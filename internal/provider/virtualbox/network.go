// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package virtualbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/NoobforAl/vgo/internal/action"
	"github.com/NoobforAl/vgo/internal/config/source"
	"github.com/NoobforAl/vgo/internal/core"
	"github.com/NoobforAl/vgo/internal/provider/virtualbox/driver"
	"github.com/NoobforAl/vgo/internal/version"
)

const (
	// hostOnlyLock is held while a host-only network is looked for and made, so
	// that two runs of vgo do not make the same one.
	hostOnlyLock = "hostonly"
	// defaultHostOnlyIP is the subnet of a DHCP network that names none.
	defaultHostOnlyIP = "192.168.56.1"
	// netConfFile lists the host-only ranges VirtualBox allows outside Windows.
	netConfFile = "/etc/vbox/networks.conf"
	// rangesSince is the first version of VirtualBox that limits the ranges.
	rangesSince = "6.1.28"
)

// network gives the machine the adapters its configuration asks for and takes
// the others away.
func (p *provider) network() action.Step {
	return step("network", func(ctx context.Context, _ *action.Run, s *session) error {
		u := s.m.UI()
		// "up" has refused what compileNetworks cannot carry out before this.
		nics, err := compileNetworks(s.m.Config(), func(source.Pos, string, ...any) {})
		if err != nil {
			return err
		}
		u.Info("Clearing any previously set network interfaces...")
		var others []string
		for n := 2; n <= maxAdapters; n++ {
			others = append(others, "--nic"+strconv.Itoa(n), "none")
		}
		if err := s.d.Modify(ctx, s.id(), others...); err != nil {
			return err
		}

		u.Output("Preparing network interfaces based on configuration...")
		var settings []string
		for i := range nics {
			attached, err := p.attach(ctx, s, &nics[i])
			if err != nil {
				return err
			}
			settings = append(settings, attached...)
			u.Detail(fmt.Sprintf("Adapter %d: %s", nics[i].slot, nics[i].kind))
		}
		if err := s.d.Modify(ctx, s.id(), settings...); err != nil {
			return err
		}
		s.nics = nics
		return nil
	})
}

// attach returns the settings of one adapter, making or choosing what it is
// attached to.
func (p *provider) attach(ctx context.Context, s *session, n *nic) ([]string, error) {
	slot := strconv.Itoa(n.slot)
	args := []string{"--nic" + slot, n.kind}
	var option, target string
	var err error
	switch n.kind {
	case kindHostOnly:
		option = "--hostonlyadapter"
		target, err = p.hostOnly(ctx, s, n)
	case kindBridged:
		option = "--bridgeadapter"
		target, err = p.bridge(ctx, s, n)
	case kindInternal:
		option, target = "--intnet", n.name
	}
	if err != nil {
		return nil, err
	}
	if option != "" {
		args = append(args, option+slot, target, "--cableconnected"+slot, "on")
	}
	if n.mac != "" {
		args = append(args, "--macaddress"+slot, n.mac)
	}
	if n.nicType != "" {
		args = append(args, "--nictype"+slot, n.nicType)
	}
	return args, nil
}

