# OpenAPI

The live OpenAPI 3.0 contract is embedded in the API binary and served at
`GET /openapi.yaml`. The interactive Swagger UI is available at `GET /swagger/`.

The UI loads Swagger UI assets from the public `unpkg.com` CDN. It is intended
for development and environments that allow that CDN; the API contract itself
does not depend on an external service.
