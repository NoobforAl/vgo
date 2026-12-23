package libvirt

import "encoding/xml"

// owner is the metadata that marks a machine or network as made by vgo. It holds
// the UUID of what it is on, so that a copy made with other tools does not count
// as vgo's.
type owner struct {
	XMLName xml.Name `xml:"https://github.com/NoobforAl/vgo/libvirt owner"`
	Home    string   `xml:"home,attr"`
	UUID    string   `xml:"uuid,attr"`
	Role    string   `xml:"role,attr,omitempty"`
}

type metadata struct {
	Owner *owner
}

// marked reports whether the metadata says that the home made the thing with
// the UUID.
func (m metadata) marked(home, uuid string) bool {
	return m.Owner != nil && home != "" && m.Owner.Home == home && m.Owner.UUID == uuid
}

// The parts of the XML of a machine that vgo writes.
type (
	domain struct {
		XMLName  xml.Name `xml:"domain"`
		Type     string   `xml:"type,attr"`
		Name     string   `xml:"name"`
		UUID     string   `xml:"uuid"`
		Metadata metadata `xml:"metadata"`
		Memory   quantity `xml:"memory"`
		VCPU     int      `xml:"vcpu"`
		OS       struct {
			Type struct {
				Arch    string `xml:"arch,attr"`
				Machine string `xml:"machine,attr,omitempty"`
				Name    string `xml:",chardata"`
			} `xml:"type"`
			Boot device `xml:"boot"`
		} `xml:"os"`
		Features struct {
			ACPI struct{} `xml:"acpi"`
			APIC struct{} `xml:"apic"`
		} `xml:"features"`
		CPU   *cpu `xml:"cpu"`
		Clock struct {
			Offset string `xml:"offset,attr"`
		} `xml:"clock"`
		Devices devices `xml:"devices"`
	}
	quantity struct {
		Unit  string `xml:"unit,attr"`
		Value uint64 `xml:",chardata"`
	}
	device struct {
		Dev string `xml:"dev,attr"`
	}
	cpu struct {
		Mode string `xml:"mode,attr"`
	}
	model struct {
		Type string `xml:"type,attr"`
	}
	devices struct {
		Disks       []disk       `xml:"disk"`
		Controllers []controller `xml:"controller"`
		Interfaces  []netCard    `xml:"interface"`
		Serial      typed        `xml:"serial"`
		Console     typed        `xml:"console"`
		// There is no graphics device: anyone on the computer could open one
		// without a password. The machine still sees a graphics card, which
		// some boot loaders need.
		Video struct {
			Model model `xml:"model"`
		} `xml:"video"`
		// Random numbers of the host: a new machine has too few of its own, and
		// its SSH server waits for them.
		RNG struct {
			Model   string       `xml:"model,attr"`
			Backend randomSource `xml:"backend"`
		} `xml:"rng"`
	}
	typed struct {
		Type string `xml:"type,attr"`
	}
	randomSource struct {
		Model string `xml:"model,attr"`
		Path  string `xml:",chardata"`
	}
	controller struct {
		Type  string `xml:"type,attr"`
		Index int    `xml:"index,attr"`
		Model string `xml:"model,attr"`
	}
	disk struct {
		Type   string `xml:"type,attr"`
		Device string `xml:"device,attr"`
		Driver struct {
			Name string `xml:"name,attr"`
			Type string `xml:"type,attr"`
		} `xml:"driver"`
		Source struct {
			File string `xml:"file,attr"`
		} `xml:"source"`
		Target struct {
			Dev string `xml:"dev,attr"`
			Bus string `xml:"bus,attr"`
		} `xml:"target"`
	}
	netCard struct {
		Type string `xml:"type,attr"`
		MAC  struct {
			Address string `xml:"address,attr"`
		} `xml:"mac"`
		Source struct {
			Network string `xml:"network,attr"`
		} `xml:"source"`
		Model model `xml:"model"`
	}
)

// The parts of the XML of a machine that vgo reads.
type (
	domainView struct {
		XMLName  xml.Name `xml:"domain"`
		Name     string   `xml:"name"`
		UUID     string   `xml:"uuid"`
		Metadata metadata `xml:"metadata"`
		Disks    []struct {
			Source  attachedTo `xml:"source"`
			Backing *backing   `xml:"backingStore"`
		} `xml:"devices>disk"`
		Interfaces []struct {
			Source attachedTo `xml:"source"`
		} `xml:"devices>interface"`
	}
	attachedTo struct {
		File    string `xml:"file,attr"`
		Network string `xml:"network,attr"`
	}
	backing struct {
		Source  attachedTo `xml:"source"`
		Backing *backing   `xml:"backingStore"`
	}
)

// uses reports whether the machine is attached to the network.
func (d domainView) uses(network string) bool {
	for _, i := range d.Interfaces {
		if i.Source.Network == network {
			return true
		}
	}
	return false
}

// opens reports whether the machine names the file as a disk or below one.
func (d domainView) opens(path string) bool {
	for _, x := range d.Disks {
		if x.Source.File == path {
			return true
		}
		for b := x.Backing; b != nil; b = b.Backing {
			if b.Source.File == path {
				return true
			}
		}
	}
	return false
}

// network is a virtual network, as vgo writes and reads it.
type (
	network struct {
		XMLName  xml.Name `xml:"network"`
		Name     string   `xml:"name"`
		UUID     string   `xml:"uuid"`
		Metadata metadata `xml:"metadata"`
		Forward  *forward `xml:"forward"`
		DNS      *dns     `xml:"dns"`
		IPs      []netIP  `xml:"ip"`

		active bool // only when read
	}
	forward struct {
		Mode string `xml:"mode,attr,omitempty"`
	}
	dns struct {
		Enable string `xml:"enable,attr,omitempty"`
	}
	netIP struct {
		Family  string `xml:"family,attr,omitempty"`
		Address string `xml:"address,attr"`
		Netmask string `xml:"netmask,attr,omitempty"`
		Prefix  int    `xml:"prefix,attr,omitempty"`
		DHCP    *dhcp  `xml:"dhcp"`
	}
	dhcp struct {
		Ranges []dhcpRange `xml:"range"`
	}
	dhcpRange struct {
		Start string `xml:"start,attr"`
		End   string `xml:"end,attr"`
	}
)

// pool is a storage pool.
type pool struct {
	XMLName   xml.Name `xml:"pool"`
	Type      string   `xml:"type,attr"`
	Available uint64   `xml:"available"`
	Path      string   `xml:"target>path"`
}

// volume is a disk image in a pool, as vgo writes and reads it.
type (
	volume struct {
		XMLName  xml.Name `xml:"volume"`
		Name     string   `xml:"name"`
		Capacity quantity `xml:"capacity"`
		Target   struct {
			Path        string       `xml:"path,omitempty"`
			Format      model        `xml:"format"`
			Permissions *permissions `xml:"permissions"`
		} `xml:"target"`
		Backing *volumeBacking `xml:"backingStore"`
	}
	permissions struct {
		Mode string `xml:"mode"`
	}
	volumeBacking struct {
		Path   string `xml:"path"`
		Format model  `xml:"format"`
	}
)
