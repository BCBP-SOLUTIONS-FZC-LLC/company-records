package port

import "time"

// Metrics records the service metrics of LLD §7.4 item 2.
type Metrics interface {
	// SecurityEvent counts a security event by its fixed name, such as tenancy_violation.
	SecurityEvent(event string)
	// PeerUnmapped counts a peer answer no mapping covers; code is the peer's errorCode, else its HTTP status.
	PeerUnmapped(dependency, code string)
	// DecryptFailure counts a failed decrypt by reason; key_missing also counts erasure_key_missing_total.
	DecryptFailure(reason string)
	// CatalogCodeMissing counts a department code the Catalog no longer knows.
	CatalogCodeMissing(code string)
	// DocumentCheckRefusal counts a document check that refused a version, by reason.
	DocumentCheckRefusal(reason string)
	// ContactHashStale sets the tenants still behind the latest key version after a re-hash run.
	ContactHashStale(tenants int)
	// IdempotencyOutcome counts a key by result: new, replayed, in_flight, reused or taken_over.
	IdempotencyOutcome(result string)
	// JobRun records one CronJob run under name.
	JobRun(name string, r JobRun)
	// DependencyRequest records the wall time of one attempt at a peer call, by dependency name, operation and
	// outcome: success or error.
	DependencyRequest(dependency, operation, outcome string, d time.Duration)
}

type JobRun struct {
	Outcome  string
	Items    map[string]int
	Duration time.Duration
	At       time.Time
	// Interval and StaleAfter are the job's schedule interval and staleness threshold (LLD §7.1 item 1).
	Interval   time.Duration
	StaleAfter time.Duration
}

const (
	JobSuccess = "success"
	JobFailure = "failure"
)

// NopMetrics records nothing; a service starts with it until the composition root sets the real one.
type NopMetrics struct{}

var _ Metrics = NopMetrics{}

func (NopMetrics) SecurityEvent(string)        {}
func (NopMetrics) PeerUnmapped(string, string) {}
func (NopMetrics) DecryptFailure(string)       {}
func (NopMetrics) CatalogCodeMissing(string)   {}
func (NopMetrics) DocumentCheckRefusal(string) {}
func (NopMetrics) ContactHashStale(int)        {}
func (NopMetrics) IdempotencyOutcome(string)   {}
func (NopMetrics) JobRun(string, JobRun)       {}

func (NopMetrics) DependencyRequest(string, string, string, time.Duration) {}
