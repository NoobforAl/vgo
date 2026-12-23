package pluginproto

import (
	"fmt"
	"regexp"
)

// Version is the protocol of this build. Version 3 added providers and changed
// nothing else, so vgo still takes a plugin of version Oldest. A plugin says 3
// only if it has a provider: a vgo that knows none then refuses it, and does not
// leave the provider out without a word.
const (
	Version = 3
	Oldest  = 2
)

// Supported says whether vgo can talk to a plugin of the protocol version.
func Supported(version int) bool { return version >= Oldest && version <= Version }

// Spoken names the versions Supported takes, for a message.
var Spoken = fmt.Sprintf("%d to %d", Oldest, Version)

// vgo sets CookieEnv to Cookie for the programs it starts as plugins, so that a
// plugin run by hand can say what it is.
const (
	CookieEnv = "VGO_PLUGIN_COOKIE"
	Cookie    = "vgo-plugin"
)

// The calls vgo makes to a plugin.
const (
	MethodDescribe  = "plugin.describe"
	MethodRun       = "command.run"
	MethodConfigure = "provisioner.configure"
	MethodProvision = "provisioner.provision"
	MethodUsable    = "folder.usable"
	MethodEnable    = "folder.enable"
	MethodStream    = "stream.write"
)

// The calls vgo makes to a provider. Each carries ProviderParams.
const (
	MethodProviderUsable  = "provider.usable"
	MethodProviderCheck   = "provider.check"
	MethodProviderState   = "provider.state"
	MethodProviderCreate  = "provider.create"
	MethodProviderStart   = "provider.start"
	MethodProviderHalt    = "provider.halt"
	MethodProviderDestroy = "provider.destroy"
	MethodProviderSSHInfo = "provider.ssh_info"
	MethodProviderSuspend = "provider.suspend"
	MethodProviderResume  = "provider.resume"
	MethodProviderPorts   = "provider.ports"
	MethodSnapshotList    = "provider.snapshot_list"
	MethodSnapshotSave    = "provider.snapshot_save"
	MethodSnapshotRestore = "provider.snapshot_restore"
	MethodSnapshotDelete  = "provider.snapshot_delete"
)

// The calls a plugin makes to vgo.
const (
	MethodOutput   = "host.output"
	MethodError    = "host.error"
	MethodMachines = "host.machines"
	MethodExecute  = "host.execute"
	MethodUpload   = "host.upload"
	MethodCreated  = "host.created"
)

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidName says whether a plugin, command or type may be called s. Such a name
// is also a safe file name.
func ValidName(s string) bool { return validName.MatchString(s) }

// Description is what a plugin says about itself.
type Description struct {
	Protocol      int        `json:"protocol"`
	Name          string     `json:"name"`
	Version       string     `json:"version"`
	Commands      []Command  `json:"commands,omitempty"`
	Provisioners  []string   `json:"provisioners,omitempty"`
	SyncedFolders []string   `json:"synced_folders,omitempty"`
	Providers     []Provider `json:"providers,omitempty"`
}

// Provider describes a provider of a plugin, so that vgo knows what it can do
// without starting it.
type Provider struct {
	Type string `json:"type"`
	// BoxFormats are the formats of the boxes it takes. Without any, its
	// machines need no box.
	BoxFormats []string `json:"box_formats,omitempty"`
	// What it can do besides what every provider does.
	Suspend   bool `json:"suspend,omitempty"`
	Snapshots bool `json:"snapshots,omitempty"`
	Ports     bool `json:"ports,omitempty"`
}

// Command describes a command of a plugin.
type Command struct {
	Name     string `json:"name"`
	Synopsis string `json:"synopsis,omitempty"`
	Flags    []Flag `json:"flags,omitempty"`
}

// Flag is one option of a command.
type Flag struct {
	Name       string `json:"name"`
	Short      string `json:"short,omitempty"`
	Usage      string `json:"usage,omitempty"`
	TakesValue bool   `json:"takes_value,omitempty"`
}

