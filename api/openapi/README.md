# OpenAPI

[`openapi.yaml`](openapi.yaml) is the versioned public REST API contract. It is embedded in the API binary and served at `/openapi.yaml`.


## Resource quotas quota and usage endpoints

The quota API is IAM-gated and returns reservation-backed counters. Reservation lifecycle commands remain an internal Go interface until resource provisioning APIs are implemented.

| Method | Path | Permission |
|---|---|---|
| GET | `/api/v1/organizations/{organizationID}/quotas` | Organization `quotas.read` |
| GET | `/api/v1/organizations/{organizationID}/usage` | Organization `usage.read` or `quotas.manage` |
| PUT | `/api/v1/organizations/{organizationID}/quotas/{resourceKey}` | Organization `quotas.manage` |
| PUT | `/api/v1/organizations/{organizationID}/projects/{projectID}/quotas/{resourceKey}` | Organization `quotas.manage` |
| GET | `/api/v1/organizations/{organizationID}/projects/{projectID}/quotas` | Project `quotas.read` or organization `quotas.manage` |
| GET | `/api/v1/organizations/{organizationID}/projects/{projectID}/usage` | Project `usage.read` or organization `quotas.manage` |

Quota update request body:

```json
{"hard_limit": 32}
```

Resource units are defined by the database `quotas.resource_catalog`. Missing organization limits deliberately block reservations; migration 00011 does not seed default numeric limits.
