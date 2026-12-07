"""Unit tests for the local Keycloak public-client reconciliation script."""

from __future__ import annotations

import importlib.util
import os
import sys
import unittest
from pathlib import Path
from unittest.mock import patch

SCRIPT = Path(__file__).resolve().parents[2] / "scripts" / "reconcile-keycloak-web-client.py"
SPEC = importlib.util.spec_from_file_location("reconcile_keycloak_web_client", SCRIPT)
assert SPEC and SPEC.loader
MODULE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(MODULE)


class KeycloakClientReconcileTests(unittest.TestCase):
    def setUp(self) -> None:
        self.requests: list[tuple[str, str, dict, bytes | None]] = []
        self.realm = {
            "realm": "mycloud",
            "registrationAllowed": False,
            "registrationEmailAsUsername": False,
            "loginWithEmailAllowed": True,
            "duplicateEmailsAllowed": False,
            "verifyEmail": False,
            "resetPasswordAllowed": False,
            "bruteForceProtected": True,
        }
        self.client = {
            "id": "internal-client-id",
            "clientId": "mycloud-web",
            "publicClient": True,
            "standardFlowEnabled": True,
            "redirectUris": ["http://127.0.0.1:8080/auth/callback"],
            "webOrigins": ["http://127.0.0.1:8080"],
            "attributes": {"pkce.code.challenge.method": "S256"},
        }

        def fake_request(url: str, *, method: str = "GET", headers=None, data=None):
            self.requests.append((url, method, headers or {}, data))
            if url.endswith("/realms/master/protocol/openid-connect/token"):
                return {"access_token": "test-access-token"}
            if url.endswith("/admin/realms/mycloud") and method == "GET":
                return dict(self.realm)
            if url.endswith("/admin/realms/mycloud") and method == "PUT":
                self.realm = MODULE.json.loads(data.decode("utf-8"))
                return None
            if "/admin/realms/mycloud/clients?clientId=mycloud-web" in url:
                return [{"id": "internal-client-id"}]
            if url.endswith("/admin/realms/mycloud/clients/internal-client-id") and method == "GET":
                return dict(self.client)
            if url.endswith("/admin/realms/mycloud/clients/internal-client-id") and method == "PUT":
                return None
            raise AssertionError(f"unexpected Keycloak request: {method} {url}")

        self.fake_request = fake_request

    def run_reconcile(self, origin: str = "http://127.0.0.1:8082") -> int:
        env = {
            "KEYCLOAK_ADMIN_URL": "http://keycloak.test:18081",
            "KEYCLOAK_REALM": "mycloud",
            "OIDC_CLIENT_ID": "mycloud-web",
            "KC_BOOTSTRAP_ADMIN_USERNAME": "admin",
            "KC_BOOTSTRAP_ADMIN_PASSWORD": "test-only",
        }
        with patch.dict(os.environ, env, clear=False), patch.object(MODULE, "request_json", self.fake_request), patch.object(sys, "argv", [str(SCRIPT), "--origin", origin]):
            return MODULE.main()

    def test_adds_actual_console_origin_and_preserves_existing_entries(self) -> None:
        self.run_reconcile()
        client_put = next(item for item in self.requests if item[1] == "PUT" and "/clients/" in item[0])
        updated = MODULE.json.loads(client_put[3].decode("utf-8"))
        self.assertIn("http://127.0.0.1:8080/auth/callback", updated["redirectUris"])
        self.assertIn("http://127.0.0.1:8082/auth/callback", updated["redirectUris"])
        self.assertIn("http://127.0.0.1:8082", updated["webOrigins"])
        self.assertIn("http://127.0.0.1:8082/*", updated["attributes"]["post.logout.redirect.uris"])
        self.assertEqual(updated["attributes"]["pkce.code.challenge.method"], "S256")
        self.assertTrue(self.realm["registrationAllowed"])
        self.assertTrue(self.realm["registrationEmailAsUsername"])
        self.assertTrue(self.realm["verifyEmail"])
        self.assertTrue(self.realm["resetPasswordAllowed"])
        self.assertTrue(self.realm["bruteForceProtected"])

    def test_registration_settings_are_idempotent(self) -> None:
        self.realm.update({
            "registrationAllowed": True,
            "registrationEmailAsUsername": True,
            "loginWithEmailAllowed": True,
            "duplicateEmailsAllowed": False,
            "verifyEmail": True,
            "resetPasswordAllowed": True,
        })
        self.run_reconcile()
        realm_puts = [item for item in self.requests if item[1] == "PUT" and item[0].endswith("/admin/realms/mycloud")]
        self.assertEqual(realm_puts, [])

    def test_refuses_to_weaken_pkce(self) -> None:
        self.client["attributes"] = {}
        with self.assertRaisesRegex(RuntimeError, "must retain PKCE S256"):
            self.run_reconcile()

    def test_rejects_non_origin_input(self) -> None:
        with patch.object(sys, "argv", [str(SCRIPT), "--origin", "http://example.test/app"]):
            with self.assertRaises(SystemExit):
                MODULE.main()


if __name__ == "__main__":
    unittest.main()
