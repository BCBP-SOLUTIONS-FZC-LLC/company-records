//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
)

var tenantTables = []string{
	"client", "vendor", "trade", "vendor_trade", "contact_lookup", "library_item", "library_item_version",
	"idempotency_key", "pending_audit_entries",
}

func TestEveryTenantTableForcesRowLevelSecurity(t *testing.T) {
	tables := append([]string{"tenant_closure"}, tenantTables...)
	for _, table := range tables {
		var enabled, forced bool
		require.NoError(t, admin(t).QueryRow(context.Background(),
			`SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = $1::regclass`, table).Scan(&enabled, &forced), table)
		assert.True(t, enabled && forced, "%s: row-level security is enabled and forced", table)
	}
	for _, table := range []string{"outbox_events", "outbox_dead_letters", "service_state"} {
		var policies int
		require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM pg_policies WHERE tablename = $1`, table).Scan(&policies))
		assert.Zero(t, policies, "%s carries no policy (§6.1 item 2)", table)
	}
}

func TestEachTableIsolatesTenantsUnderTheApplicationRole(t *testing.T) {
	a, b := seed(t, newID()), seed(t, newID())

	for _, table := range tenantTables {
		txA := begin(t, "cr_app", a.tenant)
		assert.Equal(t, 1, count(t, txA, "SELECT count(*) FROM "+table), "%s: the tenant reads its own row", table)
		assert.Equal(t, 1, count(t, txA, "SELECT count(*) FROM "+table+" WHERE tenant_id = $1", a.tenant), table)
		assert.Zero(t, count(t, txA, "SELECT count(*) FROM "+table+" WHERE tenant_id = $1", b.tenant), "%s: another tenant's row is invisible", table)

		none := begin(t, "cr_app", uuid.Nil)
		assert.Zero(t, count(t, none, "SELECT count(*) FROM "+table), "%s: no tenant setting reads nothing", table)

		empty := begin(t, "cr_app", uuid.Nil)
		exec(t, empty, `SELECT set_config('app.tenant_id', '', true)`)
		assert.Zero(t, count(t, empty, "SELECT count(*) FROM "+table), "%s: an empty tenant setting reads nothing", table)
	}

	for _, in := range newWorld(newID()).inserts() {
		tx := begin(t, "cr_app", uuid.Nil)
		exec(t, tx, `SELECT set_config('app.tenant_id', '', true)`)
		err := tryExec(tx, in.sql, in.args...)
		require.Error(t, err, in.table)
		if in.table == "library_item_version" {
			assert.Equal(t, "23503", sqlState(err), "the version trigger finds no item without a tenant")
			continue
		}
		assert.Contains(t, err.Error(), "row-level security", in.table)
	}
}

func TestEachTableRefusesAWriteForAnotherTenant(t *testing.T) {
	a, b := seed(t, newID()), newID()

	for _, in := range a.inserts() {
		tx := begin(t, "cr_app", b)
		err := tryExec(tx, in.sql, in.args...)
		require.Error(t, err, in.table)
		if in.table == "library_item_version" {
			assert.Equal(t, "23503", sqlState(err), "the version trigger looks its item up first and finds none under this tenant")
			continue
		}
		assert.Contains(t, err.Error(), "row-level security", in.table)
	}

	tx := begin(t, "cr_app", b)
	for stmt, id := range map[string]uuid.UUID{
		`UPDATE client SET name = 'Taken' WHERE id = $1`: a.client,
		`UPDATE vendor SET name = 'Taken' WHERE id = $1`: a.vendor,
		`UPDATE trade SET name = 'Taken' WHERE id = $1`:  a.trade,
	} {
		tag, err := tx.Exec(context.Background(), stmt, id)
		require.NoError(t, err)
		assert.Zero(t, tag.RowsAffected(), "another tenant's row is not updatable: %s", stmt)
	}
	tag, err := tx.Exec(context.Background(), `DELETE FROM contact_lookup WHERE client_id = $1`, a.client)
	require.NoError(t, err)
	assert.Zero(t, tag.RowsAffected())
}

func TestTenantClosureIsolatesTenants(t *testing.T) {
	a, b := newID(), newID()
	commitAs(t, "cr_app", a, func(tx pgx.Tx) { exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, a) })

	assert.Equal(t, 1, count(t, begin(t, "cr_app", a), `SELECT count(*) FROM tenant_closure`))
	assert.Zero(t, count(t, begin(t, "cr_app", b), `SELECT count(*) FROM tenant_closure`))
	err := tryExec(begin(t, "cr_app", b), `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, a)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "row-level security")
}

func TestClientAndVendorAndTradeNamesAreUniquePerTenantIgnoringCase(t *testing.T) {
	w := seed(t, newID())
	other := seed(t, newID())

	duplicates := map[string]string{
		"client": `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'ACME', 'consultant')`,
		"vendor": `INSERT INTO vendor (id, tenant_id, name) VALUES ($1, $2, 'BOLT')`,
		"trade":  `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, 'CIVIL')`,
	}
	for table, sql := range duplicates {
		err := tryExec(begin(t, "cr_app", w.tenant), sql, newID(), w.tenant)
		assert.Equal(t, "23505", sqlState(err), "%s: a name matching ignoring case is refused", table)
	}

	tx := begin(t, "cr_app", other.tenant)
	exec(t, tx, `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'acme 2', 'owner')`, newID(), other.tenant)
}

