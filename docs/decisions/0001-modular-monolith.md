# ADR 0001: Modular monolith for the initial control plane

- Status: Accepted for initial development
- Date: 2026-12-03

## Context

The platform has several domains, but the initial team and workload do not justify the operational complexity of a distributed microservice deployment.

## Decision

Build the customer-facing control plane as a Go modular monolith with explicit domain packages. Run long-running workers, scheduler and host agent as separate processes when those capabilities are introduced. Keep infrastructure adapters behind narrow interfaces owned by the domain that uses them.

## Consequences

- Simpler local development, testing and transactional boundaries.
- Clear module boundaries must be enforced through code review and package design.
- Some modules may later be extracted if scaling, security boundaries or independent release requirements justify it.
