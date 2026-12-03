#!/usr/bin/env python3
"""Exercise MyCloud's scope-aware RBAC with separate owner and member logins.

The script uses the Python standard library and Authorization Code + PKCE.
It does not print authorization codes or tokens. Run after migration 00007,
with the API running and a project owned by MYCLOUD_ORGANIZATION_ID.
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
API_BASE = os.environ.get("MYCLOUD_API_BASE_URL", "http://127.0.0.1:8082/api/v1").rstrip("/")
REDIRECT_URI = os.environ.get("OIDC_IAM_REDIRECT_URI", "http://127.0.0.1:8767/callback")
ORG_ID = os.environ.get("MYCLOUD_ORGANIZATION_ID", "").strip()
PROJECT_ID = os.environ.get("MYCLOUD_PROJECT_ID", "").strip()
OWNER_EMAIL = os.environ.get("MYCLOUD_OWNER_EMAIL", "").strip().lower()
MEMBER_EMAIL = os.environ.get("MYCLOUD_MEMBER_EMAIL", "").strip().lower()
TIMEOUT = int(os.environ.get("OIDC_CALLBACK_TIMEOUT_SECONDS", "300"))


def fail(message: str) -> None:
    print(f"ERROR: {message}", file=sys.stderr)
    raise SystemExit(1)


def fetch_json(url: str) -> dict[str, Any]:
    request = urllib.request.Request(url, headers={"Accept": "application/json"})
    with urllib.request.urlopen(request, timeout=10) as response:
        value = json.loads(response.read())
    if not isinstance(value, dict):
        raise ValueError("expected a JSON object")
    return value


def b64url(raw: bytes) -> str:
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode("ascii")


def callback_handler(state: str, result: dict[str, str], event: threading.Event):
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self) -> None:  # noqa: N802
            parsed = urllib.parse.urlsplit(self.path)
            query = urllib.parse.parse_qs(parsed.query, keep_blank_values=True)
            if parsed.path != "/callback":
                self.respond(404, b"Not found")
                return
            if not hmac.compare_digest(query.get("state", [""])[0], state):
                result["error"] = "OAuth state validation failed"
                self.respond(400, b"State validation failed. Close this tab.")
                event.set()
                return
            oauth_error = query.get("error", [""])[0]
            if oauth_error:
                result["error"] = "Keycloak authorization failed: " + oauth_error
                self.respond(400, b"Authorization failed. Close this tab.")
                event.set()
                return
            code = query.get("code", [""])[0]
            if not code:
                result["error"] = "callback did not include an authorization code"
                self.respond(400, b"No authorization code. Close this tab.")
                event.set()
                return
            result["code"] = code
            self.respond(200, b"MyCloud sign-in completed. You may close this tab.")
            event.set()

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


def login(discovery: dict[str, Any], label: str) -> str:
    verifier = secrets.token_urlsafe(64)
    challenge = b64url(hashlib.sha256(verifier.encode("ascii")).digest())
    state = secrets.token_urlsafe(32)
    result: dict[str, str] = {}
    received = threading.Event()
    redirect = urllib.parse.urlsplit(REDIRECT_URI)
    server = HTTPServer(("127.0.0.1", redirect.port), callback_handler(state, result, received))
    server.timeout = 0.5
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    authorization_url = discovery["authorization_endpoint"] + "?" + urllib.parse.urlencode({
        "client_id": CLIENT_ID,
        "response_type": "code",
        "scope": "openid profile email",
        "redirect_uri": REDIRECT_URI,
        "state": state,
        "code_challenge": challenge,
        "code_challenge_method": "S256",
        "prompt": "login",
    })
    print(f"Sign in as {label}. The authorization code and tokens will not be printed.")
    if not webbrowser.open(authorization_url):
        print("Open this URL in your browser:\n" + authorization_url)
    try:
        if not received.wait(TIMEOUT):
            fail("timed out waiting for Keycloak callback")
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2)
    if "error" in result:
        fail(result["error"])
    token_form = urllib.parse.urlencode({
        "grant_type": "authorization_code",
        "client_id": CLIENT_ID,
        "redirect_uri": REDIRECT_URI,
        "code": result["code"],
        "code_verifier": verifier,
    }).encode("ascii")
    request = urllib.request.Request(
        discovery["token_endpoint"], data=token_form,
        headers={"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(request, timeout=15) as response:
            token_data = json.loads(response.read())
    except urllib.error.HTTPError as exc:
        fail(f"Keycloak token exchange failed with HTTP {exc.code}")
    token = token_data.get("access_token")
    if not token or token_data.get("token_type", "").lower() != "bearer":
        fail("Keycloak did not return a Bearer access token")
    return token


def call_api(token: str, method: str, path: str) -> tuple[int, dict[str, Any]]:
    request = urllib.request.Request(
        API_BASE + path,
        headers={"Authorization": f"Bearer {token}", "Accept": "application/json"},
        method=method,
    )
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


def main() -> int:
    if not ORG_ID or not OWNER_EMAIL or not MEMBER_EMAIL:
        fail("set MYCLOUD_ORGANIZATION_ID, MYCLOUD_OWNER_EMAIL and MYCLOUD_MEMBER_EMAIL")
    redirect = urllib.parse.urlsplit(REDIRECT_URI)
    if redirect.scheme != "http" or redirect.hostname != "127.0.0.1" or redirect.port is None or redirect.path != "/callback":
        fail("OIDC_IAM_REDIRECT_URI must be http://127.0.0.1:<port>/callback")
    try:
        discovery = fetch_json(f"{ISSUER}/.well-known/openid-configuration")
    except Exception as exc:  # noqa: BLE001
        fail(f"cannot load OIDC discovery: {exc}")
    if discovery.get("issuer") != ISSUER:
        fail("OIDC discovery issuer mismatch")

    print("Starting MyCloud IAM smoke test (owner and member).")
    print(f"Organization: {ORG_ID}")
    owner_token = login(discovery, "the organization owner")
    status, me = call_api(owner_token, "GET", "/me")
    print(f"Owner GET /me: HTTP {status}")
    if status != 200 or str(me.get("email", "")).lower() != OWNER_EMAIL:
        fail("authenticated account does not match MYCLOUD_OWNER_EMAIL")
    status, _ = call_api(owner_token, "GET", f"/organizations/{ORG_ID}/members?page_size=10")
    print(f"Owner GET organization members: HTTP {status} (expected 200)")
    if status != 200:
        return 1

    if PROJECT_ID:
        status, _ = call_api(owner_token, "GET", f"/projects/{PROJECT_ID}")
        print(f"Owner GET project: HTTP {status} (expected 200 when owner has a project role)")
        if status != 200:
            return 1

    member_token = login(discovery, "the ordinary organization member")
    status, me = call_api(member_token, "GET", "/me")
    print(f"Member GET /me: HTTP {status}")
    if status != 200 or str(me.get("email", "")).lower() != MEMBER_EMAIL:
        fail("authenticated account does not match MYCLOUD_MEMBER_EMAIL")
    status, _ = call_api(member_token, "GET", f"/organizations/{ORG_ID}")
    print(f"Member GET organization: HTTP {status} (expected 200)")
    if status != 200:
        return 1
    status, body = call_api(member_token, "GET", f"/organizations/{ORG_ID}/members?page_size=10")
    print(f"Member GET organization members: HTTP {status} (expected 403)")
    if status != 403:
        print(json.dumps(body, indent=2))
        return 1

    if PROJECT_ID:
        status, body = call_api(member_token, "GET", f"/projects/{PROJECT_ID}")
        print(f"Member GET project without project role: HTTP {status} (expected 403)")
        if status != 403:
            print(json.dumps(body, indent=2))
            return 1

    print("IAM smoke test passed: owner allowed, ordinary member denied protected organization action.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
