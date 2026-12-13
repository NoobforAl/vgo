package box

import (
	"os"
	"path/filepath"
	"testing"
)

const description = `<?xml version="1.0"?>
<Envelope xmlns="http://schemas.dmtf.org/ovf/envelope/1" xmlns:rasd="http://schemas.dmtf.org/wbem/wscim/1/cim-schema/2/CIM_ResourceAllocationSettingData">
  <VirtualSystem>
    <VirtualHardwareSection>
      <Item>
        <rasd:Caption>2 virtual CPU</rasd:Caption>
        <rasd:ResourceType>3</rasd:ResourceType>
        <rasd:VirtualQuantity>2</rasd:VirtualQuantity>
      </Item>
      <Item>
        <rasd:AllocationUnits>MegaBytes</rasd:AllocationUnits>
        <rasd:ResourceType>4</rasd:ResourceType>
        <rasd:VirtualQuantity>2048</rasd:VirtualQuantity>
      </Item>
      <Item>
        <rasd:ResourceType>10</rasd:ResourceType>
      </Item>
    </VirtualHardwareSection>
  </VirtualSystem>
</Envelope>`

func TestHardware(t *testing.T) {
	read := func(text string) (int, int, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "box.ovf"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return Hardware(dir)
	}
	cpus, memory, err := read(description)
	if err != nil || cpus != 2 || memory != 2048 {
		t.Errorf("got %d, %d, %v", cpus, memory, err)
	}
	if cpus, memory, err = read("<Envelope/>"); err != nil || cpus != 0 || memory != 0 {
		t.Errorf("nothing said: %d, %d, %v", cpus, memory, err)
	}
	if _, _, err = read("<Envelope><VirtualHardwareSection>"); err == nil {
		t.Error("a broken file was accepted")
	}
	if cpus, memory, err = Hardware(t.TempDir()); err != nil || cpus != 0 || memory != 0 {
		t.Errorf("no file: %d, %d, %v", cpus, memory, err)
	}
	for units, want := range map[string]int{"byte * 2^20": 4, "byte * 2^30": 4096, "GigaBytes": 4096, "parsecs": 0} {
		if got := megabytes(4, units); got != want {
			t.Errorf("%q: %d", units, got)
		}
	}
}
