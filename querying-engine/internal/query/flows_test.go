package query

import "testing"

func TestBuildFlowsFoldsRareEventsAndCountsExits(t *testing.T) {
	s := FlowsSpec{Event: "signup", Depth: 2, Top: 2}
	if err := s.normalize(); err != nil {
		t.Fatal(err)
	}
	paths := []flowPath{
		{[]string{"onboarding", "invite"}, 50},
		{[]string{"onboarding"}, 20}, // session ended after one event
		{[]string{"search", "purchase"}, 15},
		{[]string{"settings", "search"}, 5}, // settings is the third most common first step → Other
		{nil, 10},                           // nothing after signup
	}
	r := buildFlows(s, paths, 100)
	if r.People != 100 {
		t.Fatalf("people = %d", r.People)
	}
	byName := map[[2]any]FlowNode{}
	for _, n := range r.Nodes {
		byName[[2]any{n.Step, n.Name}] = n
	}
	check := func(step int, name string, people, exits uint64) {
		t.Helper()
		n, ok := byName[[2]any{step, name}]
		if !ok || n.People != people || n.Exits != exits {
			t.Errorf("node %d/%s = %+v (found %v), want %d people, %d exits", step, name, n, ok, people, exits)
		}
	}
	check(0, "signup", 100, 10)
	check(1, "onboarding", 70, 20)
	check(1, "search", 15, 0)
	check(1, OtherEvents, 5, 0)
	check(2, "invite", 50, 0)
	check(2, "purchase", 15, 0)
	check(2, OtherEvents, 5, 0) // third most common second step
	if r.Nodes[0].Name != "signup" || r.Nodes[3].Name != OtherEvents {
		t.Errorf("node order = %+v, want the anchor first and Other last in its step", r.Nodes)
	}
	var into uint64
	for _, l := range r.Links {
		if r.Nodes[l.Source].Step == 0 {
			into += l.People
		}
	}
	if into != 90 { // 10 exited at the anchor
		t.Errorf("people leaving the anchor = %d, want 90", into)
	}
	bad := FlowsSpec{Event: "x", Depth: 9}
	if bad.normalize() == nil {
		t.Error("depth 9 should be rejected")
	}
}
