// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
)

// portLock is held from the choice of the host ports until the machine runs, so
// that two runs of vgo do not choose the same one.
const portLock = "fpcollision"

// forward is a configured forwarded port.
type forward struct {
	id          string
	rule        driver.Forward
	autoCorrect bool
}

var _ core.PortLister = (*provider)(nil)

// ForwardedPorts is Vagrant's "forwarded_ports" capability. It returns the
// rules VirtualBox has, in which a moved port has its new number; a machine
// that does not run forwards nothing.
func (p *provider) ForwardedPorts(ctx context.Context) ([]core.ForwardedPort, error) {
	info, found, err := p.info(ctx)
	if err != nil || !found || vmState(info) != stateRunning {
		return nil, err
	}
	out := make([]core.ForwardedPort, len(info.Forwards))
	for i, f := range info.Forwards {
		out[i] = core.ForwardedPort{Guest: f.GuestPort, Host: f.HostPort}
	}
	return out, nil
}

// compileForwards reads the forwarded ports of the configuration. Of those with
// the same host address, protocol and port, the last one counts.
func compileForwards(cfg *config.Config) ([]forward, error) {
	out := []forward{}
	at := map[string]int{}
	for _, n := range cfg.VM.Networks {
		if n.Type != config.ForwardedPort || n.Disabled.V {
			continue
		}
		invalid := func(reason string) error { return ErrPortInvalid.With("id", n.ID).With("reason", reason) }
		host, hasHost := n.Host.Get()
		guest, hasGuest := n.Guest.Get()
		if !hasHost || !hasGuest || host < 1 || host > 65535 || guest < 1 || guest > 65535 {
			return nil, invalid("it needs a guest and a host port from 1 to 65535")
		}
		protocol := n.Protocol.Or("tcp")
		if protocol != "tcp" && protocol != "udp" {
			return nil, invalid("the protocol must be tcp or udp")
		}
		// VirtualBox takes a rule as fields separated by commas.
		if strings.Contains(n.ID+n.HostIP.V+n.GuestIP.V, ",") {
			return nil, invalid("its id and addresses must not contain a comma")
		}
		f := forward{id: n.ID, autoCorrect: n.AutoCorrect.V, rule: driver.Forward{
			Adapter: n.Adapter.Or(1), Name: n.ID, Protocol: protocol,
			HostIP: n.HostIP.V, HostPort: host, GuestIP: n.GuestIP.V, GuestPort: guest,
		}}
		key := n.HostIP.V + " " + protocol + " " + strconv.Itoa(host)
		if i, ok := at[key]; ok {
			out[i] = f
			continue
		}
		at[key] = len(out)
		out = append(out, f)
	}
	return out, nil
}

// usedPorts are host ports other machines forward, with the addresses of each.
// "*" means all addresses.
type usedPorts map[int][]string

func (u usedPorts) has(ip string, port int) bool {
	addresses, ok := u[port]
	return ok && (ip == "" || slices.Contains(addresses, ip) || slices.Contains(addresses, "*"))
}