func TestClientColumnLimits(t *testing.T) {
	tenant := newID()
	tests := map[string]string{
		"name is empty":          `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, '', 'owner')`,
		"name beyond 200":        `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, repeat('x', 201), 'owner')`,
		"unknown kind":           `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'A', 'agent')`,
		"empty sector":           `INSERT INTO client (id, tenant_id, name, kind, sector) VALUES ($1, $2, 'A', 'owner', '')`,
		"region beyond 64":       `INSERT INTO client (id, tenant_id, name, kind, region) VALUES ($1, $2, 'A', 'owner', repeat('r', 65))`,
		"portal not https":       `INSERT INTO client (id, tenant_id, name, kind, portal_url) VALUES ($1, $2, 'A', 'owner', 'http://portal.example')`,
		"portal beyond 2048":     `INSERT INTO client (id, tenant_id, name, kind, portal_url) VALUES ($1, $2, 'A', 'owner', 'https://' || repeat('p', 2048))`,
		"more than 20 documents": `INSERT INTO vendor (id, tenant_id, name, prequalification_document_ids) SELECT $1, $2, 'V', array_agg(gen_random_uuid()) FROM generate_series(1, 21)`,
		"erp reference beyond":   `INSERT INTO vendor (id, tenant_id, name, erp_reference) VALUES ($1, $2, 'V', repeat('e', 101))`,
		"trade name beyond 100":  `INSERT INTO trade (id, tenant_id, name) VALUES ($1, $2, repeat('t', 101))`,
	}
	for name, sql := range tests {
		err := tryExec(begin(t, "cr_app", tenant), sql, newID(), tenant)
		assert.Equal(t, "23514", sqlState(err), name)
	}
	tx := begin(t, "cr_app", tenant)
	exec(t, tx, `INSERT INTO client (id, tenant_id, name, kind, sector, region, portal_url) VALUES ($1, $2, repeat('x', 200), 'consultant', 's', 'r', 'https://portal.example')`, newID(), tenant)
}

func TestIdempotencyKeyLengthAndShapeAreEnforcedAndTheKeyIsPerTenant(t *testing.T) {
	tenant, other := newID(), newID()
	insert := func(key, columns, values string) string {
		return `INSERT INTO idempotency_key (tenant_id, idempotency_key, fingerprint, expires_at` + columns + `) VALUES ($1, ` + key + `, 'f', now() + interval '1 day'` + values + `)`
	}
	refused := map[string]string{
		"a key of 7 characters":    insert(`repeat('k', 7)`, `, response_status`, `, 201`),
		"a key of 129 characters":  insert(`repeat('k', 129)`, `, response_status`, `, 201`),
		"neither status nor lease": insert(`repeat('k', 16)`, ``, ``),
	}
	for name, sql := range refused {
		assert.Equal(t, "23514", sqlState(tryExec(begin(t, "cr_app", tenant), sql, tenant)), name)
	}

	accepted := map[string]string{
		"a key of 8 characters":   insert(`repeat('a', 8)`, `, response_status`, `, 201`),
		"a key of 128 characters": insert(`repeat('b', 128)`, `, response_status`, `, 201`),
		"a lease alone":           insert(`repeat('c', 16)`, `, lease_until`, `, now() + interval '30 seconds'`),
	}
	tx := begin(t, "cr_app", tenant)
	for name, sql := range accepted {
		_, err := tx.Exec(context.Background(), sql, tenant)
		assert.NoError(t, err, name)
	}
	require.NoError(t, tx.Commit(context.Background()))

	assert.Equal(t, "23505", sqlState(tryExec(begin(t, "cr_app", tenant), accepted["a key of 8 characters"], tenant)), "the key is unique within a tenant")
	otherTx := begin(t, "cr_app", other)
	exec(t, otherTx, accepted["a key of 8 characters"], other)
}

