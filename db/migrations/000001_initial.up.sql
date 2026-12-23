-- Company Records Service schema (LLD §3), roles and grants (LLD §6.1) and claim functions (LLD §7.1).
-- The platform-events and platform-audit migrations run first: this file adds the tenant policies and grants of
-- their tables.

CREATE TYPE library_kind AS ENUM (
  'cv', 'certificate', 'financial_statement', 'project_sheet', 'policy', 'standing_qualification', 'approved_answer'
);

CREATE TABLE service_state (
  id            smallint    PRIMARY KEY CHECK (id = 1),
  restore_epoch int         NOT NULL DEFAULT 1 CHECK (restore_epoch > 0),
  updated_at    timestamptz NOT NULL DEFAULT now()
);
INSERT INTO service_state (id) VALUES (1);

CREATE TABLE client (
  id              uuid        PRIMARY KEY,
  tenant_id       uuid        NOT NULL,
  name            text        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 200),
  kind            text        NOT NULL CHECK (kind IN ('owner', 'consultant')),
  sector          text        CHECK (char_length(sector) BETWEEN 1 AND 64),
  region          text        CHECK (char_length(region) BETWEEN 1 AND 64),
  portal_url      text        CHECK (char_length(portal_url) <= 2048 AND portal_url LIKE 'https://%'),
  packaging_rules jsonb,
  archived_at     timestamptz,
  protected       text,
  record_version  bigint      NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, id)
);
CREATE UNIQUE INDEX client_name_uq ON client (tenant_id, lower(name));
CREATE INDEX client_name_prefix_idx ON client (tenant_id, lower(name) text_pattern_ops, id);

CREATE TABLE vendor (
  id                            uuid        PRIMARY KEY,
  tenant_id                     uuid        NOT NULL,
  name                          text        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 200),
  erp_reference                 text        CHECK (char_length(erp_reference) <= 100),
  client_approvals              jsonb       NOT NULL DEFAULT '{}',
  prequalified_until            date,
  prequalification_document_ids uuid[]      NOT NULL DEFAULT '{}' CHECK (cardinality(prequalification_document_ids) <= 20),
  archived_at                   timestamptz,
  protected                     text,
  record_version                bigint      NOT NULL DEFAULT 1,
  created_at                    timestamptz NOT NULL DEFAULT now(),
  updated_at                    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, id)
);
CREATE UNIQUE INDEX vendor_name_uq ON vendor (tenant_id, lower(name));
CREATE INDEX vendor_name_prefix_idx ON vendor (tenant_id, lower(name) text_pattern_ops, id);
CREATE INDEX vendor_archived_at_idx ON vendor (tenant_id, archived_at);

CREATE TABLE trade (
  id             uuid        PRIMARY KEY,
  tenant_id      uuid        NOT NULL,
  name           text        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
  retired_at     timestamptz,
  record_version bigint      NOT NULL DEFAULT 1,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, id)
);
CREATE UNIQUE INDEX trade_name_uq ON trade (tenant_id, lower(name));

CREATE TABLE vendor_trade (
  tenant_id uuid NOT NULL,
  vendor_id uuid NOT NULL,
  trade_id  uuid NOT NULL,
  PRIMARY KEY (tenant_id, vendor_id, trade_id),
  FOREIGN KEY (tenant_id, vendor_id) REFERENCES vendor (tenant_id, id) ON DELETE CASCADE,
  FOREIGN KEY (tenant_id, trade_id) REFERENCES trade (tenant_id, id) ON DELETE RESTRICT
);
CREATE INDEX vendor_trade_trade_idx ON vendor_trade (tenant_id, trade_id, vendor_id);

