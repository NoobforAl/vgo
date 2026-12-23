//go:build integration

// The terminal tests run the vgo program in a real terminal of Windows, a
// pseudo console, and type into it as a user does.

package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The size of the terminal, unusual so that a program shows that it learned it.
const (
	terminalColumns = 111
	terminalRows    = 33
)

// controlSequence is what moves the cursor or sets a color.
var controlSequence = regexp.MustCompile(`\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][0-9A-Z]|\x1b[=>78M]`)

var setConsoleCtrlHandler = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")

// terminal is a vgo that runs in a pseudo console.
type terminal struct {
	t       *testing.T
	console windows.Handle
	process windows.Handle
	input   *os.File
	command string

	mu     sync.Mutex
	raw    strings.Builder
	from   int // where the next wait begins in the plain text
	ended  chan struct{}
	closed sync.Once
}

// inTerminal starts vgo in a terminal of its own.
func (r *run) inTerminal(args ...string) *terminal {
	r.t.Helper()
	fail := func(what string, err error) {
		if err != nil {
			r.t.Fatalf("%s: %v", what, err)
		}
	}
	var inRead, inWrite, outRead, outWrite windows.Handle
	fail("make a pipe", windows.CreatePipe(&inRead, &inWrite, nil, 0))
	fail("make a pipe", windows.CreatePipe(&outRead, &outWrite, nil, 0))
	term := &terminal{t: r.t, command: "vgo " + strings.Join(args, " "), ended: make(chan struct{})}
	fail("make a pseudo console", windows.CreatePseudoConsole(
		windows.Coord{X: terminalColumns, Y: terminalRows}, inRead, outWrite, 0, &term.console))
	_ = windows.CloseHandle(inRead) // the console has its own
	_ = windows.CloseHandle(outWrite)

	attributes, err := windows.NewProcThreadAttributeList(1)
	fail("make the attributes", err)
	defer attributes.Delete()
	fail("set the console", attributes.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		*(*unsafe.Pointer)(unsafe.Pointer(&term.console)), unsafe.Sizeof(term.console)))
	// Without this flag Windows hands the test's own standard handles on.
	start := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	start.Cb = uint32(unsafe.Sizeof(start))
	start.Flags = windows.STARTF_USESTDHANDLES

	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{r.binary}, withAnyDisk(args)...)))
	fail("compose the command line", err)
	dir, err := windows.UTF16PtrFromString(r.project)
	fail("read the directory", err)
	var block []uint16
	for _, variable := range r.env {
		entry, err := syscall.UTF16FromString(variable)
		fail("read the environment", err)
		block = append(block, entry...)
	}
	block = append(block, 0)
	// A test started in the background ignores Ctrl-C, and so would vgo, which
	// inherits that.
	if done, _, err := setConsoleCtrlHandler.Call(0, 0); done == 0 {
		fail("listen to Ctrl-C", err)
	}
	var info windows.ProcessInformation
	fail("start vgo", windows.CreateProcess(nil, line, nil, nil, false,
		windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT,
		&block[0], dir, &start.StartupInfo, &info))
	_ = windows.CloseHandle(info.Thread)
	term.process = info.Process
	term.input = os.NewFile(uintptr(inWrite), "terminal input")

	output := os.NewFile(uintptr(outRead), "terminal output")
	go func() {
		defer close(term.ended)
		defer func() { _ = output.Close() }()
		buffer := make([]byte, 4096)
		for {
			n, err := output.Read(buffer)
			term.mu.Lock()
			term.raw.Write(buffer[:n])
			term.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	r.t.Cleanup(func() {
		term.close()
		if r.t.Failed() {
			r.t.Logf("$ %s  (in a terminal)\n%s", term.command, term.text())
		}
	})
	return term
}

// close ends vgo if it still runs, and the terminal.
func (term *terminal) close() {
	term.closed.Do(func() {
		if event, _ := windows.WaitForSingleObject(term.process, 0); event != windows.WAIT_OBJECT_0 {
			_ = windows.TerminateProcess(term.process, 1)
		}
		windows.ClosePseudoConsole(term.console)
		_ = term.input.Close()
		<-term.ended
		_ = windows.CloseHandle(term.process)
	})
}

// text is all the terminal showed, without control sequences.
func (term *terminal) text() string {
	term.mu.Lock()
	defer term.mu.Unlock()
	return controlSequence.ReplaceAllString(term.raw.String(), "")
}

// typing sends keys. "\r" is Enter and "\x03" is Ctrl-C.
func (term *terminal) typing(keys string) {
	term.t.Helper()
	if _, err := term.input.WriteString(keys); err != nil {
		term.t.Fatalf("type into the terminal: %v", err)
	}
}

// see waits until the terminal shows the text, after what was seen before.
func (term *terminal) see(part string, limit time.Duration) {
	term.t.Helper()
	deadline := time.Now().Add(limit)
	for {
		text := term.text()
		if at := strings.Index(text[min(term.from, len(text)):], part); at >= 0 {
			term.from += at + len(part)
			return
		}
		if time.Now().After(deadline) {
			term.t.Fatalf("%s: the terminal does not show %q within %s", term.command, part, limit)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// exit waits for vgo to end and returns its status.
func (term *terminal) exit(limit time.Duration) uint32 {
	term.t.Helper()
	event, err := windows.WaitForSingleObject(term.process, uint32(limit.Milliseconds()))
	if err != nil || event != windows.WAIT_OBJECT_0 {
		term.t.Fatalf("%s did not end within %s: %v", term.command, limit, err)
	}
	var status uint32
	if err := windows.GetExitCodeProcess(term.process, &status); err != nil {
		term.t.Fatal(err)
	}
	term.close()
	return status
}

// ends is exit with the status it must be.
func (term *terminal) ends(want uint32, limit time.Duration) {
	term.t.Helper()
	if got := term.exit(limit); got != want {
		term.t.Errorf("%s ended with %d, want %d", term.command, got, want)
	}
}

// The bar of "box add" is drawn in place and goes away, and the questions of
// "init" and "up" about the size of the machine take what is typed.
func TestTerminalQuestionsAndProgress(t *testing.T) {
	r, vboxmanage := start(t)
	box := os.Getenv("VGO_TEST_BOX")
	if box == "" {
		box = filepath.Join("..", "..", "testboxes", "generic-alpine319-4.3.12", "virtualbox-amd64.box")
	}
	box, err := filepath.Abs(box)
	if err != nil {
		t.Fatal(err)
	}
	add := r.inTerminal("box", "add", "--name", "vgo-test/bar", box)
	add.ends(0, 5*time.Minute)
	add.mu.Lock()
	raw := add.raw.String()
	add.mu.Unlock()
	if !strings.Contains(raw, "%") {
		t.Errorf("box add drew no bar:\n%q", raw)
	}
	t.Logf("box add in a terminal:\n%s", add.text())

	if err := os.Remove(filepath.Join(r.project, "Vagrantfile.hcl")); err != nil {
		t.Fatal(err)
	}
	ask := r.inTerminal("init", boxName)
	ask.see("Memory in MB [", time.Minute)
	ask.typing("640\r")
	ask.see("CPUs [", time.Minute)
	ask.typing("1\r")
	ask.ends(0, time.Minute)
	written, err := os.ReadFile(filepath.Join(r.project, "Vagrantfile.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	expect(t, string(written), "640")

	// More memory than any computer that runs this has.
	r.vagrantfile("  config.vm.provider \"virtualbox\" do |v|\n    v.memory = 2000000\n    v.cpus = 1\n  end")
	refused := r.inTerminal("up")
	refused.see("Choice [3]", 5*time.Minute)
	refused.typing("\r")
	refused.ends(1, time.Minute)
	expect(t, r.ok("status"), "not created")

	smaller := r.inTerminal("up")
	smaller.see("Choice [3]", 5*time.Minute)
	smaller.typing("2\r")
	smaller.see("Memory in MB", time.Minute)
	smaller.typing("512\r")
	smaller.see("CPUs [1]", time.Minute)
	smaller.typing("\r")
	smaller.ends(0, 10*time.Minute)
	t.Logf("up in a terminal:\n%s", smaller.text())
	if memory := r.storageOf(vboxmanage).MemoryMB; memory != 512 {
		t.Errorf("the machine has %d MB, want 512", memory)
	}

	shell := r.inTerminal("ssh")
	shell.see("$", time.Minute)
	shell.typing("tty; stty size\r")
	shell.see("/dev/pts/", time.Minute)
	shell.see("33 111", time.Minute)
	shell.typing("exit 7\r")
	shell.ends(7, time.Minute)
}

// Ctrl-C during "up" ends the step that runs and removes the new machine.
func TestTerminalInterruptUp(t *testing.T) {
	r, _ := start(t)
	up := r.inTerminal("up")
	up.see("Waiting for machine to boot", 10*time.Minute)
	up.typing("\x03")
	if status := up.exit(5 * time.Minute); status == 0 {
		t.Error("the interrupted up ended with 0")
	}
	t.Logf("interrupted up:\n%s", up.text())
	expect(t, r.ok("status"), "not created")
}

// exec and run with a terminal in the container.
func TestDockerTerminal(t *testing.T) {
	if _, err := dockerCLI(t, "image", "inspect", dockerBase); err != nil {
		t.Skipf("the image %s is not here: %v", dockerBase, err)
	}
	r := dockerProject(t, buildBinary(t), filepath.Join(t.TempDir(), "home"), map[string]string{
		"Vagrantfile": `Vagrant.configure("2") do |config|
  config.vm.synced_folder ".", "/vagrant", disabled: true
  config.vm.provider "docker" do |d|
    d.image = "` + dockerBase + `"
    d.cmd = ["sleep", "600"]
  end
end
`,
	})
	r.ok("up")
	for _, args := range [][]string{
		{"docker-exec", "-it", "--", "sh"},
		{"docker-run", "-t", "--", "sh"},
	} {
		shell := r.inTerminal(args...)
		shell.see("#", time.Minute)
		// The shell of Alpine throws away what is typed while it starts. The
		// docker program loses it too.
		time.Sleep(time.Second)
		for i := range 10 {
			shell.typing(fmt.Sprintf("echo r%dx$((%d+1))\r", i, i))
			shell.see(fmt.Sprintf("r%dx%d", i, i+1), 10*time.Second)
		}
		shell.typing("tty; stty size\r")
		shell.see("/dev/pts/", time.Minute)
		shell.see("33 111", time.Minute)
		shell.typing("exit 7\r")
		shell.ends(7, time.Minute)
		t.Logf("%s\n%s", shell.command, shell.text())
	}
}
