# MyCloud local browser console

The local AWS-inspired console is embedded in the Go API binary. It is served from the same origin as the REST API, so local browser calls do not require a separate frontend dev server or CORS configuration.

## Start the complete development environment

```bash
./scripts/mycloud-dev.sh up
```

The supervisor creates `.env` if needed, starts PostgreSQL/Redis/RabbitMQ, starts Keycloak and Mailpit, bootstraps least-privilege database roles, applies outstanding migrations and ownership grants, builds the Go entry points, then starts:

- `cmd/api`
- `cmd/worker/outbox`
- `cmd/worker/quota-expiry`
- `cmd/worker/provisioning` only when a provider is enabled (`PROVISIONING_ENABLE_MOCK=true` or `LIBVIRT_AGENT_ENABLED=true`)

The host agent is intentionally opt-in because it runs on a libvirt host with access to the hypervisor, image and volume directories, and its private TLS key. Do not run it in the control-plane container or grant it database credentials. After registering a host and installing its host-specific configuration, either set `MYCLOUD_START_HOST_AGENT=true` to include it in the supervisor's `up` command, run `./scripts/mycloud-dev.sh host-agent`, or use the systemd unit in `deploy/systemd/`. The process must run on the host with the required libvirt/KVM group access and readable TLS material.

Useful commands:

```bash
./scripts/mycloud-dev.sh status
./scripts/mycloud-dev.sh logs
./scripts/mycloud-dev.sh down
```

`down` stops processes and Compose services but does not remove named volumes. Do not use `make clean-dev` unless you intend to permanently delete the local database, Redis and RabbitMQ data.

## URLs

| Service | Local URL |
|---|---|
| MyCloud Console | `http://127.0.0.1:8080/` |
| REST API | `http://127.0.0.1:8080/api/v1` |
| OpenAPI | `http://127.0.0.1:8080/openapi.yaml` |
| Keycloak admin | `http://127.0.0.1:18081/` |
| Mailpit inbox | `http://127.0.0.1:8025/` |

The first-time Keycloak realm import in `deploy/keycloak/realm-mycloud.json` creates the `mycloud` realm, enables email registration and verification, configures Mailpit SMTP, and creates:

- public OIDC client `mycloud-web` with Standard Flow and PKCE S256;
- bearer-only API audience client `mycloud-api`;
- an access-token audience mapper that adds `mycloud-api` to the browser client's access token.

Keycloak imports the realm only when it does not already exist. If you already have a `mycloud` realm in the persisted Keycloak volume, the import does not overwrite it. Update the existing client instead; do not delete a volume just to re-import configuration. Verify `mycloud-web` has the redirect URI `http://127.0.0.1:8080/auth/callback`, Web Origin `http://127.0.0.1:8080`, public client authentication disabled, and PKCE S256. Its access token must have `aud` containing `mycloud-api` and `azp` equal to `mycloud-web` because the API validates both.

The realm's registration setting is enabled for local development. Users register themselves at the identity provider; the browser console uses the Keycloak registration prompt and does not collect or store passwords.

## First end-to-end workflow

1. Open the console and choose **Create account**. Keycloak handles registration and email verification. Inspect the verification message in Mailpit.
2. Sign in. The first authenticated `GET /api/v1/me` synchronizes the Keycloak identity into MyCloud.
3. Create an organization. The creator is atomically added as an active member and receives the organization `owner` role.
4. Create a project in that organization.
5. Open **Quotas & usage** and configure an organization hard limit for `compute.instances` (for example, `10`). New organizations do not receive unlimited default quotas; the resource API correctly rejects provisioning until a limit is configured. The owner can also configure the other catalog limits from this view.
6. Open **Team & IAM** and invite another email with `member`, `admin`, or `billing_admin` role. The invitee must use that email to register/sign in, verify it and accept the one-time invitation link. This is the supported IAM sub-user creation flow; MyCloud does not set a password for another person or create an identity-provider account on their behalf.
7. Open **Compute hosts** to register a host. The enrollment token is returned once. Copy it to the registered host's protected `/etc/mycloud/host-agent.env` file. Do not save it in source control or logs. Configure the host agent to send HTTPS heartbeats to the API.
8. Open **Resources** and launch a compute instance in the selected project. Resource creation is asynchronous; follow its inventory status until it is `active` or `failed`.

## Mock vs real compute

For an end-to-end UI and job-flow demonstration without allocating a VM, set this in `.env`:

```dotenv
PROVISIONING_ENABLE_MOCK=true
```

Then restart the development stack with `./scripts/mycloud-dev.sh down` followed by `./scripts/mycloud-dev.sh up`. Mock provisioning creates simulated provider resources; it does not create a guest VM.

For real KVM/libvirt provisioning, keep the mock provider disabled, configure the worker mTLS files and `LIBVIRT_AGENT_ENABLED=true`, deploy the host agent on the hypervisor, register the host in the console and wait for an `online` heartbeat. Set `LIBVIRT_DYNAMIC_PLACEMENT_ENABLED=true` only after the first host reports capacity. Keep the static Phase 2.0 endpoint configured while older resources still need delete fallback.

The launcher deliberately skips the provisioning worker when no provider is configured; this avoids starting a worker that would immediately exit with `no_provisioning_provider_adapters_registered`. It builds all five Go entry points (`api`, `outbox`, `quota-expiry`, `provisioning`, and `host-agent`). By default it starts the API and the two always-on workers; it starts provisioning only when a provider is enabled, and starts the privileged host agent only when `MYCLOUD_START_HOST_AGENT=true` is explicitly set.

## Browser security notes

- Authorization Code + PKCE (S256) is used; no client secret is shipped to the browser.
- The ID token signature, issuer, audience, expiry and nonce are checked against the Keycloak realm's published signing keys.
- The short-lived access token is kept in tab-scoped `sessionStorage`; no refresh token is stored and no persistent `localStorage` token is used.
- Invitation tokens are read from the email URL fragment, immediately removed from browser history, kept only in the current tab, and POSTed in the authenticated request body.
- The invitation acceptance API still requires the authenticated identity's verified email to match the invited address.
- The console is a local development experience. To let another machine use the invite URL, change `PUBLIC_APP_URL` to a reachable HTTPS origin and add that origin and its `/auth/callback` redirect URI to the Keycloak client. The default `127.0.0.1` URL is only for a browser running on the same development machine. Use HTTPS, production identity configuration, hardened Keycloak registration/rate limits, protected secrets, and a deployment-specific security review before exposing it publicly.