func TestContactHashConstraints(t *testing.T) {
	w := seed(t, newID())

	both := begin(t, "cr_app", w.tenant)
	err := tryExec(both, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, client_id, vendor_id) VALUES ($1, 'v1:x', 'client', $2, $3)`, w.tenant, w.client, w.vendor)
	assert.Equal(t, "23514", sqlState(err), "a hash row that names both a client and a vendor is refused")

	neither := begin(t, "cr_app", w.tenant)
	assert.Equal(t, "23514", sqlState(tryExec(neither, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind) VALUES ($1, 'v1:x', 'vendor')`, w.tenant)))

	wrongKind := begin(t, "cr_app", w.tenant)
	assert.Equal(t, "23514", sqlState(tryExec(wrongKind, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, vendor_id) VALUES ($1, 'v1:x', 'client', $2)`, w.tenant, w.vendor)))

	unprefixed := begin(t, "cr_app", w.tenant)
	assert.Equal(t, "23514", sqlState(tryExec(unprefixed, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, client_id) VALUES ($1, 'abc', 'client', $2)`, w.tenant, w.client)))

	dup := begin(t, "cr_app", w.tenant)
	assert.Equal(t, "23505", sqlState(tryExec(dup, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, client_id) VALUES ($1, 'v1:abc', 'client', $2)`, w.tenant, w.client)),
		"the same hash for the same client twice")

	ok := begin(t, "cr_app", w.tenant)
	exec(t, ok, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, vendor_id) VALUES ($1, 'v1:abc', 'vendor', $2)`, w.tenant, w.vendor)
	exec(t, ok, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, client_id) VALUES ($1, 'v2:abc', 'client', $2)`, w.tenant, w.client)
}

func TestDeletingAClientOrVendorRemovesItsHashesAndVendorTrades(t *testing.T) {
	w := seed(t, newID())
	tx := beginDeletion(t, w.tenant)
	exec(t, tx, `DELETE FROM library_item_version WHERE tenant_id = $1`, w.tenant)
	exec(t, tx, `DELETE FROM library_item WHERE tenant_id = $1`, w.tenant)
	exec(t, tx, `DELETE FROM client WHERE id = $1`, w.client)
	exec(t, tx, `DELETE FROM vendor WHERE id = $1`, w.vendor)

	assert.Zero(t, count(t, tx, `SELECT count(*) FROM contact_lookup`))
	assert.Zero(t, count(t, tx, `SELECT count(*) FROM vendor_trade`))
	assert.Equal(t, 1, count(t, tx, `SELECT count(*) FROM trade`), "the trade stays until its own delete")
}

func TestTradeADeletedVendorNamesIsRefusedUntilTheVendorTradeGoes(t *testing.T) {
	w := seed(t, newID())

	tx := beginDeletion(t, w.tenant)
	assert.Equal(t, "23001", sqlState(tryExec(tx, `DELETE FROM trade WHERE id = $1`, w.trade)), "a vendor names the trade (RESTRICT)")

	tx = beginDeletion(t, w.tenant)
	exec(t, tx, `DELETE FROM vendor_trade WHERE trade_id = $1`, w.trade)
	exec(t, tx, `DELETE FROM trade WHERE id = $1`, w.trade)
}

func TestLibraryItemRules(t *testing.T) {
	w := seed(t, newID())
	tenant := w.tenant

	tests := map[string]string{
		"a client on an item that is not a standing qualification": `INSERT INTO library_item (id, tenant_id, kind, owning_department_id, client_id) VALUES ($1, $2, 'cv', gen_random_uuid(), '` + w.client.String() + `')`,
		"a source content version without its tender":              `INSERT INTO library_item (id, tenant_id, kind, owning_department_id, source_content_version_id) VALUES ($1, $2, 'approved_answer', gen_random_uuid(), gen_random_uuid())`,
		"a source on an item that is not an approved answer":       `INSERT INTO library_item (id, tenant_id, kind, owning_department_id, source_content_version_id, source_tender_id) VALUES ($1, $2, 'cv', gen_random_uuid(), gen_random_uuid(), gen_random_uuid())`,
	}
	for name, sql := range tests {
		assert.Equal(t, "23514", sqlState(tryExec(begin(t, "cr_app", tenant), sql, newID(), tenant)), name)
	}

	source, tender := newID(), newID()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		exec(t, tx, `INSERT INTO library_item (id, tenant_id, kind, owning_department_id, source_content_version_id, source_tender_id) VALUES ($1, $2, 'approved_answer', gen_random_uuid(), $3, $4)`,
			newID(), tenant, source, tender)
	})
	dup := begin(t, "cr_app", tenant)
	err := tryExec(dup, `INSERT INTO library_item (id, tenant_id, kind, owning_department_id, source_content_version_id, source_tender_id) VALUES ($1, $2, 'approved_answer', gen_random_uuid(), $3, $4)`,
		newID(), tenant, source, tender)
	assert.Equal(t, "23505", sqlState(err), "a second item for one source content version")

	for _, change := range []string{"kind = 'cv'", "owning_department_id = gen_random_uuid()", "client_id = NULL", "source_content_version_id = gen_random_uuid()", "source_tender_id = gen_random_uuid()"} {
		err := tryExec(begin(t, "cr_app", tenant), `UPDATE library_item SET `+change+` WHERE id = $1`, w.item)
		assert.Equal(t, "CR002", sqlState(err), "a fixed column is refused: %s", change)
	}
	exec(t, begin(t, "cr_app", tenant), `UPDATE library_item SET updated_at = now() WHERE id = $1`, w.item)
}

func TestLibraryItemVersionsFollowTheItem(t *testing.T) {
	tenant := newID()
	item := newID()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		exec(t, tx, `INSERT INTO library_item (id, tenant_id, kind, owning_department_id) VALUES ($1, $2, 'certificate', gen_random_uuid())`, item, tenant)
	})
	insert := `INSERT INTO library_item_version (id, tenant_id, item_id, version_no, title, valid_until, review_by, retired, recorded_by_subject_id)
		VALUES ($1, $2, $3, $4, 'T', $5, $6, $7, gen_random_uuid())`
	in := func(tx pgx.Tx, no int, until, review any, retired bool) error {
		return tryExec(tx, insert, newID(), tenant, item, no, until, review, retired)
	}
	state := func(tx pgx.Tx) (no int, retired bool, expires *time.Time) {
		require.NoError(t, tx.QueryRow(context.Background(), `SELECT current_version_no, retired, current_expires_on FROM library_item WHERE id = $1`, item).Scan(&no, &retired, &expires))
		return
	}
	day := time.Date(2030, 6, 1, 0, 0, 0, 0, time.UTC)

	assert.Equal(t, "23514", sqlState(in(begin(t, "cr_app", tenant), 2, day, nil, false)), "version 2 before version 1")
	assert.Equal(t, "23514", sqlState(in(begin(t, "cr_app", tenant), 1, day, nil, true)), "a retired first version")
	assert.Equal(t, "23514", sqlState(in(begin(t, "cr_app", tenant), 1, day, day, false)), "both dates")
	assert.Equal(t, "23514", sqlState(in(begin(t, "cr_app", tenant), 1, nil, nil, false)), "neither date")

	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		require.NoError(t, in(tx, 1, day, nil, false))
		no, retired, expires := state(tx)
		assert.Equal(t, 1, no)
		assert.False(t, retired)
		require.NotNil(t, expires)
		assert.True(t, expires.Equal(day), "the item's expiry follows the version's validity end")
	})
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		require.NoError(t, in(tx, 2, nil, day.AddDate(0, 1, 0), true))
		no, retired, expires := state(tx)
		assert.Equal(t, 2, no)
		assert.True(t, retired)
		assert.True(t, expires.Equal(day.AddDate(0, 1, 0)), "the review-by date serves when there is no validity end")
	})

	assert.Equal(t, "23514", sqlState(in(begin(t, "cr_app", tenant), 3, day, nil, true)), "a retired item accepts only a version that returns it")
	assert.Equal(t, "23505", sqlState(in(begin(t, "cr_app", tenant), 2, day, nil, false)), "a number already used")
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		require.NoError(t, in(tx, 3, day, nil, false))
		_, retired, _ := state(tx)
		assert.False(t, retired, "a version that returns the item")
	})
}

func TestTwoVersionsRacingForOneNumberLeaveOneInTheTable(t *testing.T) {
	w := seed(t, newID())
	insert := `INSERT INTO library_item_version (id, tenant_id, item_id, version_no, title, valid_until, recorded_by_subject_id)
		VALUES ($1, $2, $3, 2, 'T', current_date + 5, gen_random_uuid())`

	first := begin(t, "cr_app", w.tenant)
	exec(t, first, insert, newID(), w.tenant, w.item)

	second := begin(t, "cr_app", w.tenant)
	var wg sync.WaitGroup
	var secondErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		secondErr = tryExec(second, insert, newID(), w.tenant, w.item)
	}()
	waitForBlockedBackend(t, "library_item_version")
	require.NoError(t, first.Commit(context.Background()))
	wg.Wait()

	assert.Equal(t, "23505", sqlState(secondErr), "the loser finds its number taken")
	assert.Equal(t, 2, count(t, begin(t, "cr_app", w.tenant), `SELECT count(*) FROM library_item_version WHERE item_id = $1`, w.item))
}

func TestVersionsAreImmutableAndOnlyTheDeletionRoleDeletesThem(t *testing.T) {
	w := seed(t, newID())

	assert.Equal(t, "CR002", sqlState(tryExec(begin(t, "cr_app", w.tenant), `UPDATE library_item_version SET title = 'Changed' WHERE id = $1`, w.version)), "an update")
	assert.Equal(t, "CR002", sqlState(tryExec(begin(t, "cr_app", w.tenant), `UPDATE library_item_version SET retired = true WHERE id = $1`, w.version)), "retiring in place")
	assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_app", w.tenant), `DELETE FROM library_item_version WHERE id = $1`, w.version)), "cr_app holds no delete privilege on it")

	assert.Equal(t, "CR002", sqlState(execErr(admin(t), `DELETE FROM library_item_version WHERE id = $1`, w.version)),
		"the trigger refuses a delete by any other role, a superuser included")

	del := beginDeletion(t, w.tenant)
	exec(t, del, `DELETE FROM library_item_version WHERE id = $1`, w.version)
	assert.Zero(t, count(t, del, `SELECT count(*) FROM library_item_version WHERE id = $1`, w.version))
}

func TestTheDeletionRoleDeletesATenantInTheOrderOfTheLLD(t *testing.T) {
	w, other := seed(t, newID()), seed(t, newID())
	commitAs(t, "cr_app", w.tenant, func(tx pgx.Tx) {
		exec(t, tx, `INSERT INTO outbox_events (id, event_type, payload, tenant_id) VALUES ($1, 'CompanyClientChanged', '{}', $2)`, newID(), w.tenant.String())
	})
	commitAs(t, "cr_app", other.tenant, func(tx pgx.Tx) {
		exec(t, tx, `INSERT INTO outbox_events (id, event_type, payload, tenant_id) VALUES ($1, 'CompanyClientChanged', '{}', $2)`, newID(), other.tenant.String())
	})

	tx := beginDeletion(t, w.tenant)
	for _, table := range []string{"library_item_version", "library_item", "contact_lookup", "vendor_trade", "client", "vendor", "trade", "idempotency_key"} {
		exec(t, tx, "DELETE FROM "+table)
		assert.Zero(t, count(t, tx, "SELECT count(*) FROM "+table), table)
	}
	exec(t, tx, `DELETE FROM outbox_events WHERE tenant_id = $1 AND published_at IS NULL`, w.tenant.String())
	exec(t, tx, `DELETE FROM outbox_dead_letters WHERE tenant_id = $1`, w.tenant.String())
	require.NoError(t, tx.Commit(context.Background()))

	assert.Equal(t, 1, count(t, begin(t, "cr_app", other.tenant), `SELECT count(*) FROM client`), "another tenant's rows stay")
	var remaining int
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM outbox_events WHERE tenant_id = $1`, other.tenant.String()).Scan(&remaining))
	assert.Equal(t, 1, remaining)
}

