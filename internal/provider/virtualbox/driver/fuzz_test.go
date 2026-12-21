package driver

import "testing"

// VBoxManage prints names chosen by users (machines, disks, interfaces), so
// its output is read without trust. Any text must parse without a panic.
func FuzzParseOutput(f *testing.F) {
	f.Add("name=\"default\"\nVMState=\"running\"\ncpus=2\nmemory=1024\n" +
		"nic1=\"nat\"\nForwarding(0)=\"ssh,tcp,127.0.0.1,2222,,22\"\n" +
		"\"SATA Controller-0-0\"=\"C:\\disk.vmdk\"\nstoragecontrollername0=\"SATA Controller\"\n")
	f.Add("\"a, b\" {0123abcd-0000-0000-0000-000000000000}\n")
	f.Add("Name:            vboxnet0\nIPAddress:       192.168.56.1\n\nUUID: x\nLocation: C:\\x.vdi\n")
	f.Add("Default machine folder:          C:\\VMs\nValue: x\n")
	f.Fuzz(func(_ *testing.T, output string) {
		_ = ParseVersion(output)
		_ = ParseInfo(output)
		_ = parseHostOnlyInterfaces(output)
		_ = parseDHCPServers(output)
		_ = parseBridgedInterfaces(output)
		_ = parseHDDs(output)
		_ = parseList(output)
		_ = parseMachineFolder(output)
		_ = parseImportPlan(output)
		_ = parseGuestProperty(output)
		_, _ = parseForward(1, output)
	})
}
