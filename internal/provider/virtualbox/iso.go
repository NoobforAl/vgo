// SPDX-License-Identifier: MIT

package virtualbox

// A writer of small ISO 9660 images with Joliet names (ECMA-119), for the
// cloud-init seed: a label and a few files in the root directory. vgo writes it
// itself so that no tool of the host is needed.

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
)

const (
	isoSector = 2048
	// The fixed places of an image, in sectors. The files follow.
	isoPVD        = 16
	isoJoliet     = 17
	isoEnd        = 18
	isoPathL      = 19
	isoPathM      = 20
	isoJolietL    = 21
	isoJolietM    = 22
	isoRoot       = 23
	isoJolietRoot = 24
	isoData       = 25

	isoPathSize = 10 // a path table with only the root
)

type isoFile struct {
	name string
	data []byte
}

// isoImage makes an image with the volume label and the files. The same input
// gives the same bytes: no time is recorded.
func isoImage(label string, files []isoFile) ([]byte, error) {
	if len(label) > 16 {
		return nil, fmt.Errorf("the volume label %q is longer than 16 characters", label)
	}
	// The files are shared by both directory trees.
	at := make([]int, len(files))
	next := isoData
	for i, f := range files {
		at[i] = next
		next += sectors(len(f.data))
	}

	image := make([]byte, next*isoSector)
	sector := func(n int) []byte { return image[n*isoSector : (n+1)*isoSector] }

	plain, err := isoDirectory(isoRoot, files, at, shortName)
	if err != nil {
		return nil, err
	}
	joliet, err := isoDirectory(isoJolietRoot, files, at, func(name string) []byte { return ucs2(name + ";1") })
	if err != nil {
		return nil, err
	}
	copy(sector(isoRoot), plain)
	copy(sector(isoJolietRoot), joliet)

	volume(sector(isoPVD), 1, label, next, isoPathL, isoPathM, isoRoot, asciiField)
	volume(sector(isoJoliet), 2, label, next, isoJolietL, isoJolietM, isoJolietRoot, ucsField)
	// The escape sequence of UCS-2 level 3.
	copy(sector(isoJoliet)[88:], "%/E")
	copy(sector(isoEnd), "\xffCD001\x01")

	pathTable(sector(isoPathL), binary.LittleEndian, isoRoot)
	pathTable(sector(isoPathM), binary.BigEndian, isoRoot)
	pathTable(sector(isoJolietL), binary.LittleEndian, isoJolietRoot)
	pathTable(sector(isoJolietM), binary.BigEndian, isoJolietRoot)

	for i, f := range files {
		copy(image[at[i]*isoSector:], f.data)
	}
	return image, nil
}

func sectors(n int) int { return (n + isoSector - 1) / isoSector }

// shortName is the name of the first tree: eight of A-Z, 0-9 and "_".
func shortName(name string) []byte {
	out := strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, strings.ToUpper(name))
	return []byte(out[:min(len(out), 8)] + ".;1")
}

func ucs2(s string) []byte {
	var out []byte
	for _, u := range utf16.Encode([]rune(s)) {
		out = binary.BigEndian.AppendUint16(out, u)
	}
	return out
}

// isoDirectory is the one sector of a root directory: itself, its parent and
// the files, sorted by name.
func isoDirectory(self int, files []isoFile, at []int, name func(string) []byte) ([]byte, error) {
	type entry struct {
		id       []byte
		at, size int
	}
	entries := make([]entry, 0, len(files))
	for i, f := range files {
		entries = append(entries, entry{name(f.name), at[i], len(f.data)})
	}
	slices.SortFunc(entries, func(a, b entry) int { return bytes.Compare(a.id, b.id) })

	out := isoRecord([]byte{0}, self, isoSector, true)
	out = append(out, isoRecord([]byte{1}, self, isoSector, true)...)
	for i, e := range entries {
		if i > 0 && bytes.Equal(e.id, entries[i-1].id) {
			return nil, fmt.Errorf("two files of the image get the name %q", e.id)
		}
		if len(e.id) > 200 {
			return nil, fmt.Errorf("a file name of the image is too long")
		}
		out = append(out, isoRecord(e.id, e.at, e.size, false)...)
	}
	if len(out) > isoSector {
		return nil, fmt.Errorf("too many files for the image")
	}
	return out, nil
}

// bothOrders32 writes a number little endian and then big endian.
func bothOrders32(b []byte, n int) {
	binary.LittleEndian.PutUint32(b, uint32(n))  // #nosec G115 -- an image is a few sectors
	binary.BigEndian.PutUint32(b[4:], uint32(n)) // #nosec G115 -- the same number
}

func bothOrders16(b []byte, n uint16) {
	binary.LittleEndian.PutUint16(b, n)
	binary.BigEndian.PutUint16(b[2:], n)
}

// isoRecord is one entry of a directory.
func isoRecord(id []byte, at, size int, directory bool) []byte {
	// A record has an even length.
	length := 33 + len(id)
	length += length % 2
	r := make([]byte, length)
	r[0] = byte(length) // #nosec G115 -- the names are at most 200 bytes
	bothOrders32(r[2:], at)
	bothOrders32(r[10:], size)
	copy(r[18:], []byte{70, 1, 1}) // 1970-01-01
	if directory {
		r[25] = 2
	}
	bothOrders16(r[28:], 1)
	r[32] = byte(len(id)) // #nosec G115 -- the same number
	copy(r[33:], id)
	return r
}

func asciiField(b []byte, s string) {
	for i := copy(b, s); i < len(b); i++ {
		b[i] = ' '
	}
}

func ucsField(b []byte, s string) {
	n := copy(b, ucs2(s))
	for ; n+1 < len(b); n += 2 {
		b[n], b[n+1] = 0, ' '
	}
}

// volume fills a volume descriptor: kind 1 is the primary one, 2 the Joliet one.
func volume(b []byte, kind byte, label string, size, pathL, pathM, root int, text func([]byte, string)) {
	b[0] = kind
	copy(b[1:], "CD001")
	b[6] = 1
	text(b[8:40], "")
	text(b[40:72], label)
	bothOrders32(b[80:], size)
	bothOrders16(b[120:], 1)
	bothOrders16(b[124:], 1)
	bothOrders16(b[128:], isoSector)
	bothOrders32(b[132:], isoPathSize)
	binary.LittleEndian.PutUint32(b[140:], uint32(pathL)) // #nosec G115 -- a fixed sector
	binary.BigEndian.PutUint32(b[148:], uint32(pathM))    // #nosec G115 -- a fixed sector
	copy(b[156:], isoRecord([]byte{0}, root, isoSector, true))
	// The names of the set, the publisher and three files: all empty.
	for _, f := range [][2]int{{190, 318}, {318, 446}, {446, 574}, {574, 702}, {702, 739}, {739, 776}, {776, 813}} {
		text(b[f[0]:f[1]], "")
	}
	// Four dates that are not given: sixteen zeros and a time zone.
	for _, start := range []int{813, 830, 847, 864} {
		copy(b[start:], "0000000000000000")
	}
	b[881] = 1
}

// pathTable lists the directories, of which there is the root.
func pathTable(b []byte, order binary.ByteOrder, root int) {
	b[0] = 1                             // the length of its name
	order.PutUint32(b[2:], uint32(root)) // #nosec G115 -- a fixed sector
	order.PutUint16(b[6:], 1)            // the root is its own parent
}
