#!/usr/bin/env python3
"""Reconcile the local Keycloak public SPA client with the actual console origin.

This is intentionally limited to the local development realm/client. It uses
Keycloak's admin REST API and preserves existing redirect/origin entries.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request
from typing import Any


def request_json(url: str, *, method: str = "GET", headers: dict[str, str] | None = None,
                 data: bytes | None = None) -> Any:
    request = urllib.request.Request(url, data=data, headers=headers or {}, method=method)
    try:
        with urllib.request.urlopen(request, timeout=10) as response:
            body = response.read()
            if not body:
                return None
            return json.loads(body.decode("utf-8"))
    except urllib.error.HTTPError as exc:
        detail = exc.read(2048).decode("utf-8", errors="replace")
        raise RuntimeError(f"Keycloak admin API returned HTTP {exc.code}: {detail}") from exc
    except urllib.error.URLError as exc:
        raise RuntimeError(f"Cannot reach Keycloak admin API: {exc.reason}") from exc


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--origin", required=True, help="Actual MyCloud console origin, e.g. http://127.0.0.1:8082")
    args = parser.parse_args()

    parsed = urllib.parse.urlsplit(args.origin)
    if parsed.scheme not in {"http", "https"} or not parsed.netloc or parsed.path not in {"", "/"} or parsed.query or parsed.fragment:
        parser.error("--origin must be an absolute HTTP(S) origin without path, query or fragment")
    origin = f"{parsed.scheme}://{parsed.netloc}"

    admin_url = os.environ.get("KEYCLOAK_ADMIN_URL", "http://127.0.0.1:18081").rstrip("/")
    realm = os.environ.get("KEYCLOAK_REALM", "mycloud").strip()
    client_id = os.environ.get("OIDC_CLIENT_ID", "mycloud-web").strip()
    username = os.environ.get("KC_BOOTSTRAP_ADMIN_USERNAME", "").strip()
    password = os.environ.get("KC_BOOTSTRAP_ADMIN_PASSWORD", "")
    if not realm or not client_id or not username or not password:
        raise RuntimeError("KEYCLOAK_REALM, OIDC_CLIENT_ID, KC_BOOTSTRAP_ADMIN_USERNAME and KC_BOOTSTRAP_ADMIN_PASSWORD are required")

    token_payload = urllib.parse.urlencode({
        "grant_type": "password",
        "client_id": "admin-cli",
        "username": username,
        "password": password,
    }).encode("utf-8")
    token_response = request_json(
        f"{admin_url}/realms/master/protocol/openid-connect/token",
        method="POST",
        headers={"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"},
        data=token_payload,
    )
    access_token = token_response.get("access_token") if isinstance(token_response, dict) else None
    if not access_token:
        raise RuntimeError("Keycloak did not issue an admin access token")
    headers = {"Authorization": f"Bearer {access_token}", "Accept": "application/json"}

    encoded_realm = urllib.parse.quote(realm, safe="")
    encoded_client = urllib.parse.quote(client_id, safe="")

    # Realm JSON import is first-initialization only. Existing Keycloak volumes
    # therefore keep stale realm settings unless we reconcile them explicitly.
    # Self-registration must remain enabled for the MyCloud Create account
    # action (OIDC prompt=create), and verified email is required for invitation
    # acceptance. Preserve every unrelated realm setting from Keycloak's GET.
    realm_config = request_json(
        f"{admin_url}/admin/realms/{encoded_realm}", headers=headers
    )
    if not isinstance(realm_config, dict):
        raise RuntimeError("Keycloak returned an invalid realm representation")
    required_realm_settings = {
        "registrationAllowed": True,
        "registrationEmailAsUsername": True,
        "loginWithEmailAllowed": True,
        "duplicateEmailsAllowed": False,
        "verifyEmail": True,
        "resetPasswordAllowed": True,
    }
    realm_changes = {
        key: value for key, value in required_realm_settings.items()
        if realm_config.get(key) is not value
    }
    realm_config.update(required_realm_settings)
    if realm_changes:
        request_json(
            f"{admin_url}/admin/realms/{encoded_realm}",
            method="PUT",
            headers={**headers, "Content-Type": "application/json"},
            data=json.dumps(realm_config, separators=(",", ":")).encode("utf-8"),
        )
        print("Keycloak realm registration and verified-email settings reconciled: "
              + ", ".join(sorted(realm_changes)))
    else:
        print("Keycloak realm registration and verified-email settings are already correct.")
    matches = request_json(
        f"{admin_url}/admin/realms/{encoded_realm}/clients?clientId={encoded_client}",
        headers=headers,
    )
    if not isinstance(matches, list) or len(matches) != 1 or not matches[0].get("id"):
        raise RuntimeError(f"Expected exactly one Keycloak client with clientId={client_id!r}")

    internal_id = urllib.parse.quote(str(matches[0]["id"]), safe="")
    client = request_json(
        f"{admin_url}/admin/realms/{encoded_realm}/clients/{internal_id}", headers=headers
    )
    if not isinstance(client, dict):
        raise RuntimeError("Keycloak returned an invalid client representation")
    if client.get("publicClient") is not True or client.get("standardFlowEnabled") is not True:
        raise RuntimeError("mycloud-web must remain a public client with Authorization Code flow enabled")

    callback = f"{origin}/auth/callback"
    redirect_uris = list(client.get("redirectUris") or [])
    web_origins = list(client.get("webOrigins") or [])
    if callback not in redirect_uris:
        redirect_uris.append(callback)
    if origin not in web_origins:
        web_origins.append(origin)

    attributes = dict(client.get("attributes") or {})
    if attributes.get("pkce.code.challenge.method") != "S256":
        raise RuntimeError("mycloud-web must retain PKCE S256; refusing to weaken the client configuration")
    logout_value = str(attributes.get("post.logout.redirect.uris", ""))
    logout_uris = [value for value in logout_value.split("##") if value]
    logout_target = f"{origin}/*"
    if logout_target not in logout_uris:
        logout_uris.append(logout_target)
    attributes["post.logout.redirect.uris"] = "##".join(logout_uris)

    client["redirectUris"] = redirect_uris
    client["webOrigins"] = web_origins
    client["attributes"] = attributes
    request_json(
        f"{admin_url}/admin/realms/{encoded_realm}/clients/{internal_id}",
        method="PUT",
        headers={**headers, "Content-Type": "application/json"},
        data=json.dumps(client, separators=(",", ":")).encode("utf-8"),
    )
    print(f"Keycloak client {client_id} now allows console origin {origin} and callback {callback} (PKCE S256 preserved).")
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except RuntimeError as exc:
        print(f"Keycloak client reconciliation failed: {exc}", file=sys.stderr)
        raise SystemExit(1)
