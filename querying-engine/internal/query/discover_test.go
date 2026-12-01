package query

import (
	"reflect"
	"testing"
)

func TestJSONKind(t *testing.T) {
	for in, want := range map[string]string{
		"Int64": "number", "UInt64": "number", "Double": "number",
		"Bool": "boolean", "String": "string", "Array": "array", "Object": "object", "Null": "null",
	} {
		if got := jsonKind(in); got != want {
			t.Errorf("jsonKind(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSortedNonEmpty(t *testing.T) {
	got := sortedNonEmpty([]string{"web", "", "android", ""})
	if !reflect.DeepEqual(got, []string{"android", "web"}) {
		t.Fatalf("got %v", got)
	}
	if got := sortedNonEmpty([]string{""}); got == nil || len(got) != 0 {
		t.Fatalf("expected empty non-nil slice (JSON [] not null), got %#v", got)
	}
}
