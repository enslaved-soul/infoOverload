package event

import (
	"strings"
	"testing"
)

func TestCleanGroups(t *testing.T) {
	e := Event{Groups: map[string]string{
		"company": "acme", "team": "growth", "Bad": "x", "1x": "y", "empty": "", "long": strings.Repeat("k", 201),
		"a1": "1", "a2": "2", "a3": "3", "a4": "4",
	}}
	dropped := e.CleanGroups()
	// Invalid entries go; of the valid ones, the first five by type name stay.
	want := map[string]string{"a1": "1", "a2": "2", "a3": "3", "a4": "4", "company": "acme"}
	if len(e.Groups) != len(want) || dropped != 5 {
		t.Fatalf("groups = %v (dropped %d)", e.Groups, dropped)
	}
	for k, v := range want {
		if e.Groups[k] != v {
			t.Errorf("groups[%s] = %q", k, e.Groups[k])
		}
	}
	none := Event{Groups: map[string]string{"Bad": "x"}}
	if none.CleanGroups(); none.Groups != nil {
		t.Errorf("all-invalid groups should become nil: %v", none.Groups)
	}
	for typ, ok := range map[string]bool{"company": true, "team_2": true, "": false, "Company": false, "_x": false, "a-b": false, strings.Repeat("a", 33): false} {
		if ValidGroupType(typ) != ok {
			t.Errorf("ValidGroupType(%q) != %v", typ, ok)
		}
	}
}
