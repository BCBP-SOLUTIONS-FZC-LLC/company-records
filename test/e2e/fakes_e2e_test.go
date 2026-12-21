//go:build e2e

package e2e_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
)

// fakePeers is one httptest server standing in for the Tender Service (under /tender), the Catalog (under /catalog)
// and Audit Log (at the root). Each answers the liveness path /readyz reports; the Catalog also answers the
// department read, the Tender Service the destruction register, and Audit Log the tenant entry read.
type fakePeers struct {
	*httptest.Server
	url string

	mu       sync.Mutex
	departed []string
	entries  map[string][]map[string]any
}

func startPeers() *fakePeers {
	f := &fakePeers{entries: map[string][]map[string]any{}}
	ok := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tender/healthz", ok)
	mux.HandleFunc("GET /catalog/healthz", ok)
	mux.HandleFunc("GET /catalog/api/v1/internal/departments", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"departments": []map[string]string{
			{"id": "0198c0a2-0000-7000-8000-0000000000b1", "code": "TENDER_BD"},
			{"id": "0198c0a2-0000-7000-8000-0000000000b2", "code": "PROCUREMENT"},
			{"id": "0198c0a2-0000-7000-8000-0000000000b3", "code": "CONTRACTS"},
		}})
	})
	mux.HandleFunc("GET /tender/api/v1/internal/key-destructions", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		items := make([]map[string]string, 0, len(f.departed))
		for _, id := range f.departed {
			items = append(items, map[string]string{"tenant_id": id, "state": "destroyed"})
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "next_cursor": nil})
	})
	mux.HandleFunc("GET /api/v1/internal/audit/events", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		events := f.entries[r.URL.Query().Get("tenant_id")]
		f.mu.Unlock()
		if events == nil {
			events = []map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"events": events, "next_cursor": nil})
	})
	f.Server = httptest.NewServer(mux)
	f.url = f.URL
	return f
}

// listDeparted makes the destruction register list these tenants until the test ends.
func (f *fakePeers) listDeparted(ids ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.departed = append(f.departed, ids...)
}

// holdEntries makes Audit Log answer these entries for the tenant, newest first.
func (f *fakePeers) holdEntries(tenant string, events ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[tenant] = events
}

func (f *fakePeers) close() { f.Close() }