func TestTheDeletionRoleUpdatesOnlyTheScheduleOfAnOutboxEvent(t *testing.T) {
	w := seed(t, newID())

	rows, err := admin(t).Query(context.Background(), `SELECT a.attrelid::regclass::text || '.' || a.attname FROM pg_attribute a
		WHERE a.attrelid IN ('outbox_events'::regclass, 'outbox_dead_letters'::regclass) AND a.attnum > 0 AND NOT a.attisdropped
		  AND has_column_privilege('cr_tenant_delete', a.attrelid, a.attnum, 'UPDATE')`)
	require.NoError(t, err)
	columns, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)

	assert.Equal(t, []string{"outbox_events.scheduled_at"}, columns)
	assert.NoError(t, tryExec(beginDeletion(t, w.tenant), `UPDATE outbox_events SET scheduled_at = scheduled_at WHERE false`))
	assert.Equal(t, "42501", sqlState(tryExec(beginDeletion(t, w.tenant), `UPDATE outbox_events SET published_at = now() WHERE false`)))
}

func TestTheDeletionRoleIsLimited(t *testing.T) {
	w := seed(t, newID())

	tx := beginDeletion(t, w.tenant)
	assert.Equal(t, "42501", sqlState(tryExec(tx, `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'X', 'owner')`, newID(), w.tenant)), "it inserts nothing")
	tx = beginDeletion(t, w.tenant)
	assert.Equal(t, "42501", sqlState(tryExec(tx, `UPDATE client SET name = 'X'`)), "it updates nothing")
	tx = beginDeletion(t, w.tenant)
	assert.Equal(t, "42501", sqlState(tryExec(tx, `SELECT * FROM tenant_closure`)), "it does not touch the closure")
	tx = beginDeletion(t, w.tenant)
	assert.Equal(t, "42501", sqlState(tryExec(tx, `DELETE FROM pending_audit_entries`)), "the audit entries are not its to delete")

	other := seed(t, newID())
	tx = beginDeletion(t, w.tenant)
	tag, err := tx.Exec(context.Background(), `DELETE FROM client WHERE id = $1`, other.client)
	require.NoError(t, err)
	assert.Zero(t, tag.RowsAffected(), "another tenant's rows are invisible to it")

	assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_app", w.tenant), `DELETE FROM client WHERE id = $1`, w.client)),
		"cr_app does not inherit the deletion privileges")
}

