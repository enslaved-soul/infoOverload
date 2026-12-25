package api

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResultCacheReusesAndShares(t *testing.T) {
	var c resultCache
	ctx := context.Background()
	var runs atomic.Int32
	release := make(chan struct{})
	slow := func() (any, error) {
		runs.Add(1)
		<-release
		return "result", nil
	}

	// Ten identical requests at once run the report once.
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, err := c.get(ctx, "k", slow); err != nil || v != "result" {
				t.Errorf("got %v, %v", v, err)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := runs.Load(); n != 1 {
		t.Errorf("ran %d times for 10 concurrent requests, want 1", n)
	}
	// Then it is reused; another key runs on its own.
	if _, err := c.get(ctx, "k", slow); err != nil || runs.Load() != 1 {
		t.Errorf("cached result not reused (runs %d, %v)", runs.Load(), err)
	}
	if _, err := c.get(ctx, "other", slow); err != nil || runs.Load() != 2 {
		t.Errorf("other key: runs %d, %v", runs.Load(), err)
	}
	// clear forgets everything.
	c.clear()
	if _, err := c.get(ctx, "k", slow); err != nil || runs.Load() != 3 {
		t.Errorf("after clear: runs %d, %v", runs.Load(), err)
	}
}

func TestResultCacheSkipsErrorsAndStaleResults(t *testing.T) {
	var c resultCache
	ctx := context.Background()
	boom := errors.New("boom")
	if _, err := c.get(ctx, "k", func() (any, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if v, _ := c.get(ctx, "k", func() (any, error) { return 1, nil }); v != 1 {
		t.Errorf("an error was cached: got %v", v)
	}

	// A result computed while the cache was cleared (data changed meanwhile) is returned but not kept.
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = c.get(ctx, "slow", func() (any, error) { close(started); <-release; return "old", nil })
	}()
	<-started
	c.clear()
	close(release)
	<-done
	if v, _ := c.get(ctx, "slow", func() (any, error) { return "new", nil }); v != "new" {
		t.Errorf("got %v, want a fresh result after clear", v)
	}
}

func TestResultCacheRetriesWhenTheSharedRunWasCancelled(t *testing.T) {
	var c resultCache
	v, err := c.get(context.Background(), "k", func() (any, error) { return nil, context.Canceled })
	if err == nil {
		// fn itself was retried (the caller's context is fine) and failed the same way again.
		t.Fatalf("got %v, want the retry's error", v)
	}
	calls := 0
	v, err = c.get(context.Background(), "k2", func() (any, error) {
		calls++
		if calls == 1 {
			return nil, context.Canceled // the request that started the shared run went away
		}
		return "ok", nil
	})
	if err != nil || v != "ok" || calls != 2 {
		t.Errorf("got %v, %v after %d calls; want ok after 2", v, err, calls)
	}
}

func TestResultKeyIgnoresRangeText(t *testing.T) {
	from, to := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	a, _ := resultKey("p", nil, "UTC", queryRequest{Type: "trends", From: "2026-01-01T00:00:00Z"}, from, to)
	b, _ := resultKey("p", nil, "UTC", queryRequest{Type: "trends", From: "2026-01-01T00:00:00.000Z"}, from, to)
	if a != b {
		t.Error("the same range written differently gives different keys")
	}
	c, _ := resultKey("p", map[string]string{"Sign Up": "signup"}, "UTC", queryRequest{Type: "trends"}, from, to)
	d, _ := resultKey("q", nil, "UTC", queryRequest{Type: "trends"}, from, to)
	e, _ := resultKey("p", nil, "Asia/Kolkata", queryRequest{Type: "trends"}, from, to)
	if a == c || a == d || a == e {
		t.Error("merges, project or time zone don't change the key")
	}
}
