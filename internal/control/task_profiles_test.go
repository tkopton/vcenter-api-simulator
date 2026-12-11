package control

import (
	"strings"
	"testing"

	"github.com/sentania/vcenter-api-simulator/internal/scenario"
)

// roleCounts is how many of a cluster's live VMs have each role ("" for
// none), and which VMs have which.
func roleCounts(c *Controller, key string) (map[string]int, map[int]string) {
	counts, roles := map[string]int{}, map[int]string{}
	for _, vm := range c.findCluster(key).LiveVMs() {
		counts[vm.Role]++
		roles[vm.Index+1] = vm.Role
	}
	return counts, roles
}

// vmIDs is every VM's id, by name, and the ids of their snapshots.
func vmIDs(c *Controller) map[string]string {
	out := map[string]string{}
	r := c.applied()
	for _, refs := range r.sim.Clusters {
		for i, vm := range refs.Cluster.VMs {
			out[vm.Name] = refs.VMs[i].Value
		}
	}
	for name, snap := range r.sim.SnapshotIDs() {
		out[name+" snapshot"] = snap
	}
	return out
}

// The console sets how many VMs a cluster has with each load profile. The
// counts are exact, the VMs that keep a profile keep it, the rest of the
// cluster gets the right-sized load, and the change outlasts a restart.
func TestVMLoadProfiles(t *testing.T) {
	sc := lively(t) // 2 clusters of 8 hosts with 5 VMs each
	dir := t.TempDir()
	c := newCtl(t, sc, dir, "first")
	key := "dc-01/cluster-01"
	q := map[string]string{"cluster": key}

	form, err := c.TaskForm("vm-profiles", q, Caller{})
	if err != nil {
		t.Fatal(err)
	}
	if form.Values["idle"] != 0 || form.Options["vms"] != 40 {
		t.Fatalf("form for a cluster without profiles: %v %v", form.Values, form.Options)
	}
	if d, _ := c.Cluster(key); d.ProfilesUsed || d.Profiles[len(d.Profiles)-1].Label != "Mixed load" || d.Profiles[len(d.Profiles)-1].N != 40 {
		t.Fatalf("cluster page before: %+v", d.Profiles)
	}

	before := vmIDs(c)
	plan := preview(t, c, "vm-profiles", q, map[string]any{"idle": 2, "oversized": 1, "oldSnapshot": 1})
	for _, want := range []string{"cluster-01-vm-001 and cluster-01-vm-002 become **idle**.", "cluster-01-vm-003 becomes **oversized**.",
		"cluster-01-vm-004 becomes **a VM with an old snapshot**.", "mixed load to a load their size fits"} {
		if !strings.Contains(plan, want) {
			t.Errorf("plan does not say %q:\n%s", want, plan)
		}
	}
	if r := do(t, c, "vm-profiles", q, map[string]any{"idle": 30, "undersized": 20}); r.Outcome != nil || r.Errors["idle"] == "" {
		t.Fatalf("50 profiles for 40 VMs: %+v", r)
	}

	out := must(t, c, "vm-profiles", q, map[string]any{"idle": 2, "oversized": 1, "oldSnapshot": 1})
	if !strings.Contains(out.Done, "2 idle, 1 oversized and 1 with an old snapshot") {
		t.Errorf("outcome: %s", out.Done)
	}
	counts, roles := roleCounts(c, key)
	if counts[scenario.RoleIdle] != 2 || counts[scenario.RoleOversized] != 1 || counts[scenario.RoleOldSnapshot] != 1 || counts[""] != 36 {
		t.Fatalf("counts after: %v", counts)
	}
	for _, vm := range c.findCluster(key).LiveVMs() {
		if vm.Role == "" && !vm.RightSized {
			t.Fatalf("%s has no profile but not the right-sized load", vm.Name)
		}
	}
	if other, _ := roleCounts(c, "dc-01/cluster-02"); other[""] != 40 {
		t.Errorf("the other cluster changed: %v", other)
	}

	ids := vmIDs(c)
	for name, id := range before {
		if ids[name] != id {
			t.Errorf("%s changed id: %s, was %s", name, ids[name], id)
		}
	}
	if ids["cluster-01-vm-004 snapshot"] == "" {
		t.Errorf("the VM given an old snapshot has none: %v", ids)
	}

	// fewer idle, one undersized: the VMs that keep their profile keep it
	must(t, c, "vm-profiles", q, map[string]any{"idle": 1, "undersized": 1})
	counts, after := roleCounts(c, key)
	if counts[scenario.RoleIdle] != 1 || counts[scenario.RoleUndersized] != 1 || counts[scenario.RoleOversized] != 1 || counts[scenario.RoleOldSnapshot] != 1 {
		t.Fatalf("counts after the second change: %v", counts)
	}
	for n, role := range roles {
		if role != "" && role != scenario.RoleIdle && after[n] != role {
			t.Errorf("VM %d lost its profile %s: %q", n, role, after[n])
		}
	}
	if d, _ := c.Cluster(key); !d.ProfilesUsed || d.Profiles[0].N != 1 || d.Profiles[len(d.Profiles)-1].Label != "Right-sized" {
		t.Errorf("cluster page after: %+v", d.Profiles)
	}
	if plan := preview(t, c, "vm-profiles", q, nil); !strings.HasPrefix(plan, "Nothing is different yet") {
		t.Errorf("unchanged counts: %s", plan)
	}
	c.Close()

	again := newCtl(t, sc, dir, "first")
	defer again.Close()
	if after := vmIDs(again); after["cluster-01-vm-004 snapshot"] != ids["cluster-01-vm-004 snapshot"] || after["cluster-01-vm-004"] != ids["cluster-01-vm-004"] {
		t.Errorf("the old snapshot changed id across a restart: %s, was %s", after["cluster-01-vm-004 snapshot"], ids["cluster-01-vm-004 snapshot"])
	}
	if restarted, roles2 := roleCounts(again, key); restarted[scenario.RoleIdle] != 1 || restarted[scenario.RoleUndersized] != 1 || len(roles2) != 40 {
		t.Errorf("after a restart: %v", restarted)
	}
}
