package harness

import (
	"testing"

	"github.com/NoobforAl/vgo/test/fakes"
)

// ContainerSingle and ContainerMulti are Single and Multi with the image that a
// docker machine needs.
const (
	ContainerSingle = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.provider "docker" do |d|
    d.image = "busybox"
  end
end
`
	ContainerMulti = `Vagrant.configure("2") do |c|
  c.vm.box = "b"
  c.vm.provider "docker" do |d|
    d.image = "busybox"
  end
  c.vm.define "web1"
  c.vm.define "db", primary: true
  c.vm.define "web2", autostart: false
end
`
)

// NewContainers is New with the provider "docker" besides "fake", whose
// machines are containers that do what the returned Containers says. It is the
// default provider; "up --provider fake" makes a machine that is no container.
func NewContainers(t testing.TB, vagrantfile string) (*Harness, *fakes.Containers) {
	t.Helper()
	h := New(t, vagrantfile)
	c := &fakes.Containers{}
	d := h.World.ContainerDescriptor("docker", c)
	d.Priority++
	if err := h.Registry.RegisterProvider(d); err != nil {
		t.Fatal(err)
	}
	return h, c
}