// Machine names a machine of vgo. Handle is how the plugin refers to it.
type Machine struct {
	Handle   uint64 `json:"handle"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
}

// Folder is one synced folder.
type Folder struct {
	ID        string         `json:"id"`
	HostPath  string         `json:"host_path"`
	GuestPath string         `json:"guest_path"`
	Options   map[string]any `json:"options,omitempty"`
}

// RunParams starts a command.
type RunParams struct {
	Command    string   `json:"command"`
	Args       []string `json:"args"`
	ProjectDir string   `json:"project_dir"`
}

// StatusResult is the exit status of a command.
type StatusResult struct {
	Status int `json:"status"`
}

// ConfigureParams makes a provisioner and gives it its settings.
type ConfigureParams struct {
	Type     string         `json:"type"`
	Settings map[string]any `json:"settings,omitempty"`
}

// InstanceResult names the provisioner that was made.
type InstanceResult struct {
	Instance uint64 `json:"instance"`
}

// ProvisionParams runs a provisioner that was configured.
type ProvisionParams struct {
	Instance uint64  `json:"instance"`
	Machine  Machine `json:"machine"`
}

// FolderParams asks about or sets up synced folders.
type FolderParams struct {
	Type    string   `json:"type"`
	Machine Machine  `json:"machine"`
	Folders []Folder `json:"folders,omitempty"`
}

// TextParams is a message for the user. With a Handle it is about a machine.
type TextParams struct {
	Handle uint64 `json:"handle,omitempty"`
	Text   string `json:"text"`
}

// MachinesResult lists the machines of the project.
type MachinesResult struct {
	Machines []Machine `json:"machines"`
}

// ExecuteParams runs a command in a guest. Its output comes back as calls to
// MethodStream with the number Stream.
type ExecuteParams struct {
	Handle uint64 `json:"handle"`
	Line   string `json:"line"`
	Sudo   bool   `json:"sudo,omitempty"`
	Stream uint64 `json:"stream"`
}

// StreamParams is output of a running guest command.
type StreamParams struct {
	Stream uint64 `json:"stream"`
	Stderr bool   `json:"stderr,omitempty"`
	Data   []byte `json:"data"`
}

// UploadParams copies from the host into a guest.
type UploadParams struct {
	Handle uint64 `json:"handle"`
	From   string `json:"from"`
	To     string `json:"to"`
}

// ProviderMachine is the machine a provider works on. Every call has all of it,
// because the plugin may have been started again since the last one.
type ProviderMachine struct {
	Handle     uint64          `json:"handle"`
	Name       string          `json:"name"`
	ID         string          `json:"id,omitempty"`
	ProjectDir string          `json:"project_dir"`
	DataDir    string          `json:"data_dir"`
	Settings   map[string]any  `json:"settings,omitempty"`
	Box        *Box            `json:"box,omitempty"`
	Ports      []ForwardedPort `json:"ports,omitempty"`
}

// Box is an installed box.
type Box struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Format  string `json:"format"`
	Dir     string `json:"dir"`
}

// ForwardedPort is a port of the host that reaches one of a machine.
type ForwardedPort struct {
	Guest       int    `json:"guest"`
	Host        int    `json:"host"`
	HostIP      string `json:"host_ip,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	AutoCorrect bool   `json:"auto_correct,omitempty"`
}

// ProviderParams is what every call to a provider carries. Force is for "halt",
// and Snapshot for the calls about one snapshot.
type ProviderParams struct {
	Type     string          `json:"type"`
	Machine  ProviderMachine `json:"machine"`
	Force    bool            `json:"force,omitempty"`
	Snapshot string          `json:"snapshot,omitempty"`
}

// StateResult is what a machine is doing.
type StateResult struct {
	State string `json:"state"`
}

// SSHInfoResult is how to reach a machine. Known is false while that is not
// known.
type SSHInfoResult struct {
	Known           bool     `json:"known"`
	Host            string   `json:"host,omitempty"`
	Port            int      `json:"port,omitempty"`
	Username        string   `json:"username,omitempty"`
	PrivateKeyPaths []string `json:"private_key_paths,omitempty"`
}

// SnapshotsResult lists the snapshots of a machine, parents before children.
type SnapshotsResult struct {
	Names []string `json:"names"`
}

// PortsResult lists the ports a machine forwards now.
type PortsResult struct {
	Ports []ForwardedPort `json:"ports"`
}

// CreatedParams gives the ID of the machine being created.
type CreatedParams struct {
	Handle uint64 `json:"handle"`
	ID     string `json:"id"`
}
