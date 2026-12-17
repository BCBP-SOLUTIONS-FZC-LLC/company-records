//go:build e2e

package e2e_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPruneJobsRunToSuccess(t *testing.T) {
	for _, name := range []string{"idempotency-prune", "outbox-prune"} {
		t.Run(name, func(t *testing.T) {
			code, out := runBinary(t.Context(), "jobs", baseEnv(), []string{name})
			require.Equal(t, 0, code, out)
			assert.Contains(t, out, "job finished")
		})
	}
}

func TestJobsRefuseAnUnknownName(t *testing.T) {
	code, out := runBinary(t.Context(), "jobs", baseEnv(), []string{"no-such-job"})
	assert.Equal(t, 2, code, out)
	assert.Contains(t, out, "usage: jobs <name>")
}
