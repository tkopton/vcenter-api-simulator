package sim

import (
	"testing"

	"github.com/vmware/govmomi/simulator"
	"github.com/vmware/govmomi/vim25/types"

	"github.com/sentania/vcenter-api-simulator/internal/registry"
	"github.com/sentania/vcenter-api-simulator/internal/scenario"
)

// A VM named for its datacenter keeps its .vmx file under the name it has
// within the datacenter, as its disk files do. vcsim draws a VM's MAC
// addresses from that path, so naming VMs for their datacenter moves no MAC
// address. Guest host names follow the VM's name, so no two VMs share one.
func TestVMFilesKeepTheShortNameWhenVMsAreNamedForTheirDatacenter(t *testing.T) {
	two := lifeScenario(t)
	two.Datacenters = append(two.Datacenters, scenario.Datacenter{Name: "dc-02", Clusters: 2})
	if err := two.Validate(); err != nil {
		t.Fatal(err)
	}
	s := lifeSim(t, two, registry.InMemory("names"))
	ctx := s.Life().as("")
	guests := map[string]string{}
	// the MAC addresses these VMs had, with these two datacenters, before
	// VMs were named for their datacenter
	macs := map[string]string{
		"dc-01/cluster-01/cluster-01-vm-001": "00:0c:29:39:35:30",
		"dc-01/cluster-02/cluster-02-vm-002": "00:0c:29:64:65:35",
		"dc-02/cluster-01/cluster-01-vm-001": "00:0c:29:63:37:34",
		"dc-02/cluster-02/cluster-02-vm-002": "00:0c:29:38:33:38",
	}
	for _, refs := range s.Clusters {
		cl := refs.Cluster
		for i, vm := range cl.VMs {
			if vm.Name != cl.Datacenter.Name+"-"+vm.Short {
				t.Fatalf("VM %s is %q within its datacenter", vm.Name, vm.Short)
			}
			obj := s.Life().reg.Get(refs.VMs[i]).(*simulator.VirtualMachine)
			var vmx, guest, mac string
			ctx.WithLock(obj, func() {
				vmx, guest = obj.Config.Files.VmPathName, obj.Guest.HostName
				for _, d := range obj.Config.Hardware.Device {
					if c, ok := d.(types.BaseVirtualEthernetCard); ok {
						mac = c.GetVirtualEthernetCard().MacAddress
					}
				}
			})
			if want, ok := macs[vm.Key]; ok {
				if mac != want {
					t.Errorf("VM %s has the MAC address %s, want the %s it had before it was named for its datacenter", vm.Name, mac, want)
				}
				delete(macs, vm.Key)
			}
			if want := "[" + cl.Datastore + "] " + vm.NamespaceUUID + "/" + vm.Short + ".vmx"; vmx != want {
				t.Errorf("VM %s has its .vmx at %q, want %q", vm.Name, vmx, want)
			}
			if want := "[" + cl.Datastore + "] " + vm.NamespaceUUID + "/" + vm.Short + ".vmdk"; "["+cl.Datastore+"] "+vm.Disks[0].Path != want {
				t.Errorf("VM %s has its first disk at %q, want %q", vm.Name, vm.Disks[0].Path, want)
			}
			if want := vm.Name + "." + cl.Domain(); guest != want {
				t.Errorf("VM %s has the guest host name %q, want %q", vm.Name, guest, want)
			}
			if other, ok := guests[guest]; ok {
				t.Errorf("%s and %s share the guest host name %s", other, vm.Name, guest)
			}
			guests[guest] = vm.Name
		}
	}
	for key := range macs {
		t.Errorf("no VM %s", key)
	}
}
