// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package config

import (
	"regexp"
	"slices"
	"strings"

	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/version"
)

// VM holds the "vm" settings of a machine.
type VM struct {
	Box                         Value[string]
	BoxVersion                  Value[string]
	BoxURL                      Value[[]string]
	BoxServerURL                Value[string]
	BoxArchitecture             Value[string] // "auto" or a name
	BoxCheckUpdate              Value[bool]
	IgnoreBoxVagrantfile        Value[bool]
	BoxDownloadCACert           Value[string]
	BoxDownloadCAPath           Value[string]
	BoxDownloadChecksum         Value[string]
	BoxDownloadChecksumType     Value[string]
	BoxDownloadClientCert       Value[string]
	BoxDownloadDisableSSLRevoke Value[bool] // ..._revoke_best_effort
	BoxDownloadInsecure         Value[bool]
	BoxDownloadLocationTrusted  Value[bool]
	BoxDownloadOptions          Value[[]source.Entry]
	// BoxExtraDownloadOptions is BoxDownloadOptions as command line arguments.
	BoxExtraDownloadOptions []string

	BaseMAC                  Value[string]
	BaseAddress              Value[string]
	BootTimeout              Value[int] // seconds
	GracefulHaltTimeout      Value[int] // seconds
	Communicator             Value[string]
	Guest                    Value[string]
	Hostname                 Value[string]
	AllowHostsModification   Value[bool]
	AllowFstabModification   Value[bool] // unset: the synced folder type decides
	AllowedSyncedFolderTypes Value[[]string]
	CloudInitFirstBootOnly   Value[bool]
	PostUpMessage            Value[string]
	UsablePortRange          Value[PortRange]

	Networks      []*Network      // definition order, implicit entries last
	SyncedFolders []*SyncedFolder // definition order, implicit entry last
	Provisioners  []*Provisioner  // definition order
	Disks         []*Disk
	CloudInits    []*CloudInit

	// ProviderOrder lists the providers in the order first mentioned, outside
	// the box's Vagrantfile.
	ProviderOrder []string
	// VirtualBox is never nil after Resolve.
	VirtualBox *VirtualBox
	// Docker and HyperV are never nil after Resolve.
	Docker *Docker
	HyperV *HyperV
	// Libvirt is never nil after Resolve.
	Libvirt *Libvirt
	// ProviderSettings are the settings of the active provider if a plugin
	// carries it out, as Provisioner.Settings. The plugin judges them.
	ProviderSettings map[string]any
}

var vmFields = fields[VM]{
	key("box", func(v *VM) *Value[string] { return &v.Box }, readString),
	key("box_version", func(v *VM) *Value[string] { return &v.BoxVersion }, readString),
	key("box_url", func(v *VM) *Value[[]string] { return &v.BoxURL }, readStrings),
	key("box_server_url", func(v *VM) *Value[string] { return &v.BoxServerURL }, readString),
	key("box_architecture", func(v *VM) *Value[string] { return &v.BoxArchitecture }, readName),
	key("box_check_update", func(v *VM) *Value[bool] { return &v.BoxCheckUpdate }, readBool),
	key("ignore_box_vagrantfile", func(v *VM) *Value[bool] { return &v.IgnoreBoxVagrantfile }, readBool),
	key("box_download_ca_cert", func(v *VM) *Value[string] { return &v.BoxDownloadCACert }, readString),
	key("box_download_ca_path", func(v *VM) *Value[string] { return &v.BoxDownloadCAPath }, readString),
	key("box_download_checksum", func(v *VM) *Value[string] { return &v.BoxDownloadChecksum }, readString),
	key("box_download_checksum_type", func(v *VM) *Value[string] { return &v.BoxDownloadChecksumType }, readName),
	key("box_download_client_cert", func(v *VM) *Value[string] { return &v.BoxDownloadClientCert }, readString),
	key("box_download_disable_ssl_revoke_best_effort", func(v *VM) *Value[bool] { return &v.BoxDownloadDisableSSLRevoke }, readBool),
	key("box_download_insecure", func(v *VM) *Value[bool] { return &v.BoxDownloadInsecure }, readBool),
	key("box_download_location_trusted", func(v *VM) *Value[bool] { return &v.BoxDownloadLocationTrusted }, readBool),
	key("box_download_options", func(v *VM) *Value[[]source.Entry] { return &v.BoxDownloadOptions }, readMap),
	key("base_mac", func(v *VM) *Value[string] { return &v.BaseMAC }, readString),
	key("base_address", func(v *VM) *Value[string] { return &v.BaseAddress }, readString),
	key("boot_timeout", func(v *VM) *Value[int] { return &v.BootTimeout }, readStrictInt),
	key("graceful_halt_timeout", func(v *VM) *Value[int] { return &v.GracefulHaltTimeout }, readStrictInt),
	key("communicator", func(v *VM) *Value[string] { return &v.Communicator }, readName),
	key("guest", func(v *VM) *Value[string] { return &v.Guest }, readName),
	key("hostname", func(v *VM) *Value[string] { return &v.Hostname }, readText),
	key("allow_hosts_modification", func(v *VM) *Value[bool] { return &v.AllowHostsModification }, readBool),
	key("allow_fstab_modification", func(v *VM) *Value[bool] { return &v.AllowFstabModification }, readBool),
	key("allowed_synced_folder_types", func(v *VM) *Value[[]string] { return &v.AllowedSyncedFolderTypes }, readNames),
	key("cloud_init_first_boot_only", func(v *VM) *Value[bool] { return &v.CloudInitFirstBootOnly }, readBool),
	key("post_up_message", func(v *VM) *Value[string] { return &v.PostUpMessage }, readString),
	key("usable_port_range", func(v *VM) *Value[PortRange] { return &v.UsablePortRange }, readPortRange),
}

