package control

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/sentania/vcenter-api-simulator/internal/scenario"
	"github.com/sentania/vcenter-api-simulator/internal/topology"
)

// VM load profiles: how many of a cluster's VMs a capacity tool such as VCF
// Operations finds idle, powered off, oversized, undersized or holding an old
// snapshot (the rightsizing roles, docs/SCENARIO.md). The screen sets counts.
// The scenario keeps them as single VMs pinned to a role (vmRoles), with the
// cluster's shares at zero, so a count is exact and stays put while Activity
// adds and removes VMs. Every other VM in the cluster carries a load its size
// fits.

func init() {
	tasks["vm-profiles"] = taskDef{form: formProfiles, plan: planProfiles}
}

// profiles are the load profiles the screen counts, in its order: the role,
// its form field, and the words for one VM that has it.
var profiles = []struct{ role, field, label, becomes string }{
	{scenario.RoleIdle, "idle", "Idle", "idle"},
	{scenario.RolePoweredOff, "poweredOff", "Powered off", "powered off"},
	{scenario.RoleOversized, "oversized", "Oversized", "oversized"},
	{scenario.RoleUndersized, "undersized", "Undersized", "undersized"},
	{scenario.RoleOldSnapshot, "oldSnapshot", "With an old snapshot", "a VM with an old snapshot"},
}

type profileParams struct {
	Cluster     string `json:"cluster"`
	Idle        N      `json:"idle"`
	PoweredOff  N      `json:"poweredOff"`
	Oversized   N      `json:"oversized"`
	Undersized  N      `json:"undersized"`
	OldSnapshot N      `json:"oldSnapshot"`
}

func (p profileParams) count(role string) N {
	switch role {
	case scenario.RoleIdle:
		return p.Idle
	case scenario.RolePoweredOff:
		return p.PoweredOff
	case scenario.RoleOversized:
		return p.Oversized
	case scenario.RoleUndersized:
		return p.Undersized
	case scenario.RoleOldSnapshot:
		return p.OldSnapshot
	}
	return N{}
}

// liveByNumber is a cluster's VMs as they are now, by VM number.
func liveByNumber(cl *topology.Cluster) []*topology.VM {
	vms := append([]*topology.VM{}, cl.LiveVMs()...)
	sort.Slice(vms, func(i, j int) bool { return vms[i].Index < vms[j].Index })
	return vms
}

// ProfileCount is one load profile on a cluster's page.
type ProfileCount struct {
	Label string `json:"label"`
	N     int    `json:"n"`
}

// clusterProfiles is how many of a cluster's VMs have each load profile, and
// whether the cluster uses them at all (otherwise every VM has the
// simulator's mixed load).
func clusterProfiles(cl *topology.Cluster) ([]ProfileCount, bool) {
	counts := map[string]int{}
	rest := 0
	for _, vm := range cl.LiveVMs() {
		if vm.Role == "" {
			rest++
		}
		counts[vm.Role]++
	}
	used := cl.Spec.VMs.Rightsizing != nil || len(cl.VMRoles) > 0
	var out []ProfileCount
	for _, p := range profiles {
		out = append(out, ProfileCount{Label: p.label, N: counts[p.role]})
	}
	label := "Right-sized"
	if !used {
		label = "Mixed load"
	}
	return append(out, ProfileCount{Label: label, N: rest}), used
}

func formProfiles(c *Controller, q map[string]string, _ Caller) (*Form, error) {
	cl := c.findCluster(q["cluster"])
	if cl == nil {
		return nil, noCluster(q["cluster"])
	}
	counts, _ := clusterProfiles(cl)
	values := map[string]any{"cluster": cl.Key}
	for i, p := range profiles {
		values[p.field] = counts[i].N
	}
	age := cl.Spec.VMs.Rightsizing.SnapshotAge()
	return &Form{Title: "Change VM load profiles in " + cl.Name, Crumbs: clusterCrumbs(cl.Key), Mix: true,
		Intro:  fmt.Sprintf("Choose how many of the cluster's %s a capacity tool such as VCF Operations should single out. Every other VM gets a load its size fits.", plural(len(cl.LiveVMs()), "VM")),
		Values: values, Options: map[string]any{"vms": len(cl.LiveVMs()), "ageMin": age.Min, "ageMax": age.Max}}, nil
}

