// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package driver

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// ValidID reports whether id has the form of a machine ID. Anything else could
// name a machine by its name, which vgo never does.
func ValidID(id string) bool { return uuidPattern.MatchString(id) }

// Info asks about the machine with the ID. The error is ErrVMNotFound when
// VirtualBox has no such machine.
func (d *Driver) Info(ctx context.Context, uuid string) (Info, error) {
	if !ValidID(uuid) {
		return Info{}, ErrInvalidID.With("uuid", strconv.Quote(uuid))
	}
	out, err := d.retry(ctx, "showvminfo", uuid, "--machinereadable")
	if notFound(err) {
		return Info{}, ErrVMNotFound.With("uuid", uuid).Wrap(err)
	}
	if err != nil {
		return Info{}, err
	}
	return ParseInfo(out), nil
}

// VM is a machine VirtualBox knows.
type VM struct {
	Name, UUID string
}

// ListVMs returns every registered machine.
func (d *Driver) ListVMs(ctx context.Context) ([]VM, error) { return d.list(ctx, "vms") }

// ListRunningVMs returns the machines that run.
func (d *Driver) ListRunningVMs(ctx context.Context) ([]VM, error) { return d.list(ctx, "runningvms") }

func (d *Driver) list(ctx context.Context, what string) ([]VM, error) {
	out, err := d.retry(ctx, "list", what)
	if err != nil {
		return nil, err
	}
	return parseList(out), nil
}

// MachineFolder returns where VirtualBox creates machines.
func (d *Driver) MachineFolder(ctx context.Context) (string, error) {
	out, err := d.retry(ctx, "list", "systemproperties")
	if err != nil {
		return "", err
	}
	folder := parseMachineFolder(out)
	if folder == "" {
		return "", ErrMachineFolder
	}
	return folder, nil
}

// PlanImport asks what importing the appliance would do, without doing it.
func (d *Driver) PlanImport(ctx context.Context, ovf string) (ImportPlan, error) {
	out, err := d.retry(ctx, "import", ovf, "--dry-run")
	if err != nil {
		return ImportPlan{}, err
	}
	plan := parseImportPlan(out)
	if plan.SuggestedName == "" {
		return ImportPlan{}, ErrNoName.With("output", d.scrub(out))
	}
	return plan, nil
}

// Import imports the appliance as a new machine with the name. percent, if not
// nil, is told how far the copying of the disks is. It is not retried: a second
// attempt could make a second machine.
func (d *Driver) Import(ctx context.Context, ovf, name string, plan ImportPlan, percent func(int)) error {
	args := []string{"import", ovf, "--vsys", "0", "--vmname", name}
	for _, disk := range plan.Disks {
		path, err := target(plan, disk.Path, name)
		if err != nil {
			return err
		}
		args = append(args, "--vsys", "0", "--unit", disk.Unit, "--disk", path)
	}
	return d.stream(ctx, &progressWriter{report: percent}, args...)
}

// CloneLinked makes a machine with the name whose disks build on those of a
// snapshot of another machine. It is not retried, as Import is not.
func (d *Driver) CloneLinked(ctx context.Context, uuid, snapshot, name string, percent func(int)) error {
	if !ValidID(uuid) {
		return ErrInvalidID.With("uuid", strconv.Quote(uuid))
	}
	// There is no reading phase to skip, as there is before an import.
	progress := &progressWriter{report: percent, importing: true}
	return d.stream(ctx, progress, "clonevm", uuid, "--snapshot", snapshot, "--options", "link",
		"--name", name, "--register")
}

