package port

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestJobOutcomesAreSuccessAndFailure(t *testing.T) {
	assert.Equal(t, "success", JobSuccess)
	assert.Equal(t, "failure", JobFailure)
}

func TestNopMetrics_RecordsNothingAndDoesNotPanic(t *testing.T) {
	var m Metrics = NopMetrics{}

	assert.NotPanics(t, func() {
		m.SecurityEvent("tenancy_violation")
		m.PeerUnmapped("tender-service", "401")
		m.DecryptFailure("key_missing")
		m.CatalogCodeMissing("PROCUREMENT")
		m.DocumentCheckRefusal("not_found")
		m.ContactHashStale(0)
		m.IdempotencyOutcome("new")
		m.JobRun("idempotency-prune", JobRun{Outcome: JobSuccess})
	})
}
