"""The ``lookup`` tool: local fixture and approved remote lookup service.

Both executors share the same key validation and return shape:

- success: ``{"key": <key>, "value": <value>}``
- failure: ``{"key": <key-or-empty>, "error": <error_class>}``

``error_class`` is drawn from a closed set so it is safe to surface to the
model and record in bounded logs: ``invalid_key``, ``not_found``,
``unavailable``, ``bad_response``.
"""

from __future__ import annotations

import http.client
import json
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

from .client import open_endpoint

MAX_KEY_LENGTH = 128
MAX_VALUE_LENGTH = 1024
# json.dumps with the default ensure_ascii escapes each non-ASCII character as
# \uXXXX — 6 bytes per BMP character and 12 bytes per astral character (a
# UTF-16 surrogate pair) — so a valid maximum-length key/value can occupy up
# to 12 bytes per character on the wire, plus the JSON envelope. Responses
# above this cap are rejected; responses within it always carry a value the
# tool accepts.
MAX_RESPONSE_BYTES = 12 * MAX_VALUE_LENGTH + 12 * MAX_KEY_LENGTH + 256

TOOL_SCHEMA: dict[str, Any] = {
    "type": "function",
    "function": {
        "name": "lookup",
        "description": (
            "Look up the inventory code for a key. The key is the lower-case "
            "hyphenated identifier, for example 'harbour-north-beacon'."
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "key": {
                    "type": "string",
                    "minLength": 1,
                    "maxLength": MAX_KEY_LENGTH,
                }
            },
            "required": ["key"],
            "additionalProperties": False,
        },
    },
}

ERROR_INVALID_KEY = "invalid_key"
ERROR_NOT_FOUND = "not_found"
ERROR_UNAVAILABLE = "unavailable"
ERROR_BAD_RESPONSE = "bad_response"


def validate_key(key: Any) -> str | None:
    """Return a cleaned key, or None when the key is unusable."""
    if not isinstance(key, str):
        return None
    cleaned = key.strip()
    if not cleaned or len(cleaned) > MAX_KEY_LENGTH:
        return None
    return cleaned


def _error(key: str, error_class: str) -> dict[str, str]:
    return {"key": key, "error": error_class}


class LocalLookupTool:
    """Answer lookups from the bundled fixture. Never touches the network."""

    def __init__(self, fixture_path: str | Path):
        # Local imports avoid an import cycle at module load; benchmarks does
        # not import this module at its top level either.
        from .benchmarks import load_fixture

        self.fixture_path = Path(fixture_path)
        # Same loader, same size limit and same validation as benchmark task
        # validation: both accept or reject the same fixture.
        document = load_fixture(self.fixture_path)
        self._entries = document["entries"]

    def __call__(self, key: Any) -> dict[str, str]:
        cleaned = validate_key(key)
        if cleaned is None:
            return _error("", ERROR_INVALID_KEY)
        record = self._entries.get(cleaned)
        if not isinstance(record, dict):
            return _error(cleaned, ERROR_NOT_FOUND)
        value = str(record.get("value", ""))[:MAX_VALUE_LENGTH]
        if not value:
            return _error(cleaned, ERROR_NOT_FOUND)
        return {"key": cleaned, "value": value}


class RemoteLookupTool:
    """Query an approved remote lookup service over HTTP(S).

    ``base_url`` must be an http(s) URL approved by the administrator and
    recorded in the sandbox egress policy. The optional bearer token is read
    from the environment, never from the job file.
    """

    def __init__(
        self, base_url: str, token: str | None = None, timeout_seconds: float = 5.0
    ):
        if not isinstance(base_url, str) or not base_url.lower().startswith(
            ("http://", "https://")
        ):
            raise ValueError("lookup_url must be an http(s) URL")
        self.base_url = base_url.rstrip("/")
        self.token = token
        self.timeout_seconds = float(timeout_seconds)

    def __call__(self, key: Any) -> dict[str, str]:
        cleaned = validate_key(key)
        if cleaned is None:
            return _error("", ERROR_INVALID_KEY)
        url = f"{self.base_url}/lookup/{urllib.request.quote(cleaned, safe='')}"
        request = urllib.request.Request(url, method="GET")
        request.add_header("Accept", "application/json")
        if self.token:
            request.add_header("Authorization", f"Bearer {self.token}")
        try:
            with open_endpoint(request, timeout=self.timeout_seconds) as response:
                body = response.read(MAX_RESPONSE_BYTES + 1)
        except urllib.error.HTTPError as exc:
            if exc.code == 404:
                return _error(cleaned, ERROR_NOT_FOUND)
            return _error(cleaned, ERROR_UNAVAILABLE)
        except (
            urllib.error.URLError,
            TimeoutError,
            OSError,
            http.client.HTTPException,
        ):
            return _error(cleaned, ERROR_UNAVAILABLE)
        if len(body) > MAX_RESPONSE_BYTES:
            return _error(cleaned, ERROR_BAD_RESPONSE)
        try:
            payload = json.loads(body)
        except (json.JSONDecodeError, UnicodeDecodeError):
            return _error(cleaned, ERROR_BAD_RESPONSE)
        if not isinstance(payload, dict) or payload.get("key") != cleaned:
            return _error(cleaned, ERROR_BAD_RESPONSE)
        value = payload.get("value")
        if not isinstance(value, str) or not value or len(value) > MAX_VALUE_LENGTH:
            return _error(cleaned, ERROR_BAD_RESPONSE)
        return {"key": cleaned, "value": value}
