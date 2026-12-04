# MyCloud Phase 1.5 — Resource quotas and usage foundation

This phase adds migration `00011` and the Go `internal/modules/quotas` module. It implements organization/project quota limits, a resource catalogue, allocated/reserved counters, idempotent atomic multi-resource reservations, commit/release/expiry operations, and IAM-gated quota/usage read and limit-management APIs.

No default quotas are assigned; administrators must configure organization limits before any reservation is accepted. Reservation lifecycle writes are performed only by reviewed database functions; the API cannot directly update usage or reservation tables.

This is reservation-backed usage accounting, not live infrastructure metering. VM, volume, network provisioning, measured consumption and the production scheduler/expiry worker remain later milestones.
