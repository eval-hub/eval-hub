"""Reference implementation of an approved remote lookup service.

Serves the bundled fixture over HTTP for development and qualification. A
deployment used for a real ``agent-remote-lookup`` run is administrator
infrastructure: its endpoint URL and allowed destination are recorded in the
sandbox egress policy, and the EvalHub provider registration binds the
benchmark to it. This module is the minimal, dependency-free reference for
that service — nothing in the agent depends on it beyond the documented
``GET /lookup/{key}`` contract.

Endpoints:

- ``GET /healthz``           -> ``{"status": "ok"}``
- ``GET /lookup/{key}``      -> ``{"key": <key>, "value": <value>}`` or 404

Optional bearer authentication: when ``--token`` (or ``LOOKUP_SERVICE_TOKEN``)
is set, every request except ``/healthz`` must carry
``Authorization: Bearer <token>``.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import unquote, urlparse

from .benchmarks import DEFAULT_FIXTURE, load_fixture
from .tools import MAX_RESPONSE_BYTES, validate_key


def _json_response(handler: BaseHTTPRequestHandler, status: int, payload: dict) -> None:
    body = json.dumps(payload, separators=(",", ":")).encode("utf-8")
    if len(body) > MAX_RESPONSE_BYTES:
        body = b'{"error":"response_overflow"}'
    handler.send_response(status)
    handler.send_header("Content-Type", "application/json")
    handler.send_header("Content-Length", str(len(body)))
    handler.send_header("Cache-Control", "no-store")
    handler.end_headers()
    handler.wfile.write(body)


def make_handler(entries: dict, token: str | None):
    class LookupHandler(BaseHTTPRequestHandler):
        server_version = "ReferenceLookup/0.1"
        protocol_version = "HTTP/1.1"

        def log_message(self, fmt, *args):  # keep stdout clean; log to stderr
            print(f"lookup-service: {fmt % args}", file=sys.stderr)

        def do_GET(self):
            path = urlparse(self.path).path
            if path == "/healthz":
                _json_response(self, HTTPStatus.OK, {"status": "ok"})
                return
            if token is not None:
                expected = f"Bearer {token}"
                if self.headers.get("Authorization", "") != expected:
                    _json_response(
                        self, HTTPStatus.UNAUTHORIZED, {"error": "unauthorized"}
                    )
                    return
            prefix = "/lookup/"
            if not path.startswith(prefix):
                _json_response(self, HTTPStatus.NOT_FOUND, {"error": "not_found"})
                return
            key = unquote(path[len(prefix) :])
            cleaned = validate_key(key)
            if cleaned is None:
                _json_response(self, HTTPStatus.BAD_REQUEST, {"error": "invalid_key"})
                return
            record = entries.get(cleaned)
            if not isinstance(record, dict):
                _json_response(self, HTTPStatus.NOT_FOUND, {"error": "not_found"})
                return
            value = str(record.get("value", ""))
            if not value:
                _json_response(self, HTTPStatus.NOT_FOUND, {"error": "not_found"})
                return
            _json_response(self, HTTPStatus.OK, {"key": cleaned, "value": value})

        def do_POST(self):
            _json_response(
                self, HTTPStatus.METHOD_NOT_ALLOWED, {"error": "method_not_allowed"}
            )

    return LookupHandler


def main() -> int:
    parser = argparse.ArgumentParser(
        description="Reference lookup service (development/qualification)"
    )
    parser.add_argument(
        "--host", default="127.0.0.1", help="bind host (default 127.0.0.1)"
    )
    parser.add_argument(
        "--port", type=int, default=8091, help="bind port (default 8091)"
    )
    parser.add_argument(
        "--fixture", default=str(DEFAULT_FIXTURE), help="path to the fixture JSON"
    )
    parser.add_argument(
        "--token",
        default=os.environ.get("LOOKUP_SERVICE_TOKEN"),
        help="require this bearer token (default: LOOKUP_SERVICE_TOKEN env; unset = no auth)",
    )
    args = parser.parse_args()

    fixture = load_fixture(args.fixture)
    entries = fixture["entries"]

    server = ThreadingHTTPServer(
        (args.host, args.port), make_handler(entries, args.token)
    )
    print(
        f"lookup-service: listening on http://{args.host}:{args.port} (fixture={args.fixture})",
        file=sys.stderr,
    )
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