// merge applies a higher layer with the rule of each kind of entry.
func (v *VM) merge(src *VM) {
	vmFields.merge(v, src)
	v.mergeNetworks(src.Networks)
	v.mergeSyncedFolders(src.SyncedFolders)
	v.mergeProvisioners(src.Provisioners)
	// Disks and cloud-init entries have no identity across layers: append only.
	for _, x := range src.Disks {
		c := *x
		v.Disks = append(v.Disks, &c)
	}
	for _, x := range src.CloudInits {
		c := *x
		v.CloudInits = append(v.CloudInits, &c)
	}
}

// finalize applies the defaults and implicit entries, once, after all layers.
func (f *fragment) finalize(env *Environment) *Config {
	cfg := f.cfg
	v := &cfg.VM

	if v.BoxVersion.State == Set {
		if v.BoxVersion.V = versionList(v.BoxVersion.V); v.BoxVersion.V == "" {
			v.BoxVersion.State = Null
		}
	}
	fallback(&v.BoxArchitecture, "auto")
	if v.BoxCheckUpdate.State == Unset {
		off, _ := env.lookupEnv("VAGRANT_BOX_UPDATE_CHECK_DISABLE")
		v.BoxCheckUpdate = set(strings.TrimSpace(off) == "", source.Pos{})
	}
	boolDefault(&v.BoxCheckUpdate, true)
	boolDefault(&v.IgnoreBoxVagrantfile, false)
	boolDefault(&v.BoxDownloadDisableSSLRevoke, false)
	boolDefault(&v.BoxDownloadInsecure, false)
	boolDefault(&v.BoxDownloadLocationTrusted, false)
	boolDefault(&v.CloudInitFirstBootOnly, true)
	if v.AllowHostsModification.State == Unset {
		v.AllowHostsModification = set(true, source.Pos{})
	}
	fallback(&v.BoxDownloadChecksum, "")
	fallback(&v.BoxDownloadOptions, []source.Entry{})
	v.BoxExtraDownloadOptions = commandOptions(v.BoxDownloadOptions.V)
	fallback(&v.BootTimeout, 300)
	fallback(&v.GracefulHaltTimeout, 60)
	fallback(&v.PostUpMessage, "")
	fallback(&v.UsablePortRange, PortRange{Lo: 2200, Hi: 2250})

	v.finalizeNetworks(env.provider)
	// Provisioners such as chef_solo add synced folders.
	v.finalizeProvisioners(env)
	v.finalizeSyncedFolders(env.plugins)
	for _, x := range v.Disks {
		x.finalize(env.provider)
	}

	v.ProviderOrder = f.providers
	v.VirtualBox = compileVirtualBox(f.vbox)
	v.Docker = compileDocker(f.docker)
	v.HyperV = compileHyperV(f.hyperv)
	v.Libvirt = compileLibvirt(env, f.libvirt)
	if _, ok := env.plugins.provider(env.provider); ok {
		settings := map[string]any{}
		for _, block := range f.plugged[env.provider] {
			settings = mergeSettings(settings, block)
		}
		v.ProviderSettings = plainSettings(settings)
	}

	cfg.SSH.finalize()
	cfg.WinRM.finalize()
	cfg.RDP.finalize()
	cfg.NFS.finalize()
	cfg.SMB.finalize()
	// Scrubbed from everything vgo prints. The password every box has is not.
	if cfg.UsesWinRM() {
		if p := cfg.WinRM.Password.V; p != "" && p != defaultWinRMPassword {
			env.sensitive = append(env.sensitive, p)
		}
	}
	cfg.Vagrant.finalize()
	return &cfg
}

