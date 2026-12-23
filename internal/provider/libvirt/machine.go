package libvirt

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/hostcheck"
)

const (
	driverKVM = "kvm"
	// machineArch is the only kind of machine vgo runs with libvirt.
	machineArch = "x86_64"
	// maxDisks is what an IDE machine can have.
	maxDisks = 4
)

// The commands of virsh that change what a machine does.
const (
	powerStart   = "start"
	powerTurnOff = "destroy"
	powerResume  = "resume"
	powerSave    = "managedsave"
	powerDiscard = "managedsave-remove"
)

func (p *provider) power(ctx context.Context, s *session, command string, options ...string) error {
	v, err := p.virsh(s.rec.URI)
	if err != nil {
		return err
	}
	return v.power(ctx, command, s.rec.UUID, options...)
}

// describe is the machine the configuration asks for, on these disks and
// networks. The first network is the one vgo reaches it through.
func describe(m core.MachineContext, rec record, home string, disks, networks []string, nics []nic, smaller *hostcheck.Size) domain {
	l := m.Config().VM.Libvirt
	memory, cpus := l.Memory.V, l.CPUs.V
	if smaller != nil {
		memory, cpus = smaller.MemoryMB, smaller.CPUs
	}
	d := domain{
		Type: l.Driver.V, Name: rec.Name, UUID: rec.UUID,
		Metadata: metadata{Owner: &owner{Home: home, UUID: rec.UUID}},
		Memory:   quantity{Unit: "MiB", Value: uint64(max(memory, 0))}, // #nosec G115 -- not negative
		VCPU:     cpus,
	}
	d.OS.Type.Arch, d.OS.Type.Machine, d.OS.Type.Name = machineArch, l.MachineType.V, "hvm"
	d.OS.Boot.Dev = "hd"
	d.Clock.Offset = "utc"
	switch {
	case l.CPUMode.V != "":
		d.CPU = &cpu{Mode: l.CPUMode.V}
	case l.Driver.V == driverKVM:
		d.CPU = &cpu{Mode: "host-model"}
	}

	bus := l.DiskBus.V
	letters := map[string]string{"virtio": "vd", "ide": "hd"}[bus]
	if letters == "" {
		letters = "sd"
	}
	if bus == "scsi" {
		d.Devices.Controllers = []controller{{Type: "scsi", Model: "virtio-scsi"}}
	}
	for i, path := range disks {
		x := disk{Type: "file", Device: "disk"}
		x.Driver.Name, x.Driver.Type = "qemu", "qcow2"
		x.Source.File = path
		x.Target.Dev, x.Target.Bus = letters+string(rune('a'+i)), bus
		d.Devices.Disks = append(d.Devices.Disks, x)
	}
	for i, name := range networks {
		mac := macOf(rec.UUID, 0)
		if i > 0 {
			mac = nics[i-1].address(rec.UUID)
		}
		x := netCard{Type: "network", Model: model{Type: l.NICModel.V}}
		x.MAC.Address, x.Source.Network = colons(mac), name
		d.Devices.Interfaces = append(d.Devices.Interfaces, x)
	}
	d.Devices.Serial.Type, d.Devices.Console.Type = "pty", "pty"
	d.Devices.Video.Model.Type = "vga"
	d.Devices.RNG.Model = "virtio"
	d.Devices.RNG.Backend = randomSource{Model: "random", Path: "/dev/urandom"}
	return d
}

// define gives a machine that is off what the configuration says. The caller
// holds the lock, so that no other run removes a network before the machine that
// needs it is there.
func (p *provider) define(ctx context.Context, v virsh, s *session, home string) error {
	nics, err := compileNetworks(s.m.Config())
	if err != nil {
		return err
	}
	disks, err := v.disks(ctx, s.rec)
	if err != nil {
		return err
	}
	networks, err := p.attachments(ctx, v, home, nics)
	if err != nil {
		return err
	}
	if err := v.define(ctx, describe(s.m, s.rec, home, disks, networks, nics, s.smaller), "define"); err != nil {
		return fmt.Errorf("set the machine up: %w", err)
	}
	return nil
}

// configure is define for a machine that was made before, and removes the
// networks nothing needs any more.
func (p *provider) configure() action.Step {
	return step("configure", func(ctx context.Context, _ *action.Run, s *session) error {
		s.phase("Configuring")
		s.m.UI().Info("Configuring the VM...")
		v, err := p.virsh(s.rec.URI)
		if err != nil {
			return err
		}
		return p.locked(ctx, func(home string) error {
			if err := v.owned(ctx, home, s.rec.UUID); err != nil {
				return err
			}
			if err := p.define(ctx, v, s, home); err != nil {
				return err
			}
			return p.dropNetworks(ctx, v, home, "")
		})
	})
}

// createStep makes the machine from the box, and takes it away again when "up"
// does not reach its end. A machine that has started and then fails with a
// reported error, such as a boot timeout, is kept to be looked at, and so is one
// that answered and then failed in any way but an interrupt. One that never
// started is removed.
type createStep struct {
	p *provider
	s *session // set by Call, for Recover
}

