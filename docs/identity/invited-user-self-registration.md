# Invited-user self-registration (local Keycloak development)

## Why the earlier test required an administrator-created user

Invitation delivery implemented authenticated invitation acceptance. Its acceptance API requires a valid MyCloud identity with a verified email address, because the service must bind the one-time invitation to the person who controls the invited mailbox. The earlier smoke test therefore used a pre-created Keycloak user as a test fixture.

That was a development shortcut, not the intended customer onboarding model. MyCloud should not ask an organization administrator to create another person's password or manually provision a Keycloak user. The intended flow is:

1. An organization owner/admin invites an email address.
2. The recipient opens the invitation email.
3. If they already have a MyCloud identity, they sign in.
4. If they do not have an identity, they select **Register** on the Keycloak sign-in page and create their own account.
5. Keycloak sends an email-verification message.
6. The recipient verifies the same email address that received the invitation. With Keycloak self-registration and realm-level Verify email enabled, the default registration flow asks the user to set a password after email verification.
7. The recipient signs in, and MyCloud synchronizes the OIDC identity on the first authenticated API call.
8. The recipient submits the invitation token; MyCloud verifies the token and verified-email match, then atomically creates membership and assigns the invited role.

A registered identity alone grants no organization membership. The invitation token and verified-email check remain the authority for joining the organization.

## Start Keycloak and Mailpit together

From the repository root:

```bash
make identity-mail-up
```

This starts the `keycloak` and `mailpit` Compose services on the same private Compose network. Open:

- Keycloak admin console: <http://127.0.0.1:18081>
- Mailpit inbox: <http://127.0.0.1:8025>

## Enable self-registration in the `mycloud` realm

In the Keycloak Admin Console:

1. Select realm `mycloud` (not `master`).
2. Open **Realm settings → Login**.
3. Enable **User registration**.
4. Enable **Verify email**.
5. Enable **Login with email**.
6. Keep duplicate emails disabled.
7. Save.

The exact labels can vary slightly with Keycloak console versions. Keycloak documents this as the realm's User registration switch. When self-registration and Verify email are both enabled, the default flow verifies the email first and then lets the user set a password; enabling Forget password is also recommended so an incomplete registration can be recovered. See the [Keycloak 26.8 Server Administration Guide](https://www.keycloak.org/docs/26.8.0/server_admin/) for the current behavior.

## Configure Keycloak verification email to Mailpit

In **Realm settings → Email**, configure the local SMTP capture service:

| Setting | Local development value |
|---|---|
| From | `no-reply@mycloud.local` |
| Host | `mailpit` |
| Port | `1025` |
| Authentication | Off |
| SSL | Off |
| StartTLS | Off |

Use the hostname `mailpit`, not `127.0.0.1`, because Keycloak connects to Mailpit container-to-container over the Compose network. Save and use Keycloak's **Test connection** action. Then inspect the verification message at <http://127.0.0.1:8025>.

This plaintext SMTP configuration is only for local development on the private Compose network. Production must use an approved mail provider with authenticated TLS, verified sender domains, SPF, DKIM, DMARC, bounce handling and abuse controls.

## Browser client redirect configuration

For the browser console, add this callback to **Clients → mycloud-web → Valid redirect URIs**:

```text
http://127.0.0.1:8080/auth/callback
```

Add this to **Web origins**:

```text
http://127.0.0.1:8080
```

The older CLI smoke tests still use their own callbacks on ports `8765` and `8766`; keep those entries too when you use those scripts.

## Test a recipient who does not yet exist in Keycloak

Use a fresh test email address that is not already a Keycloak user.

1. Sign in to MyCloud as an organization owner/admin.
2. Create an invitation addressed to the fresh email, leaving it pending. The existing helper can do this:

   ```bash
   MYCLOUD_INVITEE_EMAIL=new-user@example.test \
     python3 scripts/invitation-smoke-test.py --leave-pending
   ```

3. Start the outbox worker in another terminal:

   ```bash
   make run-outbox-worker
   ```

4. Open Mailpit, read the invitation email, and copy the token value from the URL fragment after `#token=`. Do not paste the full link into logs or chat.
5. Start the acceptance helper:

   ```bash
   MYCLOUD_INVITEE_EMAIL=new-user@example.test \
     python3 scripts/invitation-acceptance-smoke-test.py
   ```

7. When the Keycloak login page appears, select **Register**. Create the account using exactly `new-user@example.test`. With Verify email enabled, Keycloak's default flow sends a verification email before allowing the user to set their password and complete sign-in.
8. Open the Keycloak verification email in Mailpit and complete verification. Follow the prompts to set the account password, then finish sign-in if Keycloak asks.
9. The callback helper exchanges the authorization code and posts the invitation token to MyCloud. The verified-email comparison must succeed before membership is created.

The CLI helper can still be used for integration testing. In normal browser use, the embedded MyCloud Console reads the invitation token from the URL fragment, removes it from browser history, authenticates the invitee through Keycloak, and submits the token to the acceptance API. The user account is self-registered; the organization owner does not create an invitee password or provision the invitee in the Keycloak Admin Console.

## Security notes

- Self-registration creates an identity, not an organization membership or project permission.
- The API accepts only a Keycloak access token intended for `mycloud-api` and checks issuer, signature, expiry and audience.
- The invitation acceptance transaction verifies the invitation token hash, invitation state, expiry, active organization and exact normalized email match before creating membership.
- Users must not be able to join by supplying an email address in the request body; MyCloud uses the verified email claim from the authenticated identity.
- Open registration can attract spam accounts. Before public launch, add Keycloak brute-force protection, abuse/risk controls, registration rate limits, email deliverability controls and appropriate CAPTCHA or invitation-gated registration policy.
- If MyCloud later chooses invitation-gated account creation, build it as an explicit onboarding workflow. Do not create a password for an invitee or silently provision a usable Keycloak account through an administrator service account.

## Current scope boundary

The embedded MyCloud Console implements the local browser sign-in/registration and invitation acceptance flow. It uses Authorization Code with PKCE (S256), validates the returned ID token using Keycloak's published signing keys, keeps the short-lived access token in tab-scoped session storage, and does not store a refresh token. This is a local development console; review deployment origins, HTTPS, token/session policy, abuse controls and operational security before exposing it publicly.
