package core_test

import "testing"

func TestReloadConfigResolvesAgain(t *testing.T) {
	f := newFixture(t, "Vagrant.configure(\"2\") do |c|\n  c.vm.box = \"a\"\nend\n")
	m := f.machine(f.open(), "default")
	before := m.Config()
	if err := m.ReloadConfig(); err != nil {
		t.Fatal(err)
	}
	after := m.Config()
	if after == before || after.VM.Box.V != "a" {
		t.Errorf("not resolved again: same %v, box %q", after == before, after.VM.Box.V)
	}
}