func TestAWriteOfAClosedTenantAnswersCR001(t *testing.T) {
	w := seed(t, newID())
	commitAs(t, "cr_app", w.tenant, func(tx pgx.Tx) { exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, w.tenant) })

	statements := map[string]string{
		"client insert":      `INSERT INTO client (id, tenant_id, name, kind) VALUES (gen_random_uuid(), $1, 'N', 'owner')`,
		"client update":      `UPDATE client SET name = 'N' WHERE tenant_id = $1`,
		"vendor insert":      `INSERT INTO vendor (id, tenant_id, name) VALUES (gen_random_uuid(), $1, 'N')`,
		"vendor update":      `UPDATE vendor SET name = 'N' WHERE tenant_id = $1`,
		"trade insert":       `INSERT INTO trade (id, tenant_id, name) VALUES (gen_random_uuid(), $1, 'N')`,
		"trade update":       `UPDATE trade SET name = 'N' WHERE tenant_id = $1`,
		"vendor_trade":       `UPDATE vendor_trade SET trade_id = trade_id WHERE tenant_id = $1`,
		"contact_lookup":     `UPDATE contact_lookup SET email_hmac = 'v1:z' WHERE tenant_id = $1`,
		"library_item":       `UPDATE library_item SET updated_at = now() WHERE tenant_id = $1`,
		"idempotency insert": `INSERT INTO idempotency_key (tenant_id, idempotency_key, fingerprint, response_status, expires_at) VALUES ($1, 'closed-key-1', 'f', 200, now())`,
		"idempotency update": `UPDATE idempotency_key SET fingerprint = 'g' WHERE tenant_id = $1`,
		"version insert": `INSERT INTO library_item_version (id, tenant_id, item_id, version_no, title, valid_until, recorded_by_subject_id)
			SELECT gen_random_uuid(), $1, id, 2, 'T', current_date, gen_random_uuid() FROM library_item WHERE tenant_id = $1`,
	}
	for name, sql := range statements {
		err := tryExec(begin(t, "cr_app", w.tenant), sql, w.tenant)
		assert.Equal(t, "CR001", sqlState(err), name)
	}

	other := newID()
	exec(t, begin(t, "cr_app", other), `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'Fine', 'owner')`, newID(), other)
	assert.Equal(t, 1, count(t, begin(t, "cr_app", w.tenant), `SELECT count(*) FROM tenant_closure`), "the closure row stays and is read")
}

// advisoryWaiters counts backends waiting for the tenant's advisory lock.
func advisoryWaiters(t *testing.T, tenant uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, admin(t).QueryRow(context.Background(), `
		SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
		  AND ((classid::bigint << 32) | objid::bigint) = tenant_lock_key($1)`, tenant).Scan(&n))
	return n
}

func waitForAdvisoryWaiter(t *testing.T, tenant uuid.UUID) {
	t.Helper()
	poll(t, "a backend waiting for the tenant's advisory lock", func() bool { return advisoryWaiters(t, tenant) > 0 })
}

func TestAClosureWaitsForAWriteAlreadyRunning(t *testing.T) {
	tenant := newID()
	write := begin(t, "cr_app", tenant)
	exec(t, write, `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'Running', 'owner')`, newID(), tenant)

	deletion := begin(t, "cr_app", tenant)
	exec(t, deletion, `SET LOCAL lock_timeout = '300ms'`)
	err := tryExec(deletion, `SELECT pg_advisory_xact_lock(tenant_lock_key($1))`, tenant)
	assert.Equal(t, "55P03", sqlState(err), "the exclusive lock is refused while the write holds it shared")

	require.NoError(t, write.Commit(context.Background()))
	deletion = begin(t, "cr_app", tenant)
	exec(t, deletion, `SELECT pg_advisory_xact_lock(tenant_lock_key($1))`, tenant)
	exec(t, deletion, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, tenant)
	require.NoError(t, deletion.Commit(context.Background()))
	assert.Equal(t, 1, count(t, begin(t, "cr_app", tenant), `SELECT count(*) FROM client`), "the write that ended first is kept for the deletion to delete")
}

func TestAWriteThatMeetsAClosureInProgressWaitsThenIsRefused(t *testing.T) {
	tenant := newID()
	deletion := begin(t, "cr_app", tenant)
	exec(t, deletion, `SELECT pg_advisory_xact_lock(tenant_lock_key($1))`, tenant)
	exec(t, deletion, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, tenant)

	write := begin(t, "cr_app", tenant)
	var wg sync.WaitGroup
	var writeErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		writeErr = tryExec(write, `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'Late', 'owner')`, newID(), tenant)
	}()
	waitForAdvisoryWaiter(t, tenant)
	require.NoError(t, deletion.Commit(context.Background()))
	wg.Wait()

	assert.Equal(t, "CR001", sqlState(writeErr), "the write waited for the lock, then found the closure")
}