-- email_hmac is the key version, a colon and the digest (LLD §2.3); the re-hash claim reads the version from it.
CREATE TABLE contact_lookup (
  tenant_id   uuid NOT NULL,
  email_hmac  text NOT NULL CHECK (email_hmac ~ '^v[0-9]+:.+$'),
  record_kind text NOT NULL CHECK (record_kind IN ('client', 'vendor')),
  client_id   uuid,
  vendor_id   uuid,
  CHECK ((record_kind = 'client') = (client_id IS NOT NULL) AND (record_kind = 'vendor') = (vendor_id IS NOT NULL)),
  FOREIGN KEY (tenant_id, client_id) REFERENCES client (tenant_id, id) ON DELETE CASCADE,
  FOREIGN KEY (tenant_id, vendor_id) REFERENCES vendor (tenant_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX contact_lookup_uq ON contact_lookup (tenant_id, email_hmac, record_kind, COALESCE(client_id, vendor_id));

CREATE TABLE library_item (
  id                        uuid         PRIMARY KEY,
  tenant_id                 uuid         NOT NULL,
  kind                      library_kind NOT NULL,
  owning_department_id      uuid         NOT NULL,
  client_id                 uuid,
  source_content_version_id uuid,
  source_tender_id          uuid,
  current_version_no        int          NOT NULL DEFAULT 0,
  retired                   boolean      NOT NULL DEFAULT false,
  current_expires_on        date,
  created_at                timestamptz  NOT NULL DEFAULT now(),
  updated_at                timestamptz  NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, id),
  UNIQUE (tenant_id, source_content_version_id),
  CHECK (client_id IS NULL OR kind = 'standing_qualification'),
  CHECK ((source_content_version_id IS NULL) = (source_tender_id IS NULL)),
  CHECK (source_content_version_id IS NULL OR kind = 'approved_answer'),
  FOREIGN KEY (tenant_id, client_id) REFERENCES client (tenant_id, id) ON DELETE RESTRICT
);
CREATE INDEX library_item_department_kind_idx ON library_item (tenant_id, owning_department_id, kind);
CREATE INDEX library_item_expiry_idx ON library_item (tenant_id, owning_department_id, current_expires_on) WHERE NOT retired;

CREATE TABLE library_item_version (
  id                     uuid        PRIMARY KEY,
  tenant_id              uuid        NOT NULL,
  item_id                uuid        NOT NULL,
  version_no             int         NOT NULL CHECK (version_no > 0),
  title                  text        NOT NULL CHECK (char_length(title) BETWEEN 1 AND 300),
  valid_until            date,
  review_by              date,
  document_version_ids   uuid[]      NOT NULL DEFAULT '{}' CHECK (cardinality(document_version_ids) <= 20),
  retired                boolean     NOT NULL DEFAULT false,
  recorded_by_subject_id uuid        NOT NULL,
  protected              text,
  created_at             timestamptz NOT NULL DEFAULT now(),
  UNIQUE (item_id, version_no),
  CHECK (num_nonnulls(valid_until, review_by) = 1),
  FOREIGN KEY (tenant_id, item_id) REFERENCES library_item (tenant_id, id) ON DELETE RESTRICT
);

CREATE TABLE idempotency_key (
  tenant_id       uuid        NOT NULL,
  idempotency_key text        NOT NULL CHECK (char_length(idempotency_key) BETWEEN 8 AND 128),
  fingerprint     text        NOT NULL,
  response_status smallint,
  result_id       uuid,
  lease_until     timestamptz,
  expires_at      timestamptz NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, idempotency_key),
  CHECK (response_status IS NOT NULL OR lease_until IS NOT NULL)
);
CREATE INDEX idempotency_key_expires_at_idx ON idempotency_key (expires_at);

CREATE TABLE tenant_closure (
  tenant_id uuid        PRIMARY KEY,
  closed_at timestamptz NOT NULL DEFAULT now()
);

-- Triggers (LLD §3.5, §3.6, §3.10).

-- The key of the advisory lock a write holds shared and the deletion route holds exclusively.
CREATE FUNCTION tenant_lock_key(p_tenant uuid) RETURNS bigint LANGUAGE sql IMMUTABLE AS $$
  SELECT hashtextextended('company-records:tenant:' || p_tenant::text, 0)
$$;

-- The lock is taken before the closure row is read, so a closure that commits first is seen and one that waits for
-- the lock starts after the write ends. CR001 is the state the service answers with 409 TENANT_CLOSED.
CREATE FUNCTION refuse_closed_tenant() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pg_advisory_xact_lock_shared(tenant_lock_key(NEW.tenant_id));
  IF EXISTS (SELECT 1 FROM tenant_closure WHERE tenant_id = NEW.tenant_id) THEN
    RAISE EXCEPTION 'tenant % is closed', NEW.tenant_id USING ERRCODE = 'CR001';
  END IF;
  RETURN NEW;
