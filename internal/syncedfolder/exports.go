// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package syncedfolder

import (
	"cmp"
	"fmt"
	"hash/crc32"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// /etc/exports holds a block for each machine between two marker lines, as with
// Vagrant. The markers differ from Vagrant's, so that neither program takes the
// blocks of the other for old ones of its own.
const (
	beginMark = "# VGO-BEGIN: "
	endMark   = "# VGO-END: "
)

// blockKey names the block of a machine.
type blockKey struct {
	uid     string // the user vgo runs as
	home    string // which state directory of vgo knows the machine
	machine string // the ID of the machine
}

func (k blockKey) String() string { return k.uid + " " + k.home + " " + k.machine }

// plainID is what an ID of a machine looks like that can stand in a marker.
var plainID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)

// block is the text of a block, with both markers.
func block(key blockKey, lines []string) string {
	return beginMark + key.String() + "\n" + strings.Join(lines, "\n") + "\n" + endMark + key.String() + "\n"
}

// editBlocks gives every block of vgo to replace, which returns the text to put
// in its place. Nothing outside a block is touched. A block that does not end is
// an error: what belongs to it cannot be known.
func editBlocks(content string, replace func(key blockKey, text string) string) (string, error) {
	var out, inside strings.Builder
	var open *blockKey
	for line := range strings.Lines(content) {
		text := strings.TrimRight(line, "\r\n")
		if open == nil {
			mark, ok := strings.CutPrefix(text, beginMark)
			fields := strings.Fields(mark)
			if !ok {
				out.WriteString(line)
				continue
			}
			if len(fields) != 3 {
				return "", ErrExportsDamaged.With("line", text)
			}
			open = &blockKey{uid: fields[0], home: fields[1], machine: fields[2]}
			inside.Reset()
			inside.WriteString(line)
			continue
		}
		if strings.HasPrefix(text, beginMark) {
			return "", ErrExportsDamaged.With("line", beginMark+open.String())
		}
		inside.WriteString(line)
		if text == endMark+open.String() {
			out.WriteString(replace(*open, inside.String()))
			open = nil
		}
	}
	if open != nil {
		return "", ErrExportsDamaged.With("line", beginMark+open.String())
	}
	return out.String(), nil
}

