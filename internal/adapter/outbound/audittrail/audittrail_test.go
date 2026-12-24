package audittrail

import (
	"context"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/audit"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

func TestEntryOfAPersonsChange(t *testing.T) {
	tenant, user := uuid.New(), uuid.New()
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

	got, err := entryOf(port.AuditEntry{
		TenantID: tenant, Action: "client.created", ActorID: user, TargetKind: "client", TargetID: "c-1", OccurredAt: at,
		Metadata: map[string]any{"fields": []string{"name"}},
	})

	require.NoError(t, err)
	assert.Equal(t, tenant, got.TenantID)
	assert.Equal(t, "company_records.client.created", got.EntryType)
	assert.Equal(t, "company_records.client.created", got.SourceEventType)
	assert.Equal(t, "create", got.Action)
	assert.Equal(t, audit.UserActor(user), got.Actor)
	assert.Equal(t, &audit.Target{Type: "client", ID: "c-1"}, got.Target)
	assert.Equal(t, at, got.OccurredAt, "the time of the change, not of the enqueue")
	assert.JSONEq(t, `{"fields":["name"]}`, string(got.Metadata))
}

func TestEntryOfASystemChangeNamesTheSystemActorAndNeedsNoTarget(t *testing.T) {
	got, err := entryOf(port.AuditEntry{TenantID: uuid.New(), Action: "tenant.records_deleted", System: true, OccurredAt: time.Now()})

	require.NoError(t, err)
	assert.Equal(t, audit.ServiceAccountActor(uuid.MustParse("00000000-0000-0000-0000-0000000000c1")), got.Actor)
	assert.Nil(t, got.Target)
	assert.Empty(t, got.Metadata)
	assert.Equal(t, "delete", got.Action)
}

func TestEntryOfRefusesMetadataThatCannotBeEncoded(t *testing.T) {
	_, err := entryOf(port.AuditEntry{Action: "client.updated", Metadata: map[string]any{"f": func() {}}})

	assert.ErrorContains(t, err, "audit metadata of client.updated")
}

func TestVerbOfEveryAction(t *testing.T) {
	tests := map[string]string{
		"trade.created": "create", "trade.renamed": "update", "trade.retired": "update", "trade.returned": "update",
		"client.created": "create", "client.updated": "update", "client.archived": "update", "client.restored": "update",
		"client.contact_erased": "delete", "vendor.contact_erased": "delete", "library.versioned": "create",
		"library.retired": "update", "library.returned": "update", "library.promoted": "create",
		"privacy.contact_erasure": "delete", "privacy.contact_access": "read", "tenant.records_deleted": "delete",
	}
	for action, want := range tests {
		assert.Equal(t, want, verb(action), action)
	}
}

func TestRecordNeedsATransaction(t *testing.T) {
	err := New(nil, 0).Record(context.Background(), port.AuditEntry{Action: "client.created"})

	assert.ErrorIs(t, err, postgres.ErrNoTx)
}
