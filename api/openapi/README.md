# OpenAPI contract

`openapi.yaml` is embedded into the API binary by `spec.go` and served at `/openapi.yaml`. It documents the implemented REST contract, including organization/project IAM, custom IAM policy catalogues and attachments, effective-access preview, invitations, membership, organization audit history, quotas, metering, inventory, compute hosts and internal host heartbeats.

When adding or changing a router endpoint, update this contract in the same change. Keep request fields, response envelopes, permission requirements, status codes, and path parameters aligned with the corresponding handler. Quota reservation manager methods used only inside Go are not public REST endpoints.

Run `python3 scripts/check-openapi-routes.py` to verify that every registered API method/path is represented in this contract and that no documented operation is missing from the router. The full local check is `./scripts/project-check.sh`.

The API version root is `/api/v1` (OpenAPI path `/` under the `/api/v1` server URL). `GET /healthz`, `GET /readyz` and `GET /openapi.yaml` are operational endpoints outside the versioned API prefix; their OpenAPI path items override the server URL to `/`.
