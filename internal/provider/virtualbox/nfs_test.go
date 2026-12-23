package virtualbox

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NoobforAl/vgo/internal/core"
)

func nfsOf(t *testing.T, m *core.Machine) core.NFSProvider {
	t.Helper()
	p, ok := m.Provider().(core.NFSProvider)
	if !ok {
		t.Fatal("the provider has no NFS")
	}
	return p
}

func TestNFSAddresses(t *testing.T) {
	h := networkedHost(t, `
  config.vm.network "public_network", bridge: "eth0"
  config.vm.network "private_network", ip: "192.168.56.10"`)
	got, err := nfsOf(t, h.up()).NFSAddresses(t.Context())
	if err != nil || got.Host != "192.168.56.1" || !slices.Equal(got.Machine, []string{"192.168.56.10"}) {
		t.Errorf("static: %+v, %v", got, err)
	}
}

func TestNFSAddressesFromDHCP(t *testing.T) {
	h := networkedHost(t, `config.vm.network "private_network", type: "dhcp"`)
	p := nfsOf(t, h.up())
	// The guest names an address of another network and that of the host first.
	h.vbox.vms[0].leased = map[string]string{
		"/VirtualBox/GuestInfo/Net/0/V4/IP": "10.0.2.15",
		"/VirtualBox/GuestInfo/Net/1/V4/IP": "192.168.56.1",
		"/VirtualBox/GuestInfo/Net/2/V4/IP": "192.168.56.101",
	}
	got, err := p.NFSAddresses(t.Context())
	if err != nil || !slices.Equal(got.Machine, []string{"192.168.56.101"}) {
		t.Errorf("leased: %+v, %v", got, err)
	}
	h.vbox.vms[0].leased = nil
	if _, err := p.NFSAddresses(t.Context()); !errors.Is(err, ErrNFSNoAddress) {
		t.Errorf("no lease: %v", err)
	}
}

func TestNFSNeedsAHostOnlyNetwork(t *testing.T) {
	h := networkedHost(t, `config.vm.network "public_network", bridge: "eth0"`)
	if err := nfsOf(t, h.machine()).CheckNFS(); !errors.Is(err, ErrNFSNoHostOnly) {
		t.Errorf("CheckNFS: %v", err)
	}
}

// What the folders left on the computer goes while the machine is still known,
// and the machine stays when it does not go.
func TestDestroyCleansTheFoldersFirst(t *testing.T) {
	h := networkedHost(t, "")
	h.up()
	h.folders.cleanErr = errors.New("no sudo")
	if m, err := h.run("destroy"); !errors.Is(err, h.folders.cleanErr) || m.ID() == "" {
		t.Errorf("destroy: %v", err)
	}
	h.only()
	h.folders.cleanErr = nil
	if _, err := h.run("destroy"); err != nil {
		t.Fatal(err)
	}
	log := strings.Join(h.vbox.ran(""), "\n")
	if strings.LastIndex(log, "folders cleanup") > strings.LastIndex(log, "unregistervm") {
		t.Errorf("order:\n%s", log)
	}
}
