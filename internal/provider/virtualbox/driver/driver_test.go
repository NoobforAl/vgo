// SPDX-License-Identifier: MIT

package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/NoobforAl/vgo/internal/platform"
	"github.com/NoobforAl/vgo/internal/process"
	"github.com/NoobforAl/vgo/internal/process/processtest"
)

const testID = "0a1b2c3d-1111-2222-3333-444455556666"

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// scripted answers the runs of VBoxManage in order, and records them.
type scripted struct {
	t       *testing.T
	answers []process.Result
	lines   []string
}

func (s *scripted) LookPath(string) (string, error) { return "VBoxManage", nil }

func (s *scripted) Run(_ context.Context, c process.Command) (process.Result, error) {
	s.t.Helper()
	if !c.Shield {
		s.t.Errorf("command %q is not shielded from Ctrl-C", c.Args)
	}
	s.lines = append(s.lines, strings.Join(c.Args, " "))
	if len(s.answers) == 0 {
		s.t.Fatalf("unexpected command %q", c.Args)
	}
	res := s.answers[0]
	s.answers = s.answers[1:]
	if c.Stderr != nil {
		// In pieces, as a program writes its progress.
		for data := res.Stderr; len(data) > 0; {
			n := min(3, len(data))
			if _, err := c.Stderr.Write(data[:n]); err != nil {
				s.t.Fatal(err)
			}
			data = data[n:]
		}
		res.Stderr = nil
	}
	return res, nil
}

func out(stdout string) process.Result { return process.Result{Stdout: []byte(stdout)} }

func failed(stderr string) process.Result {
	return process.Result{ExitCode: 1, Stderr: []byte(stderr)}
}

