#!/usr/bin/env python3
"""Local Authorization Code + PKCE smoke test for MyCloud's Keycloak OIDC setup.

Uses only the Python standard library. Never prints the authorization code or tokens.
Run from the MyCloud repository root after configuring the Keycloak redirect URI.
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
API_ME_URL = os.environ.get("MYCLOUD_ME_URL", "http://127.0.0.1:8082/api/v1/me")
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
    print(f"API endpoint: {API_ME_URL}")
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

    api_request = urllib.request.Request(
        API_ME_URL,
        headers={
            "Authorization": f"Bearer {access_token}",
            "Accept": "application/json",
        },
    )
    try:
        with urllib.request.urlopen(api_request, timeout=15) as response:
            payload = response.read().decode("utf-8", errors="replace")
            print(f"MyCloud API HTTP {response.status}")
            try:
                print(json.dumps(json.loads(payload), indent=2))
            except json.JSONDecodeError:
                print(payload)
            return 0 if response.status == 200 else 1
    except urllib.error.HTTPError as exc:
        payload = exc.read(4096).decode("utf-8", errors="replace")
        print(f"MyCloud API HTTP {exc.code}")
        print(payload)
        return 1
    except Exception as exc:  # noqa: BLE001
        fail(f"Unable to call MyCloud API: {exc}")


if __name__ == "__main__":
    raise SystemExit(main())
