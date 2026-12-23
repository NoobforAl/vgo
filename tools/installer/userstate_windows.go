package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

// uninstallKeys are the lists behind Installed Apps. Windows Installer may put a
// per-user product into the list of the computer, so all of them are read.
var uninstallKeys = []struct {
	root   registry.Key
	name   string
	access uint32
}{
	{registry.CURRENT_USER, "user", 0},
	{registry.LOCAL_MACHINE, "computer", registry.WOW64_64KEY},
	{registry.LOCAL_MACHINE, "computer (32-bit)", registry.WOW64_32KEY},
}

const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall`

// userState is everything of the current user that the installer may touch, and
// vgo's own data, which it must not touch.
type userState struct {
	path          []byte            // Path as it is in the registry
	pathType      uint32            // 0 when there is no Path
	uninstall     map[string]string // "list name" to name
	installFolder string
	folder        fs.FileInfo // nil when the folder does not exist
	home          map[string]string
}

func readUserState() (userState, error) {
	var s userState
	env, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE)
	if err != nil {
		return s, fmt.Errorf("open the user's environment: %w", err)
	}
	defer func() { _ = env.Close() }()
	buf := make([]byte, 1<<16)
	n, kind, err := env.GetValue("Path", buf)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return s, fmt.Errorf("read the user's Path: %w", err)
	}
	if err == nil {
		s.path, s.pathType = buf[:n], kind
	}

	if s.uninstall, err = readUninstallList(); err != nil {
		return s, err
	}

	local, err := os.UserCacheDir() // %LocalAppData%
	if err != nil {
		return s, fmt.Errorf("find LocalAppData: %w", err)
	}
	s.installFolder = filepath.Join(local, "Programs", "vgo")
	if s.folder, err = os.Stat(s.installFolder); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s, fmt.Errorf("look for %s: %w", s.installFolder, err)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return s, fmt.Errorf("find the home folder: %w", err)
	}
	s.home, err = listTree(filepath.Join(home, ".vgo.d"))
	return s, err
}

func readUninstallList() (map[string]string, error) {
	entries := map[string]string{}
	for _, u := range uninstallKeys {
		k, err := registry.OpenKey(u.root, uninstallKey, registry.ENUMERATE_SUB_KEYS|u.access)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("open the list of installed apps: %w", err)
		}
		names, err := k.ReadSubKeyNames(-1)
		_ = k.Close()
		if err != nil {
			return nil, fmt.Errorf("read the list of installed apps: %w", err)
		}
		for _, n := range names {
			entries[u.name+" "+n] = n
		}
	}
	return entries, nil
}

// listTree returns the size and time of every file, or nil without the folder.
func listTree(dir string) (map[string]string, error) {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		files[name] = fmt.Sprint(info.Size(), info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}
	return files, nil
}

// compare returns an error for each thing that is not as it was in s.
func (s userState) compare(now userState) error {
	var errs []error
	if !s.samePath(now) {
		errs = append(errs, fmt.Errorf("the user's Path is not as before: type %d, %d bytes; it was type %d, %d bytes",
			now.pathType, len(now.path), s.pathType, len(s.path)))
	}
	if !maps.Equal(s.uninstall, now.uninstall) {
		errs = append(errs, errors.New("the list of installed apps is not as before"))
	}
	if (s.folder == nil) != (now.folder == nil) {
		errs = append(errs, fmt.Errorf("%s was not removed", s.installFolder))
	}
	if !maps.Equal(s.home, now.home) {
		errs = append(errs, errors.New(".vgo.d changed"))
	}
	return errors.Join(errs...)
}

// samePath reports whether Path is as it was in s. Windows Installer drops a
// semicolon at the end of the old one, which has no meaning.
func (s userState) samePath(now userState) bool {
	return s.pathType == now.pathType && (bytes.Equal(s.path, now.path) ||
		decodeUTF16(now.path) == strings.TrimSuffix(decodeUTF16(s.path), ";"))
}

// checkPathAdded checks that now has the install folder at the end of Path,
// once, and nothing else changed.
func (s userState) checkPathAdded(now userState) error {
	want := s.installFolder + `\`
	if old := decodeUTF16(s.path); old != "" {
		want = strings.TrimSuffix(old, ";") + ";" + want
	}
	if got := decodeUTF16(now.path); got != want {
		return errors.New("the user's Path is not the old one with the install folder added at the end")
	}
	if s.pathType != 0 && s.pathType != now.pathType {
		return fmt.Errorf("the registry type of Path became %d, it was %d", now.pathType, s.pathType)
	}
	return nil
}

func (s userState) restorePath() error {
	now, err := readUserState()
	if err != nil {
		return err
	}
	if s.pathType == now.pathType && bytes.Equal(s.path, now.path) {
		return nil
	}
	env, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open the user's environment: %w", err)
	}
	defer func() { _ = env.Close() }()
	switch s.pathType {
	case 0:
		err = env.DeleteValue("Path")
	case registry.EXPAND_SZ:
		err = env.SetExpandStringValue("Path", decodeUTF16(s.path))
	case registry.SZ:
		err = env.SetStringValue("Path", decodeUTF16(s.path))
	default:
		err = fmt.Errorf("it had the unexpected type %d", s.pathType)
	}
	if err != nil {
		return fmt.Errorf("put the user's Path back: %w", err)
	}
	fmt.Println("installer: the user's Path was put back by the test")
	return nil
}

func decodeUTF16(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return strings.TrimRight(string(utf16.Decode(u)), "\x00")
}

// readUninstallEntry returns what Installed Apps shows for a product, and which
// list it is in.
func readUninstallEntry(product string) (entry map[string]string, list string, err error) {
	for _, u := range uninstallKeys {
		k, err := registry.OpenKey(u.root, uninstallKey+`\`+product, registry.QUERY_VALUE|u.access)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, "", fmt.Errorf("open the entry in Installed Apps: %w", err)
		}
		defer func() { _ = k.Close() }()
		if hidden, _, hiddenErr := k.GetIntegerValue("SystemComponent"); hiddenErr == nil && hidden != 0 {
			return nil, "", errors.New("the entry in Installed Apps is hidden")
		}
		entry = map[string]string{}
		for _, name := range []string{"DisplayName", "DisplayVersion", "Publisher", "Comments", "InstallLocation"} {
			if entry[name], _, err = k.GetStringValue(name); err != nil {
				return nil, "", fmt.Errorf("read %s of the entry in Installed Apps: %w", name, err)
			}
		}
		return entry, u.name, nil
	}
	return nil, "", fmt.Errorf("%s is not in Installed Apps", product)
}