// forwardedElsewhere reads the ports the other running machines forward.
func forwardedElsewhere(ctx context.Context, d *driver.Driver, own string) (usedPorts, error) {
	vms, err := d.ListRunningVMs(ctx)
	if err != nil {
		return nil, err
	}
	used := usedPorts{}
	for _, vm := range vms {
		if vm.UUID == own {
			continue
		}
		info, err := d.Info(ctx, vm.UUID)
		if errors.Is(err, driver.ErrVMNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.State != stateRunning {
			continue
		}
		for _, f := range info.Forwards {
			ip := f.HostIP
			if ip == "" {
				ip = "*"
			}
			used[f.HostPort] = append(used[f.HostPort], ip)
		}
	}
	return used, nil
}

// collisions is Vagrant's HandleForwardedPortCollisions.
type collisions struct {
	used  usedPorts
	inUse func(ip string, port int) bool // something listens there
	// remap names the port a machine already forwards for a configured one.
	remap  map[int]int
	repair bool
	low    int // the range a port is moved into
	high   int
	report func(old, guest, moved int)
	vmName string
}

func (c *collisions) taken(ip string, port int) bool {
	return c.used.has(ip, port) || c.inUse(ip, port)
}

// resolve checks the host ports and moves those that may be moved. It changes
// the entries of forwards.
func (c *collisions) resolve(forwards []forward, configured []int) error {
	moved := map[int]bool{}
	for i := range forwards {
		f := &forwards[i]
		if f.rule.Protocol != "tcp" {
			continue
		}
		host := f.rule.HostPort
		if other, ok := c.remap[host]; ok {
			host = other
		}
		if !c.taken(f.rule.HostIP, host) {
			continue
		}
		guest := f.rule.GuestPort
		if !c.repair || !f.autoCorrect {
			return ErrPortCollision.With("guest_port", guest).With("host_port", host)
		}
		replacement := 0
		for port := c.low; port <= c.high; port++ {
			_, used := c.used[port]
			if used || moved[port] || slices.Contains(configured, port) || c.inUse(f.rule.HostIP, port) {
				continue
			}
			replacement = port
			break
		}
		if replacement == 0 {
			return ErrPortListEmpty.With("vm_name", c.vmName).With("guest_port", guest).With("host_port", host)
		}
		moved[replacement] = true
		f.rule.HostPort = replacement
		c.report(host, guest, replacement)
	}
	return nil
}

// checkPorts chooses the host ports, and holds the lock on them while the steps
// after it run; the step that starts the machine lets go earlier.
func (p *provider) checkPorts(repair bool) action.Step {
	return around("handle_forwarded_port_collisions",
		func(ctx context.Context, _ *action.Run, s *session, next action.Next) (err error) {
			if repair {
				s.phase("Configuring the VM")
			}
			cfg := s.m.Config()
			forwards, err := compileForwards(cfg)
			if err != nil {
				return err
			}

			lockCtx, cancel := interruptible(ctx)
			defer cancel()
			lock, err := p.Home.Lock(lockCtx, portLock)
			if err != nil {
				return orInterrupted(lockCtx, fmt.Errorf("lock the forwarded ports: %w", err))
			}
			var unlockErr error
			s.unlockPorts = sync.OnceFunc(func() { unlockErr = lock.Unlock() })
			defer func() {
				s.unlockPorts()
				err = errors.Join(err, unlockErr)
			}()

			used, err := forwardedElsewhere(ctx, s.d, s.id())
			if err != nil {
				return err
			}
			c := &collisions{
				used:   used,
				inUse:  func(ip string, port int) bool { return p.host.portInUse(ctx, ip, port) },
				remap:  map[int]int{},
				repair: repair,
				low:    cfg.VM.UsablePortRange.V.Lo,
				high:   cfg.VM.UsablePortRange.V.Hi,
				vmName: s.m.Name(),
				report: func(old, guest, moved int) {
					s.m.UI().Info(fmt.Sprintf("Fixed port collision for %d => %d. Now on port %d.", guest, old, moved))
				},
			}
			info, err := s.d.Info(ctx, s.id())
			if err != nil {
				return err
			}
			var configured []int
			for _, n := range cfg.VM.Networks {
				if n.Type != config.ForwardedPort {
					continue
				}
				configured = append(configured, n.Host.V)
				// A port that was moved keeps its new number.
				for _, f := range info.Forwards {
					if f.Name == n.ID {
						c.remap[n.Host.V] = f.HostPort
					}
				}
			}
			if err := c.resolve(forwards, configured); err != nil {
				return err
			}
			s.forwards = forwards
			return next(ctx)
		})
}

func (p *provider) clearForwardedPorts() action.Step {
	return step("clear_forwarded_ports", func(ctx context.Context, _ *action.Run, s *session) error {
		info, err := s.d.Info(ctx, s.id())
		if err != nil {
			return err
		}
		if len(info.Forwards) == 0 {
			return nil
		}
		s.m.UI().Info("Clearing any previously set forwarded ports...")
		return s.d.DeleteForwards(ctx, s.id(), info.Forwards)
	})
}

func (p *provider) forwardPorts() action.Step {
	return step("forward_ports", func(ctx context.Context, _ *action.Run, s *session) error {
		u := s.m.UI()
		if slices.ContainsFunc(s.forwards, func(f forward) bool { return f.rule.HostPort <= 1024 }) {
			u.Warn("You are trying to forward to privileged ports (ports <= 1024). Most\n" +
				"operating systems restrict this to only privileged process (typically\n" +
				"processes running as an administrative user). This is a warning in case\n" +
				"the port forwarding doesn't work. If any problems occur, please try a\n" +
				"port higher than 1024.")
		}
		u.Output("Forwarding ports...")
		rules := make([]driver.Forward, len(s.forwards))
		for i, f := range s.forwards {
			rules[i] = f.rule
			u.Detail(fmt.Sprintf("%d (guest) => %d (host) (adapter %d)",
				f.rule.GuestPort, f.rule.HostPort, f.rule.Adapter))
		}
		return s.d.ForwardPorts(ctx, s.id(), rules)
	})
}
