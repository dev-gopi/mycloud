#!/usr/bin/env python3
"""Local end-to-end invitation API smoke test using Keycloak Authorization Code + PKCE.

Uses only the Python standard library. Never prints the authorization code or tokens.
Run after the invitation API and encryption key are configured. Use --leave-pending
for Invitation delivery email-delivery testing; the default flow still tests create/list/resend/revoke.
"""

from __future__ import annotations

import base64
import hashlib
import hmac
import json
import os
import secrets
import sys
import threading
import urllib.error
import urllib.parse
import urllib.request
import webbrowser
from http.server import BaseHTTPRequestHandler, HTTPServer
from typing import Any


ISSUER = os.environ.get(
    "OIDC_ISSUER_URL", "http://127.0.0.1:18081/realms/mycloud"
).rstrip("/")
CLIENT_ID = os.environ.get("OIDC_CLIENT_ID", "mycloud-web")
API_BASE_URL = os.environ.get("MYCLOUD_API_BASE_URL", "http://127.0.0.1:8082/api/v1").rstrip("/")
REDIRECT_URI = os.environ.get(
    "OIDC_REDIRECT_URI", "http://127.0.0.1:8765/callback"
)
CALLBACK_TIMEOUT_SECONDS = int(os.environ.get("OIDC_CALLBACK_TIMEOUT_SECONDS", "300"))


def fail(message: str, exit_code: int = 1) -> None:
    print(f"ERROR: {message}", file=sys.stderr)
    raise SystemExit(exit_code)


def get_json(url: str) -> dict[str, Any]:
    request = urllib.request.Request(url, headers={"Accept": "application/json"})
    with urllib.request.urlopen(request, timeout=10) as response:
        data = json.loads(response.read())
    if not isinstance(data, dict):
        raise ValueError("Expected a JSON object")
    return data


def b64url(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode("ascii")


def make_handler(expected_state: str, result: dict[str, str], received: threading.Event):
    class CallbackHandler(BaseHTTPRequestHandler):
        def do_GET(self) -> None:  # noqa: N802 - BaseHTTPRequestHandler API
            parsed = urllib.parse.urlsplit(self.path)
            if parsed.path != "/callback":
                self.send_error(404)
                return

            params = urllib.parse.parse_qs(parsed.query, keep_blank_values=True)
            returned_state = params.get("state", [""])[0]
            if not hmac.compare_digest(returned_state, expected_state):
                result["error"] = "OAuth state validation failed"
                self._respond(400, b"State validation failed. You may close this tab.")
                received.set()
                return

            oauth_error = params.get("error", [""])[0]
            if oauth_error:
                description = params.get("error_description", [""])[0]
                result["error"] = f"Authorization failed: {oauth_error}: {description}"
                self._respond(400, b"Authorization failed. You may close this tab.")
                received.set()
                return

            code = params.get("code", [""])[0]
            if not code:
                result["error"] = "Callback did not contain an authorization code"
                self._respond(400, b"No authorization code received. You may close this tab.")
                received.set()
                return

            result["code"] = code
            self._respond(200, b"MyCloud authorization code received. You may close this tab.")
            received.set()

        def _respond(self, status: int, body: bytes) -> None:
            self.send_response(status)
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, _format: str, *_args: object) -> None:
            # Do not log callback URLs: they contain short-lived authorization codes.
            return

    return CallbackHandler


