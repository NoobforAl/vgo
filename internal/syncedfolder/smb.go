// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package syncedfolder

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/secrets"
)

const (
	// smbRecord is the file of a machine's data that lists the shares vgo made
	// for it. It holds no name of an account and no password.
	smbRecord = "smb_shares"
	// credentialTries is how often vgo asks for a name and password.
	credentialTries = 5
	// longestShare is how long the name of a share of Windows may be.
	longestShare = 80
)

// smbUsable says why the machine cannot have folders of the type "smb", or nil.
func (o Options) smbUsable(m core.MachineContext) error {
	if !m.Config().SMB.Functional.V {
		return ErrSMBNotSupported.With("reason", "config.smb.functional is false.")
	}
	_, err := o.smbHost()
	return err
}

// checkSMB refuses the settings of an SMB folder that cannot be carried out.
func checkSMB(f folder) error {
	s := &f.set
	invalid := func(reason string) error {
		return ErrInvalid.With("folder", label(s)).With("reason", reason)
	}
	if id, ok := s.SMBID.Get(); ok {
		if id == "" || len(id) > longestShare || strings.HasPrefix(id, "-") || hasControl(id) ||
			strings.ContainsAny(id, `/\[]:|<>+=;,*?"`) || strings.TrimSpace(id) != id {
			return invalid(fmt.Sprintf("smb_id %q cannot be the name of a share", id))
		}
	}
	if host := s.SMBHost.V; strings.HasPrefix(host, "-") || hasControl(host) || strings.ContainsAny(host, " /\\,") {
		return invalid(fmt.Sprintf("smb_host %q is not an address or a name of a computer", host))
	}
	if hasControl(s.SMBUsername.V) || strings.HasPrefix(s.SMBUsername.V, "-") {
		return invalid("smb_username cannot be the name of an account")
	}
	// The value is not repeated.
	if hasControl(s.SMBPassword.V) {
		return invalid("smb_password must not hold control characters")
	}
	return nil
}

// credentials are the login of an account of this computer.
type credentials struct {
	user     string
	password *secrets.Secret
}

// configured returns the first pair a folder names, which is used for all that
// name none, and the last user name without a password.
func configured(folders []folder) (pair *credentials, user string) {
	password := ""
	for _, f := range folders {
		user = cmp.Or(f.set.SMBUsername.V, user)
		password = cmp.Or(f.set.SMBPassword.V, password)
		if user != "" && password != "" {
			return &credentials{user: user, password: secrets.NewSecret([]byte(password))}, user
		}
	}
	return nil, user
}

// complete reports whether the settings give a name and a password.
func complete(folders []folder) bool {
	pair, _ := configured(folders)
	if pair != nil {
		pair.password.Destroy()
	}
	return pair != nil
}

// login returns the name and password for the folders: those of the settings, or
// what the user answers, who is asked once for a machine.
func (s *manager) login(ctx context.Context, m core.MachineContext, host smbHost, folders []folder) (*credentials, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := m.Data().Dir()
	if known, ok := s.logins[key]; ok {
		return known, nil
	}
	pair, user := configured(folders)
	if pair == nil {
		var err error
		if pair, err = s.askLogin(ctx, m, host, user); err != nil {
			return nil, err
		}
	}
	if s.logins == nil {
		s.logins = map[string]*credentials{}
	}
	s.logins[key] = pair
	return pair, nil
}