// hostOnly returns the name of the host-only adapter of a network. One that
// matches is used as it is; one is made only when none does. vgo never changes
// or removes an adapter or a DHCP server that is there.
func (p *provider) hostOnly(ctx context.Context, s *session, n *nic) (name string, err error) {
	lockCtx, cancel := interruptible(ctx)
	defer cancel()
	lock, err := p.Home.Lock(lockCtx, hostOnlyLock)
	if err != nil {
		return "", orInterrupted(lockCtx, fmt.Errorf("lock the host-only networks: %w", err))
	}
	defer func() { err = errors.Join(err, lock.Unlock()) }()

	found, err := s.d.HostOnlyInterfaces(ctx)
	if err != nil {
		return "", err
	}
	// The name of the network of an adapter stands for the adapter too.
	wanted := n.name
	named, isNamed := first(found, func(f driver.HostOnlyInterface) bool {
		return wanted != "" && (f.Name == wanted || f.NetworkName == wanted)
	})
	if isNamed {
		wanted = named.Name
	}

	ip := n.ip
	if !ip.IsValid() {
		ip = netip.MustParseAddr(defaultHostOnlyIP)
		if own, parseErr := netip.ParseAddr(named.IP); parseErr == nil && own.Is4() {
			ip = own
		}
	}
	subnet, err := ip.Prefix(n.bits)
	if err != nil {
		return "", ErrNetworkAddressInvalid.With("address", ip).With("mask", n.bits).With("error", err.Error())
	}
	if err = p.checkHostOnlyRange(s.d.Version(), ip); err != nil {
		return "", err
	}
	if ip.Is4() {
		if err = checkCollision(ctx, s.d, subnet); err != nil {
			return "", err
		}
	}

	match, matched := first(found, func(f driver.HostOnlyInterface) bool {
		if wanted != "" {
			return f.Name == wanted
		}
		if ip.Is4() {
			return sameSubnet(f.IP, netmaskOr(f.Netmask, 24), subnet)
		}
		prefix, parseErr := strconv.Atoi(f.IPv6Prefix)
		return parseErr == nil && sameSubnet(f.IPv6, prefix, subnet)
	})
	switch {
	case matched:
		name = match.Name
		if own := n.adapterIP; own.IsValid() && own.String() != match.IP && own.String() != match.IPv6 {
			s.m.UI().Warn(fmt.Sprintf("adapter_ip %s is not used: the host-only adapter '%s' is there already,\n"+
				"and vgo does not change it.", own, name))
		}
	case n.name != "":
		return "", ErrNetworkNotFound.With("name", n.name)
	default:
		if name, err = p.createHostOnly(ctx, s, n, subnet); err != nil {
			return "", err
		}
	}
	if n.dhcp {
		if err = p.dhcpServer(ctx, s, n, name, subnet); err != nil {
			return "", err
		}
	}
	return name, nil
}

// first returns the first element the test accepts.
func first[T any](list []T, accepts func(T) bool) (T, bool) {
	for _, v := range list {
		if accepts(v) {
			return v, true
		}
	}
	var none T
	return none, false
}

// createHostOnly makes a host-only adapter for the subnet.
func (p *provider) createHostOnly(ctx context.Context, s *session, n *nic, subnet netip.Prefix) (string, error) {
	adapterIP := n.adapterIP
	if !adapterIP.IsValid() {
		adapterIP = firstAddress(subnet)
	}
	mask := strconv.Itoa(subnet.Bits())
	if adapterIP.Is4() {
		mask = netmaskText(subnet.Bits())
	}
	failed := func(cause error) error {
		return ErrHostOnlyCreate.With("ip", adapterIP).With("netmask", mask).Wrap(cause)
	}

	s.m.UI().Detail("Creating a new host-only network...")
	name, err := s.d.CreateHostOnly(ctx)
	if err != nil {
		return "", failed(err)
	}
	if adapterIP.Is4() {
		err = s.d.ConfigureHostOnlyIPv4(ctx, name, adapterIP.String(), mask)
	} else {
		err = s.d.ConfigureHostOnlyIPv6(ctx, name, adapterIP.String(), subnet.Bits())
	}
	if err != nil {
		return "", failed(fmt.Errorf("the adapter '%s' was made but has no address; remove it in VirtualBox: %w", name, err))
	}
	return name, nil
}

