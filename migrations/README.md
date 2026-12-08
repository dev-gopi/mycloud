# Database migrations

Goose migrations are append-only schema/evolution history. The established database baseline includes migration `00019` (custom IAM policies); do not edit an already-applied migration to change behavior. Add a new numbered migration and review its owner-role guard, RLS/FORCE RLS policies, indexes, constraints, function `search_path`, grants/revokes and rollback implications.

Run `make migrate-status`, `make migrate-up`, the full project integration/RLS tests and `scripts/transfer-db-ownership.sh` after schema changes. Never use `docker compose down -v` or `make clean-dev` unless local database destruction is explicitly intended.


Migration `00018_audit_root_iam.sql` adds the organization audit-read permission and read-only `security_auditor` role, extends append-only audit actions and target nullability for account-level events, and updates tenant RLS for authorized audit reads plus verified invitation-acceptance writes. The migration deliberately retains the expanded audit action constraint and nullable target column on rollback because immutable events may already depend on them.

- `00020_provisioning_operation_history.sql` adds immutable customer-visible queue/attempt events for asynchronous provisioning operations, with tenant RLS and a safe cleanup retry history. Existing jobs receive a baseline snapshot; pre-existing worker attempts cannot be reconstructed.
