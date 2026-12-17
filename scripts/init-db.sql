-- Local development bootstrap of the company_records database (LLD §6.1).
--
-- Runs once, as the compose superuser (POSTGRES_USER=postgres), when the postgres volume is first created. The
-- superuser is the local migration role. It creates the service's login roles with local development passwords; the
-- migration creates the same roles when absent (without passwords) and grants their privileges:
--
--   cr_app            API request handlers                    NOBYPASSRLS
--   cr_relay          outbox relay and the outbox prune job   NOBYPASSRLS
--   cr_audit_drainer  audit delivery                          NOBYPASSRLS
--   cr_job            CronJobs                                NOBYPASSRLS
--   cr_operator       the restore runbook                     NOBYPASSRLS
--
-- No role is a superuser: a superuser bypasses row-level security, so a pool connected as one would never exercise the
-- tenant policies, and the service refuses to start when a pool's role is not the one it expects (LLD §6.1 item 4).
-- The passwords match scripts/pgbouncer/userlist.txt and scripts/dev-secrets.sh.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_app') THEN
    CREATE ROLE cr_app LOGIN PASSWORD 'devpassword' NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_relay') THEN
    CREATE ROLE cr_relay LOGIN PASSWORD 'devpassword' NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_audit_drainer') THEN
    CREATE ROLE cr_audit_drainer LOGIN PASSWORD 'devpassword' NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_job') THEN
    CREATE ROLE cr_job LOGIN PASSWORD 'devpassword' NOSUPERUSER NOBYPASSRLS;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cr_operator') THEN
    CREATE ROLE cr_operator LOGIN PASSWORD 'devpassword' NOSUPERUSER NOBYPASSRLS;
  END IF;
END
$$;

GRANT CONNECT ON DATABASE company_records TO cr_app, cr_relay, cr_audit_drainer, cr_job, cr_operator;
GRANT USAGE ON SCHEMA public TO cr_app, cr_relay, cr_audit_drainer, cr_job, cr_operator;
