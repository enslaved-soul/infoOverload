package api

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"
)

func TestRetryOnMemoryPressureRetriesOnceOnlyForCode241(t *testing.T) {
	ctx := context.Background()
	calls := 0
	err := retryOnMemoryPressure(ctx, func() error {
		calls++
		if calls == 1 {
			return fmt.Errorf("wrapped: %w", &proto.Exception{Code: 241, Message: "memory limit exceeded"})
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("memory error: calls=%d err=%v, want a single retry that succeeds", calls, err)
	}

	calls = 0
	err = retryOnMemoryPressure(ctx, func() error { calls++; return &proto.Exception{Code: 241} })
	if err == nil || calls != 2 {
		t.Fatalf("persistent memory error: calls=%d err=%v, want 2 calls then the error", calls, err)
	}

	calls = 0
	err = retryOnMemoryPressure(ctx, func() error { calls++; return &proto.Exception{Code: 62} })
	if err == nil || calls != 1 {
		t.Fatalf("syntax error: calls=%d, want no retry", calls)
	}

	calls = 0
	err = retryOnMemoryPressure(ctx, func() error { calls++; return errors.New("invalid query") })
	if err == nil || calls != 1 {
		t.Fatalf("plain error: calls=%d, want no retry", calls)
	}
}