END $$;

CREATE TRIGGER client_closed BEFORE INSERT OR UPDATE ON client FOR EACH ROW EXECUTE FUNCTION refuse_closed_tenant();
CREATE TRIGGER vendor_closed BEFORE INSERT OR UPDATE ON vendor FOR EACH ROW EXECUTE FUNCTION refuse_closed_tenant();
CREATE TRIGGER trade_closed BEFORE INSERT OR UPDATE ON trade FOR EACH ROW EXECUTE FUNCTION refuse_closed_tenant();
CREATE TRIGGER vendor_trade_closed BEFORE INSERT OR UPDATE ON vendor_trade FOR EACH ROW EXECUTE FUNCTION refuse_closed_tenant();
CREATE TRIGGER contact_lookup_closed BEFORE INSERT OR UPDATE ON contact_lookup FOR EACH ROW EXECUTE FUNCTION refuse_closed_tenant();
CREATE TRIGGER library_item_closed BEFORE INSERT OR UPDATE ON library_item FOR EACH ROW EXECUTE FUNCTION refuse_closed_tenant();
CREATE TRIGGER library_item_version_closed BEFORE INSERT OR UPDATE ON library_item_version FOR EACH ROW EXECUTE FUNCTION refuse_closed_tenant();
CREATE TRIGGER idempotency_key_closed BEFORE INSERT OR UPDATE ON idempotency_key FOR EACH ROW EXECUTE FUNCTION refuse_closed_tenant();

-- An item's kind, department, client and source never change (LLD §3.5).
CREATE FUNCTION library_item_fixed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.kind IS DISTINCT FROM OLD.kind OR NEW.owning_department_id IS DISTINCT FROM OLD.owning_department_id
     OR NEW.client_id IS DISTINCT FROM OLD.client_id
     OR NEW.source_content_version_id IS DISTINCT FROM OLD.source_content_version_id
     OR NEW.source_tender_id IS DISTINCT FROM OLD.source_tender_id THEN
    RAISE EXCEPTION 'a library item keeps its kind, department, client and source' USING ERRCODE = 'CR002';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER library_item_fixed BEFORE UPDATE ON library_item FOR EACH ROW EXECUTE FUNCTION library_item_fixed();

-- A version is the next number of its item and moves the item's current fields (LLD §3.6). A number at or below the
-- current one is a duplicate (23505, answered as a conflict); a number beyond the next breaks the sequence (23514).
CREATE FUNCTION library_item_version_insert() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE item library_item%ROWTYPE;
BEGIN
  SELECT * INTO item FROM library_item WHERE tenant_id = NEW.tenant_id AND id = NEW.item_id FOR UPDATE;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'library item % does not exist', NEW.item_id USING ERRCODE = '23503';
  END IF;
  IF NEW.version_no <= item.current_version_no THEN
    RAISE EXCEPTION 'version % of item % exists', NEW.version_no, NEW.item_id USING ERRCODE = '23505';
  END IF;
  IF NEW.version_no <> item.current_version_no + 1 THEN
    RAISE EXCEPTION 'version % does not follow version %', NEW.version_no, item.current_version_no USING ERRCODE = '23514';
  END IF;
  IF NEW.version_no = 1 AND NEW.retired THEN
    RAISE EXCEPTION 'the first version is not retired' USING ERRCODE = '23514';
  END IF;
  IF item.retired AND NEW.retired THEN
    RAISE EXCEPTION 'a retired item accepts only a version that returns it' USING ERRCODE = '23514';
  END IF;
  UPDATE library_item
     SET current_version_no = NEW.version_no, retired = NEW.retired,
         current_expires_on = COALESCE(NEW.valid_until, NEW.review_by), updated_at = now()
   WHERE tenant_id = NEW.tenant_id AND id = NEW.item_id;
  RETURN NEW;