def main() -> int:
    redirect = urllib.parse.urlsplit(REDIRECT_URI)
    if redirect.scheme != "http" or redirect.hostname != "127.0.0.1":
        fail("For this local-only helper, OIDC_REDIRECT_URI must use http://127.0.0.1")
    if redirect.path != "/callback" or redirect.query or redirect.fragment:
        fail("OIDC_REDIRECT_URI must end in /callback and contain no query or fragment")
    if redirect.port is None:
        fail("OIDC_REDIRECT_URI must include an explicit port")

    try:
        discovery = get_json(f"{ISSUER}/.well-known/openid-configuration")
    except Exception as exc:  # noqa: BLE001 - report network/JSON errors to operator
        fail(f"Unable to load OIDC discovery document: {exc}")

    if discovery.get("issuer") != ISSUER:
        fail(
            "Discovery issuer mismatch: "
            f"configured={ISSUER!r}, discovered={discovery.get('issuer')!r}"
        )
    authorization_endpoint = discovery.get("authorization_endpoint")
    token_endpoint = discovery.get("token_endpoint")
    if not authorization_endpoint or not token_endpoint:
        fail("Discovery document is missing authorization_endpoint or token_endpoint")

    verifier = secrets.token_urlsafe(64)
    challenge = b64url(hashlib.sha256(verifier.encode("ascii")).digest())
    state = secrets.token_urlsafe(32)
    result: dict[str, str] = {}
    received = threading.Event()

    try:
        server = HTTPServer(
            ("127.0.0.1", redirect.port), make_handler(state, result, received)
        )
    except OSError as exc:
        fail(f"Unable to bind local callback listener on 127.0.0.1:{redirect.port}: {exc}")

    server.timeout = 0.5
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()

    auth_params = {
        "client_id": CLIENT_ID,
        "response_type": "code",
        "scope": "openid profile email",
        "redirect_uri": REDIRECT_URI,
        "state": state,
        "code_challenge": challenge,
        "code_challenge_method": "S256",
    }
    authorization_url = f"{authorization_endpoint}?{urllib.parse.urlencode(auth_params)}"

    print("Starting local Authorization Code + PKCE flow.")
    print(f"Issuer:       {ISSUER}")
    print(f"Client ID:    {CLIENT_ID}")
    print(f"API base:     {API_BASE_URL}")
    print("The authorization code and tokens will not be printed.")
    opened = webbrowser.open(authorization_url)
    if not opened:
        print("Open this URL in your browser:\n" + authorization_url)

    try:
        callback_received = received.wait(timeout=CALLBACK_TIMEOUT_SECONDS)
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2)

    if not callback_received:
        fail("Timed out waiting for Keycloak callback")
    if "error" in result:
        fail(result["error"])

    token_form = urllib.parse.urlencode(
        {
            "grant_type": "authorization_code",
            "client_id": CLIENT_ID,
            "redirect_uri": REDIRECT_URI,
            "code": result["code"],
            "code_verifier": verifier,
        }
    ).encode("ascii")
    token_request = urllib.request.Request(
        token_endpoint,
        data=token_form,
        headers={"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"},
        method="POST",
    )

    try:
        with urllib.request.urlopen(token_request, timeout=15) as response:
            token_data = json.loads(response.read())
    except urllib.error.HTTPError as exc:
        details = exc.read(4096).decode("utf-8", errors="replace")
        fail(f"Token exchange failed with HTTP {exc.code}: {details}")
    except Exception as exc:  # noqa: BLE001
        fail(f"Token exchange failed: {exc}")

    access_token = token_data.get("access_token")
    token_type = token_data.get("token_type", "")
    if not access_token or token_type.lower() != "bearer":
        fail("Token response did not contain a Bearer access_token")

    def call_api(method: str, path: str, body: dict[str, Any] | None = None) -> tuple[int, dict[str, Any]]:
        payload = None if body is None else json.dumps(body).encode("utf-8")
        headers = {
            "Authorization": f"Bearer {access_token}",
            "Accept": "application/json",
        }
        if payload is not None:
            headers["Content-Type"] = "application/json"
        request = urllib.request.Request(
            f"{API_BASE_URL}{path}", data=payload, headers=headers, method=method
        )
        try:
            with urllib.request.urlopen(request, timeout=15) as response:
                raw = response.read().decode("utf-8", errors="replace")
                parsed = json.loads(raw) if raw else {}
                return response.status, parsed
        except urllib.error.HTTPError as exc:
            raw = exc.read(4096).decode("utf-8", errors="replace")
            try:
                parsed = json.loads(raw)
            except json.JSONDecodeError:
                parsed = {"body": raw}
            return exc.code, parsed

    print("Checking authenticated identity...")
    status, me = call_api("GET", "/me")
    print(f"GET /me: HTTP {status}")
    if status != 200:
        print(json.dumps(me, indent=2))
        return 1
    print(json.dumps(me, indent=2))

    suffix = secrets.token_hex(4)
    organization_slug = f"smoke-org-{suffix}"

    print("Creating a development organization...")
    status, organization = call_api(
        "POST",
        "/organizations",
        {"name": f"MyCloud Smoke Organization {suffix}", "slug": organization_slug},
    )
    print(f"POST /organizations: HTTP {status}")
    if status != 201 or not organization.get("id"):
        print(json.dumps(organization, indent=2))
        return 1
    organization_id = organization["id"]
    print(f"Created organization ID: {organization_id}")

    status, organization_page = call_api("GET", "/organizations?page_size=20")
    print(f"GET /organizations: HTTP {status}")
    if status != 200 or not any(item.get("id") == organization_id for item in organization_page.get("items", [])):
        print(json.dumps(organization_page, indent=2))
        return 1

    invitee_email = os.environ.get("MYCLOUD_INVITEE_EMAIL", f"invitee-{suffix}@example.test")
    print("Creating an organization invitation...")
    status, created_result = call_api(
        "POST",
        f"/organizations/{organization_id}/invitations",
        {"email": invitee_email, "role_key": "member"},
    )
    print(f"POST /organizations/{{id}}/invitations: HTTP {status}")
    invitation = created_result.get("invitation", {})
    if status != 201 or not invitation.get("id") or created_result.get("delivery_status") != "queued":
        print(json.dumps(created_result, indent=2))
        return 1
    invitation_id = invitation["id"]
    if "token" in created_result or "ciphertext" in created_result:
        print("ERROR: API response unexpectedly exposed invitation secret material")
        return 1
    print(f"Created invitation ID: {invitation_id}; delivery status: queued")

    status, invitation_page = call_api("GET", f"/organizations/{organization_id}/invitations?page_size=20")
    print(f"GET /organizations/{{id}}/invitations: HTTP {status}")
    if status != 200 or not any(item.get("id") == invitation_id for item in invitation_page.get("items", [])):
        print(json.dumps(invitation_page, indent=2))
        return 1

    if "--leave-pending" in sys.argv[1:]:
        print("Invitation delivery test setup passed; invitation remains pending.")
        print(f"Organization ID: {organization_id}")
        print(f"Invitation ID:   {invitation_id}")
        print(f"Recipient:       {invitee_email}")
        print("Start the outbox worker and inspect the message in Mailpit.")
        return 0

    print("Resending invitation (rotates the token and queues another encrypted outbox event)...")
    status, resend_result = call_api("POST", f"/organizations/{organization_id}/invitations/{invitation_id}/resend")
    print(f"POST /invitations/{{id}}/resend: HTTP {status}")
    if status != 200 or resend_result.get("invitation", {}).get("id") != invitation_id or resend_result.get("delivery_status") != "queued":
        print(json.dumps(resend_result, indent=2))
        return 1

    print("Revoking invitation...")
    status, revoked = call_api("DELETE", f"/organizations/{organization_id}/invitations/{invitation_id}")
    print(f"DELETE /invitations/{{id}}: HTTP {status}")
    if status != 200 or revoked.get("id") != invitation_id or revoked.get("status") != "revoked":
        print(json.dumps(revoked, indent=2))
        return 1

    print("Invitation smoke test passed: create, list, resend and revoke are working.")
    print("Two encrypted outbox events should exist for this invitation; no email is sent in this implementation.")
    print("The smoke test intentionally leaves its organization and invitation history in the development database.")
    return 0

if __name__ == "__main__":
    raise SystemExit(main())
