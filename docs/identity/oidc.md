# MyCloud OIDC access-token validation

MyCloud uses Keycloak as an OpenID Connect identity provider. Authentication is performed by Keycloak; MyCloud owns organization membership, project membership, roles, permissions and resource authorization.

## Required configuration

```dotenv
OIDC_ISSUER_URL=http://127.0.0.1:18081/realms/mycloud
OIDC_AUDIENCE=mycloud-api
OIDC_ALLOWED_CLIENT_IDS=mycloud-web
```

HTTP is allowed only when `APP_ENV=development`. Production requires HTTPS.

## Token validation

The API obtains the JWKS URI from the OIDC discovery document and uses the published public keys. The verifier:

- accepts only RS256;
- validates the signature against the JWKS;
- validates the exact configured issuer;
- requires the configured API audience;
- requires and validates expiration;
- validates `nbf` when present;
- allows a 30-second clock skew;
- requires a non-empty subject;
- requires Keycloak access-token `typ=Bearer`;
- restricts `azp` to configured trusted client IDs.

The encryption key (`use=enc`) in a JWKS is not a signing key and is not used to verify access tokens.

## Identity synchronization

The `GET /api/v1/me` endpoint synchronizes an authenticated identity into `identity.users` using the stable pair `(issuer, subject)`. Email and display name are mutable profile attributes and are not identity keys. Suspended or deleted local identities are rejected. This synchronization does not grant an organization membership or project permission.

## Development versus production

The local Keycloak configuration uses `start-dev` and HTTP for development only. Production must use Keycloak's optimized production mode, HTTPS, trusted certificates, hardened administrator credentials, restricted management interfaces, backup/restore procedures and an appropriately secured database.

The API is a resource server. It does not accept ID tokens as API bearer credentials and does not trust tenant IDs, organization IDs, project IDs or application roles supplied by the browser. Tenant access is resolved from MyCloud's database and authorization layer.
