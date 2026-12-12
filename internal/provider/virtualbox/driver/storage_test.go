// SPDX-License-Identifier: MIT

package driver

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

const storageInfo = `CfgFile="C:\\VMs\\m\\m.vbox"
storagecontrollername0="IDE Controller"
storagecontrollertype0="PIIX4"
storagecontrollermaxportcount0="2"
storagecontrollerportcount0="2"
storagecontrollername1="SATA"
storagecontrollertype1="IntelAhci"
storagecontrollermaxportcount1="30"
"IDE Controller-0-0"="none"
"IDE Controller-1-0"="emptydrive"
"IDE Controller-tempeject-1-0"="off"
"SATA-1-0"="C:\\VMs\\m\\data.vdi"
"SATA-ImageUUID-1-0"="22222222-2222-2222-2222-222222222222"
"SATA-0-0"="C:\\VMs\\m\\box.vmdk"
"SATA-ImageUUID-0-0"="11111111-1111-1111-1111-111111111111"
`

func TestParseInfoReadsStorage(t *testing.T) {
	info := ParseInfo(storageInfo)
	if info.CfgFile != `C:\VMs\m\m.vbox` {
		t.Errorf("CfgFile = %q", info.CfgFile)
	}
	want := []Controller{
		{Name: "IDE Controller", Type: "PIIX4", Ports: 2, Media: []Medium{{Port: 1, Location: "emptydrive"}}},
		{Name: "SATA", Type: "IntelAhci", Ports: 30, Media: []Medium{
			{Location: `C:\VMs\m\box.vmdk`, UUID: "11111111-1111-1111-1111-111111111111"},
			{Port: 1, Location: `C:\VMs\m\data.vdi`, UUID: "22222222-2222-2222-2222-222222222222"},
		}},
	}
	if !reflect.DeepEqual(info.Controllers, want) {
		t.Errorf("Controllers = %+v\nwant %+v", info.Controllers, want)
	}
}

const hddList = `UUID:           11111111-1111-1111-1111-111111111111
Parent UUID:    base
State:          created
Type:           normal (base)
Location:       C:\VMs\m\box.vmdk
Storage format: VMDK
Capacity:       40960 MBytes
Encryption:     disabled
In use by VMs:  m (UUID: aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa) [clean (UUID: cccccccc-cccc-cccc-cccc-cccccccccccc)]
                other (UUID: bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb)
Child UUIDs:    22222222-2222-2222-2222-222222222222

UUID:           22222222-2222-2222-2222-222222222222
Parent UUID:    11111111-1111-1111-1111-111111111111
Location:       /vms/m/Snapshots/{22222222-2222-2222-2222-222222222222}.vmdk
Storage format: vmdk
Capacity:       40960 MBytes
`

func TestListHDDs(t *testing.T) {
	d, s := open(t, out(hddList))
	got, err := d.ListHDDs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []HDD{
		{
			UUID: "11111111-1111-1111-1111-111111111111", Location: `C:\VMs\m\box.vmdk`, Format: "VMDK",
			CapacityMB: 40960,
			Machines:   []string{"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"},
		},
		{
			UUID: "22222222-2222-2222-2222-222222222222", Parent: "11111111-1111-1111-1111-111111111111",
			Location: "/vms/m/Snapshots/{22222222-2222-2222-2222-222222222222}.vmdk", Format: "VMDK",
			CapacityMB: 40960,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListHDDs = %+v\nwant %+v", got, want)
	}
	if s.lines[len(s.lines)-1] != "list --long hdds" {
		t.Errorf("commands = %q", s.lines)
	}
}

func TestDiskInfo(t *testing.T) {
	block, _, _ := strings.Cut(hddList, "\n\n")
	d, s := open(t, out(block+"\n"), out("nothing\n"))
	got, err := d.DiskInfo(t.Context(), "box.vmdk")
	if err != nil || got.UUID != "11111111-1111-1111-1111-111111111111" || got.CapacityMB != 40960 {
		t.Errorf("DiskInfo = %+v, %v", got, err)
	}
	if s.lines[len(s.lines)-1] != "showmediuminfo disk box.vmdk" {
		t.Errorf("commands = %q", s.lines)
	}
	if _, err := d.DiskInfo(t.Context(), "box.vmdk"); err == nil {
		t.Error("no error for output without a disk")
	}
}

func TestMediumCommands(t *testing.T) {
	const id = "33333333-3333-3333-3333-333333333333"
	d, s := open(t, out("0%...100%\nMedium created. UUID: "+id+"\n"), out("no id here\n"),
		out(""), out(""), out(""), out(""), out(""))
	ctx := t.Context()
	got, err := d.CreateDisk(ctx, "a.vdi", 1<<30, "VDI")
	if err != nil || got != id {
		t.Errorf("CreateDisk = %q, %v", got, err)
	}
	if _, err := d.CloneDisk(ctx, id, "b.vdi", "VDI"); !errors.Is(err, ErrNoMediumID) {
		t.Errorf("CloneDisk without an ID = %v", err)
	}
	slot := Slot{Controller: "SATA Controller", Port: 2}
	for _, err := range []error{
		d.ResizeDisk(ctx, id, 2<<30), d.Attach(ctx, testID, slot, HardDisk, id), d.Detach(ctx, testID, slot),
		d.DeleteDisk(ctx, id), d.ForgetDVD(ctx, "seed.iso"),
	} {
		if err != nil {
			t.Error(err)
		}
	}
	at := "storageattach " + testID + " --storagectl SATA Controller --port 2 --device 0 "
	want := []string{
		"createmedium disk --filename a.vdi --sizebyte 1073741824 --format VDI",
		"clonemedium disk " + id + " b.vdi --format VDI",
		"modifymedium disk " + id + " --resizebyte 2147483648",
		at + "--type hdd --medium " + id,
		at + "--medium none",
		"closemedium disk " + id + " --delete",
		"closemedium dvd seed.iso",
	}
	if tail := s.lines[len(s.lines)-len(want):]; !reflect.DeepEqual(tail, want) {
		t.Errorf("commands = %q\nwant %q", tail, want)
	}
}
