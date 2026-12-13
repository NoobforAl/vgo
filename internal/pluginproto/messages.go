package pluginproto

import "regexp"

// Version is the protocol of this build. vgo refuses a plugin of another one.
const Version = 1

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

// The calls a plugin makes to vgo.
const (
	MethodOutput   = "host.output"
	MethodError    = "host.error"
	MethodMachines = "host.machines"
	MethodExecute  = "host.execute"
	MethodUpload   = "host.upload"
)

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidName says whether a plugin, command or type may be called s. Such a name
// is also a safe file name.
func ValidName(s string) bool { return validName.MatchString(s) }

// Description is what a plugin says about itself.
type Description struct {
	Protocol      int       `json:"protocol"`
	Name          string    `json:"name"`
	Version       string    `json:"version"`
	Commands      []Command `json:"commands,omitempty"`
	Provisioners  []string  `json:"provisioners,omitempty"`
	SyncedFolders []string  `json:"synced_folders,omitempty"`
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
