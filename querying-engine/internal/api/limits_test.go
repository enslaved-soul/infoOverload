package api

import (
	"errors"
	"net/http/httptest"
	"testing"
)

func TestRangeIsCapped(t *testing.T) {
	if _, _, err := parseTimes("1970-01-01", "2100-01-01"); !errors.Is(err, errRangeTooLong) {
		t.Fatalf("all of history: err = %v, want errRangeTooLong", err)
	}
	if _, _, err := parseTimes("2024-12-13", "2026-12-13"); err != nil { // 730 days, the dashboard's maximum
		t.Fatalf("two years: %v", err)
	}
	if _, _, err := parseTimes("2026-12-13", "2026-12-01"); !errors.Is(err, errRange) {
		t.Fatalf("reversed: %v", err)
	}
}

// Report queries carry read-only mode and a memory cap to ClickHouse.
func TestReportSettings(t *testing.T) {
	s := reportSettings(0)
	if s["readonly"] != 2 || s["max_memory_usage"] != int64(DefaultQueryMemory) || s["max_bytes_before_external_group_by"] != int64(DefaultQueryMemory/2) {
		t.Fatalf("defaults = %v", s)
	}
	if got := reportSettings(256 << 20)["max_memory_usage"]; got != int64(256<<20) {
		t.Fatalf("max_memory_usage = %v", got)
	}
	ctx, cancel := (&Handler{}).analyticsCtx(httptest.NewRequest("POST", "/v1/query", nil))
	defer cancel()
	if _, ok := ctx.Deadline(); !ok {
		t.Fatal("no deadline")
	}
}
