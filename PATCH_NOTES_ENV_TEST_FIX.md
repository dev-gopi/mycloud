# Patch: isolate Go tests from local `.env` configuration

## Problem

The Makefile previously included `.env` at global scope and exported every variable to every target. That made `make test` inherit a developer's local `HTTP_ADDR` (for example `127.0.0.1:8082`), while `TestLoadDefaults` expects the code default `127.0.0.1:8080`.

## Changes

- Removed global `.env` inclusion/export from the Makefile.
- Docker Compose continues to read `.env` automatically.
- `run-api` and migration targets continue to source `.env` explicitly.
- Configuration tests now set all relevant variables explicitly, so the tests are deterministic and independent of a developer's machine.
- Added a test that confirms an explicitly configured `HTTP_ADDR` is respected.

## Apply

From the MyCloud repository root:

```bash
unzip -o mycloud-env-test-fix.zip -d .
make test
make vet
```

No containers or database volumes need to be recreated.
