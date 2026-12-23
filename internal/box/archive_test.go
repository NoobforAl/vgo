package box_test

import (
	"archive/tar"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/NoobforAl/vgo/internal/box"
)

// bzip2Box is a tar.bz2 of metadata.json and box.ovf: the standard library
// cannot write bzip2.
const bzip2Box = "QlpoOTFBWSZTWfQKVK8AAJP7gcuAAAhQAX2QCCB3N99KBAAICCAAkoapoyBo0GgAaMhpkEkqfqJ6mmTQ9Q9RtRoA" +
	"PUP3Odw7DUYAHrSQjSdyJYEY3lpmEIYBlCkqcW2kAUBgRhNxFtVzXjzlKorjMsHwyB7DSBTHXML44BZltcV6miyUfPQ9IMY4" +
	"mS8IgOQUw3hIP4u5IpwoSHoFKleA"

func TestAddFormats(t *testing.T) {
	bz2, err := base64.StdEncoding.DecodeString(bzip2Box)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"tar":    tarBytes(t, plainBox()),
		"tar.gz": gzipBytes(t, tarBytes(t, plainBox())),
		"bz2":    bz2,
		"zip":    zipBytes(t, plainBox()),
		"dots": tarBytes(t, []member{
			{name: "./", typ: tar.TypeDir},
			file("./metadata.json", virtualboxMetadata),
			{name: "./include/", typ: tar.TypeDir},
			file(`include\Vagrantfile`, "x"),
		}),
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			// The name of the file says nothing about its format.
			path := e.write("any.box", data)
			b := e.mustAdd(box.AddRequest{Name: "b", Sources: []string{path}})
			if got := readFile(t, filepath.Join(b.Dir, "metadata.json")); got != virtualboxMetadata {
				t.Errorf("metadata.json = %q", got)
			}
			assertVerified(t, e.store, b)
		})
	}
}

func TestHostileArchives(t *testing.T) {
	meta := file("metadata.json", virtualboxMetadata)
	link := func(name, target string) member { return member{name: name, link: target, typ: tar.TypeSymlink} }
	hard := func(name, target string) member { return member{name: name, link: target, typ: tar.TypeLink} }
	tarred := func(members ...member) func(*testing.T) []byte {
		return func(t *testing.T) []byte { return gzipBytes(t, tarBytes(t, append([]member{meta}, members...))) }
	}
	zipped := func(members ...member) func(*testing.T) []byte {
		return func(t *testing.T) []byte { return zipBytes(t, append([]member{meta}, members...)) }
	}
	raw := func(data string) func(*testing.T) []byte { return func(*testing.T) []byte { return []byte(data) } }

	tests := []struct {
		name string
		data func(*testing.T) []byte
		want error
	}{
		{"absolute path", tarred(file("/etc/passwd", "x")), box.ErrUnsafeArchive},
		{"absolute backslash path", tarred(file(`\evil`, "x")), box.ErrUnsafeArchive},
		{"dot dot", tarred(file("../evil", "x")), box.ErrUnsafeArchive},
		{"dot dot inside", tarred(file("a/../../evil", "x")), box.ErrUnsafeArchive},
		{"dot dot backslash", tarred(file(`..\..\evil`, "x")), box.ErrUnsafeArchive},
		{"drive letter", tarred(file(`C:\evil`, "x")), box.ErrUnsafeArchive},
		{"drive relative", tarred(file("C:evil", "x")), box.ErrUnsafeArchive},
		{"alternate stream", tarred(file("disk:stream", "x")), box.ErrUnsafeArchive},
		{"trailing dot", tarred(file(".. /evil", "x")), box.ErrUnsafeArchive},
		{"symlink out", tarred(link("l", "../outside")), box.ErrUnsafeArchive},
		{"symlink absolute", tarred(link("l", "/etc/passwd")), box.ErrUnsafeArchive},
		{"symlink drive", tarred(link("l", `C:\Windows\win.ini`)), box.ErrUnsafeArchive},
		{"symlink chain out", tarred(link("here", "."), link("l", "here/../x")), box.ErrUnsafeArchive},
		{"symlink loop", tarred(link("a", "b"), link("b", "a")), box.ErrUnsafeArchive},
		{"symlink to nothing", tarred(link("l", "missing")), box.ErrUnsafeArchive},
		{"symlink to directory", tarred(file("d/f", "x"), link("l", "d")), box.ErrUnsafeArchive},
		{"hard link out", tarred(hard("l", "../outside")), box.ErrUnsafeArchive},
		{"device", tarred(member{name: "dev", typ: tar.TypeChar}), box.ErrUnsafeArchive},
		{"block device", tarred(member{name: "dev", typ: tar.TypeBlock}), box.ErrUnsafeArchive},
		{"pipe", tarred(member{name: "p", typ: tar.TypeFifo}), box.ErrUnsafeArchive},
		{"twice", tarred(file("d", "1"), file("d", "2")), box.ErrUnsafeArchive},
		{"twice in another case", tarred(file("disk", "1"), file("DISK", "2")), box.ErrUnsafeArchive},
		{"directories differing in case", tarred(file("A/x", "1"), file("a/y", "2")), box.ErrUnsafeArchive},
		{"file over link", tarred(file("t", "1"), link("l", "t"), file("l", "2")), box.ErrUnsafeArchive},
		{"through a file", tarred(file("f", "1"), file("f/g", "2")), box.ErrUnsafeArchive},
		{"through a link", tarred(link("d", "."), file("d/evil", "x")), box.ErrUnsafeArchive},
		{"link after its use", tarred(file("d/evil", "x"), link("d", "..")), box.ErrUnsafeArchive},
		{"vgo's record", tarred(file("vgo-checksums.json", "{}")), box.ErrUnsafeArchive},
		{"a master VM", tarred(file("VirtualBox_master.json", "{}")), box.ErrUnsafeArchive},
		{"zip dot dot", zipped(file("../evil", "x")), box.ErrUnsafeArchive},
		{"zip absolute", zipped(file("/evil", "x")), box.ErrUnsafeArchive},
		{"zip symlink out", zipped(link("l", "../../x")), box.ErrUnsafeArchive},
		{"zip device", zipped(member{name: "dev", typ: tar.TypeChar}), box.ErrUnsafeArchive},
		{"zip twice", zipped(file("d", "1"), file("d", "2")), box.ErrUnsafeArchive},
		{"xz", raw("\xfd7zXZ\x00rest"), box.ErrUnpackage},
		{"zstd", raw("\x28\xb5\x2f\xfdrest"), box.ErrUnpackage},
		{"garbage", raw("this is no archive at all"), box.ErrUnpackage},
		{"empty", raw(""), box.ErrUnpackage},
		{"truncated", func(t *testing.T) []byte {
			data := gzipBytes(t, tarBytes(t, plainBox()))
			return data[:len(data)-12]
		}, box.ErrUnpackage},
		{"bad gzip checksum", func(t *testing.T) []byte {
			data := gzipBytes(t, tarBytes(t, plainBox()))
			data[len(data)-8] ^= 0xff
			return data
		}, box.ErrUnpackage},
		{"no metadata", func(t *testing.T) []byte { return tarBytes(t, []member{file("box.ovf", "x")}) }, box.ErrMetadataFileNotFound},
		{"metadata in a directory only", func(t *testing.T) []byte {
			return tarBytes(t, []member{file("sub/metadata.json", virtualboxMetadata)})
		}, box.ErrMetadataFileNotFound},
		{"metadata not JSON", func(t *testing.T) []byte { return tarBytes(t, []member{file("metadata.json", "nope")}) }, box.ErrMetadataCorrupted},
		{"metadata without provider", func(t *testing.T) []byte {
			return tarBytes(t, []member{file("metadata.json", "{}")})
		}, box.ErrMetadataMissingFields},
		{"provider leaves the store", func(t *testing.T) []byte {
			return tarBytes(t, []member{file("metadata.json", `{"provider":"../../x"}`)})
		}, box.ErrInvalidName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			path := e.write("bad.box", tt.data(t))
			_, err := e.add(box.AddRequest{Name: "bad", Sources: []string{path}})
			if !errors.Is(err, tt.want) {
				t.Fatalf("Add = %v, want %v", err, tt.want)
			}
			e.assertEmptyStore()
		})
	}
}

