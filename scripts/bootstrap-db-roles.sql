\set ON_ERROR_STOP on

-- Read passwords from the environment passed to psql.
\getenv quota_worker_password MYCLOUD_QUOTA_WORKER_DB_PASSWORD
\getenv worker_password MYCLOUD_WORKER_DB_PASSWORD
\getenv migrator_password MYCLOUD_MIGRATOR_DB_PASSWORD

-- 1. Database owner: no direct login.
SELECT
    'CREATE ROLE mycloud_owner
     NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION NOBYPASSRLS'
WHERE NOT EXISTS (
    SELECT 1 FROM pg_roles WHERE rolname = 'mycloud_owner'
)
\gexec

ALTER ROLE mycloud_owner
    NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB
    NOCREATEROLE NOREPLICATION NOBYPASSRLS;


-- 2. Restricted security helper role.
SELECT
    'CREATE ROLE mycloud_rls
     NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION BYPASSRLS'
WHERE NOT EXISTS (
    SELECT 1 FROM pg_roles WHERE rolname = 'mycloud_rls'
)
\gexec

ALTER ROLE mycloud_rls
    NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB
    NOCREATEROLE NOREPLICATION BYPASSRLS;


-- 3. Dedicated migration login.
SELECT format(
    'CREATE ROLE mycloud_migrator
     LOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION NOBYPASSRLS
     PASSWORD %L',
    :'migrator_password'
)
WHERE NOT EXISTS (
    SELECT 1 FROM pg_roles WHERE rolname = 'mycloud_migrator'
)
\gexec

SELECT format(
    'ALTER ROLE mycloud_migrator
     LOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION NOBYPASSRLS
     PASSWORD %L',
    :'migrator_password'
)
\gexec


-- 4. Dedicated worker login.
SELECT format(
    'CREATE ROLE mycloud_worker
     LOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION NOBYPASSRLS
     PASSWORD %L',
    :'worker_password'
)
WHERE NOT EXISTS (
    SELECT 1 FROM pg_roles WHERE rolname = 'mycloud_worker'
)
\gexec

SELECT format(
    'ALTER ROLE mycloud_worker
     LOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION NOBYPASSRLS
     PASSWORD %L',
    :'worker_password'
)
\gexec


SELECT format(
    'CREATE ROLE mycloud_quota_worker
     LOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION NOBYPASSRLS
     PASSWORD %L',
    :'quota_worker_password'
)
WHERE NOT EXISTS (
    SELECT 1 FROM pg_roles WHERE rolname = 'mycloud_quota_worker'
)
\gexec

SELECT format(
    'ALTER ROLE mycloud_quota_worker
     LOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION NOBYPASSRLS
     PASSWORD %L',
    :'quota_worker_password'
)
\gexec

-- 5. Explicit role switching without automatic inheritance.
GRANT mycloud_owner TO mycloud_migrator
    WITH INHERIT FALSE, SET TRUE;

-- GRANT mycloud_rls TO mycloud_owner
--     WITH INHERIT FALSE, SET TRUE;

-- The RLS helper is reserved for SECURITY DEFINER function ownership.
-- The database owner must never be able to assume this role.
REVOKE mycloud_rls FROM mycloud_owner;


-- 6. Database connection permissions.
GRANT CONNECT ON DATABASE mycloud
    TO mycloud_app, mycloud_worker, mycloud_quota_worker, mycloud_migrator;

-- Goose creates its version table before it can apply the first migration.
-- The migration URL switches to this non-login role, so grant its schema
-- access during bootstrap rather than only after migrations have completed.
GRANT USAGE, CREATE ON SCHEMA public TO mycloud_owner;


-- 7. Verify role definitions.
SELECT
    rolname,
    rolcanlogin,
    rolsuper,
    rolcreaterole,
    rolcreatedb,
    rolbypassrls
FROM pg_roles
WHERE rolname IN (
    'mycloud_app',
    'mycloud_owner',
    'mycloud_rls',
    'mycloud_migrator',
    'mycloud_worker',
    'mycloud_quota_worker'
)
ORDER BY rolname;


-- 8. Verify memberships.
SELECT
    parent.rolname AS granted_role,
    member.rolname AS member_role,
    m.inherit_option,
    m.set_option
FROM pg_auth_members m
JOIN pg_roles parent ON parent.oid = m.roleid
JOIN pg_roles member ON member.oid = m.member
WHERE parent.rolname IN ('mycloud_owner', 'mycloud_rls')
ORDER BY parent.rolname, member.rolname;