// appendBlock adds a block at the end.
func appendBlock(content, text string) string {
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	// A backslash at the end of the last line would make the marker part of it.
	if strings.HasSuffix(strings.TrimRight(content, "\r\n"), `\`) {
		content += "\n"
	}
	return content + text
}

// nfsExport is one directory opened to a machine.
type nfsExport struct {
	folder  string // how it is named in messages
	path    string
	options []string
}

// octalPath writes a path as exports(5) of Linux reads it: every byte that could
// end the path, start a comment or be an option becomes its number.
func octalPath(path string) string {
	var out strings.Builder
	for i := range len(path) {
		switch c := path[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.IndexByte("/._-", c) >= 0:
			out.WriteByte(c)
		default:
			fmt.Fprintf(&out, `\%03o`, c)
		}
	}
	return out.String()
}

var octal = regexp.MustCompile(`\\[0-3][0-7]{2}`)

// fromOctal undoes octalPath, and what the server writes into its own table.
func fromOctal(path string) string {
	return octal.ReplaceAllStringFunc(path, func(s string) string {
		n, err := strconv.ParseUint(s[1:], 8, 8)
		if err != nil {
			return s
		}
		return string([]byte{byte(n)})
	})
}

// plainOption is one export option, such as "rw", "anonuid=1000" or
// "sec=krb5:krb5p". Nothing in it can end the list it stands in.
var plainOption = regexp.MustCompile(`^[a-z][a-z0-9_]*(=[A-Za-z0-9_./:@+-]+)?$`)

// exportOptions splits the options at the commas and refuses what is none.
func exportOptions(folder string, written []string) ([]string, error) {
	var out []string
	for _, item := range written {
		for one := range strings.SplitSeq(item, ",") {
			if !plainOption.MatchString(one) {
				return nil, ErrInvalid.With("folder", folder).With("reason", fmt.Sprintf("%q is not an option of an NFS export", one))
			}
			out = append(out, one)
		}
	}
	return out, nil
}

func hasOption(options []string, names ...string) bool {
	return slices.ContainsFunc(options, func(o string) bool {
		name, _, _ := strings.Cut(o, "=")
		return slices.Contains(names, name)
	})
}

// linuxOptions are the options of a Linux export, as Vagrant makes them. An
// empty uid or gid leaves the mapping to the server.
func linuxOptions(folder, path string, written []string, uid, gid string) ([]string, error) {
	if written == nil {
		written = []string{"rw", "no_subtree_check", "all_squash"}
	}
	out, err := exportOptions(folder, written)
	if err != nil {
		return nil, err
	}
	if uid != "" && !hasOption(out, "anonuid") {
		out = append(out, "anonuid="+uid)
	}
	if gid != "" && !hasOption(out, "anongid") {
		out = append(out, "anongid="+gid)
	}
	if !hasOption(out, "fsid") {
		// 0 would make the directory the root of everything NFS 4 shows.
		out = append(out, "fsid="+strconv.FormatUint(uint64(max(crc32.ChecksumIEEE([]byte(path)), 1)), 10))
	}
	return out, nil
}

// darwinOptions are the options of a macOS export.
func darwinOptions(folder string, written []string, uid, gid string) ([]string, error) {
	if written == nil {
		written = []string{"alldirs"}
	}
	out, err := exportOptions(folder, written)
	if err != nil {
		return nil, err
	}
	if uid != "" && !hasOption(out, "mapall", "maproot") {
		id := uid
		if gid != "" {
			id += ":" + gid
		}
		out = append(out, "mapall="+id)
	}
	return out, nil
}

// uniqueExports drops a directory named twice, and refuses one that is to be
// opened in two ways.
func uniqueExports(exports []nfsExport) ([]nfsExport, error) {
	out := make([]nfsExport, 0, len(exports))
	for _, e := range exports {
		i := slices.IndexFunc(out, func(o nfsExport) bool { return o.path == e.path })
		if i < 0 {
			out = append(out, e)
		} else if !slices.Equal(out[i].options, e.options) {
			return nil, ErrNFSDupePerms.With("hostpath", e.path)
		}
	}
	return out, nil
}

// linuxLines are the lines of the exports for the addresses.
func linuxLines(exports []nfsExport, clients []netip.Addr) []string {
	var out []string
	for _, a := range clients {
		for _, e := range exports {
			out = append(out, octalPath(e.path)+" "+a.String()+"("+strings.Join(e.options, ",")+")")
		}
	}
	return out
}

// darwinLines are the lines for macOS, which has no way to write every byte.
func darwinLines(exports []nfsExport, clients []netip.Addr) ([]string, error) {
	exports = slices.Clone(exports)
	// The directory closest to the root comes first.
	slices.SortStableFunc(exports, func(a, b nfsExport) int { return cmp.Compare(len(a.path), len(b.path)) })
	addresses := make([]string, len(clients))
	for i, a := range clients {
		addresses[i] = a.String()
	}
	var out []string
	for i, e := range exports {
		if hasControl(e.path) || strings.ContainsAny(e.path, `"\`) {
			return nil, ErrInvalid.With("folder", e.folder).
				With("reason", `macOS cannot export a directory with a quote or "\" in its path`)
		}
		for _, above := range exports[:i] {
			if strings.HasPrefix(e.path, strings.TrimSuffix(above.path, "/")+"/") && !slices.Equal(e.options, above.options) {
				return nil, ErrNFSDupePerms.With("hostpath", e.path)
			}
		}
		out = append(out, `"`+e.path+`" -`+strings.Join(e.options, " -")+" "+strings.Join(addresses, " "))
	}
	return out, nil
}

// served reports whether the table of the server has every export for every
// address.
func served(table string, exports []nfsExport, clients []netip.Addr) bool {
	have := map[string]bool{}
	for line := range strings.Lines(table) {
		path, client, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if address, _, open := strings.Cut(client, "("); ok && open {
			have[fromOctal(path)+"\x00"+address] = true
		}
	}
	for _, e := range exports {
		for _, a := range clients {
			if !have[e.path+"\x00"+a.String()] {
				return false
			}
		}
	}
	return true
}