END $$;
CREATE TRIGGER library_item_version_insert BEFORE INSERT ON library_item_version FOR EACH ROW EXECUTE FUNCTION library_item_version_insert();

-- A version is never updated, and only the tenant deletion role deletes one (LLD §3.6).
CREATE FUNCTION library_item_version_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' AND current_user = 'cr_tenant_delete' THEN
    RETURN OLD;
  END IF;
  RAISE EXCEPTION 'a library item version is immutable' USING ERRCODE = 'CR002';
END $$;
CREATE TRIGGER library_item_version_immutable BEFORE UPDATE OR DELETE ON library_item_version FOR EACH ROW EXECUTE FUNCTION library_item_version_immutable();

-- Row-level security (LLD §6.1 item 2): enabled and forced on every tenant table.
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['client', 'vendor', 'trade', 'vendor_trade', 'contact_lookup', 'library_item',
                           'library_item_version', 'idempotency_key', 'tenant_closure']
  LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format($p$CREATE POLICY tenant_isolation ON %I
      USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
      WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)$p$, t);
  END LOOP;
END $$;

-- Roles are cluster-wide, so each is created only when absent.
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_app') THEN CREATE ROLE cr_app NOSUPERUSER NOBYPASSRLS LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_relay') THEN CREATE ROLE cr_relay NOSUPERUSER NOBYPASSRLS LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_audit_drainer') THEN CREATE ROLE cr_audit_drainer NOSUPERUSER NOBYPASSRLS LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_job') THEN CREATE ROLE cr_job NOSUPERUSER NOBYPASSRLS LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_operator') THEN CREATE ROLE cr_operator NOSUPERUSER NOBYPASSRLS LOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_system') THEN CREATE ROLE cr_system NOSUPERUSER BYPASSRLS NOLOGIN; END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_tenant_delete') THEN CREATE ROLE cr_tenant_delete NOSUPERUSER NOBYPASSRLS NOLOGIN; END IF;
END $$;

-- The API reaches the deletion role only through SET LOCAL ROLE. Where the platform's role setup made the roles it also
-- made this membership, and the migration role may not grant it again (LLD §6.1).
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_auth_members WHERE roleid = 'cr_tenant_delete'::regrole AND member = 'cr_app'::regrole) THEN
    GRANT cr_tenant_delete TO cr_app WITH INHERIT FALSE, SET TRUE;
  END IF;
END $$;

GRANT USAGE ON SCHEMA public TO cr_app, cr_relay, cr_audit_drainer, cr_job, cr_operator, cr_system, cr_tenant_delete;
GRANT EXECUTE ON FUNCTION tenant_lock_key(uuid) TO cr_app, cr_job, cr_tenant_delete;

GRANT SELECT, INSERT, UPDATE ON client, vendor, trade, vendor_trade, contact_lookup, library_item, library_item_version, idempotency_key TO cr_app;
GRANT DELETE ON contact_lookup, vendor_trade, idempotency_key TO cr_app;
GRANT SELECT, INSERT ON tenant_closure TO cr_app;
GRANT SELECT ON service_state TO cr_app, cr_job;
GRANT UPDATE ON service_state TO cr_operator;

GRANT SELECT ON client, vendor, trade, vendor_trade, contact_lookup, library_item, library_item_version, idempotency_key, tenant_closure TO cr_job;
GRANT INSERT, DELETE ON contact_lookup TO cr_job;
GRANT UPDATE (updated_at) ON client, vendor TO cr_job;
GRANT DELETE ON idempotency_key TO cr_job;

GRANT SELECT, DELETE ON client, vendor, trade, vendor_trade, contact_lookup, library_item, library_item_version, idempotency_key TO cr_tenant_delete;

-- The claim functions read across tenants as their owner and return tenant ids and keys only (LLD §7.1).
GRANT SELECT ON contact_lookup, idempotency_key, tenant_closure, client, vendor, trade, library_item TO cr_system;