func TestClaimFunctionsReturnTenantsAndKeysOnly(t *testing.T) {
	a, b := newID(), newID()
	for _, tenant := range []uuid.UUID{a, b} {
		commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
			exec(t, tx, `INSERT INTO idempotency_key (tenant_id, idempotency_key, fingerprint, response_status, expires_at)
				VALUES ($1::uuid, 'expired-' || $1::text, 'f', 200, now() - interval '1 hour'), ($1::uuid, 'fresh-' || $1::text, 'f', 200, now() + interval '1 hour')`, tenant)
		})
	}
	job := connect(t, "cr_job")
	rows, err := job.Query(context.Background(), `SELECT * FROM claim_expired_idempotency_keys(100000)`)
	require.NoError(t, err)
	fields := rows.FieldDescriptions()
	require.Len(t, fields, 2)
	assert.Equal(t, []string{"tenant_id", "idempotency_key"}, []string{fields[0].Name, fields[1].Name})
	got := map[uuid.UUID][]string{}
	for rows.Next() {
		var tenant uuid.UUID
		var key string
		require.NoError(t, rows.Scan(&tenant, &key))
		got[tenant] = append(got[tenant], key)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"expired-" + a.String()}, got[a], "only the expired key of each tenant, across tenants")
	assert.Equal(t, []string{"expired-" + b.String()}, got[b])

	assert.Equal(t, "42501", sqlState(execErr(connect(t, "cr_app"), `SELECT * FROM claim_expired_idempotency_keys(1)`)), "cr_app cannot claim")
	assert.Equal(t, "42501", sqlState(execErr(connect(t, "cr_relay"), `SELECT * FROM claim_hash_key_versions(NULL, 1)`)))

	roles := []string{"cr_app", "cr_job", "cr_relay", "cr_audit_drainer", "cr_operator", "cr_tenant_delete"}
	for function, grantee := range map[string]string{
		"claim_expired_idempotency_keys(int)": "cr_job",
		"claim_hash_key_versions(uuid, int)":  "cr_job",
		"claim_tenants(uuid, int)":            "cr_app",
	} {
		var definer bool
		var owner string
		var config []string
		var public bool
		require.NoError(t, admin(t).QueryRow(context.Background(), `
			SELECT p.prosecdef, pg_get_userbyid(p.proowner), p.proconfig,
			  EXISTS (SELECT 1 FROM aclexplode(COALESCE(p.proacl, acldefault('f', p.proowner))) a WHERE a.grantee = 0)
			FROM pg_proc p WHERE p.oid = $1::regprocedure`, function).Scan(&definer, &owner, &config, &public), function)
		assert.True(t, definer, "%s runs SECURITY DEFINER", function)
		assert.Equal(t, "cr_system", owner, function)
		assert.Equal(t, []string{"search_path=public, pg_temp"}, config, function)
		assert.False(t, public, "%s is revoked from PUBLIC", function)
		for _, role := range roles {
			var may bool
			require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT has_function_privilege($1, $2::regprocedure, 'EXECUTE')`, role, function).Scan(&may))
			assert.Equal(t, role == grantee, may, "%s executes %s", role, function)
		}
	}
}

func TestTheMigrationSeedsOneRestoreEpochThatStaysSingleAndPositive(t *testing.T) {
	ctx := context.Background()
	dsn := newDatabase(t)
	require.NoError(t, postgres.Migrate(ctx, dsn, migrations.FS, nopLog{}))
	conn, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()

	var rows, id, epoch int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) OVER (), id, restore_epoch FROM service_state`).Scan(&rows, &id, &epoch))
	assert.Equal(t, []int{1, 1, 1}, []int{rows, id, epoch})

	assert.Equal(t, "23505", sqlState(execErr(conn, `INSERT INTO service_state (id) VALUES (1)`)), "a second row")
	assert.Equal(t, "23514", sqlState(execErr(conn, `INSERT INTO service_state (id) VALUES (2)`)), "an id other than 1")
	for _, value := range []int{0, -1} {
		assert.Equal(t, "23514", sqlState(execErr(conn, `UPDATE service_state SET restore_epoch = $1`, value)), "restore_epoch %d", value)
	}
}

func TestAClosedTenantsExpiredKeyIsStillDeleted(t *testing.T) {
	tenant := newID()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		exec(t, tx, `INSERT INTO idempotency_key (tenant_id, idempotency_key, fingerprint, response_status, expires_at)
			VALUES ($1, 'expired-key-1', 'f', 200, now() - interval '1 hour')`, tenant)
	})
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) { exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, tenant) })

	assert.Equal(t, "CR001", sqlState(tryExec(begin(t, "cr_app", tenant), `UPDATE idempotency_key SET fingerprint = 'g' WHERE idempotency_key = 'expired-key-1'`)))
	for role, tx := range map[string]pgx.Tx{"cr_job": begin(t, "cr_job", tenant), "cr_tenant_delete": beginDeletion(t, tenant)} {
		tag, err := tx.Exec(context.Background(), `DELETE FROM idempotency_key WHERE idempotency_key = 'expired-key-1'`)
		require.NoError(t, err, role)
		assert.EqualValues(t, 1, tag.RowsAffected(), role)
		require.NoError(t, tx.Rollback(context.Background()))
	}
}

