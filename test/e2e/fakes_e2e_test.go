//go:build e2e

package e2e_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
)

// fakePeers is one httptest server standing in for the Tender Service (under /tender), the Catalog (under /catalog)
// and Audit Log (at the root). Each answers the liveness path /readyz reports; the Catalog also answers the
// department read.
type fakePeers struct {
	*httptest.Server
	url string
}

func startPeers() *fakePeers {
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
	s := httptest.NewServer(mux)
	return &fakePeers{Server: s, url: s.URL}
}

func (f *fakePeers) close() { f.Close() }