func (s *manager) askLogin(ctx context.Context, m core.MachineContext, host smbHost, user string) (*credentials, error) {
	u := m.UI()
	if !u.Interactive() {
		return nil, ErrSMBCredentials
	}
	// The first interrupt of the user ends the question too.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := action.Interrupted(ctx)
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	u.Output("The machine logs in to this computer to mount the SMB shared folders. Give the\n" +
		"name and password of an account of this computer that may use the folders.")
	u.Detail("The machine gets to know the password. For a box you do not trust, use an account\n" +
		"made only for this.")
	for range credentialTries {
		question := "Username (user[@domain]): "
		if user != "" {
			question = "Username (" + user + "): "
		}
		answer, err := u.Ask(question)
		if err != nil {
			return nil, fmt.Errorf("ask for the user name: %w", err)
		}
		user = cmp.Or(strings.TrimSpace(answer), user)
		password, err := u.AskSecret(ctx, "Password (will be hidden): ")
		switch {
		case ctx.Err() != nil:
			return nil, action.ErrInterrupted.Wrap(err)
		case err != nil:
			return nil, fmt.Errorf("ask for the password: %w", err)
		}
		if user != "" && len(password) > 0 && !hasControl(user) && !bytes.ContainsAny(password, "\x00\r\n") {
			if s.Scrubber != nil {
				s.Scrubber.Add(string(password))
			}
			ok, err := host.valid(ctx, user, password)
			if err != nil {
				clear(password)
				return nil, err
			}
			if ok {
				return &credentials{user: user, password: secrets.NewSecret(password)}, nil
			}
		}
		clear(password)
		u.Warn("This computer does not accept that name and password.")
	}
	return nil, ErrSMBWrongCredentials
}

// of is the account a folder is shared with.
func (c *credentials) of(f folder) string { return cmp.Or(f.set.SMBUsername.V, c.user) }

