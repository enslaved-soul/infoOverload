//go:build integration

package api

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/store"
)

// Against a real ClickHouse: report queries can read but not write, and carry the memory cap.
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/api/
func TestIntegrationReportQueriesAreReadOnly(t *testing.T) {
	addr := os.Getenv("CLICKHOUSE_ADDR")
	if addr == "" {
		addr = "localhost:9001"
	}
	conn, err := store.Connect(addr, "default", "default", os.Getenv("CLICKHOUSE_PASSWORD"))
	if err != nil {
		t.Skipf("no ClickHouse at %s: %v", addr, err)
	}
	defer conn.Close()
	h := &Handler{queryMemory: 300 << 20}
	ctx, cancel := h.analyticsCtx(httptest.NewRequest("POST", "/v1/query", nil))
	defer cancel()

	var mem string
	if err := conn.QueryRow(ctx, "SELECT toString(getSetting('max_memory_usage'))").Scan(&mem); err != nil || mem != "314572800" {
		t.Fatalf("max_memory_usage = %q, %v", mem, err)
	}
	err = conn.Exec(ctx, "CREATE TABLE it_should_not_exist (a UInt8) ENGINE = Memory")
	if err == nil || !strings.Contains(err.Error(), "readonly") {
		_ = conn.Exec(t.Context(), "DROP TABLE IF EXISTS it_should_not_exist")
		t.Fatalf("CREATE TABLE in a report context: %v, want a readonly error", err)
	}
}
