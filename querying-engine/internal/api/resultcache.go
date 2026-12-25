package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	// resultTTL is how long a report's result is reused. Dashboards load many reports at once and are reopened
	// often; data arriving meanwhile shows up within this time.
	resultTTL = time.Minute
	// maxResults bounds the cache; a full cache drops expired entries, then everything.
	maxResults = 1000
)

// resultCache keeps report results briefly, and runs identical reports requested at the same time once.
// Results are shared between requests: callers only read them. The zero value is ready to use.
type resultCache struct {
	mu      sync.Mutex
	entries map[string]cachedResult
	gen     uint64 // bumped by clear; a result computed across a clear is not kept
	flights singleflight.Group
}

type cachedResult struct {
	v   any
	exp time.Time
}

// get returns the result for key, computing it with fn when it isn't cached.
func (c *resultCache) get(ctx context.Context, key string, fn func() (any, error)) (any, error) {
	now := time.Now()
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && now.Before(e.exp) {
		c.mu.Unlock()
		return e.v, nil
	}
	gen := c.gen
	c.mu.Unlock()

	v, err, _ := c.flights.Do(key, func() (any, error) {
		v, err := fn()
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.gen != gen {
			return v, nil
		}
		if c.entries == nil {
			c.entries = map[string]cachedResult{}
		}
		if len(c.entries) >= maxResults {
			for k, e := range c.entries {
				if !now.Before(e.exp) {
					delete(c.entries, k)
				}
			}
			if len(c.entries) >= maxResults {
				c.entries = map[string]cachedResult{}
			}
		}
		c.entries[key] = cachedResult{v: v, exp: time.Now().Add(resultTTL)}
		return v, nil
	})
	// The request that ran the shared report went away (its client disconnected): run it again for this one.
	if err != nil && errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return fn()
	}
	return v, err
}

// clear forgets every result, after anything that changes what reports show (deleted data, cohorts, merged
// events, a project's time zone, imports).
func (c *resultCache) clear() {
	c.mu.Lock()
	c.entries = nil
	c.gen++
	c.mu.Unlock()
}

// clearAfterAdminWrites clears cached results after every change made through the admin API. Changes are rare
// and each one can affect reports in ways that are hard to pin to particular entries.
func (h *Handler) clearAfterAdminWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if strings.HasPrefix(r.URL.Path, "/v1/admin/") {
				h.results.clear()
			}
		}
	})
}

// resultKey identifies a report: the project, how it reads events (merged names, time zone) and the request,
// with its time range as given to the query.
func resultKey(project string, merges map[string]string, loc string, body queryRequest, from, to time.Time) (string, error) {
	body.From, body.To = "", ""
	b, err := json.Marshal(struct {
		P string            `json:"p"`
		M map[string]string `json:"m"` // encoding/json sorts map keys
		L string            `json:"l"`
		F int64             `json:"f"`
		T int64             `json:"t"`
		B queryRequest      `json:"b"`
	}{project, merges, loc, from.UnixMilli(), to.UnixMilli(), body})
	return string(b), err
}
