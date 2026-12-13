// Portions derived from HashiCorp Vagrant, Copyright IBM Corp.
// SPDX-License-Identifier: MIT

package docker

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/NoobforAl/vgo/internal/config"
	"github.com/NoobforAl/vgo/internal/ui"
)

// defaultNetwork is the network of private networks that name no address.
const defaultNetwork = "vgo_network"

// networkLock keeps two machines from making the same network.
const networkLock = "docker-networks"

// attachment is one network a container is connected to.
type attachment struct {
	id, name string
	address  netip.Addr // zero lets Docker choose
	aliases  []string
}

// privateNetworks returns the private networks of the machine.
func (p *provider) privateNetworks() []*config.Network {
	var out []*config.Network
	for _, n := range p.m.Config().VM.Networks {
		if n.Type == config.PrivateNetwork && !n.Disabled.V {
			out = append(out, n)
		}
	}
	return out
}

// checkNetworks refuses what the provider cannot connect.
func (p *provider) checkNetworks() error {
	for _, n := range p.m.Config().VM.Networks {
		if n.Type == config.PublicNetwork && !n.Disabled.V {
			return ErrPublicNetwork
		}
	}
	for _, n := range p.privateNetworks() {
		refuse := func(reason string) error {
			return ErrNetwork.With("name", p.m.Name()).With("reason", reason)
		}
		if n.IP6.V != "" || strings.Contains(n.IP.V, ":") || strings.Contains(n.Subnet.V, ":") {
			return refuse("IPv6 is not supported")
		}
		for _, o := range n.ProviderOptions {
			if strings.HasPrefix(o.Key, "docker") {
				return refuse(fmt.Sprintf("the option %q is not supported", o.Key))
			}
		}
		if _, err := config.DockerSubnet(n); err != nil {
			return refuse(err.Error())
		}
		if n.IP.V != "" && n.AddressType.V != "dhcp" {
			if _, err := netip.ParseAddr(n.IP.V); err != nil {
				return refuse(fmt.Sprintf("ip %q is not an IP address", n.IP.V))
			}
		}
	}
	return nil
}

// attachNetworks finds or makes the networks of the machine, as Vagrant's
// PrepareNetworks does. It returns also the ones it made.
func (p *provider) attachNetworks(ctx context.Context, api client.APIClient, u ui.UI) (out []attachment, made []string, err error) {
	for _, n := range p.privateNetworks() {
		a := attachment{aliases: n.Alias.V}
		if n.AddressType.V != "dhcp" && n.IP.V != "" {
			if a.address, err = netip.ParseAddr(n.IP.V); err != nil {
				return out, made, ErrNetwork.With("name", p.m.Name()).With("reason", err.Error())
			}
		}
		created, err := p.findNetwork(ctx, api, u, n, &a)
		if err != nil {
			return out, made, err
		}
		if created {
			made = append(made, a.id)
		}
		out = append(out, a)
	}
	return out, made, nil
}

// findNetwork fills in the network of one private_network, and reports whether
// it had to make it.
func (p *provider) findNetwork(ctx context.Context, api client.APIClient, u ui.UI,
	n *config.Network, a *attachment,
) (bool, error) {
	refuse := func(reason string) error {
		return ErrNetwork.With("name", p.m.Name()).With("reason", reason)
	}
	var subnet netip.Prefix
	if n.AddressType.V != "dhcp" {
		var err error
		if subnet, err = config.DockerSubnet(n); err != nil {
			return false, refuse(err.Error())
		}
	}
	list, err := api.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return false, fmt.Errorf("list the Docker networks: %w", err)
	}

	name := n.Name.V
	var found *network.Summary
	switch {
	case name != "":
		for i := range list.Items {
			if list.Items[i].Name == name {
				found = &list.Items[i]
			}
		}
		if found != nil && a.address.IsValid() && !holds(found, a.address) {
			return false, refuse(fmt.Sprintf("the address %s is not inside a subnet of the network %q", a.address, name))
		}
	case subnet.IsValid():
		for i := range list.Items {
			if hasSubnet(&list.Items[i], subnet, a.address) {
				found = &list.Items[i]
				break
			}
		}
		name = defaultNetwork + "_" + strings.ReplaceAll(subnet.String(), "/", "_")
	default:
		name = defaultNetwork
		for i := range list.Items {
			if list.Items[i].Name == name {
				found = &list.Items[i]
			}
		}
	}

	if found != nil {
		a.id, a.name = found.ID, found.Name
		if found.Labels[labelNetwork] == "" {
			u.Detail(fmt.Sprintf("Using the existing Docker network '%s', which vgo will leave in place.", found.Name))
		}
		return false, nil
	}

	labels, err := p.labels()
	if err != nil {
		return false, err
	}
	delete(labels, labelOwner)
	labels[labelNetwork] = "true"
	opts := client.NetworkCreateOptions{Driver: "bridge", Labels: labels}
	if subnet.IsValid() {
		opts.IPAM = &network.IPAM{Config: []network.IPAMConfig{{Subnet: subnet}}}
	}
	u.Info(fmt.Sprintf("Creating network '%s'...", name))
	res, err := api.NetworkCreate(ctx, name, opts)
	if err != nil {
		return false, refuse(fmt.Sprintf("the network %q could not be made: %v", name, err))
	}
	a.id, a.name = res.ID, name
	return true, nil
}

