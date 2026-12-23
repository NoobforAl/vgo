// Package source is the neutral form of a configuration file. Both front ends,
// HCL and the Ruby subset, produce it, and only internal/config gives it
// meaning. It records what a file says, in order, with positions.
package source

import "slices"

// Pos is a place in a file. Line and Column start at 1; zero means unknown.
type Pos struct {
	File   string
	Line   int
	Column int
}

// Kind is the type of a literal value.
type Kind int

// The literal kinds. Null is an explicit nil, which differs from a setting that
// is absent.
const (
	Null Kind = iota + 1
	Bool
	Int
	Float
	String
	Symbol
	List
	Map
	Range
)

// Value is a literal.
type Value struct {
	Kind  Kind
	Bool  bool
	Int   int64
	Float float64
	Str   string  // String and Symbol, without quotes or the leading colon
	List  []Value // List
	Map   []Entry // Map, in file order
	Lo    int64   // Range, inclusive
	Hi    int64   // Range, inclusive; "a...b" is stored as a..b-1
	Pos   Pos
}

// Entry is one key and value of a Map, or one keyword argument. String and symbol
// keys are not told apart. A key appears once: the last one written wins, at the
// position of the first.
type Entry struct {
	Key   string
	Value Value
	Pos   Pos
}

// Node is a Setting or a Call.
type Node interface {
	Position() Pos
	node()
}

// Setting is an assignment. In "config.vm.box = x" the path is ["vm", "box"].
// Inside a block, the path is relative to the block's parameter.
type Setting struct {
	Path  []string
	Value Value
	Pos   Pos
}

// Call is a method call or a labelled block. In
// config.vm.network "forwarded_port", guest: 80 the path is ["vm", "network"],
// Args holds the string and Kwargs holds guest.
type Call struct {
	Path   []string
	Args   []Value
	Kwargs []Entry
	Block  *Block // nil without a block
	Pos    Pos
}

// Block is the body of a Call.
type Block struct {
	// Body holds what is set on the block's first parameter.
	Body []Node
	// Override holds what is set on the second parameter of a provider block.
	// HasOverride tells an empty override from none.
	Override    []Node
	HasOverride bool
	// Skipped means the body was not read, which is only allowed for providers
	// vgo does not know.
	Skipped bool
	// Unread says which statements of a libvirt block could not be read. They
	// count only when that provider is used.
	Unread Diagnostics
	Pos    Pos
}

// Position returns where the setting is.
func (s Setting) Position() Pos { return s.Pos }

// Position returns where the call is.
func (c Call) Position() Pos { return c.Pos }

func (Setting) node() {}
func (Call) node()    {}

// Requirement is one "Vagrant.require_version" call, or the HCL equivalent. All
// constraints must hold.
type Requirement struct {
	Constraints []string
	Pos         Pos
}

// File is one parsed configuration file.
type File struct {
	Path         string
	Requirements []Requirement
	// Configs holds one node list per configure block. They merge in order, like
	// separate layers. An HCL file has one.
	Configs [][]Node
	// Includes are further files to read after this one, relative to its
	// directory; a missing one is skipped. Only the box template uses this.
	Includes []string
	Warnings Diagnostics
}

// KnownProviders are the providers whose blocks are read. Blocks for any other
// provider are accepted and skipped, as Vagrant does.
var KnownProviders = []string{"virtualbox", "hyperv", "docker", "libvirt"}

// plannedProviders are the other providers with a name known from Vagrant. vgo
// may have them later, so a plugin cannot take these names.
var plannedProviders = []string{
	"vmware_desktop", "vmware_fusion", "vmware_workstation", "parallels",
}

// BuiltinProvider reports whether the name is one that no plugin may have.
func BuiltinProvider(name string) bool {
	return slices.Contains(KnownProviders, name) || slices.Contains(plannedProviders, name)
}
