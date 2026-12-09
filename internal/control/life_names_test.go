package control

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/sentania/vcenter-api-simulator/internal/life"
	"github.com/sentania/vcenter-api-simulator/internal/scenario"
)

// Clusters and VMs are named for their datacenter once there are several,
// so adding a second datacenter renames every VM of the first, and a data
// directory written before that naming holds the names it no longer uses.
// Activity remembers by name the VMs it has powered off, is backing up or
// is restarting after a host crash; these tests are that it finds each of
// them again under its new name.

// offKeys is the VMs that are powered off, by key, as the vCenter has them.
func offKeys(c *Controller) []string {
	off := append([]string(nil), c.applied().sim.Life().Snapshot().Off...)
	sort.Strings(off)
	return off
}

// backedUp is the VMs that carry a backup snapshot, by key.
func backedUp(c *Controller) []string {
	var out []string
	for k := range c.applied().sim.Life().Snapshot().Backups {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// quiet turns every behaviour that happens by itself down to nothing, so
// that only what a test does now explains what it sees.
func quiet(t *testing.T, c *Controller) {
	t.Helper()
	zero := 0.0
	for _, b := range []string{life.Moves, life.Power, life.Adds, life.Removes, life.Maintenance, life.Patching, life.Backups, life.Crash} {
		if _, err := c.ActivityDial(ActDial{Behaviour: b, Level: &zero, Confirmed: true}); err != nil {
			t.Fatalf("turning %s down: %v", b, err)
		}
	}
}

func doNow(t *testing.T, c *Controller, cluster, b string) {
	t.Helper()
	done, err := c.ActivityDoNow(cluster, b, true)
	if err != nil || !strings.Contains(done.Done, "Done, once") {
		t.Fatalf("%s now in %s: %+v, %v", b, cluster, done, err)
	}
}

// secondDatacenter is the console's "Add a cluster", in a new datacenter.
func secondDatacenter(t *testing.T, c *Controller) {
	t.Helper()
	old := c.applied().sim
	must(t, c, "add-cluster", nil, map[string]any{"dc": "new", "hosts": 3, "vms": 1})
	if c.applied().sim == old {
		t.Fatal("adding a datacenter did not rebuild the vCenter")
	}
	for _, cl := range c.applied().topo.Clusters() {
		if !strings.HasPrefix(cl.Name, cl.Datacenter.Name+"-") || !strings.HasPrefix(cl.VMs[0].Name, cl.Name+"-vm-") {
			t.Fatalf("with two datacenters cluster %s is named %q and its first VM %q", cl.Key, cl.Name, cl.VMs[0].Name)
		}
	}
}

// allOnAgain is that every VM Activity powered off comes back by itself,
// and that stopping Activity leaves none off.
func allOnAgain(t *testing.T, c *Controller, clk *clock, before []string) {
	t.Helper()
	// the longest a VM stays off is two hours
	play(c, clk, 3*time.Hour)
	if after := offKeys(c); len(after) != 0 {
		t.Errorf("%d of the %d VMs Activity powered off never came back on: %v", len(after), len(before), after)
	}
	if n := len(c.life.State.Off); n != 0 {
		t.Errorf("Activity still remembers %d VMs as off", n)
	}
}

func TestActivityPowersItsVMsOnAgainAfterASecondDatacenterRenamesThem(t *testing.T) {
	for _, stop := range []bool{false, true} {
		name := "by itself"
		if stop {
			name = "when stopped"
		}
		t.Run(name, func(t *testing.T) {
			clk := &clock{t: monday9}
			c := newCtlAt(t, lively(t), "", "names-off", clk.now)
			startActivity(t, c)
			quiet(t, c)
			for _, key := range []string{"dc-01/cluster-01", "dc-01/cluster-02"} {
				for i := 0; i < 3; i++ {
					doNow(t, c, key, life.Power)
				}
			}
			before := offKeys(c)
			if len(before) != 6 {
				t.Fatalf("%d VMs are off, want 6: %v", len(before), before)
			}
			secondDatacenter(t, c)
			if got := offKeys(c); strings.Join(got, " ") != strings.Join(before, " ") {
				t.Fatalf("the rebuild changed which VMs are off: %v, before %v", got, before)
			}
			for _, o := range c.life.State.Off {
				if !strings.HasPrefix(o.VM, "dc-01-cluster-0") {
					t.Errorf("Activity remembers %s in %s by a name it no longer has", o.VM, o.Cluster)
				}
			}
			if !stop {
				allOnAgain(t, c, clk, before)
				return
			}
			// stopping Activity promises to put everything back
			if _, err := c.ActivityStop(true); err != nil {
				t.Fatal(err)
			}
			if left := offKeys(c); len(left) != 0 {
				t.Errorf("after Activity is stopped, %d of %d VMs are still powered off: %v", len(left), len(before), left)
			}
			on := 0
			for _, en := range c.life.Log {
				if strings.Contains(en.Text, "was powered on again, early") {
					on++
					if !strings.HasPrefix(en.Text, "dc-01-cluster-0") {
						t.Errorf("the log names a VM as it was: %q", en.Text)
					}
				}
			}
			if on != len(before) {
				t.Errorf("the log has %d power-on lines for %d VMs", on, len(before))
			}
		})
	}
}

// twoDatacenters is lively with a second datacenter of one cluster.
func twoDatacenters(t *testing.T) *scenario.Scenario {
	t.Helper()
	s := lively(t)
	s.Datacenters = append(s.Datacenters, scenario.Datacenter{Name: "dc-02", Clusters: 1})
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// before clusters were named for their datacenter, a VM's name was its
// name within the datacenter
func nameBefore(vm string) string {
	if i := strings.Index(vm, "cluster-"); i > 0 {
		return vm[i:]
	}
	return vm
}

// writtenBefore makes a closed controller's life.json what the build
// before the renaming wrote: the same file, the VMs by the names they had
// then. It reports how many names it put back.
func writtenBefore(t *testing.T, c *Controller) int {
	t.Helper()
	path := c.lifePath()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved lifeState
	if err := json.Unmarshal(b, &saved); err != nil {
		t.Fatal(err)
	}
	st := &saved.Engine.State
	renamed := 0
	old := func(vm string) string {
		was := nameBefore(vm)
		if was == vm {
			t.Fatalf("%s is not named for its datacenter", vm)
		}
		renamed++
		return was
	}
	for i := range st.Off {
		st.Off[i].VM = old(st.Off[i].VM)
	}
	for i := range st.Jobs.Snapshots {
		st.Jobs.Snapshots[i].VM = old(st.Jobs.Snapshots[i].VM)
	}
	if job := st.Jobs.Backup; job != nil {
		for i := range job.Pending {
			job.Pending[i] = old(job.Pending[i])
		}
	}
	for i := range st.Jobs.Crashes {
		for j := range st.Jobs.Crashes[i].VMs {
			st.Jobs.Crashes[i].VMs[j] = old(st.Jobs.Crashes[i].VMs[j])
		}
	}
	if b, err = json.Marshal(saved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return renamed
}

// A data directory written while two datacenters each had a
// "cluster-01-vm-001" holds those names in life.json. Started on, Activity
// finds the VMs under the names they have now.
func TestActivityFindsItsVMsInADataDirectoryWrittenBeforeTheyWereRenamed(t *testing.T) {
	dir := t.TempDir()
	clk := &clock{t: monday9}
	c := newCtlAt(t, twoDatacenters(t), dir, "names-upgrade", clk.now)
	startActivity(t, c)
	quiet(t, c)
	for _, key := range []string{"dc-01/cluster-01", "dc-02/cluster-01"} {
		for i := 0; i < 3; i++ {
			doNow(t, c, key, life.Power)
		}
	}
	doNow(t, c, "dc-01/cluster-02", life.Backups)
	play(c, clk, 3*time.Minute)
	before, snapshots := offKeys(c), backedUp(c)
	if len(before) != 6 || len(snapshots) == 0 || c.life.State.Jobs.Backup == nil {
		t.Fatalf("%d VMs off, %d backed up, backup job %v: too little to test with", len(before), len(snapshots), c.life.State.Jobs.Backup)
	}
	c.Close()
	if renamed := writtenBefore(t, c); renamed < len(before)+len(snapshots)+1 {
		t.Fatalf("only %d names were put back", renamed)
	}

	clk.add(time.Minute)
	c = newCtlAt(t, twoDatacenters(t), dir, "names-upgrade", clk.now)
	if got := offKeys(c); strings.Join(got, " ") != strings.Join(before, " ") {
		t.Fatalf("the restart changed which VMs are off: %v, before %v", got, before)
	}
	if got := backedUp(c); strings.Join(got, " ") != strings.Join(snapshots, " ") {
		t.Fatalf("the restart changed which VMs carry a backup snapshot: %v, before %v", got, snapshots)
	}
	pending := len(c.life.State.Jobs.Backup.Pending)
	if pending == 0 {
		t.Fatal("no VM is left to back up")
	}
	allOnAgain(t, c, clk, before)
	if left := backedUp(c); len(left) != 0 {
		t.Errorf("%d of %d backup snapshots were never removed: %v", len(left), len(snapshots), left)
	}
	if got := c.applied().sim.Life().Posted()["task VirtualMachine.createSnapshot"]; got != pending {
		t.Errorf("%d of the %d VMs still to back up were backed up", got, pending)
	}
	if c.life.JobsPending() {
		t.Errorf("the backup never finished: %+v", c.life.State.Jobs)
	}
}

// A backup that is under way when the VMs are renamed carries on: the
// snapshots already taken are removed when their ten minutes are up, and
// the VMs still to do are done.
func TestActivityBackupCarriesOnAfterItsVMsAreRenamed(t *testing.T) {
	for _, stop := range []bool{false, true} {
		name := "by itself"
		if stop {
			name = "when stopped"
		}
		t.Run(name, func(t *testing.T) {
			clk := &clock{t: monday9}
			c := newCtlAt(t, lively(t), "", "names-backup", clk.now)
			startActivity(t, c)
			quiet(t, c)
			doNow(t, c, "dc-01/cluster-01", life.Backups)
			play(c, clk, 4*time.Minute)
			snapshots := backedUp(c)
			job := c.life.State.Jobs.Backup
			if len(snapshots) == 0 || job == nil || len(job.Pending) == 0 {
				t.Fatalf("%d VMs backed up, backup job %+v: too little to test with", len(snapshots), job)
			}
			pending := len(job.Pending)
			secondDatacenter(t, c)
			if got := backedUp(c); strings.Join(got, " ") != strings.Join(snapshots, " ") {
				t.Fatalf("the rebuild changed which VMs carry a backup snapshot: %v, before %v", got, snapshots)
			}
			if stop {
				if _, err := c.ActivityStop(true); err != nil {
					t.Fatal(err)
				}
				if left := backedUp(c); len(left) != 0 {
					t.Errorf("after Activity is stopped, %d of %d backup snapshots are still there: %v", len(left), len(snapshots), left)
				}
				return
			}
			play(c, clk, time.Hour)
			if left := backedUp(c); len(left) != 0 {
				t.Errorf("%d backup snapshots were never removed: %v", len(left), left)
			}
			if got := c.applied().sim.Life().Posted()["task VirtualMachine.createSnapshot"]; got != pending {
				t.Errorf("%d of the %d VMs still to back up were backed up", got, pending)
			}
			if c.life.JobsPending() {
				t.Errorf("the backup never finished: %+v", c.life.State.Jobs)
			}
		})
	}
}

// A host that has crashed when the VMs are renamed still has its VMs
// restarted on other hosts by HA: when a second datacenter is added, and
// in a data directory written before the VMs were named for theirs.
func TestActivityRestartsACrashedHostsVMsAfterTheyAreRenamed(t *testing.T) {
	t.Run("second datacenter", func(t *testing.T) {
		clk := &clock{t: monday9}
		c := newCtlAt(t, lively(t), "", "names-crash", clk.now)
		crashedHostsVMsAreRestarted(t, clk, c, func() *Controller {
			secondDatacenter(t, c)
			return c
		})
	})
	t.Run("data directory", func(t *testing.T) {
		dir := t.TempDir()
		clk := &clock{t: monday9}
		c := newCtlAt(t, twoDatacenters(t), dir, "names-crash", clk.now)
		crashedHostsVMsAreRestarted(t, clk, c, func() *Controller {
			c.Close()
			if writtenBefore(t, c) == 0 {
				t.Fatal("no name was put back")
			}
			return newCtlAt(t, twoDatacenters(t), dir, "names-crash", clk.now)
		})
	})
}

// crashedHostsVMsAreRestarted crashes a host of dc-01/cluster-01, lets
// rename change the VMs' names, and plays on.
func crashedHostsVMsAreRestarted(t *testing.T, clk *clock, c *Controller, rename func() *Controller) {
	t.Helper()
	startActivity(t, c)
	quiet(t, c)
	doNow(t, c, "dc-01/cluster-01", life.Crash)
	crashes := c.life.State.Jobs.Crashes
	if len(crashes) != 1 || len(crashes[0].VMs) == 0 {
		t.Fatalf("crashes %+v: too little to test with", crashes)
	}
	host, vms := crashes[0].Host, len(crashes[0].VMs)
	onHost := func() int {
		n := 0
		for _, h := range c.applied().sim.Life().Clusters()[0].Hosts {
			if h.Name == host {
				n = h.VMs
			}
		}
		return n
	}
	c = rename()
	if got := onHost(); got < vms {
		t.Fatalf("after the rebuild %d VMs are on the crashed host, before %d", got, vms)
	}
	lines := len(c.life.Log)
	play(c, clk, 3*time.Minute)
	restarted := 0
	for _, en := range c.life.Log[lines:] {
		restarted += en.Counts["restart"]
		for _, d := range en.Details {
			if en.Counts["restart"] > 0 && !strings.HasPrefix(d, "dc-01-cluster-01-vm-") {
				t.Errorf("the log names a restarted VM as it was: %q", d)
			}
		}
	}
	if restarted != vms {
		t.Errorf("HA restarted %d of the crashed host's %d VMs", restarted, vms)
	}
	if got := onHost(); got != 0 {
		t.Errorf("%d VMs are still on the crashed host", got)
	}
	play(c, clk, 20*time.Minute)
	if c.life.JobsPending() {
		t.Errorf("the host never came back: %+v", c.life.State.Jobs)
	}
}
