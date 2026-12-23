// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
)

// Disk is one vm.disk entry.
type Disk struct {
	Type    string // "disk", "dvd" or "floppy"
	Name    Value[string]
	Size    Value[int64] // bytes
	File    Value[string]
	Primary Value[bool]
	DiskExt Value[string]
	// ProviderConfig holds the provider options, by provider name.
	ProviderConfig map[string][]source.Entry
	Pos            source.Pos
}

// CloudInit is one vm.cloud_init entry.
type CloudInit struct {
	Type        string // "user_data"
	ContentType Value[string]
	Filename    Value[string] // content_disposition_filename
	Path        Value[string]
	Inline      Value[string]
	Pos         source.Pos
}

var sizePattern = regexp.MustCompile(`^([0-9]+)\s?(KB|MB|GB|TB)$`)

var sizeShift = map[string]uint{"KB": 10, "MB": 20, "GB": 30, "TB": 40}

// readSize reads a number of bytes or a text such as "10GB", in units of 1024.
func readSize(v source.Value) (int64, error) {
	bad := errors.New(`expected a size such as "10GB" (KB, MB, GB or TB) or a positive number of bytes`)
	if v.Kind == source.Int && v.Int > 0 {
		return v.Int, nil
	}
	if v.Kind != source.String {
		return 0, bad
	}
	m := sizePattern.FindStringSubmatch(strings.TrimSpace(v.Str))
	if m == nil {
		return 0, bad
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	shift := sizeShift[m[2]]
	if err != nil || n <= 0 || n > math.MaxInt64>>shift {
		return 0, bad
	}
	return n << shift, nil
}

var diskFields = fields[Disk]{
	key("name", func(d *Disk) *Value[string] { return &d.Name }, readString),
	key("size", func(d *Disk) *Value[int64] { return &d.Size }, readSize),
	key("file", func(d *Disk) *Value[string] { return &d.File }, readString),
	key("primary", func(d *Disk) *Value[bool] { return &d.Primary }, readBool),
	key("disk_ext", func(d *Disk) *Value[string] { return &d.DiskExt }, readName),
}

var cloudInitFields = fields[CloudInit]{
	key("content_type", func(c *CloudInit) *Value[string] { return &c.ContentType }, readString),
	key("content_disposition_filename", func(c *CloudInit) *Value[string] { return &c.Filename }, readString),
	key("path", func(c *CloudInit) *Value[string] { return &c.Path }, readString),
	key("inline", func(c *CloudInit) *Value[string] { return &c.Inline }, readString),
}

func (d *decoder) disk(vm *VM, c source.Call) {
	d.noBlock(c)
	d.maxArgs(c, 1)
	disk := &Disk{Type: "disk", Pos: c.Pos, ProviderConfig: map[string][]source.Entry{}}
	if len(c.Args) > 0 {
		kind, ok := d.argName(c, 0, "a disk type")
		if !ok {
			return
		}
		disk.Type = kind
	}
	for _, e := range c.Kwargs {
		provider, option, scoped := strings.Cut(e.Key, "__")
		if (scoped || e.Value.Kind == source.Map) && !slices.Contains(source.KnownProviders, provider) {
			d.warnf(e.Pos, "disk option %q is ignored: provider %q is not supported", e.Key, provider)
		}
		switch {
		case scoped && !strings.Contains(option, "__"):
			disk.ProviderConfig[provider] = append(disk.ProviderConfig[provider],
				source.Entry{Key: option, Value: e.Value, Pos: e.Pos})
		case e.Value.Kind == source.Map:
			disk.ProviderConfig[e.Key] = append(disk.ProviderConfig[e.Key], e.Value.Map...)
		case scoped:
			d.errorf(e.Pos, "disk option %q is not of the form provider__option", e.Key)
		default:
			assign(d, diskFields, disk, "disk", e.Key, e.Value, e.Pos)
		}
	}
	vm.Disks = append(vm.Disks, disk)
}

func (d *decoder) cloudInit(vm *VM, c source.Call) {
	d.maxArgs(c, 1)
	ci := &CloudInit{Type: "user_data", Pos: c.Pos}
	if len(c.Args) > 0 && c.Args[0].Kind != source.Null {
		kind, ok := d.argName(c, 0, "a type")
		if !ok {
			return
		}
		ci.Type = kind
	}
	for _, e := range append(slices.Clone(c.Kwargs), d.bodyEntries(c.Block, "cloud_init")...) {
		assign(d, cloudInitFields, ci, "cloud_init", e.Key, e.Value, e.Pos)
	}
	vm.CloudInits = append(vm.CloudInits, ci)
}

var unsafeInName = regexp.MustCompile(`(?i)[^-a-z0-9_]`)

// diskExts are the image formats of a provider, the default first.
var diskExts = map[string][]string{
	"virtualbox": {"vdi", "vmdk", "vhd"},
	"hyperv":     {"vhdx", "vhd"},
}

func (d *Disk) finalize(provider string) {
	boolDefault(&d.Primary, false)
	if name, ok := d.Name.Get(); ok {
		d.Name.V = unsafeInName.ReplaceAllString(name, "_")
	} else if d.Name.State == Unset && d.Primary.V {
		d.Name = set("vagrant_primary", d.Pos)
	}
	if ext, ok := d.DiskExt.Get(); ok {
		d.DiskExt.V = strings.ToLower(ext)
		return
	}
	ext := "vdi"
	if exts := diskExts[provider]; len(exts) > 0 {
		ext = exts[0]
	}
	d.DiskExt = set(ext, d.Pos)
}

func (c *checker) disks(disks []*Disk) {
	names, files := map[string]bool{}, map[string]bool{}
	primaries := 0
	for _, d := range disks {
		switch d.Type {
		case "disk", "dvd":
		case "floppy":
			if c.env.provider == "virtualbox" {
				c.missingf(d.Pos, "floppy disks are not implemented yet for the virtualbox provider")
			}
		default:
			c.errorf(d.Pos, "unknown disk type %q; accepted: disk, dvd, floppy", d.Type)
		}
		if d.Primary.V && d.Type == "disk" {
			if primaries++; primaries > 1 {
				c.errorf(d.Pos, "only one disk may be primary")
			}
		}
		name := d.Name.V
		switch {
		case name == "":
			c.errorf(d.Pos, "a disk needs a name")
		case names[name]:
			c.errorf(d.Pos, "disk name %q is used more than once; a later layer cannot override a disk", name)
		}
		names[name] = true
		if exts := diskExts[c.env.provider]; len(exts) > 0 && !slices.Contains(exts, d.DiskExt.V) {
			c.errorf(d.DiskExt.Pos, "disk %q: unknown disk_ext %q; accepted: %s", name, d.DiskExt.V, strings.Join(exts, ", "))
		}
		if d.Type == "disk" && d.Size.State != Set {
			c.errorf(d.Pos, `disk %q needs a size such as "10GB"`, name)
		}
		if d.Type == "dvd" && d.File.State != Set {
			c.errorf(d.Pos, "dvd %q needs a file", name)
		}
		if d.Type == "dvd" && d.Primary.V {
			c.errorf(d.Primary.Pos, "dvd %q cannot be primary", name)
		}
		if file, ok := d.File.Get(); ok {
			c.wantFile(d.File, "disk file")
			if files[file] {
				c.errorf(d.File.Pos, "disk file %q is used more than once", file)
			}
			files[file] = true
		}
		if len(d.ProviderConfig) > 0 && d.ProviderConfig[c.env.provider] == nil {
			c.warnf(d.Pos, "disk %q has no options for the active provider %q", name, c.env.provider)
		}
	}
}

var contentTypes = []string{
	"text/cloud-boothook", "text/cloud-config", "text/cloud-config-archive", "text/jinja2",
	"text/part-handler", "text/upstart-job", "text/x-include-once-url", "text/x-include-url",
	"text/x-shellscript",
}

func (c *checker) cloudInits(entries []*CloudInit) {
	for _, ci := range entries {
		if ci.Type != "user_data" {
			c.errorf(ci.Pos, "unknown cloud_init type %q; accepted: user_data", ci.Type)
		}
		if t, ok := ci.ContentType.Get(); !ok {
			c.errorf(ci.Pos, "cloud_init needs a content_type; accepted: %s", strings.Join(contentTypes, ", "))
		} else if !slices.Contains(contentTypes, t) {
			c.errorf(ci.ContentType.Pos, "unknown cloud_init content_type %q; accepted: %s", t, strings.Join(contentTypes, ", "))
		}
		if ci.Path.State == Set && ci.Inline.State == Set {
			c.errorf(ci.Path.Pos, "cloud_init: set path or inline, not both")
		}
		c.wantFile(ci.Path, "cloud_init path")
	}
}
