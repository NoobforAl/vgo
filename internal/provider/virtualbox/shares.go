// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/NoobforAl/vgo/internal/core"
)

const (
	// sharesFile records the names of every shared folder vgo ever added to a
	// machine, which are the ones it may remove. A name stays when its folder is
	// gone: restoring a snapshot brings the folder back.
	sharesFile = "virtualbox_shares"
	// symlinkWarningFile says that the warning about links has been shown.
	symlinkWarningFile = "vbox_symlink_create_warning"
	// symlinkKey is the setting that lets a guest make links in a share.
	symlinkKey = "VBoxInternal2/SharedFoldersEnableSymlinksCreate/"
)

var _ core.SharedFolderHost = (*provider)(nil)

// SetShares replaces the shared folders vgo added before with these. A folder
// somebody else added stays, unless it has the name of one of these.
func (p *provider) SetShares(ctx context.Context, shares []core.Share) error {
	// Everything is checked before anything is changed.
	names := make([]string, len(shares))
	for i, share := range shares {
		switch {
		case share.Name == "" || strings.HasPrefix(share.Name, "-") || strings.ContainsAny(share.Name, `/\`) ||
			strings.ContainsFunc(share.Name, unicode.IsControl):
			return ErrShareInvalid.With("name", strconv.Quote(share.Name)).With("reason", "it is not a usable name")
		case slices.Contains(names[:i], share.Name):
			return ErrShareInvalid.With("name", strconv.Quote(share.Name)).With("reason", "the name is used twice")
		case !filepath.IsAbs(share.HostPath):
			return ErrShareInvalid.With("name", strconv.Quote(share.Name)).
				With("reason", "the host path "+strconv.Quote(share.HostPath)+" is not absolute")
		}
		names[i] = share.Name
	}

	info, found, err := p.info(ctx)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("virtualbox: there is no machine to share folders with")
	}
	d, err := p.driver(ctx)
	if err != nil {
		return err
	}
	id := p.m.ID()

	before, err := p.recordedShares()
	if err != nil {
		return err
	}
	// Recorded before they are added, so that a run that fails half way leaves
	// nothing vgo would not remove the next time. Names are never taken out.
	all := slices.Concat(before, names)
	slices.Sort(all)
	if err := p.recordShares(slices.Compact(all)); err != nil {
		return err
	}
	for _, name := range info.Shares {
		if !slices.Contains(before, name) && !slices.Contains(names, name) {
			continue
		}
		if err := d.RemoveShare(ctx, id, name); err != nil {
			return err
		}
		if !slices.Contains(names, name) {
			if err := d.SetExtraData(ctx, id, symlinkKey+name, ""); err != nil {
				return err
			}
		}
	}

	links := false
	for _, share := range shares {
		value := "" // removes what an earlier run allowed
		if share.SymlinksCreate {
			value, links = "1", true
		}
		if err := d.SetExtraData(ctx, id, symlinkKey+share.Name, value); err != nil {
			return err
		}
		if err := d.AddShare(ctx, id, share.Name, p.hostPath(share.HostPath)); err != nil {
			return err
		}
	}
	if links {
		return p.warnSymlinks()
	}
	return nil
}

// hostPath writes a directory as VirtualBox takes it. On Windows that is the
// form for long paths, as Vagrant gives it.
func (p *provider) hostPath(path string) string {
	if p.Platform.OS != "windows" {
		return path
	}
	path = strings.ReplaceAll(path, "/", `\`)
	switch {
	case len(path) <= 3 && len(path) >= 2 && path[1] == ':':
		return path[:2] + `\` // a whole drive
	case strings.HasPrefix(path, `\\`):
		return path
	}
	return `\\?\` + path
}

func (p *provider) recordedShares() ([]string, error) {
	data, err := p.m.Data().ReadFile(sharesFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the shared folders of the machine: %w", err)
	}
	var names []string
	if err := json.Unmarshal(data, &names); err != nil {
		return nil, fmt.Errorf("read the shared folders of the machine: %w", err)
	}
	return names, nil
}

func (p *provider) recordShares(names []string) error {
	data, err := json.Marshal(names)
	if err != nil {
		return fmt.Errorf("record the shared folders of the machine: %w", err)
	}
	if err := p.m.Data().WriteFile(sharesFile, data); err != nil {
		return fmt.Errorf("record the shared folders of the machine: %w", err)
	}
	return nil
}

// warnSymlinks says once that the guest can make links in the shared folders.
func (p *provider) warnSymlinks() error {
	_, err := p.m.Data().ReadFile(symlinkWarningFile)
	switch {
	case err == nil:
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read whether the shared folder warning was shown: %w", err)
	}
	if err := p.m.Data().WriteFile(symlinkWarningFile, nil); err != nil {
		return fmt.Errorf("remember that the shared folder warning was shown: %w", err)
	}
	p.m.UI().Warn("vgo is currently configured to create VirtualBox synced folders with\n" +
		"the `SharedFoldersEnableSymlinksCreate` option enabled. If the vgo\n" +
		"guest is not trusted, you may want to disable this option. For more\n" +
		"information on this option, please refer to the VirtualBox manual:\n\n" +
		"  https://www.virtualbox.org/manual/ch04.html#sharedfolders\n\n" +
		"Set SharedFoldersEnableSymlinksCreate: false on a synced folder to disable it.")
	return nil
}
