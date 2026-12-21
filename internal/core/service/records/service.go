// Package records serves the four mesh operations of the Tender Service on the tenant's records: the client match, the
// records read and the tenant deletion (contract §4.2 to §4.4, LLD §2.7, §9.2).
package records

import (
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

// The sizes of LLD §4.10 and §9.2.
const (
	DefaultPageSize    = 500
	DefaultBatchSize   = 1000
	DefaultDeleteLimit = 8 * time.Second
)

// Deps are what the service needs. A zero PageSize, BatchSize or Budget takes its default.
type Deps struct {
	Finder       port.ContactFinder
	Crypto       port.Encrypter
	Clients      port.ClientStore
	ClientPages  port.ClientPager
	VendorPages  port.VendorPager
	LibraryPages port.LibraryVersionPager
	Snapshot     port.Snapshotter
	Epoch        port.RestoreEpoch
	Run          port.Transactor
	Deletion     port.TenantDeletion
	Audit        port.AuditTrail
	Clock        port.Clock
	PageSize     int
	BatchSize    int
	Budget       time.Duration
}

type Service struct {
	d Deps
}

func New(d Deps) *Service {
	if d.PageSize == 0 {
		d.PageSize = DefaultPageSize
	}
	if d.BatchSize == 0 {
		d.BatchSize = DefaultBatchSize
	}
	if d.Budget == 0 {
		d.Budget = DefaultDeleteLimit
	}
	return &Service{d: d}
}
