package sdk

import "context"

// Provider makes and runs machines of one type. A project uses it with
// "vm.provider" and the name of the type.
//
// vgo does the rest: it locks the machine, keeps its ID, waits for SSH, replaces
// the insecure key, sets the hostname, copies rsync folders, runs the
// provisioners and fires the triggers.
//
// vgo may start the plugin again between any two calls, so keep nothing in
// memory: a call gets all there is to know about the machine. A context that
// ends means that the user interrupted or that the call took too long. Stop
// then: vgo ends the program a few seconds later.
type Provider interface {
	// Usable returns why the provider cannot work on this computer, or nil. It
	// changes nothing.
	Usable(ctx context.Context) error
	// Check refuses settings that cannot be carried out, unknown ones too. vgo
	// calls it before it creates or starts a machine. It changes nothing.
	Check(ctx context.Context, m ProviderMachine) error
	// State says what the machine with the ID of m is doing. It changes nothing.
	// NotCreated makes vgo forget the machine, so return an error, not
	// NotCreated, when the answer cannot be found out.
	State(ctx context.Context, m ProviderMachine) (MachineState, error)
	// Create makes a machine and leaves it off. It gives the ID to m.Created as
	// early as it can. If it fails after that, vgo calls Destroy.
	Create(ctx context.Context, m ProviderMachine) error
	// Start starts a machine that is Stopped, with the settings as they are now.
	// It need not wait for SSH.
	Start(ctx context.Context, m ProviderMachine) error
	// Halt turns the machine off and returns when it is. With force it does not
	// let the guest shut down in an orderly way. A Suspended machine loses its
	// saved state.
	Halt(ctx context.Context, m ProviderMachine, force bool) error
	// Destroy removes the machine, whatever it is doing. It is no error if the
	// machine, or a part of it, is not there.
	Destroy(ctx context.Context, m ProviderMachine) error
	// SSHInfo says how to reach the running machine, or nil while that is not
	// known. vgo asks again.
	SSHInfo(ctx context.Context, m ProviderMachine) (*SSHInfo, error)
}

// Suspender is a Provider that can suspend a machine.
type Suspender interface {
	Suspend(ctx context.Context, m ProviderMachine) error
	// Resume lets a Suspended machine go on.
	Resume(ctx context.Context, m ProviderMachine) error
}

// Snapshotter is a Provider that keeps snapshots.
type Snapshotter interface {
	// Snapshots returns the names of the snapshots, parents before children.
	Snapshots(ctx context.Context, m ProviderMachine) ([]string, error)
	SaveSnapshot(ctx context.Context, m ProviderMachine, name string) error
	// RestoreSnapshot puts a machine back that vgo has turned off. vgo then
	// starts it, unless it is running already.
	RestoreSnapshot(ctx context.Context, m ProviderMachine, name string) error
	DeleteSnapshot(ctx context.Context, m ProviderMachine, name string) error
}

// PortForwarder is a Provider that forwards the ports of ProviderMachine.Ports.
// vgo refuses forwarded ports for a provider that is not one.
type PortForwarder interface {
	// ForwardedPorts returns the ports that are forwarded now.
	ForwardedPorts(ctx context.Context, m ProviderMachine) ([]ForwardedPort, error)
}

// ProviderFactory creates providers of one type.
type ProviderFactory struct {
	Type string // the name used in the project file
	// New makes a provider. vgo looks at what it returns to learn whether it is
	// a Suspender, a Snapshotter or a PortForwarder, so New must do nothing else.
	New func() Provider
	// BoxFormats are the formats of the boxes the provider takes, such as
	// "virtualbox": what a box calls its provider. vgo then requires a box,
	// downloads it and gives Create its directory. Without any, machines of the
	// provider use no box.
	BoxFormats []string
}

// MachineState is what a machine is doing.
type MachineState string

// The states of a machine.
const (
	NotCreated MachineState = "not_created"
	Stopped    MachineState = "stopped"
	Running    MachineState = "running"
	// Suspended is only for a Provider that is a Suspender.
	Suspended MachineState = "suspended"
)

// ProviderMachine is the machine a Provider works on.
type ProviderMachine interface {
	// Name is the name of the machine in the project.
	Name() string
	// ID is what Create gave to Created, or empty before that.
	ID() string
	// ProjectDir is the directory of the Vagrantfile.
	ProjectDir() string
	// DataDir is a directory in which the plugin may keep files about the
	// machine. It is there from Create on, and goes with the machine. vgo keeps
	// files of its own in it, so start the names of yours with "plugin-".
	DataDir() string
	// Settings are those of the "vm.provider" block, as they are now.
	Settings() Values
	// Box is the box to make the machine from. It is set for Create, and nil if
	// the provider takes no boxes.
	Box() *Box
	// Ports are the forwarded ports the project asks for.
	Ports() []ForwardedPort
	// Output writes a line for the user about this machine.
	Output(msg string)
	// Created records the ID of the machine that Create makes. Choose the ID
	// yourself if you can, and call Created before you make anything: then vgo
	// can clean up after a crash at any point. It is called once.
	Created(ctx context.Context, id string) error
}

// Box is an installed box.
type Box struct {
	Name    string
	Version string
	Format  string // one of ProviderFactory.BoxFormats
	Dir     string // where its files are; do not change them
}

// ForwardedPort is a port of the host that reaches one of the machine.
type ForwardedPort struct {
	Guest, Host int
	HostIP      string // empty for every address
	Protocol    string // "tcp" or "udp"
	// AutoCorrect allows another host port if Host is taken.
	AutoCorrect bool
}

// SSHInfo is how a machine is reached.
type SSHInfo struct {
	Host string
	Port int // 0 is 22
	// Username is empty for the one of the project, which is "vagrant" unless
	// it says otherwise.
	Username string
	// PrivateKeyPaths are absolute. Without any vgo uses Vagrant's insecure key
	// and replaces it.
	PrivateKeyPaths []string
}
