#!/usr/bin/env python3
"""Accept one MyCloud invitation using a real Keycloak login.

The invitation token is read without echo, is never printed, and is sent only
in the authenticated POST body. This helper is intended for local development.
"""

from __future__ import annotations

import base64
import getpass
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
REDIRECT_URI = os.environ.get("OIDC_ACCEPT_REDIRECT_URI", "http://127.0.0.1:8765/callback")
EXPECTED_EMAIL = os.environ.get("MYCLOUD_INVITEE_EMAIL", "").strip().lower()
CALLBACK_TIMEOUT = int(os.environ.get("OIDC_CALLBACK_TIMEOUT_SECONDS", "300"))


def fail(message: str, code: int = 1) -> None:
    print(f"ERROR: {message}", file=sys.stderr)
    raise SystemExit(code)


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
            returned_state = query.get("state", [""])[0]
            if not hmac.compare_digest(returned_state, expected_state):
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
            # Never log callback URLs because they include authorization codes.
            return

    return Handler


def main() -> int:
    token = getpass.getpass("Paste invitation token from the Mailpit link fragment (input hidden): ").strip()
    if not token or len(token) > 128:
        fail("invitation token is empty or too long")

    redirect = urllib.parse.urlsplit(REDIRECT_URI)
    if redirect.scheme != "http" or redirect.hostname != "127.0.0.1" or redirect.port is None:
        fail("OIDC_ACCEPT_REDIRECT_URI must be a loopback http URL with an explicit port")
    if redirect.path != "/callback" or redirect.query or redirect.fragment:
        fail("OIDC_ACCEPT_REDIRECT_URI must end in /callback without query or fragment")

    try:
        discovery = get_json(f"{ISSUER}/.well-known/openid-configuration")
    except Exception as exc:  # noqa: BLE001 - CLI boundary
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
        fail(f"cannot bind OIDC callback listener on 127.0.0.1:{redirect.port}: {exc}")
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
    print("Starting invitee sign-in using Authorization Code + PKCE.")
    print(f"Issuer: {ISSUER}")
    print(f"Client: {CLIENT_ID}")
    print("The token, authorization code and access token will not be printed.")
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
    email = str(me.get("email", "")).strip().lower()
    if not me.get("email_verified"):
        fail("the signed-in Keycloak account does not have a verified email address")
    if EXPECTED_EMAIL and email != EXPECTED_EMAIL:
        fail("the signed-in account email does not match MYCLOUD_INVITEE_EMAIL")
    print(f"Authenticated invitee: {email}")

    status, accepted = call_api("POST", "/invitations/accept", {"token": token})
    print(f"POST /invitations/accept: HTTP {status}")
    if status != 200:
        print(json.dumps(accepted, indent=2))
        return 1
    print(json.dumps(accepted, indent=2))
    print("Invitation accepted successfully. The token was not printed.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