CREATE FUNCTION claim_expired_idempotency_keys(p_limit int) RETURNS TABLE (tenant_id uuid, idempotency_key text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT k.tenant_id, k.idempotency_key FROM idempotency_key k WHERE k.expires_at < now() ORDER BY k.expires_at LIMIT p_limit
$$;

-- Each tenant after p_after that still has hashes, with the key versions its hashes carry. A closed tenant is left out.
CREATE FUNCTION claim_hash_key_versions(p_after uuid, p_limit int) RETURNS TABLE (tenant_id uuid, key_versions text[])
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT c.tenant_id, array_agg(DISTINCT split_part(c.email_hmac, ':', 1) ORDER BY split_part(c.email_hmac, ':', 1))
  FROM contact_lookup c
  WHERE (p_after IS NULL OR c.tenant_id > p_after)
    AND NOT EXISTS (SELECT 1 FROM tenant_closure z WHERE z.tenant_id = c.tenant_id)
  GROUP BY c.tenant_id ORDER BY c.tenant_id LIMIT p_limit
$$;

-- Each tenant after p_after that holds a record or a closure row, closed tenants included. The restore repair checks
-- every one of them (LLD §9.1 step 4).
CREATE FUNCTION claim_tenants(p_after uuid, p_limit int) RETURNS TABLE (tenant_id uuid)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = public, pg_temp AS $$
  SELECT t.tenant_id FROM (
    SELECT c.tenant_id FROM client c UNION SELECT v.tenant_id FROM vendor v UNION SELECT r.tenant_id FROM trade r
    UNION SELECT i.tenant_id FROM library_item i UNION SELECT z.tenant_id FROM tenant_closure z
  ) t
  WHERE p_after IS NULL OR t.tenant_id > p_after
  ORDER BY t.tenant_id LIMIT p_limit
$$;

REVOKE EXECUTE ON FUNCTION claim_expired_idempotency_keys(int), claim_hash_key_versions(uuid, int), claim_tenants(uuid, int) FROM PUBLIC;
-- Granted while the migration role still owns the functions.
GRANT EXECUTE ON FUNCTION claim_expired_idempotency_keys(int), claim_hash_key_versions(uuid, int) TO cr_job;
GRANT EXECUTE ON FUNCTION claim_tenants(uuid, int) TO cr_app;
-- A new owner needs CREATE on the schema, unless the migration role is a superuser; cr_system holds it only for this.
GRANT CREATE ON SCHEMA public TO cr_system;
ALTER FUNCTION claim_expired_idempotency_keys(int) OWNER TO cr_system;
ALTER FUNCTION claim_hash_key_versions(uuid, int) OWNER TO cr_system;
ALTER FUNCTION claim_tenants(uuid, int) OWNER TO cr_system;
REVOKE CREATE ON SCHEMA public FROM cr_system;

-- The library tables: the platform migrations ran first (LLD §3.7). cr_app enqueues into the outbox; the library's
-- insert also names ordering_key and published_at of existing rows, so those two columns are readable and nothing else.
-- The relay also moves an event to the dead-letter table.
DO $$
BEGIN
  IF to_regclass('outbox_events') IS NULL OR to_regclass('outbox_dead_letters') IS NULL OR to_regclass('pending_audit_entries') IS NULL THEN
    RAISE EXCEPTION 'the platform-events and platform-audit migrations must run before the service migration';
  END IF;
END $$;

GRANT INSERT ON outbox_events, outbox_dead_letters TO cr_app;
GRANT SELECT (ordering_key, published_at) ON outbox_events TO cr_app;
GRANT SELECT, UPDATE, DELETE ON outbox_events, outbox_dead_letters TO cr_relay;
GRANT INSERT ON outbox_dead_letters TO cr_relay;
GRANT SELECT, DELETE ON outbox_events, outbox_dead_letters TO cr_tenant_delete;
-- The library's purge of one tenant locks its unpublished rows and promotes the next of each ordering key.
GRANT UPDATE (scheduled_at) ON outbox_events TO cr_tenant_delete;

ALTER TABLE pending_audit_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE pending_audit_entries FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON pending_audit_entries
  USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
  WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);
CREATE POLICY audit_drainer_all ON pending_audit_entries FOR ALL TO cr_audit_drainer USING (true) WITH CHECK (true);
GRANT SELECT, INSERT ON pending_audit_entries TO cr_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON pending_audit_entries TO cr_audit_drainer;
