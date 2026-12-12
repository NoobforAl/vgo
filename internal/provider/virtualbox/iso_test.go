// SPDX-License-Identifier: MIT

package virtualbox

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

// readISO reads an image back through the volume descriptor of the given kind:
// 1 for the primary one, 2 for the Joliet one.
func readISO(t *testing.T, image []byte, kind byte) (label string, files map[string]string) {
	t.Helper()
	if len(image)%2048 != 0 || len(image) < 19*2048 {
		t.Fatalf("an image of %d bytes", len(image))
	}
	var volume []byte
	for n := 16; ; n++ {
		d := image[n*2048 : (n+1)*2048]
		if string(d[1:6]) != "CD001" || d[6] != 1 {
			t.Fatalf("sector %d is no volume descriptor", n)
		}
		if d[0] == 255 {
			break
		}
		if d[0] == kind {
			volume = d
		}
	}
	if volume == nil {
		t.Fatalf("no volume descriptor of kind %d", kind)
	}
	if got := binary.LittleEndian.Uint32(volume[80:]); int(got)*2048 != len(image) ||
		binary.BigEndian.Uint32(volume[84:]) != got {
		t.Errorf("volume space size = %d sectors of %d bytes", got, len(image))
	}
	text := func(b []byte) string {
		if kind == 1 {
			return string(b)
		}
		units := make([]uint16, len(b)/2)
		for i := range units {
			units[i] = binary.BigEndian.Uint16(b[2*i:])
		}
		return string(utf16.Decode(units))
	}
	label = strings.TrimRight(text(volume[40:72]), " ")

	root := volume[156:190]
	at, length := binary.LittleEndian.Uint32(root[2:]), binary.LittleEndian.Uint32(root[10:])
	dir := image[at*2048 : at*2048+length]
	// The path table must lead to the same directory.
	table := image[binary.LittleEndian.Uint32(volume[140:])*2048:]
	big := image[binary.BigEndian.Uint32(volume[148:])*2048:]
	if binary.LittleEndian.Uint32(table[2:]) != at || binary.BigEndian.Uint32(big[2:]) != at {
		t.Error("the path tables do not name the root")
	}

	files = map[string]string{}
	for n := 0; len(dir) > 0 && dir[0] > 0; n++ {
		r := dir[:dir[0]]
		dir = dir[dir[0]:]
		id := r[33 : 33+int(r[32])]
		extent, size := binary.LittleEndian.Uint32(r[2:]), binary.LittleEndian.Uint32(r[10:])
		if binary.BigEndian.Uint32(r[6:]) != extent || binary.BigEndian.Uint32(r[14:]) != size {
			t.Errorf("record %q: the byte orders differ", id)
		}
		if n < 2 {
			if r[25] != 2 || !bytes.Equal(id, []byte{byte(n)}) || extent != at {
				t.Errorf("record %d is not the directory itself or its parent: %v", n, r)
			}
			continue
		}
		name := strings.TrimSuffix(text(id), ";1")
		files[name] = string(image[extent*2048 : extent*2048+size])
	}
	return label, files
}

func TestISOImage(t *testing.T) {
	long := strings.Repeat("x", 5000)
	image, err := isoImage("cidata", []isoFile{
		{name: "user-data", data: []byte(long)},
		{name: "meta-data", data: []byte("instance-id: i-1\n")},
		{name: "empty"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for kind, names := range map[byte][]string{
		2: {"user-data", "meta-data", "empty"},
		1: {"USER_DAT.", "META_DAT.", "EMPTY."},
	} {
		label, files := readISO(t, image, kind)
		if label != "cidata" {
			t.Errorf("kind %d: label = %q", kind, label)
		}
		if len(files) != 3 || files[names[0]] != long || files[names[1]] != "instance-id: i-1\n" ||
			files[names[2]] != "" {
			t.Errorf("kind %d: files = %.60q", kind, files)
		}
	}
	if string(image[17*2048+88:17*2048+91]) != "%/E" {
		t.Error("the second descriptor is not marked as Joliet")
	}

	again, err := isoImage("cidata", []isoFile{
		{name: "user-data", data: []byte(long)},
		{name: "meta-data", data: []byte("instance-id: i-1\n")},
		{name: "empty"},
	})
	if err != nil || !bytes.Equal(image, again) {
		t.Errorf("the same files gave another image (%v)", err)
	}
}

func TestISOImageRefuses(t *testing.T) {
	for name, files := range map[string][]isoFile{
		"names that become one": {{name: "user-data-a"}, {name: "user-data-b"}},
		"too many files":        manyFiles(80),
	} {
		if _, err := isoImage("cidata", files); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := isoImage("a label that is too long", nil); err == nil {
		t.Error("a long label: no error")
	}
}

func manyFiles(n int) []isoFile {
	out := make([]isoFile, n)
	for i := range out {
		out[i] = isoFile{name: string([]rune{rune('a' + i/26), rune('a' + i%26)})}
	}
	return out
}
