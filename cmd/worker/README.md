# Workers

Worker entry points are grouped by responsibility:

- `outbox/` delivers invitation email events.
- `quota-expiry/` expires stale quota reservations.

Run them locally with `make run-outbox-worker` and `make run-quota-expiry-worker`.
