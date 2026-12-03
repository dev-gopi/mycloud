# MyCloud Phase 1.4.5 test setup correction

This patch changes only `internal/app/api/authorization_middleware_test.go`.

The test called `requireOrganizationPermission` directly, without running the request through a Chi router. Because `chi.URLParam` reads the route context, the middleware saw an empty organizationID and correctly returned HTTP 400 before it could test the missing-authorizer behavior. The test now supplies a Chi route context with a valid UUID, so it reaches the intended branch and expects HTTP 503 when the authorizer is not configured.

No production middleware behavior or database schema is changed.

Apply from the repository root:

```bash
unzip -o ~/Downloads/mycloud-phase1.4.5-test-fix.zip -d .
gofmt -w internal/app/api/authorization_middleware_test.go
make test
make vet
go test -race ./...
make test-integration
```