// dhcpServer makes sure the adapter has a DHCP server for the network, without
// touching one that is there.
//
// Vagrant refuses any server that differs from the one it would have made. vgo
// also uses a server that hands out addresses of the subnet when the
// configuration does not describe the server, such as the one VirtualBox makes
// when it is installed, which Vagrant would remove.
func (p *provider) dhcpServer(ctx context.Context, s *session, n *nic, adapter string, subnet netip.Prefix) error {
	or := func(set netip.Addr, other netip.Addr) string {
		if set.IsValid() {
			return set.String()
		}
		return other.String()
	}
	want := driver.DHCPServer{
		Interface: adapter,
		IP:        or(n.dhcpIP, inSubnet(subnet, 2)),
		Netmask:   netmaskText(subnet.Bits()),
		Lower:     or(n.dhcpLower, inSubnet(subnet, 3)),
		Upper:     or(n.dhcpUpper, lastHost(subnet)),
	}
	servers, err := s.d.DHCPServers(ctx)
	if err != nil {
		return err
	}
	have, found := first(servers, func(d driver.DHCPServer) bool { return d.Interface == adapter })
	if !found {
		return s.d.CreateDHCPServer(ctx, want)
	}

	inside := func(address string) bool {
		a, parseErr := netip.ParseAddr(address)
		return parseErr == nil && subnet.Contains(a)
	}
	matches := have.IP == want.IP && have.Lower == want.Lower && have.Upper == want.Upper
	refused := func(reason string) error {
		return ErrNetworkDHCPAttached.With("adapter", adapter).With("reason", reason).
			With("lower", have.Lower).With("upper", have.Upper)
	}
	switch {
	case !have.Enabled:
		return refused("it is disabled")
	case !inside(have.Lower) || !inside(have.Upper):
		return refused("its addresses are outside the network " + subnet.String())
	case !matches && n.dhcpSet():
		return refused("it differs from the dhcp_ip, dhcp_lower and dhcp_upper of the configuration")
	case !matches:
		s.m.UI().Detail(fmt.Sprintf("Using the DHCP server the network has already (%s to %s).",
			have.Lower, have.Upper))
	}
	return nil
}

// netmaskOr is the length of a netmask VirtualBox printed, or other when it
// printed none that can be read.
func netmaskOr(mask string, other int) int {
	if bits, ok := netmaskBits(mask, false); ok {
		return bits
	}
	return other
}

// sameSubnet reports whether the address with that netmask length has the
// network address of the subnet.
func sameSubnet(address string, bits int, subnet netip.Prefix) bool {
	a, err := netip.ParseAddr(address)
	if err != nil {
		return false
	}
	other, err := a.WithZone("").Prefix(bits)
	return err == nil && other.Addr() == subnet.Addr()
}

// checkCollision refuses a subnet another adapter of the host is in: the host
// would send the traffic of the machine there.
func checkCollision(ctx context.Context, d *driver.Driver, subnet netip.Prefix) error {
	bridged, err := d.BridgedInterfaces(ctx)
	if err != nil {
		return err
	}
	for _, b := range bridged {
		bits := netmaskOr(b.Netmask, 24)
		if b.Status != "Down" && sameSubnet(b.IP, bits, subnet) {
			return ErrNetworkCollision.With("netaddr", subnet.Addr()).With("that_netaddr", subnet.Addr()).
				With("interface_name", b.Name)
		}
	}
	return nil
}

// checkHostOnlyRange refuses an address VirtualBox does not allow for a
// host-only network. Windows has no such limit.
func (p *provider) checkHostOnlyRange(vbox string, ip netip.Addr) error {
	if p.Platform.OS == "windows" || olderThan(vbox, rangesSince) || (p.Platform.OS == "darwin" && !olderThan(vbox, "7.0")) {
		return nil
	}
	ranges := []netip.Prefix{netip.MustParsePrefix("192.168.56.0/21"), netip.MustParsePrefix("fe80::/10")}
	data, err := p.host.readFile(netConfFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read the allowed host-only ranges: %w", err)
	default:
		ranges = parseNetConf(string(data))
	}
	if slices.ContainsFunc(ranges, func(r netip.Prefix) bool { return r.Contains(ip) }) {
		return nil
	}
	shown := make([]string, len(ranges))
	for i, r := range ranges {
		shown[i] = r.String()
	}
	return ErrHostSubnet.With("address", ip).With("ranges", strings.Join(shown, ", "))
}

// parseNetConf reads the lines "* 10.0.0.0/8 fd00::/8" of networks.conf.
func parseNetConf(contents string) []netip.Prefix {
	var out []netip.Prefix
	for line := range strings.Lines(contents) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "*")
		if !ok {
			continue
		}
		for entry := range strings.FieldsSeq(rest) {
			if r, err := netip.ParsePrefix(entry); err == nil {
				out = append(out, r)
			} else if a, err := netip.ParseAddr(entry); err == nil {
				out = append(out, netip.PrefixFrom(a, a.BitLen()))
			}
		}
	}
	return out
}