func planProfiles(c *Controller, raw json.RawMessage, _ Caller) (*Plan, error) {
	var in profileParams
	if err := decodeParams(raw, &in); err != nil {
		return nil, err
	}
	cl := c.findCluster(in.Cluster)
	if cl == nil {
		return nil, noCluster(in.Cluster)
	}
	old := c.applied()
	p := &Plan{Go: "Change load profiles", dest: "/cluster/" + cl.Key}
	vms := liveByNumber(cl)
	total := 0
	for _, pr := range profiles {
		n := in.count(pr.role)
		if !n.in(0, len(vms)) {
			p.bad(pr.field, "Enter a number from 0 to %d.", len(vms))
			continue
		}
		total += n.V
	}
	if len(p.Errors) == 0 && total > len(vms) {
		p.bad("idle", "Together that is %s, and the cluster has %s.", plural(total, "VM"), plural(len(vms), "VM"))
	}
	if len(p.Errors) > 0 {
		return p, nil
	}

	// Keep each VM's profile where the counts allow, so that as little
	// changes as possible; take what is missing from VMs without a profile,
	// lowest numbers first (the VMs the cluster was built with, before any
	// Activity added: idle detection skips VMs created recently), then from
	// VMs whose profile is no longer wanted.
	assign := map[int]string{}
	var free, released []*topology.VM
	kept := map[string]int{}
	for _, vm := range vms {
		want := in.count(vm.Role).V
		if vm.Role != "" && kept[vm.Role] < want {
			kept[vm.Role]++
			assign[vm.Index+1] = vm.Role
			continue
		}
		if vm.Role == "" {
			free = append(free, vm)
		} else {
			released = append(released, vm)
		}
	}
	pool := append(free, released...)
	for _, pr := range profiles {
		for kept[pr.role] < in.count(pr.role).V {
			vm := pool[0]
			pool = pool[1:]
			assign[vm.Index+1] = pr.role
			kept[pr.role]++
		}
	}

	becomes := map[string][]string{}
	for _, vm := range vms {
		if role := assign[vm.Index+1]; role != vm.Role {
			becomes[role] = append(becomes[role], vm.Name)
		}
	}
	_, used := clusterProfiles(cl)
	for _, pr := range profiles {
		if names := becomes[pr.role]; len(names) > 0 {
			p.Sum = append(p.Sum, say("%s %s %s.", listAnd(names), verb(len(names), "becomes", "become"), bold(pr.becomes)))
		}
	}
	if names := becomes[""]; len(names) > 0 {
		p.Sum = append(p.Sum, say("%s %s a load %s size fits.", listAnd(names), verb(len(names), "gets", "get"), verb(len(names), "its", "their")))
	}
	if !used {
		p.Sum = append(p.Sum, say("The cluster's other VMs change from the simulator's mixed load to a load their size fits, so only the VMs above stand out."))
	}
	if len(p.Sum) == 0 {
		p.Idle = "Nothing is different yet. Change a number and this box will say what happens."
		return p, nil
	}
	age := cl.Spec.VMs.Rightsizing.SnapshotAge()
	p.Sum = append(p.Sum,
		note("A VM that changes is rebuilt with its new profile: an oversized VM has 8 vCPUs and 32 GB, a powered-off one stays off, and one with an old snapshot gets a snapshot dated %d to %d days back. VMs keep their names and ids, so your tool keeps their history.", age.Min, age.Max),
		note("A capacity tool judges VMs over days of data, so a new profile shows there after its next analyses."))

	next := clone(old.sc)
	o := override(next, cl.Key)
	if len(assign) > 0 {
		o.VMRoles = assign
	} else {
		o.VMRoles = nil
	}
	// the counts are the pins: no shares on top of them
	rs := &scenario.Rightsizing{}
	if cur := cl.Spec.VMs.Rightsizing; cur != nil && cur.SnapshotAgeDays != nil {
		a := *cur.SnapshotAgeDays
		rs.SnapshotAgeDays = &a
	}
	o.VMs.Rightsizing = rs
	var counts []string
	for _, pr := range profiles {
		if n := in.count(pr.role).V; n > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n, lowerProfile(pr.label)))
		}
	}
	summary := "no VM singled out"
	if len(counts) > 0 {
		summary = listAnd(counts)
	}
	p.text = "Change VM load profiles in " + clusterLabel(old.sc, cl.Key)
	p.apply = func() (*Outcome, error) {
		if _, err := c.applyScenario(next, false); err != nil {
			return nil, err
		}
		return &Outcome{Done: fmt.Sprintf("VM load profiles changed in %s: %s. The other VMs have a load their size fits.", clusterLabel(old.sc, cl.Key), summary),
			Marks: []Mark{{Type: "cluster", ID: cl.Key, Tag: "Changed"}}}, nil
	}
	return p, nil
}

func lowerProfile(label string) string {
	switch label {
	case "With an old snapshot":
		return "with an old snapshot"
	}
	return lower1(label)
}

// verb is the word for one thing or for several.
func verb(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
