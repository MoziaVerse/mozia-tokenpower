-- Run once against each TokenPower PostgreSQL database as an administrator.
-- Pass a secret at runtime with -v monitor_password="...".
-- Never commit the password or a rendered DSN.

\if :{?monitor_password}
\else
\echo 'ERROR: pass -v monitor_password="your_strong_password"'
\quit 1
\endif

SELECT format(
  'CREATE ROLE tokenpower_monitor WITH LOGIN PASSWORD %L CONNECTION LIMIT 5',
  :'monitor_password'
)
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tokenpower_monitor')\gexec

SELECT format(
  'ALTER ROLE tokenpower_monitor WITH LOGIN PASSWORD %L CONNECTION LIMIT 5',
  :'monitor_password'
)\gexec

GRANT pg_monitor TO tokenpower_monitor;
GRANT CONNECT ON DATABASE postgres TO tokenpower_monitor;
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_database WHERE datname = current_database()) THEN
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO tokenpower_monitor', current_database());
  END IF;
END
$$;