// olderThan reports whether version a is below b. A version that cannot be read
// counts as new.
func olderThan(a, b string) bool {
	va, errA := version.Parse(a)
	vb, errB := version.Parse(b)
	return errA == nil && errB == nil && va.Compare(vb) < 0
}

const bridgeQuestion = "Which interface should the network bridge to? "

// bridge returns the name of the host adapter a public network is bridged to.
func (p *provider) bridge(ctx context.Context, s *session, n *nic) (string, error) {
	all, err := s.d.BridgedInterfaces(ctx)
	if err != nil {
		return "", err
	}
	var up []string
	for _, b := range all {
		if b.Status != "Down" && b.Status != "Unknown" {
			up = append(up, b.Name)
		}
	}
	for _, wanted := range n.bridge {
		if name, ok := first(up, func(name string) bool { return strings.EqualFold(name, wanted) }); ok {
			return name, nil
		}
	}
	u := s.m.UI()
	if len(n.bridge) > 0 {
		u.Info(fmt.Sprintf("Specific bridge '%s' not found. You may be asked to specify\n"+
			"which network to bridge to.", strings.Join(n.bridge, "', '")))
	}
	switch len(up) {
	case 0:
		return "", ErrBridge.With("reason", "VirtualBox reports no network interface that is up")
	case 1:
		return up[0], nil
	}
	listed := make([]string, len(up))
	for i, name := range up {
		listed[i] = fmt.Sprintf("%d) %s", i+1, name)
	}
	cannotAsk := ErrBridge.With("reason", "several interfaces can be bridged and vgo cannot ask which one:\n\n"+
		strings.Join(listed, "\n")+"\n\nName one with the \"bridge\" option of the network")
	if !u.Interactive() {
		return "", cannotAsk
	}
	u.Info("Available bridged network interfaces:")
	for _, line := range listed {
		u.Info(line)
	}
	u.Info("When choosing an interface, it is usually the one that is\nbeing used to connect to the internet.\n")
	for {
		if interrupted(ctx) {
			return "", action.ErrInterrupted
		}
		answer, err := u.Ask(bridgeQuestion)
		if err != nil {
			return "", cannotAsk.Wrap(err)
		}
		choice, err := strconv.Atoi(strings.TrimSpace(answer))
		if err == nil && choice >= 1 && choice <= len(up) {
			return up[choice-1], nil
		}
		// An input that has ended answers nothing for ever.
		if strings.TrimSpace(answer) == "" {
			return "", cannotAsk
		}
	}
}

// guestNetworks says which interfaces of the running machine belong to the
// adapters vgo set up, counting the enabled adapters in the order of their slots.
func guestNetworks(info driver.Info, nics []nic) ([]core.GuestNetwork, error) {
	index := map[int]int{}
	for _, slot := range slices.Sorted(maps.Keys(info.NICs)) {
		if info.NICs[slot] != "none" {
			index[slot] = len(index)
		}
	}
	var out []core.GuestNetwork
	for _, n := range nics {
		if !n.configure {
			continue
		}
		number, ok := index[n.slot]
		mac := strings.ToLower(info.MACs[n.slot])
		if !ok || mac == "" {
			return nil, ErrNetworkInvalid.With("reason", fmt.Sprintf("VirtualBox reports no network adapter %d "+
				"on the machine; a customization may have changed it", n.slot))
		}
		g := core.GuestNetwork{Interface: number, MAC: mac, DHCP: n.dhcp, AutoConfig: n.autoConfig}
		switch {
		case n.dhcp || !n.ip.IsValid():
		case n.ip.Is6():
			g.IP, g.IPv6, g.Prefix = n.ip.String(), true, n.bits
		default:
			g.IP, g.Netmask = n.ip.String(), netmaskText(n.bits)
		}
		out = append(out, g)
	}
	return out, nil
}