// holds reports whether the address lies in a subnet of the network.
func holds(n *network.Summary, address netip.Addr) bool {
	return slices.ContainsFunc(n.IPAM.Config, func(c network.IPAMConfig) bool { return c.Subnet.Contains(address) })
}

// hasSubnet reports whether the network serves a private network that names an
// address, or else exactly this subnet.
func hasSubnet(n *network.Summary, subnet netip.Prefix, address netip.Addr) bool {
	// The network every container is on takes no fixed address.
	if n.Name == "bridge" {
		return false
	}
	if address.IsValid() {
		return holds(n, address)
	}
	return slices.ContainsFunc(n.IPAM.Config, func(c network.IPAMConfig) bool { return c.Subnet.Masked() == subnet })
}

func (p *provider) connect(ctx context.Context, api client.APIClient, id string, networks []attachment, u ui.UI) error {
	for _, a := range networks {
		settings := &network.EndpointSettings{Aliases: a.aliases}
		if a.address.IsValid() {
			settings.IPAMConfig = &network.EndpointIPAMConfig{IPv4Address: a.address}
		}
		u.Info(fmt.Sprintf("Connecting to network '%s'...", a.name))
		if _, err := api.NetworkConnect(ctx, a.id, client.NetworkConnectOptions{Container: id, EndpointConfig: settings}); err != nil {
			return ErrNetwork.With("name", p.m.Name()).With("reason",
				fmt.Sprintf("the container could not join the network %q: %v", a.name, err))
		}
	}
	return nil
}

// removeNetworks removes those of the networks that vgo made for this project
// and that no container uses any more.
func (p *provider) removeNetworks(ctx context.Context, api client.APIClient, u ui.UI, ids []string) error {
	for _, id := range ids {
		res, err := api.NetworkInspect(ctx, id, client.NetworkInspectOptions{})
		if cerrdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("look at a Docker network: %w", err)
		}
		labels := res.Network.Labels
		if labels[labelNetwork] == "" || labels[labelProject] != p.m.ProjectDir() {
			continue
		}
		// Stopped containers are not listed by the network itself.
		users, err := api.ContainerList(ctx, client.ContainerListOptions{
			All: true, Filters: client.Filters{}.Add("network", res.Network.ID),
		})
		if err != nil {
			return fmt.Errorf("list the containers of a network: %w", err)
		}
		if len(users.Items) > 0 {
			continue
		}
		u.Info(fmt.Sprintf("Removing network '%s'...", res.Network.Name))
		switch _, err := api.NetworkRemove(ctx, res.Network.ID, client.NetworkRemoveOptions{}); {
		case err == nil || cerrdefs.IsNotFound(err):
		case cerrdefs.IsConflict(err) || cerrdefs.IsPermissionDenied(err):
			u.Warn(fmt.Sprintf("The network '%s' is in use and was not removed.", res.Network.Name))
		default:
			return fmt.Errorf("remove a Docker network: %w", err)
		}
	}
	return nil
}