// versionList drops the trailing commas of a box version, as Ruby's split does.
// An empty result means any version.
func versionList(constraints string) string {
	return strings.TrimRight(constraints, ",")
}

// commandOptions turns download options into command line arguments.
func commandOptions(options []source.Entry) []string {
	var out []string
	for _, e := range options {
		switch {
		case e.Value.Kind == source.Bool && e.Value.Bool:
			out = append(out, "--"+e.Key)
		case e.Value.Kind == source.String:
			out = append(out, "--"+e.Key, e.Value.Str)
		}
	}
	return out
}

var hostnamePattern = regexp.MustCompile(`(?i)^[a-z0-9][-.a-z0-9]*$`)

func (c *checker) vm(v *VM) {
	box, hasBox := v.Box.Get()
	switch {
	case !hasBox && c.env.provider != "docker" && !c.env.plugins.boxless(c.env.provider):
		c.errorf(v.Box.Pos, `vm.box is required: set the name of a box, for example "generic/alpine319"`)
	case hasBox && box == "":
		c.errorf(v.Box.Pos, "vm.box must not be empty")
	}
	if name, ok := v.Hostname.Get(); ok && !hostnamePattern.MatchString(name) {
		c.errorf(v.Hostname.Pos, "vm.hostname %q is invalid: use letters, digits, hyphens and dots, starting with a letter or digit", name)
	}
	if constraints, ok := v.BoxVersion.Get(); ok {
		for part := range strings.SplitSeq(constraints, ",") {
			if _, err := version.ParseRequirement(strings.TrimSpace(part)); err != nil {
				c.errorf(v.BoxVersion.Pos, "vm.box_version: %q is not a version constraint such as \">= 1.0\"", part)
			}
		}
	}
	c.wantFile(v.BoxDownloadCACert, "vm.box_download_ca_cert")
	if p, ok := v.BoxDownloadCAPath.Get(); ok && !c.isDir(p) {
		c.errorf(v.BoxDownloadCAPath.Pos, "vm.box_download_ca_path: directory %q does not exist", p)
	}
	hasType := v.BoxDownloadChecksumType.State == Set
	switch sum := v.BoxDownloadChecksum.V; {
	case hasType && sum == "":
		c.errorf(v.BoxDownloadChecksumType.Pos, "vm.box_download_checksum_type is set, so vm.box_download_checksum is required")
	case !hasType && sum != "":
		c.errorf(v.BoxDownloadChecksum.Pos, "vm.box_download_checksum is set, so vm.box_download_checksum_type is required")
	}
	for _, e := range v.BoxDownloadOptions.V {
		falsy := e.Value.Kind == source.Null || (e.Value.Kind == source.Bool && !e.Value.Bool)
		if !falsy && e.Value.Kind != source.Bool && e.Value.Kind != source.String {
			c.errorf(e.Pos, "vm.box_download_options: %q must be true or a string", e.Key)
		}
	}
	for name, b := range map[string]Value[bool]{
		"allow_fstab_modification": v.AllowFstabModification,
		"allow_hosts_modification": v.AllowHostsModification,
	} {
		if b.State == Null {
			c.errorf(b.Pos, "vm.%s must be true or false", name)
		}
	}
	for _, t := range v.AllowedSyncedFolderTypes.V {
		if !slices.Contains(folderTypes, t) && !c.env.plugins.folder(t) {
			c.errorf(v.AllowedSyncedFolderTypes.Pos, "vm.allowed_synced_folder_types: unknown type %q; accepted: %s",
				t, accepted(folderTypes, c.env.plugins.SyncedFolders))
		}
	}

	c.networks(v.Networks)
	c.syncedFolders(v.SyncedFolders)
	c.disks(v.Disks)
	c.cloudInits(v.CloudInits)
	switch {
	case c.env.IgnoreProvider:
		c.warnf(source.Pos{}, "the provider settings were not validated")
	case c.env.provider == "virtualbox":
		c.virtualBox(v)
	case c.env.provider == "docker":
		c.docker(v)
	case c.env.provider == "hyperv":
		c.hyperV(v)
	case c.env.provider == "libvirt":
		c.libvirt(v)
	}
	c.provisioners(v.Provisioners)
}
