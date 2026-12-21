-- The platform migrations own outbox_events, outbox_dead_letters and pending_audit_entries: only the service's policies
-- and grants on them are removed. Roles are cluster-wide and stay.

DROP POLICY IF EXISTS audit_drainer_all ON pending_audit_entries;
DROP POLICY IF EXISTS tenant_isolation ON pending_audit_entries;
ALTER TABLE pending_audit_entries NO FORCE ROW LEVEL SECURITY;
ALTER TABLE pending_audit_entries DISABLE ROW LEVEL SECURITY;
REVOKE ALL ON pending_audit_entries FROM cr_app, cr_audit_drainer;
REVOKE ALL ON outbox_events, outbox_dead_letters FROM cr_app, cr_relay, cr_tenant_delete;

DROP FUNCTION IF EXISTS claim_tenants(uuid, int);
DROP FUNCTION IF EXISTS claim_hash_key_versions(uuid, int);
DROP FUNCTION IF EXISTS claim_expired_idempotency_keys(int);

DROP TABLE IF EXISTS tenant_closure, idempotency_key, library_item_version, library_item, contact_lookup, vendor_trade, trade, vendor, client, service_state;

DROP FUNCTION IF EXISTS library_item_version_immutable();
DROP FUNCTION IF EXISTS library_item_version_insert();
DROP FUNCTION IF EXISTS library_item_fixed();
DROP FUNCTION IF EXISTS refuse_closed_tenant();
DROP FUNCTION IF EXISTS tenant_lock_key(uuid);
DROP TYPE IF EXISTS library_kind;
