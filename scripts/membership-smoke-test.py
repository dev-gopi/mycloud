#!/usr/bin/env python3
"""Exercise organization membership APIs with a real Keycloak login.

The script changes one member's organization role to billing_admin and back to
member, then suspends and reactivates that member. It never prints OAuth tokens.
Set MYCLOUD_ORGANIZATION_ID and MYCLOUD_MEMBER_EMAIL before running.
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

ISSUER = os.environ.get("OIDC_ISSUER_URL", "http://127.0.0.1:18081/realms/mycloud").rstrip("/")
CLIENT_ID = os.environ.get("OIDC_CLIENT_ID", "mycloud-web")
API_BASE_URL = os.environ.get("MYCLOUD_API_BASE_URL", "http://127.0.0.1:8082/api/v1").rstrip("/")
REDIRECT_URI = os.environ.get("OIDC_MEMBERSHIP_REDIRECT_URI", "http://127.0.0.1:8766/callback")
ORGANIZATION_ID = os.environ.get("MYCLOUD_ORGANIZATION_ID", "").strip()
MEMBER_EMAIL = os.environ.get("MYCLOUD_MEMBER_EMAIL", "").strip().lower()
ADMIN_EMAIL = os.environ.get("MYCLOUD_ADMIN_EMAIL", "").strip().lower()
CALLBACK_TIMEOUT = int(os.environ.get("OIDC_CALLBACK_TIMEOUT_SECONDS", "300"))


def fail(message: str) -> None:
    print(f"ERROR: {message}", file=sys.stderr)
    raise SystemExit(1)


def get_json(url: str) -> dict[str, Any]:
    request = urllib.request.Request(url, headers={"Accept": "application/json"})
    with urllib.request.urlopen(request, timeout=10) as response:
        value = json.loads(response.read())
    if not isinstance(value, dict):
        raise ValueError("expected JSON object")
    return value


def b64url(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode("ascii")


def callback_handler(expected_state: str, result: dict[str, str], received: threading.Event):
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self) -> None:  # noqa: N802 - stdlib callback method
            parsed = urllib.parse.urlsplit(self.path)
            if parsed.path != "/callback":
                self.send_error(404)
                return
            query = urllib.parse.parse_qs(parsed.query, keep_blank_values=True)
            if not hmac.compare_digest(query.get("state", [""])[0], expected_state):
                result["error"] = "OAuth state validation failed"
                self.respond(400, b"State validation failed. Close this tab.")
                received.set()
                return
            oauth_error = query.get("error", [""])[0]
            if oauth_error:
                result["error"] = "Keycloak authorization failed: " + oauth_error
                self.respond(400, b"Authorization failed. Close this tab.")
                received.set()
                return
            code = query.get("code", [""])[0]
            if not code:
                result["error"] = "callback did not contain an authorization code"
                self.respond(400, b"No authorization code received. Close this tab.")
                received.set()
                return
            result["code"] = code
            self.respond(200, b"MyCloud sign-in completed. You may close this tab.")
            received.set()

        def respond(self, status: int, body: bytes) -> None:
            self.send_response(status)
            self.send_header("Content-Type", "text/plain; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, _format: str, *_args: object) -> None:
            return

    return Handler


def main() -> int:
    if not ORGANIZATION_ID or not MEMBER_EMAIL:
        fail("set MYCLOUD_ORGANIZATION_ID and MYCLOUD_MEMBER_EMAIL")
    redirect = urllib.parse.urlsplit(REDIRECT_URI)
    if redirect.scheme != "http" or redirect.hostname != "127.0.0.1" or redirect.port is None:
        fail("OIDC_MEMBERSHIP_REDIRECT_URI must be a loopback http URL with an explicit port")
    if redirect.path != "/callback" or redirect.query or redirect.fragment:
        fail("OIDC_MEMBERSHIP_REDIRECT_URI must end in /callback without query or fragment")

    try:
        discovery = get_json(f"{ISSUER}/.well-known/openid-configuration")
    except Exception as exc:  # noqa: BLE001
        fail(f"unable to load OIDC discovery document: {exc}")
    if discovery.get("issuer") != ISSUER:
        fail("OIDC discovery issuer does not match OIDC_ISSUER_URL")
    authorization_endpoint = discovery.get("authorization_endpoint")
    token_endpoint = discovery.get("token_endpoint")
    if not authorization_endpoint or not token_endpoint:
        fail("OIDC discovery document is missing required endpoints")

    verifier = secrets.token_urlsafe(64)
    challenge = b64url(hashlib.sha256(verifier.encode("ascii")).digest())
    state = secrets.token_urlsafe(32)
    result: dict[str, str] = {}
    received = threading.Event()
    try:
        server = HTTPServer(("127.0.0.1", redirect.port), callback_handler(state, result, received))
    except OSError as exc:
        fail(f"cannot bind OIDC callback listener: {exc}")
    server.timeout = 0.5
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    authorization_url = authorization_endpoint + "?" + urllib.parse.urlencode({
        "client_id": CLIENT_ID,
        "response_type": "code",
        "scope": "openid profile email",
        "redirect_uri": REDIRECT_URI,
        "state": state,
        "code_challenge": challenge,
        "code_challenge_method": "S256",
        "prompt": "login",
    })
    print("Starting organization membership test using Authorization Code + PKCE.")
    print(f"Issuer: {ISSUER}")
    print(f"Organization: {ORGANIZATION_ID}")
    print(f"Target member: {MEMBER_EMAIL}")
    print("The authorization code and tokens will not be printed.")
    if not webbrowser.open(authorization_url):
        print("Open this URL in your browser:\n" + authorization_url)
    try:
        callback_ok = received.wait(CALLBACK_TIMEOUT)
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2)
    if not callback_ok:
        fail("timed out waiting for Keycloak login")
    if "error" in result:
        fail(result["error"])

    form = urllib.parse.urlencode({
        "grant_type": "authorization_code",
        "client_id": CLIENT_ID,
        "redirect_uri": REDIRECT_URI,
        "code": result["code"],
        "code_verifier": verifier,
    }).encode("ascii")
    token_request = urllib.request.Request(
        token_endpoint,
        data=form,
        headers={"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(token_request, timeout=15) as response:
            token_data = json.loads(response.read())
    except urllib.error.HTTPError as exc:
        fail(f"Keycloak token exchange failed with HTTP {exc.code}")
    except Exception as exc:  # noqa: BLE001
        fail(f"Keycloak token exchange failed: {exc}")
    access_token = token_data.get("access_token")
    if not access_token or token_data.get("token_type", "").lower() != "bearer":
        fail("Keycloak did not return a Bearer access token")

    def call_api(method: str, path: str, body: dict[str, Any] | None = None) -> tuple[int, dict[str, Any]]:
        data = None if body is None else json.dumps(body).encode("utf-8")
        headers = {"Authorization": f"Bearer {access_token}", "Accept": "application/json"}
        if data is not None:
            headers["Content-Type"] = "application/json"
        request = urllib.request.Request(API_BASE_URL + path, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(request, timeout=15) as response:
                raw = response.read().decode("utf-8", errors="replace")
                return response.status, json.loads(raw) if raw else {}
        except urllib.error.HTTPError as exc:
            raw = exc.read(4096).decode("utf-8", errors="replace")
            try:
                return exc.code, json.loads(raw)
            except json.JSONDecodeError:
                return exc.code, {"error": raw}

    status, me = call_api("GET", "/me")
    print(f"GET /me: HTTP {status}")
    if status != 200:
        print(json.dumps(me, indent=2))
        return 1
    actor_email = str(me.get("email", "")).strip().lower()
    if ADMIN_EMAIL and actor_email != ADMIN_EMAIL:
        fail("signed-in account does not match MYCLOUD_ADMIN_EMAIL")
    if actor_email == MEMBER_EMAIL:
        fail("sign in as an organization owner/admin, not as the member being managed")
    print(f"Authenticated manager: {actor_email}")

    org_path = f"/organizations/{ORGANIZATION_ID}/members"
    status, page = call_api("GET", org_path + "?page_size=100")
    print(f"GET organization members: HTTP {status}")
    if status != 200:
        print(json.dumps(page, indent=2))
        return 1
    target = next((item for item in page.get("items", []) if str(item.get("email", "")).lower() == MEMBER_EMAIL), None)
    if not target or not target.get("user_id"):
        fail("target member was not found in this organization; check organization ID and member email")
    member_id = target["user_id"]
    print(f"Target member found: {member_id}; current status: {target.get('status')}; roles: {target.get('roles', [])}")
    member_path = f"{org_path}/{member_id}"

    for role in ("billing_admin", "member"):
        status, result = call_api("PATCH", member_path + "/role", {"role_key": role})
        print(f"PATCH member role -> {role}: HTTP {status}")
        if status != 200 or role not in result.get("roles", []):
            print(json.dumps(result, indent=2))
            return 1

    status, result = call_api("POST", member_path + "/suspend")
    print(f"POST suspend member: HTTP {status}")
    if status != 200 or result.get("status") != "suspended":
        print(json.dumps(result, indent=2))
        return 1

    status, result = call_api("POST", member_path + "/reactivate")
    print(f"POST reactivate member: HTTP {status}")
    if status != 200 or result.get("status") != "active":
        print(json.dumps(result, indent=2))
        return 1

    print("Membership smoke test passed: list, role change, suspend and reactivate are working.")
    print("Removal is intentionally not performed by this non-destructive smoke test.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