func TestLibraryItemVersionColumnLimits(t *testing.T) {
	tenant, item := newID(), newID()
	commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
		exec(t, tx, `INSERT INTO library_item (id, tenant_id, kind, owning_department_id) VALUES ($1, $2, 'certificate', gen_random_uuid())`, item, tenant)
	})
	insert := func(number int, title, documents int) error {
		return tryExec(begin(t, "cr_app", tenant), `INSERT INTO library_item_version (id, tenant_id, item_id, version_no, title, valid_until, recorded_by_subject_id, document_version_ids)
			SELECT $1, $2, $3, $4, repeat('t', $5), current_date, gen_random_uuid(), ARRAY(SELECT gen_random_uuid() FROM generate_series(1, $6))`,
			newID(), tenant, item, number, title, documents)
	}

	// The version trigger runs before the CHECK constraints, and reads 0 as a number already taken.
	assert.Equal(t, "23505", sqlState(insert(0, 1, 0)), "version 0")
	assert.Equal(t, "23514", sqlState(insert(1, 0, 0)), "an empty title")
	assert.Equal(t, "23514", sqlState(insert(1, 301, 0)), "a title of 301 characters")
	assert.Equal(t, "23514", sqlState(insert(1, 1, 21)), "21 documents")
	assert.NoError(t, insert(1, 300, 20), "300 characters and 20 documents")
}

func execErr(c *pgx.Conn, sql string, args ...any) error {
	_, err := c.Exec(context.Background(), sql, args...)
	return err
}