// splitUser takes the domain out of "user@domain" and "domain\user".
func splitUser(name string) (user, domain string) {
	if before, after, ok := strings.Cut(name, `\`); ok {
		return after, before
	}
	user, domain, _ = strings.Cut(name, "@")
	return user, domain
}

// mark tells the shares of a machine from all others.
func (s *manager) mark(m core.MachineContext) string { return "vgo " + tag(s.homeDir(), m.ID()) }

// smbName is the name of the share of a folder.
func (s *manager) smbName(m core.MachineContext, f folder) string {
	return cmp.Or(f.set.SMBID.V, "vgo-"+tag(s.homeDir(), m.ID())+"-"+tag(f.id()))
}

func recordedShares(m core.MachineContext) ([]hostShare, error) {
	data, err := m.Data().ReadFile(smbRecord)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // already names the machine
	}
	var out []hostShare
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("read the SMB shares of machine %q: %w", m.Name(), err)
	}
	return out, nil
}

func recordShares(m core.MachineContext, shares []hostShare) error {
	if len(shares) == 0 {
		return m.Data().RemoveFile(smbRecord) //nolint:wrapcheck // already names the file
	}
	data, err := json.Marshal(shares)
	if err != nil {
		return fmt.Errorf("remember the SMB shares: %w", err)
	}
	return m.Data().WriteFile(smbRecord, data) //nolint:wrapcheck // already names the file
}

// mayShare reports whether vgo may change the shares of this computer.
func (s *manager) mayShare() (bool, error) {
	if s.Platform.OS != "windows" {
		return true, nil // sudo asks
	}
	admin, err := s.Platform.IsAdmin()
	if err != nil {
		return false, fmt.Errorf("find out whether vgo runs as an administrator: %w", err)
	}
	return admin, nil
}

func findShare(shares []hostShare, name string) (hostShare, bool) {
	for _, s := range shares {
		if strings.EqualFold(s.Name, name) {
			return s, true
		}
	}
	return hostShare{}, false
}

// checkSMBFolders reports before anything is made what keeps the SMB folders
// from working.
func (s *manager) checkSMBFolders(m core.MachineContext, folders []folder) error {
	folders = ofKind(folders, TypeSMB)
	if len(folders) == 0 {
		return nil
	}
	names := map[string]bool{}
	for _, f := range folders {
		name := strings.ToLower(s.smbName(m, f))
		if names[name] {
			return ErrInvalid.With("folder", label(&f.set)).With("reason", "another folder has the same smb_id or id")
		}
		names[name] = true
	}
	if !complete(folders) && !m.UI().Interactive() {
		return ErrSMBCredentials
	}
	may, err := s.mayShare()
	if err != nil || may {
		return err
	}
	// Shares of an earlier run can be used as they are.
	recorded, err := recordedShares(m)
	if err != nil {
		return err
	}
	for _, f := range folders {
		if old, ok := findShare(recorded, s.smbName(m, f)); !ok || !s.samePath(old.Path, realPath(f.host)) {
			return ErrSMBAdmin.With("what", "make")
		}
	}
	return nil
}

// share makes the shares of the folders and removes those no folder needs any
// more. The machine is off.
func (s *manager) share(ctx context.Context, m core.MachineContext, folders []folder) error {
	folders = ofKind(folders, TypeSMB)
	recorded, err := recordedShares(m)
	if err != nil {
		return err
	}
	if len(folders) == 0 {
		if len(recorded) == 0 {
			return nil
		}
		// The machine works without; "destroy" is stricter.
		if err = s.unshare(ctx, m); err != nil {
			m.UI().Warn("SMB shares the machine no longer uses are still there: " + err.Error())
		}
		return nil
	}
	host, err := s.smbHost()
	if err != nil {
		return err
	}
	u := m.UI()
	u.Output("Preparing SMB shared folders...")
	login, err := s.login(ctx, m, host, folders)
	if err != nil {
		return err
	}
	may, err := s.mayShare()
	if err != nil {
		return err
	}
	there, err := host.list(ctx)
	if err != nil {
		return err
	}
	var create []newShare
	var kept []hostShare
	mark := s.mark(m)
	for _, f := range folders {
		name := s.smbName(m, f)
		now, exists := findShare(there, name)
		old, known := findShare(recorded, name)
		ours := exists && known && host.owns(now, mark, old.Path)
		same := exists && s.samePath(now.Path, f.host)
		switch {
		case exists && !ours && !same:
			return ErrSMBName.With("name", name).With("existing", now.Path).With("path", f.host)
		case exists && !ours:
			continue // somebody else's share of the same directory does as well
		case !may && !same:
			return ErrSMBAdmin.With("what", "make")
		}
		kept = append(kept, hostShare{Name: name, Path: f.host})
		if may {
			create = append(create, newShare{Name: name, Path: f.host, User: login.of(f)})
		}
	}
	var remove []string
	for _, old := range recorded {
		if _, ok := findShare(kept, old.Name); ok {
			continue
		}
		if now, exists := findShare(there, old.Name); exists && host.owns(now, mark, old.Path) {
			remove = append(remove, old.Name)
		}
	}
	if !may && len(remove) > 0 {
		u.Warn("SMB shares the machine no longer uses are still there, because only an administrator\n" +
			"can remove them. \"vgo destroy\" removes them.")
	}
	if !may || len(create)+len(remove) == 0 {
		return nil
	}
	for _, c := range create {
		u.Detail(fmt.Sprintf("Sharing %s as %s, for the account %s", c.Path, c.Name, c.User))
	}
	// Written first: what is half done has to be found again.
	all := slices.Clone(kept)
	for _, old := range recorded {
		if _, ok := findShare(all, old.Name); !ok {
			all = append(all, old)
		}
	}
	if err := recordShares(m, all); err != nil {
		return err
	}
	if err := host.change(ctx, mark, remove, create); err != nil {
		return err
	}
	return recordShares(m, kept)
}

// unshare removes the shares vgo made for the machine.
func (s *manager) unshare(ctx context.Context, m core.MachineContext) error {
	recorded, err := recordedShares(m)
	if err != nil || len(recorded) == 0 {
		return err
	}
	host, err := s.smbHost()
	if err != nil {
		return err
	}
	there, err := host.list(ctx)
	if err != nil {
		return err
	}
	var remove []string
	mark := s.mark(m)
	for _, old := range recorded {
		if now, exists := findShare(there, old.Name); exists && host.owns(now, mark, old.Path) {
			remove = append(remove, old.Name)
		}
	}
	if len(remove) > 0 {
		may, err := s.mayShare()
		if err != nil {
			return err
		}
		if !may {
			return ErrSMBAdmin.With("what", "remove")
		}
		m.UI().Info("Removing SMB shares: " + strings.Join(remove, ", "))
		if err := host.change(ctx, mark, remove, nil); err != nil {
			return err
		}
	}
	return recordShares(m, nil)
}

// hostAddresses are the IPv4 addresses of this computer a machine could reach.
func hostAddresses() ([]string, error) {
	all, err := net.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("list the addresses of this computer: %w", err)
	}
	var out []string
	for _, a := range all {
		p, err := netip.ParsePrefix(a.String())
		if ip := p.Addr(); err == nil && ip.Is4() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
			out = append(out, ip.String())
		}
	}
	return out, nil
}

// smbTarget is what mounting the SMB folders of a machine needs.
type smbTarget struct {
	mounter core.SMBMounter
	host    string // for the folders without smb_host
	options []string
	login   *credentials
}

// openSMB makes the machine ready to mount.
func (s *manager) openSMB(ctx context.Context, t core.FolderTarget, folders []folder) (*smbTarget, error) {
	mounter, ok := t.Guest.(core.SMBMounter)
	if !ok {
		return nil, ErrGuest.With("guest", t.Guest.Name()).With("what", "mounting SMB shared folders")
	}
	host, err := s.smbHost()
	if err != nil {
		return nil, err
	}
	out := &smbTarget{mounter: mounter, options: host.options()}
	if out.login, err = s.login(ctx, t.Machine, host, folders); err != nil {
		return nil, err
	}
	if err = mounter.InstallSMB(ctx, t.Communicator); err != nil {
		return nil, err //nolint:wrapcheck // the guest says what failed
	}
	if !slices.ContainsFunc(folders, func(f folder) bool { return f.set.SMBHost.V == "" }) {
		return out, nil
	}
	addresses, err := s.addresses()
	if err != nil {
		return nil, err
	}
	if out.host, err = mounter.ReachableHost(ctx, t.Communicator, addresses); err != nil {
		return nil, err //nolint:wrapcheck // the guest says what failed
	}
	if out.host == "" {
		return nil, ErrSMBNoHost.With("addresses", strings.Join(addresses, ", "))
	}
	return out, nil
}

// mergeOptions lets the options of the user take the place of those of vgo.
func mergeOptions(base, own []string) []string {
	name := func(option string) string { key, _, _ := strings.Cut(option, "="); return key }
	var given []string
	for _, o := range own {
		given = append(given, strings.Split(o, ",")...)
	}
	out := slices.DeleteFunc(slices.Clone(base), func(o string) bool {
		return slices.ContainsFunc(given, func(g string) bool { return name(g) == name(o) })
	})
	return append(out, given...)
}

func (s *manager) mountSMB(ctx context.Context, t core.FolderTarget, target *smbTarget, f folder) error {
	if target == nil || target.login == nil {
		return ErrSMBCredentials
	}
	password := target.login.password
	if own := f.set.SMBPassword.V; own != "" {
		password = secrets.NewSecret([]byte(own))
		defer password.Destroy()
	}
	user, domain := splitUser(target.login.of(f))
	options := target.options
	if !s.Platform.IsSet("VAGRANT_DISABLE_SMBMFSYMLINKS") {
		options = append(slices.Clone(options), "mfsymlinks")
	}
	return target.mounter.MountSMB(ctx, t.Communicator, core.SMBMount{ //nolint:wrapcheck // the guest says what failed
		Host: cmp.Or(f.set.SMBHost.V, target.host), Share: s.smbName(t.Machine, f), GuestPath: f.guest(),
		Owner: f.set.Owner.V, Group: f.set.Group.V, Username: user, Domain: domain, Password: password,
		Options: mergeOptions(options, f.set.MountOptions.V),
	})
}