func TestLinksInsideTheBoxBecomeCopies(t *testing.T) {
	members := plainBox(
		file("disks/base.vmdk", "disk"),
		member{name: "soft", link: "disks/base.vmdk", typ: tar.TypeSymlink},
		member{name: "disks/up", link: "../box.ovf", typ: tar.TypeSymlink},
		member{name: "chain", link: "soft", typ: tar.TypeSymlink},
		member{name: "hard", link: "disks/base.vmdk", typ: tar.TypeLink},
	)
	for name, data := range map[string][]byte{
		"tar": tarBytes(t, members),
		"zip": zipBytes(t, members[:len(members)-1]), // zip has no hard links
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			b := e.mustAdd(box.AddRequest{Name: "l", Sources: []string{e.write("l.box", data)}})
			for file, want := range map[string]string{"soft": "disk", "disks/up": "<ovf/>", "chain": "disk"} {
				path := filepath.Join(b.Dir, filepath.FromSlash(file))
				info, err := os.Lstat(path)
				if err != nil || !info.Mode().IsRegular() || readFile(t, path) != want {
					t.Errorf("%s is not a copy: %v %v", file, info, err)
				}
			}
			if name == "tar" && !slices.Contains(tree(t, b.Dir), "hard") {
				t.Error("the hard link is missing")
			}
			assertVerified(t, e.store, b)
		})
	}
}

// Links through links must not multiply the work without end.
func TestTangledLinks(t *testing.T) {
	members := plainBox(member{name: "l0", link: ".", typ: tar.TypeSymlink})
	names := []string{"l0"}
	for _, name := range []string{"l1", "l2", "l3", "l4", "l5", "l6", "l7", "l8"} {
		target := ""
		for range 50 {
			target += names[len(names)-1] + "/"
		}
		members = append(members, member{name: name, link: target, typ: tar.TypeSymlink})
		names = append(names, name)
	}
	e := newEnv(t)
	_, err := e.add(box.AddRequest{Name: "t", Sources: []string{e.write("t.box", tarBytes(t, members))}})
	if !errors.Is(err, box.ErrUnsafeArchive) {
		t.Fatalf("Add = %v", err)
	}
	e.assertEmptyStore()
}

func FuzzAdd(f *testing.F) {
	t := &testing.T{}
	f.Add(tarBytes(t, plainBox()))
	f.Add(gzipBytes(t, tarBytes(t, plainBox(member{name: "l", link: "box.ovf", typ: tar.TypeSymlink}))))
	f.Add(zipBytes(t, plainBox()))
	f.Fuzz(func(t *testing.T, data []byte) {
		e := newEnv(t)
		b, err := e.add(box.AddRequest{Name: "f", Sources: []string{e.write("f.box", data)}})
		if err != nil {
			return
		}
		// A box that was accepted is whole, and nothing else was written.
		assertVerified(t, e.store, b)
		entries, err := os.ReadDir(filepath.Dir(e.home))
		if err != nil || len(entries) != 2 {
			t.Errorf("written outside the home: %v %v", entries, err)
		}
	})
}
