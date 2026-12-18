package main

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/service/rehash"
)

type rehasher interface {
	Run(ctx context.Context) (rehash.Result, error)
}

// rehashContacts runs the contact re-hash and reports what it did. The tenants still behind are pushed as the gauge of
// the re-hash alert only when the run reached the end, so a run that stopped early leaves the last full run's value
// (LLD §7.1 item 5).
func rehashContacts(ctx context.Context, svc rehasher, m port.Metrics) (map[string]int, error) {
	res, err := svc.Run(ctx)
	items := map[string]int{"rehashed": res.Rehashed, "current": res.Current, "closed": res.Closed, "behind": res.Behind}
	if err != nil {
		return items, err
	}
	m.ContactHashStale(res.Behind)
	return items, res.Err()
}