func (p *provider) create() action.Step {
	return action.Step{ID: stepID("create"), New: func() action.Middleware { return &createStep{p: p} }}
}

// Call implements action.Middleware.
func (c *createStep) Call(ctx context.Context, r *action.Run, next action.Next) error {
	s, ok := sessionKey.Get(r)
	if !ok || s.box == nil {
		return errNoSession
	}
	p := c.p
	s.phase("Creating the machine")
	// What an "up" that was cut short left behind.
	left, found, err := p.record()
	if err != nil {
		return err
	}
	if found {
		if err = p.remove(ctx, left); err != nil {
			return fmt.Errorf("clean up after an earlier run: %w", err)
		}
	}

	l := s.m.Config().VM.Libvirt
	uuid := p.host.uuid()
	s.rec = record{URI: l.URI.V, Pool: l.StoragePool.V, UUID: uuid, Name: newName(s.m, uuid)}
	v, err := p.virsh(s.rec.URI)
	if err != nil {
		return err
	}
	c.s = s
	u := s.m.UI()
	u.Info(fmt.Sprintf("Creating the VM from the box '%s'...", s.box.Name))
	u.Detail("Name: " + s.rec.Name)
	err = p.locked(ctx, func(home string) error {
		for _, i := range s.images {
			s.rec.Boxes = append(s.rec.Boxes, boxVolumeName(home, v, s.rec.Pool, i))
		}
		s.created = true
		if writeErr := p.writeRecord(s.rec); writeErr != nil {
			return writeErr
		}
		for n, i := range s.images {
			base, diskErr := p.boxVolume(ctx, v, s.rec.Pool, s.rec.Boxes[n], i)
			if diskErr != nil {
				return diskErr
			}
			if diskErr = v.makeDisk(ctx, s.rec.Pool, uuid, n, base); diskErr != nil {
				return diskErr
			}
		}
		return p.define(ctx, v, s, home)
	})
	if err != nil {
		return err
	}
	if err = s.m.SetID(ctx, uuid); err != nil {
		return err
	}
	meta, err := json.Marshal(core.BoxMeta{
		Name: s.box.Name, Version: s.box.Version, Provider: s.box.Provider, Architecture: s.box.Architecture,
	})
	if err != nil {
		return fmt.Errorf("record the box of the machine: %w", err)
	}
	if err := s.m.Data().WriteFile(core.BoxMetaFile, meta); err != nil {
		return fmt.Errorf("record the box of the machine: %w", err)
	}
	return next(ctx)
}

// Recover implements action.Recoverer.
func (c *createStep) Recover(ctx context.Context, r *action.Run, cause error) {
	s := c.s
	if s == nil || !s.created {
		return
	}
	u := s.m.UI()
	made := s.m.ID() != ""
	if made && (keepOnError(r) || s.started && reported(cause) || s.ready && !abandoned(cause)) {
		u.Warn("The machine is kept. \"vgo destroy\" removes it.")
		return
	}
	u.Info("Destroying VM and associated drives...")
	err := core.CleanFolders(ctx, c.p.Folders, s.m)
	if err == nil {
		err = c.p.remove(ctx, s.rec)
	}
	if err == nil {
		// This also forgets the record.
		err = s.m.SetID(ctx, "")
	}
	if err != nil {
		again := "The next \"vgo up\" tries again."
		if made {
			again = "\"vgo destroy\" tries again."
		}
		u.Error(fmt.Sprintf("vgo could not remove what it made for the machine (%s): %v\n%s", s.rec.Name, err, again))
	}
}

// remove deletes a machine, its disks and what nothing else uses then. The
// machine goes last, so that a removal that fails can be tried again. Nothing is
// an error that is gone already.
func (p *provider) remove(ctx context.Context, rec record) error {
	v, err := p.virsh(rec.URI)
	if err != nil {
		return err
	}
	return p.locked(ctx, func(home string) error {
		state, err := v.state(ctx, rec.UUID)
		if err != nil {
			return err
		}
		there := state != string(core.StateNotCreated)
		if there {
			if err := v.owned(ctx, home, rec.UUID); err != nil {
				return err
			}
			if !is(state, stateShutoff, stateSaved) {
				if err := v.power(ctx, powerTurnOff, rec.UUID); err != nil {
					return fmt.Errorf("turn the machine off: %w", err)
				}
			}
		}
		if err := v.deleteDisks(ctx, rec); err != nil {
			return err
		}
		if err := p.dropBoxVolumes(ctx, v, rec); err != nil {
			p.m.UI().Warn(fmt.Sprintf("The copy of the box in the storage pool '%s' is kept: %v", rec.Pool, err))
		}
		if err := p.dropNetworks(ctx, v, home, rec.UUID); err != nil {
			return err
		}
		if !there {
			return nil
		}
		if err := v.power(ctx, "undefine", rec.UUID, "--managed-save", "--snapshots-metadata"); err != nil {
			return fmt.Errorf("delete the machine: %w", err)
		}
		return nil
	})
}
