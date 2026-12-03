# Phase 1.4.6 quick start

```bash
cd ~/workspace/mycloud
unzip -o ~/Downloads/mycloud-phase1.4.6-rls.zip -d .
make tidy
make fmt
make test
make vet
go test -race ./...
make migrate-status
make migrate-up
make test-integration
```

The new RLS test can be run alone with `make test-rls`. Migration 00008 must be run using the normal `mycloud_app` database role, not a PostgreSQL superuser.