func TestHashKeyVersionClaimListsTenantsWithTheirVersionsAndSkipsClosedOnes(t *testing.T) {
	open, closed, empty := newID(), newID(), newID()
	for _, tenant := range []uuid.UUID{open, closed} {
		client := newID()
		commitAs(t, "cr_app", tenant, func(tx pgx.Tx) {
			exec(t, tx, `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'C', 'owner')`, client, tenant)
			exec(t, tx, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, client_id) VALUES ($1, 'v2:a', 'client', $2), ($1, 'v10:b', 'client', $2), ($1, 'v2:c', 'client', $2)`, tenant, client)
		})
	}
	commitAs(t, "cr_app", closed, func(tx pgx.Tx) { exec(t, tx, `INSERT INTO tenant_closure (tenant_id) VALUES ($1)`, closed) })

	job := connect(t, "cr_job")
	rows, err := job.Query(context.Background(), `SELECT tenant_id, key_versions FROM claim_hash_key_versions(NULL, 100000)`)
	require.NoError(t, err)
	got := map[uuid.UUID][]string{}
	var order []uuid.UUID
	for rows.Next() {
		var tenant uuid.UUID
		var versions []string
		require.NoError(t, rows.Scan(&tenant, &versions))
		got[tenant] = versions
		order = append(order, tenant)
	}
	require.NoError(t, rows.Err())

	assert.Equal(t, []string{"v10", "v2"}, got[open], "each key version once")
	assert.NotContains(t, got, closed, "a closed tenant is left out")
	assert.NotContains(t, got, empty)
	assert.IsIncreasing(t, tenantStrings(order), "ordered by tenant id so the next page can continue")

	page, err := job.Query(context.Background(), `SELECT tenant_id FROM claim_hash_key_versions($1, 100000)`, open)
	require.NoError(t, err)
	for page.Next() {
		var tenant uuid.UUID
		require.NoError(t, page.Scan(&tenant))
		assert.Greater(t, tenant.String(), open.String(), "a page after a tenant starts beyond it")
	}
	require.NoError(t, page.Err())
}

func tenantStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

func TestRolePrivileges(t *testing.T) {
	w := seed(t, newID())
	ctx := context.Background()

	t.Run("the relay reaches the outbox tables only", func(t *testing.T) {
		relay := connect(t, "cr_relay")
		assert.NoError(t, execErr(relay, `SELECT count(*) FROM outbox_events`))
		assert.NoError(t, execErr(relay, `UPDATE outbox_events SET attempts = attempts WHERE false`))
		assert.NoError(t, execErr(relay, `DELETE FROM outbox_dead_letters WHERE false`))
		assert.NoError(t, execErr(relay, `INSERT INTO outbox_dead_letters (id, event_type, payload, attempts, created_at) SELECT id, event_type, payload, attempts, created_at FROM outbox_events WHERE false`))
		for _, table := range []string{"client", "pending_audit_entries", "tenant_closure", "service_state", "idempotency_key"} {
			assert.Equal(t, "42501", sqlState(execErr(connect(t, "cr_relay"), "SELECT 1 FROM "+table)), table)
		}
	})

	t.Run("the audit drainer reads every tenant's entries and nothing else", func(t *testing.T) {
		drainer := connect(t, "cr_audit_drainer")
		var n int
		require.NoError(t, drainer.QueryRow(ctx, `SELECT count(*) FROM pending_audit_entries WHERE tenant_id = $1`, w.tenant).Scan(&n))
		assert.Equal(t, 1, n)
		second := seed(t, newID())
		require.NoError(t, drainer.QueryRow(ctx, `SELECT count(*) FROM pending_audit_entries WHERE tenant_id = ANY($1)`, []uuid.UUID{w.tenant, second.tenant}).Scan(&n))
		assert.Equal(t, 2, n, "with no tenant setting it reads every tenant's entries")
		assert.NoError(t, execErr(drainer, `UPDATE pending_audit_entries SET attempts = attempts + 1 WHERE tenant_id = $1`, w.tenant))
		assert.NoError(t, execErr(drainer, `DELETE FROM pending_audit_entries WHERE tenant_id = $1`, uuid.New()))
		assert.Equal(t, "42501", sqlState(execErr(connect(t, "cr_audit_drainer"), `SELECT 1 FROM client`)))
		assert.Equal(t, "42501", sqlState(execErr(connect(t, "cr_audit_drainer"), `SELECT 1 FROM outbox_events`)))
	})

	t.Run("the application enqueues and cannot read events or other roles' tables", func(t *testing.T) {
		app := begin(t, "cr_app", w.tenant)
		exec(t, app, `INSERT INTO outbox_events (id, event_type, payload, tenant_id) VALUES ($1, 'E', '{}', $2)`, newID(), w.tenant.String())
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_app", w.tenant), `SELECT payload FROM outbox_events`)), "the payload is not readable")
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_app", w.tenant), `UPDATE service_state SET restore_epoch = 9`)))
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_app", w.tenant), `UPDATE tenant_closure SET closed_at = now()`)))
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_app", w.tenant), `DELETE FROM tenant_closure`)))
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_app", w.tenant), `DELETE FROM client`)))
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_app", w.tenant), `UPDATE pending_audit_entries SET attempts = 1`)))
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_app", w.tenant), `DELETE FROM pending_audit_entries`)))
		assert.Equal(t, 1, count(t, begin(t, "cr_app", w.tenant), `SELECT restore_epoch FROM service_state`))
	})

	t.Run("the job reads, replaces hashes and locks a record", func(t *testing.T) {
		job := begin(t, "cr_job", w.tenant)
		assert.Equal(t, 1, count(t, job, `SELECT count(*) FROM client`))
		exec(t, job, `SELECT id FROM client WHERE id = $1 FOR UPDATE`, w.client)
		exec(t, job, `UPDATE client SET updated_at = updated_at WHERE id = $1`, w.client)
		exec(t, job, `DELETE FROM contact_lookup WHERE client_id = $1`, w.client)
		exec(t, job, `INSERT INTO contact_lookup (tenant_id, email_hmac, record_kind, client_id) VALUES ($1, 'v2:abc', 'client', $2)`, w.tenant, w.client)
		exec(t, job, `DELETE FROM idempotency_key WHERE false`)
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_job", w.tenant), `UPDATE client SET name = 'Job'`)), "no other column")
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_job", w.tenant), `INSERT INTO client (id, tenant_id, name, kind) VALUES ($1, $2, 'J', 'owner')`, newID(), w.tenant)))
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_job", w.tenant), `DELETE FROM client`)))
		assert.Equal(t, "42501", sqlState(tryExec(begin(t, "cr_job", w.tenant), `SELECT 1 FROM pending_audit_entries`)))
		assert.Zero(t, count(t, begin(t, "cr_job", uuid.Nil), `SELECT count(*) FROM client`), "the job is under row-level security, with no tenant it sees nothing")
	})

	t.Run("the operator changes the restore epoch only", func(t *testing.T) {
		op := connect(t, "cr_operator")
		assert.NoError(t, execErr(op, `UPDATE service_state SET restore_epoch = 1`))
		assert.Equal(t, "42501", sqlState(execErr(connect(t, "cr_operator"), `SELECT 1 FROM client`)))
	})

	t.Run("no login role bypasses row-level security", func(t *testing.T) {
		for _, role := range []string{"cr_app", "cr_relay", "cr_audit_drainer", "cr_job", "cr_operator", "cr_tenant_delete"} {
			var bypass bool
			require.NoError(t, admin(t).QueryRow(ctx, `SELECT rolbypassrls OR rolsuper FROM pg_roles WHERE rolname = $1`, role).Scan(&bypass))
			assert.False(t, bypass, role)
		}
		var login, bypass bool
		require.NoError(t, admin(t).QueryRow(ctx, `SELECT rolcanlogin, rolbypassrls FROM pg_roles WHERE rolname = 'cr_system'`).Scan(&login, &bypass))
		assert.False(t, login)
		assert.True(t, bypass)
		require.NoError(t, admin(t).QueryRow(ctx, `SELECT rolcanlogin FROM pg_roles WHERE rolname = 'cr_tenant_delete'`).Scan(&login))
		assert.False(t, login)
	})

	t.Run("the claim functions belong to the system role", func(t *testing.T) {
		var owner string
		require.NoError(t, admin(t).QueryRow(ctx, `SELECT pg_get_userbyid(proowner) FROM pg_proc WHERE proname = 'claim_expired_idempotency_keys'`).Scan(&owner))
		assert.Equal(t, "cr_system", owner)
	})

}

func TestMigrationsRoundTripWithTheLibraryTablesLeftAlone(t *testing.T) {
	ctx := context.Background()
	dsn := newDatabase(t)
	runner := &migrate.Runner{FS: migrations.FS, DSN: dsn}
	require.NoError(t, postgres.Migrate(ctx, dsn, migrations.FS, nopLog{}))

	conn, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	tables := func() int {
		var n int
		require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('client', 'vendor', 'trade', 'vendor_trade', 'contact_lookup', 'library_item', 'library_item_version', 'idempotency_key', 'tenant_closure', 'service_state')`).Scan(&n))
		return n
	}
	assert.Equal(t, 10, tables())

	require.NoError(t, (&migrate.Runner{FS: migrations.FS, DSN: dsn}).Down(ctx, 1))
	assert.Zero(t, tables())
	var library int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE tablename IN ('outbox_events', 'outbox_dead_letters', 'pending_audit_entries')`).Scan(&library))
	assert.Equal(t, 3, library, "the library tables stay")
	require.NoError(t, runner.Up(ctx), "the up migration runs again over the library tables")
	assert.Equal(t, 10, tables())
}

func TestTheServiceMigrationRefusesToRunBeforeThePlatformMigrations(t *testing.T) {
	dsn := newDatabase(t)

	err := (&migrate.Runner{FS: migrations.FS, DSN: dsn}).Up(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "must run before the service migration")
}
