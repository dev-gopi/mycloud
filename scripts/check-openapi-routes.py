#!/usr/bin/env python3
"""Check that the chi API routes and OpenAPI operations stay in sync.

This script intentionally uses only the Python standard library so it can run
in a fresh development checkout without installing extra packages.
"""

from __future__ import annotations

import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
ROUTER_FILE = ROOT / "internal/app/api/router.go"
OPENAPI_FILE = ROOT / "api/openapi/openapi.yaml"
API_PREFIX = "/api/v1"
CONSOLE_ONLY_PATHS = {
    "/",
    "/auth/callback",
    "/invitations/accept",
    "/console-config.json",
}


def fail(message: str) -> None:
    print(f"ERROR: {message}", file=sys.stderr)
    raise SystemExit(1)


def decode_go_string(token: str) -> str:
    try:
        value = json.loads(token)
    except json.JSONDecodeError as exc:
        raise ValueError(f"unsupported Go string literal {token!r}: {exc}") from exc
    if not isinstance(value, str):
        raise ValueError(f"expected a string literal, got {token!r}")
    return value


def resolve_path_expression(expression: str, variables: dict[str, str]) -> str:
    """Resolve the simple string and local-base expressions used by chi routes."""
    parts = [part.strip() for part in expression.split("+")]
    resolved: list[str] = []
    for part in parts:
        if not part:
            raise ValueError(f"empty part in route expression {expression!r}")
        if part.startswith('"') and part.endswith('"'):
            resolved.append(decode_go_string(part))
        elif re.fullmatch(r"[A-Za-z_]\w*", part) and part in variables:
            resolved.append(variables[part])
        else:
            raise ValueError(f"unsupported route path expression {expression!r}")
    return "".join(resolved)


def normalize_route(method: str, path: str, root_router: bool) -> tuple[str, str] | None:
    method = method.lower()
    if not path.startswith("/"):
        raise ValueError(f"route path must start with '/': {path!r}")

    if root_router:
        if path in CONSOLE_ONLY_PATHS or path.startswith("/assets/") or path == "/assets/*":
            return None
        if path == API_PREFIX or path == API_PREFIX + "/":
            path = "/"
        elif path.startswith(API_PREFIX + "/"):
            path = path[len(API_PREFIX) :]
        elif path not in {"/healthz", "/readyz", "/openapi.yaml"}:
            # The root router also serves the embedded browser console. Only
            # the versioned API and documented operational endpoints belong
            # in the OpenAPI operation comparison.
            return None
    else:
        # All non-root-router registrations in NewRouter are inside
        # r.Route("/api/v1", ...).
        path = path

    return method, path


def read_router_operations() -> set[tuple[str, str]]:
    if not ROUTER_FILE.is_file():
        fail(f"router source not found: {ROUTER_FILE.relative_to(ROOT)}")

    operations: set[tuple[str, str]] = set()
    variables: dict[str, str] = {}
    variable_pattern = re.compile(r"\b([A-Za-z_]\w*)\s*:=\s*(\"(?:\\.|[^\"\\])*\")")
    call_pattern = re.compile(r"\.(Get|Post|Put|Patch|Delete|Head|Options)\s*\(\s*([^,]+?)\s*,")
    root_call_pattern = re.compile(r"\br\.(?:Get|Post|Put|Patch|Delete|Head|Options)\s*\(")

    for line_number, line in enumerate(ROUTER_FILE.read_text(encoding="utf-8").splitlines(), 1):
        for variable_match in variable_pattern.finditer(line):
            variables[variable_match.group(1)] = decode_go_string(variable_match.group(2))

        call_match = call_pattern.search(line)
        if not call_match:
            continue

        method, expression = call_match.groups()
        try:
            path = resolve_path_expression(expression, variables)
            operation = normalize_route(method, path, bool(root_call_pattern.search(line)))
        except ValueError as exc:
            fail(f"{ROUTER_FILE.relative_to(ROOT)}:{line_number}: {exc}")

        if operation is not None:
            operations.add(operation)

    if not operations:
        fail("no API routes were found in router.go; the route parser may need updating")
    return operations


def read_openapi_operations() -> set[tuple[str, str]]:
    if not OPENAPI_FILE.is_file():
        fail(f"OpenAPI contract not found: {OPENAPI_FILE.relative_to(ROOT)}")

    operations: set[tuple[str, str]] = set()
    in_paths = False
    current_path: str | None = None
    path_pattern = re.compile(r"^  (/.*):\s*$")
    method_pattern = re.compile(r"^    (get|post|put|patch|delete|head|options|trace):\s*$")

    for line_number, line in enumerate(OPENAPI_FILE.read_text(encoding="utf-8").splitlines(), 1):
        if line.strip() == "paths:":
            in_paths = True
            current_path = None
            continue
        if not in_paths:
            continue
        if line and not line.startswith(" "):
            break

        path_match = path_pattern.match(line)
        if path_match:
            current_path = path_match.group(1)
            continue

        method_match = method_pattern.match(line)
        if method_match and current_path is not None:
            operations.add((method_match.group(1), current_path))

    if not operations:
        fail("no OpenAPI path operations were found; check the paths section indentation")
    return operations


def main() -> int:
    router_operations = read_router_operations()
    openapi_operations = read_openapi_operations()

    missing_from_contract = sorted(router_operations - openapi_operations)
    missing_from_router = sorted(openapi_operations - router_operations)

    print(f"Router operations:  {len(router_operations)}")
    print(f"OpenAPI operations: {len(openapi_operations)}")

    if missing_from_contract or missing_from_router:
        if missing_from_contract:
            print("\nRoutes missing from api/openapi/openapi.yaml:", file=sys.stderr)
            for method, path in missing_from_contract:
                print(f"  {method.upper():7} {path}", file=sys.stderr)
        if missing_from_router:
            print("\nOpenAPI operations missing from internal/app/api/router.go:", file=sys.stderr)
            for method, path in missing_from_router:
                print(f"  {method.upper():7} {path}", file=sys.stderr)
        return 1

    print("OpenAPI and router operations match.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