// open returns a driver that answers with the results after its version.
func open(t *testing.T, answers ...process.Result) (*Driver, *scripted) {
	t.Helper()
	s := &scripted{t: t, answers: append([]process.Result{out("7.2.22r175245\r\n")}, answers...)}
	d, err := Open(t.Context(), Options{
		Runner:   s,
		Platform: testPlatform("linux", nil),
		Wait:     func(context.Context, time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	s.lines = nil
	return d, s
}

func testPlatform(goos string, env map[string]string) platform.Platform {
	return platform.Platform{OS: goos, LookupEnv: func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}}
}

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{
		"7.2.22r175245\r\n":                   "7.2.22",
		"4.1.8r1234_OSE\n":                    "4.1.8",
		"7.0.14_Ubuntur161095\n":              "7.0.14",
		"WARNING: something\n\n6.1.50r1610\n": "6.1.50",
		"":                                    "",
	} {
		if got := ParseVersion(in); got != want {
			t.Errorf("ParseVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOpenRefuses(t *testing.T) {
	tests := []struct {
		name    string
		answers []process.Result
		want    error
	}{
		{"old version", []process.Result{out("3.2.1r1\n")}, ErrInvalidVersion},
		{"future version", []process.Result{out("8.0.0r1\n")}, ErrInvalidVersion},
		{"broken version", []process.Result{out("4.2.14r1\n")}, ErrBrokenVersion},
		{"kernel module", []process.Result{{
			Stdout: []byte("7.0.0r1\n"),
			Stderr: []byte("WARNING: The vboxdrv kernel module is not loaded."),
		}}, ErrKernelModule},
		{"incomplete", []process.Result{out("Please install the dkms package\n")}, ErrInstallIncomplete},
		{"silent three times", []process.Result{out(""), out(""), out("")}, ErrNotDetected},
		{"failing", []process.Result{failed("boom"), failed("boom"), failed("boom")}, ErrNotDetected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &scripted{t: t, answers: tt.answers}
			_, err := Open(t.Context(), Options{Runner: s, Platform: testPlatform("linux", nil)})
			if !errors.Is(err, tt.want) {
				t.Errorf("Open = %v, want %v", err, tt.want)
			}
			if len(s.answers) != 0 {
				t.Errorf("%d answers were not asked for", len(s.answers))
			}
		})
	}
}

func TestOpenWithoutVBoxManage(t *testing.T) {
	_, err := Open(t.Context(), Options{Runner: &processtest.Fake{}, Platform: testPlatform("linux", nil)})
	if !errors.Is(err, ErrNotDetected) {
		t.Errorf("Open = %v, want ErrNotDetected", err)
	}
}

func TestFindOnWindows(t *testing.T) {
	at := func(dir string) string { return filepath.Join(dir, "VBoxManage.exe") }
	tests := []struct {
		name string
		env  map[string]string
		file string
		want string
	}{
		{"install path", map[string]string{"VBOX_INSTALL_PATH": "D:/a;D:/vb"}, at("D:/vb"), at("D:/vb")},
		{"msi path", map[string]string{"VBOX_MSI_INSTALL_PATH": "E:/vb"}, at("E:/vb"), at("E:/vb")},
		{"program files", map[string]string{"SYSTEMDRIVE": "F:"}, at("F:/Program Files/Oracle/VirtualBox"),
			at("F:/Program Files/Oracle/VirtualBox")},
		{"nowhere", nil, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Find(&processtest.Fake{}, testPlatform("windows", tt.env),
				func(p string) bool { return p == tt.file })
			if got != tt.want {
				t.Errorf("Find = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseInfo(t *testing.T) {
	info := ParseInfo(fixture(t, "showvminfo.txt"))
	if info.State != "running" || info.Inaccessible || info.GuestAdditionsVersion != "7.0.14" {
		t.Errorf("info = %+v", info)
	}
	if want := map[int]string{1: "nat", 2: "hostonly", 3: "nat", 4: "none"}; !reflect.DeepEqual(info.NICs, want) {
		t.Errorf("NICs = %v, want %v", info.NICs, want)
	}
	want := []Forward{
		{Adapter: 1, Name: "ssh", Protocol: "tcp", HostIP: "127.0.0.1", HostPort: 2222, GuestPort: 22},
		{Adapter: 1, Name: "tcp8080", Protocol: "tcp", HostPort: 8080, GuestPort: 80},
		{Adapter: 3, Name: "with,comma", Protocol: "udp", HostIP: "0.0.0.0", HostPort: 5300,
			GuestIP: "10.0.2.15", GuestPort: 53},
	}
	if !reflect.DeepEqual(info.Forwards, want) {
		t.Errorf("Forwards = %+v\nwant %+v", info.Forwards, want)
	}
	if !ParseInfo("name=\"<inaccessible>\"\n").Inaccessible {
		t.Error("an inaccessible machine is not reported as one")
	}
}

func TestInfoTellsMissingFromFailing(t *testing.T) {
	missing := failed("VBoxManage: error: Could not find a registered machine with UUID {" + testID + "}\n" +
		"VBoxManage: error: Details: code VBOX_E_OBJECT_NOT_FOUND (0x80bb0001)\n")
	d, s := open(t, missing)
	if _, err := d.Info(t.Context(), testID); !errors.Is(err, ErrVMNotFound) {
		t.Errorf("Info of a missing machine = %v, want ErrVMNotFound", err)
	}
	if len(s.lines) != 1 {
		t.Errorf("a missing machine was asked about %d times", len(s.lines))
	}

	busy := failed("VBoxManage: error: The object is busy\n")
	d, s = open(t, busy, busy, busy)
	_, err := d.Info(t.Context(), testID)
	if !errors.Is(err, ErrCommand) || errors.Is(err, ErrVMNotFound) {
		t.Errorf("Info = %v, want the VBoxManage error", err)
	}
	if len(s.lines) != 3 {
		t.Errorf("tried %d times, want 3", len(s.lines))
	}
	for _, part := range []string{"showvminfo " + testID, "The object is busy"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}
}

func TestErrorWithExitZero(t *testing.T) {
	bad := process.Result{Stderr: []byte("VBoxManage.exe: error: something broke\r\n")}
	d, _ := open(t, bad, bad, bad)
	if _, err := d.ListVMs(t.Context()); !errors.Is(err, ErrCommand) {
		t.Errorf("ListVMs = %v, want the VBoxManage error", err)
	}
}

func TestOnlyIDsAreDeleted(t *testing.T) {
	d, s := open(t)
	for _, id := range []string{"", "my-own-vm", testID + " --delete"} {
		if err := d.Delete(t.Context(), id); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Delete(%q) = %v, want ErrInvalidID", id, err)
		}
	}
	if len(s.lines) != 0 {
		t.Errorf("VBoxManage ran: %q", s.lines)
	}
}

func TestListVMs(t *testing.T) {
	d, _ := open(t, out("\"a b\" {"+testID+"}\r\n\"<inaccessible>\" {00000000-0000-0000-0000-000000000001}\r\n"))
	vms, err := d.ListVMs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []VM{{"a b", testID}, {"<inaccessible>", "00000000-0000-0000-0000-000000000001"}}
	if !slices.Equal(vms, want) {
		t.Errorf("ListVMs = %v, want %v", vms, want)
	}
}

func TestImport(t *testing.T) {
	progress := "0%...10%...100%\r\nInterpreting box.ovf...\r\nOK.\r\n0%...10%...50%...100%\r\n"
	d, s := open(t, out(fixture(t, "import-dry-run.txt")), process.Result{Stderr: []byte(progress)})
	plan, err := d.PlanImport(t.Context(), "box.ovf")
	if err != nil {
		t.Fatal(err)
	}
	want := ImportPlan{
		SuggestedName: "generic-alpine319-virtualbox-x64",
		SettingsFile:  `C:\Users\user\VirtualBox VMs\generic-alpine319-virtualbox-x64\generic-alpine319-virtualbox-x64.vbox`,
		Disks:         []ImportDisk{{Unit: "11", Path: "generic-alpine319-virtualbox-x64-disk001.vmdk"}},
	}
	if !reflect.DeepEqual(plan, want) {
		t.Fatalf("plan = %+v, want %+v", plan, want)
	}
	var percent []int
	err = d.Import(t.Context(), "box.ovf", "new", plan, func(n int) { percent = append(percent, n) })
	if err != nil {
		t.Fatal(err)
	}
	// Reading the appliance has its own percentages, which are not the import.
	if !slices.Equal(percent, []int{10, 50, 100}) {
		t.Errorf("progress = %v", percent)
	}
	line := "import box.ovf --vsys 0 --vmname new --vsys 0 --unit 11 " +
		`--disk C:\Users\user\VirtualBox VMs\new\generic-alpine319-virtualbox-x64-disk001.vmdk`
	if s.lines[1] != line {
		t.Errorf("ran %q\nwant %q", s.lines[1], line)
	}
}

func TestImportTarget(t *testing.T) {
	plan := ImportPlan{SuggestedName: "base", SettingsFile: "/home/u/VMs/base/base.vbox"}
	for disk, want := range map[string]string{
		"d.vmdk":                        "/home/u/VMs/new/d.vmdk",
		"sub/d.vmdk":                    "/home/u/VMs/new/sub/d.vmdk",
		"/home/u/VMs/base/d.vmdk":       "/home/u/VMs/new/d.vmdk",
		`C:\VMs\base\d.vmdk`:            `C:\VMs\new\d.vmdk`,
		"/elsewhere/kept/as/it/is.vmdk": "/elsewhere/kept/as/it/is.vmdk",
	} {
		got, err := target(plan, disk, "new")
		if err != nil || got != want {
			t.Errorf("target(%q) = %q, %v; want %q", disk, got, err, want)
		}
	}
}

// A bare file name with no folder to put it in must not reach VirtualBox.
func TestImportNeedsAFolderForABareDiskName(t *testing.T) {
	d, s := open(t)
	plan := ImportPlan{SuggestedName: "base", Disks: []ImportDisk{{Unit: "1", Path: "d.vmdk"}}}
	if err := d.Import(t.Context(), "box.ovf", "new", plan, nil); !errors.Is(err, ErrImportFolder) {
		t.Errorf("Import = %v", err)
	}
	if len(s.lines) != 0 {
		t.Errorf("ran %q", s.lines)
	}
}

func TestImportIsNotRetried(t *testing.T) {
	d, s := open(t, failed("VBoxManage: error: no space\n"))
	err := d.Import(t.Context(), "box.ovf", "new", ImportPlan{}, nil)
	if !errors.Is(err, ErrCommand) || !strings.Contains(err.Error(), "no space") {
		t.Errorf("Import = %v", err)
	}
	if len(s.lines) != 1 {
		t.Errorf("imported %d times", len(s.lines))
	}
}

func TestCloneLinked(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000001"
	d, s := open(t, process.Result{Stderr: []byte("0%...50%...100%\r\n")}, failed("VBoxManage: error: no space\n"))
	var percent []int
	if err := d.CloneLinked(t.Context(), id, "base", "new", func(n int) { percent = append(percent, n) }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(percent, []int{50, 100}) {
		t.Errorf("progress = %v", percent)
	}
	// A second attempt could make a second machine.
	if err := d.CloneLinked(t.Context(), id, "base", "new", nil); !errors.Is(err, ErrCommand) {
		t.Errorf("CloneLinked = %v", err)
	}
	line := "clonevm " + id + " --snapshot base --options link --name new --register"
	if !slices.Equal(s.lines, []string{line, line}) {
		t.Errorf("ran %q", s.lines)
	}
	if err := d.CloneLinked(t.Context(), "--help", "base", "new", nil); !errors.Is(err, ErrInvalidID) {
		t.Errorf("CloneLinked = %v", err)
	}
}

func TestRenamedDisk(t *testing.T) {
	for in, want := range map[string]string{
		`C:\vms\box\box\disk.vmdk`: `C:\vms\box\new\disk.vmdk`,
		"/vms/box/disk.vmdk":       "/vms/new/disk.vmdk",
		"box-disk.vmdk":            "box-disk.vmdk",
	} {
		if got := renamed(in, "box", "new"); got != want {
			t.Errorf("renamed(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStart(t *testing.T) {
	// VirtualBox 6 and 7 may start the machine and still exit with an error.
	d, _ := open(t, process.Result{ExitCode: 1, Stdout: []byte("VM \"x\" has been successfully started.\r\n")})
	if err := d.Start(t.Context(), testID, "headless"); err != nil {
		t.Errorf("Start = %v", err)
	}
	broken := failed("VBoxManage: error: VT-x is not available\n")
	d, s := open(t, broken, broken, broken)
	err := d.Start(t.Context(), testID, "gui")
	if !errors.Is(err, ErrCommand) || !strings.Contains(err.Error(), "VT-x") {
		t.Errorf("Start = %v", err)
	}
	if s.lines[0] != "startvm "+testID+" --type gui" {
		t.Errorf("ran %q", s.lines[0])
	}
}

// silent is a VBoxManage that never ends, and ends only when it is stopped.
type silent struct {
	scripted
	stdout string
	runs   int
}

func (s *silent) Run(ctx context.Context, c process.Command) (process.Result, error) {
	if c.Args[0] != "startvm" {
		return s.scripted.Run(ctx, c)
	}
	s.runs++
	if c.WaitDelay == 0 {
		s.t.Error("vgo would wait forever for a program that VBoxManage left behind")
	}
	<-ctx.Done()
	return out(s.stdout), fmt.Errorf("run VBoxManage: %w", ctx.Err())
}

func TestStartGivesUp(t *testing.T) {
	try := func(t *testing.T, stdout string, stop time.Duration) (time.Duration, string, error) {
		t.Helper()
		s := &silent{scripted: scripted{t: t, answers: []process.Result{out("7.2.22r175245\n")}}, stdout: stdout}
		var log bytes.Buffer
		d, err := Open(t.Context(), Options{
			Runner: s, Platform: testPlatform("linux", nil),
			Scrub:  func(s string) string { return strings.ReplaceAll(s, "headless", "***") },
			Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), stop)
		defer cancel()
		begin := time.Now()
		err = d.Start(ctx, testID, "headless")
		if s.runs != 1 {
			t.Errorf("VBoxManage startvm ran %d times", s.runs)
		}
		return time.Since(begin), log.String(), err
	}
	// The clock of synctest jumps to the end of every wait.
	synctest.Test(t, func(t *testing.T) {
		took, log, err := try(t, "", time.Hour)
		if !errors.Is(err, ErrStartTimeout) || !strings.Contains(err.Error(), "within 10 minutes") || took != startLimit {
			t.Errorf("Start = %v after %s", err, took)
		}
		for _, want := range []string{
			`msg="VBoxManage starts" command="startvm ` + testID + ` --type ***"`,
			`msg="VBoxManage did not finish" command="startvm ` + testID + ` --type ***" took=10m0s`,
			`msg="VBoxManage ends" command=--version took=0s exit=0`,
		} {
			if !strings.Contains(log, want) {
				t.Errorf("the log has no %s:\n%s", want, log)
			}
		}
	})
	synctest.Test(t, func(t *testing.T) {
		if _, _, err := try(t, "VM \"x\" has been successfully started.\n", time.Hour); err != nil {
			t.Errorf("the machine started, but Start = %v", err)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		took, _, err := try(t, "", time.Minute)
		if err == nil || errors.Is(err, ErrStartTimeout) || took != time.Minute {
			t.Errorf("stopped by the user: Start = %v after %s", err, took)
		}
	})
}

func TestPortRules(t *testing.T) {
	d, s := open(t, out(""), out(""))
	rules := []Forward{{Adapter: 1, Name: "ssh", Protocol: "tcp", HostIP: "127.0.0.1", HostPort: 2222, GuestPort: 22}}
	if err := d.ForwardPorts(t.Context(), testID, rules); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteForwards(t.Context(), testID, rules); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"modifyvm " + testID + " --natpf1 ssh,tcp,127.0.0.1,2222,,22",
		"modifyvm " + testID + " --natpf1 delete ssh",
	}
	if !slices.Equal(s.lines, want) {
		t.Errorf("ran %q, want %q", s.lines, want)
	}
}

func TestMachineFolderAndGuestAdditions(t *testing.T) {
	d, _ := open(t,
		out("API version:                     7_2\r\nDefault machine folder:          D:\\My VMs\r\n"),
		out("Value: 7.0.14_Ubuntu\r\n"),
		out("No value set!\r\n"), out(fixture(t, "showvminfo.txt")))
	folder, err := d.MachineFolder(t.Context())
	if err != nil || folder != `D:\My VMs` {
		t.Errorf("MachineFolder = %q, %v", folder, err)
	}
	for _, want := range []string{"7.0.14", "7.0.14"} {
		got, err := d.GuestAdditionsVersion(t.Context(), testID)
		if err != nil || got != want {
			t.Errorf("GuestAdditionsVersion = %q, %v; want %q", got, err, want)
		}
	}
}