// target is where a disk of the new machine goes. It must be a full path:
// VirtualBox takes any other from the directory vgo runs in, which would put the
// disk into the project.
func target(plan ImportPlan, disk, name string) (string, error) {
	if strings.HasPrefix(disk, "/") || strings.HasPrefix(disk, `\`) || (len(disk) > 2 && disk[1] == ':') {
		return renamed(disk, plan.SuggestedName, name), nil
	}
	// The settings file is in the folder of the machine, named after it.
	cut := strings.LastIndexAny(plan.SettingsFile, `\/`)
	if cut < 0 {
		return "", ErrImportFolder.With("disk", disk)
	}
	return renamed(plan.SettingsFile[:cut+1], plan.SuggestedName, name) + disk, nil
}

// renamed puts the disk into a folder of the new name when its path holds one of
// the suggested name. Only the last occurrence changes.
func renamed(path, suggested, name string) string {
	for _, sep := range []string{`\`, "/"} {
		if i := strings.LastIndex(path, sep+suggested+sep); i >= 0 {
			return path[:i] + sep + name + sep + path[i+len(suggested)+2:]
		}
	}
	return path
}

// SetName renames the machine.
func (d *Driver) SetName(ctx context.Context, uuid, name string) error {
	_, err := d.retry(ctx, "modifyvm", uuid, "--name", name)
	if errors.Is(err, ErrCommand) && strings.Contains(err.Error(), "VERR_ALREADY_EXISTS") {
		return ErrNameExists.With("stderr", err.Error())
	}
	return err
}

// Modify changes settings of a machine that is powered off.
func (d *Driver) Modify(ctx context.Context, uuid string, settings ...string) error {
	_, err := d.retry(ctx, append([]string{"modifyvm", uuid}, settings...)...)
	return err
}

// Customize runs a VBoxManage command the configuration asks for.
func (d *Driver) Customize(ctx context.Context, args []string) error {
	_, err := d.retry(ctx, args...)
	return err
}

// ForwardPorts adds NAT port forwarding rules.
func (d *Driver) ForwardPorts(ctx context.Context, uuid string, rules []Forward) error {
	if len(rules) == 0 {
		return nil
	}
	var args []string
	for _, r := range rules {
		args = append(args, "--natpf"+strconv.Itoa(r.Adapter), strings.Join([]string{
			r.Name, r.Protocol, r.HostIP, strconv.Itoa(r.HostPort), r.GuestIP, strconv.Itoa(r.GuestPort),
		}, ","))
	}
	return d.Modify(ctx, uuid, args...)
}

// DeleteForwards removes port forwarding rules that Info reported.
func (d *Driver) DeleteForwards(ctx context.Context, uuid string, rules []Forward) error {
	if len(rules) == 0 {
		return nil
	}
	var args []string
	for _, r := range rules {
		args = append(args, "--natpf"+strconv.Itoa(r.Adapter), "delete", r.Name)
	}
	return d.Modify(ctx, uuid, args...)
}

var started = regexp.MustCompile(`VM ".+?" has been successfully started`)

// Start powers the machine on, or resumes its saved state. mode is "gui" or
// "headless". It gives up after startLimit, and then does not try again:
// VirtualBox may still be starting the machine.
func (d *Driver) Start(ctx context.Context, uuid, mode string) (err error) {
	args := []string{"startvm", uuid, "--type", mode}
	limited, cancel := context.WithTimeout(ctx, startLimit)
	defer cancel()
	for n := 1; ; n++ {
		res, runErr := d.run(limited, d.command(args...))
		switch {
		case ctx.Err() == nil && started.Match(res.Stdout):
			return nil
		case runErr != nil && ctx.Err() == nil && limited.Err() != nil:
			return ErrStartTimeout.With("limit", int(startLimit.Minutes())).Wrap(errors.Join(err, runErr))
		case runErr != nil:
			return errors.Join(err, runErr)
		case res.ExitCode == 0:
			return nil
		}
		err = d.failure(args, res)
		if n == attempts {
			return err
		}
		if waitErr := d.wait(limited, retryDelay); waitErr != nil {
			return errors.Join(waitErr, err)
		}
	}
}

// PowerOff turns the machine off at once.
func (d *Driver) PowerOff(ctx context.Context, uuid string) error {
	_, err := d.retry(ctx, "controlvm", uuid, "poweroff")
	return err
}

// Suspend writes the machine's memory to disk and turns it off. Start goes on
// from there.
func (d *Driver) Suspend(ctx context.Context, uuid string) error {
	_, err := d.retry(ctx, "controlvm", uuid, "savestate")
	return err
}

// Resume unpauses the machine.
func (d *Driver) Resume(ctx context.Context, uuid string) error {
	_, err := d.once(ctx, "controlvm", uuid, "resume")
	return err
}

// DiscardState throws away the saved state of the machine.
func (d *Driver) DiscardState(ctx context.Context, uuid string) error {
	_, err := d.retry(ctx, "discardstate", uuid)
	return err
}

// Delete unregisters the machine and deletes its files. The error is
// ErrVMNotFound when there is no such machine.
func (d *Driver) Delete(ctx context.Context, uuid string) error {
	if !ValidID(uuid) {
		return ErrInvalidID.With("uuid", strconv.Quote(uuid))
	}
	_, err := d.retry(ctx, "unregistervm", uuid, "--delete")
	if notFound(err) {
		return ErrVMNotFound.With("uuid", uuid).Wrap(err)
	}
	return err
}

// GuestProperty returns what the guest additions say under a name, or "".
func (d *Driver) GuestProperty(ctx context.Context, uuid, name string) (string, error) {
	out, err := d.retry(ctx, "guestproperty", "get", uuid, name)
	if err != nil {
		return "", err
	}
	return parseGuestProperty(out), nil
}

// GuestAdditionsVersion returns the version of the guest additions, or "" when
// none is reported.
func (d *Driver) GuestAdditionsVersion(ctx context.Context, uuid string) (string, error) {
	version, err := d.GuestProperty(ctx, uuid, "/VirtualBox/GuestAdd/Version")
	if err != nil {
		return "", err
	}
	if version != "" {
		version, _, _ = strings.Cut(version, "_")
		return version, nil
	}
	info, err := d.Info(ctx, uuid)
	if err != nil {
		return "", err
	}
	return info.GuestAdditionsVersion, nil
}
