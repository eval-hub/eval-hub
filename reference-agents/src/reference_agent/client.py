"""Minimal stdlib client for OpenAI-compatible chat completions.

Deliberately dependency-free: the reference benchmarks must run in a minimal
sandbox image. The client never logs request or response bodies and never
includes the API key in error messages.
"""

from __future__ import annotations

import http.client
import json
import urllib.error
import urllib.request
from typing import Any

MAX_RESPONSE_BYTES = 1 << 20  # 1 MiB; the model endpoint should answer far below this


class ModelError(Exception):
    """The model endpoint could not be reached or returned an unusable reply."""


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def open_endpoint(request, timeout):
    """Never follow a redirect away from the approved endpoint."""
    return urllib.request.build_opener(_NoRedirect).open(request, timeout=timeout)


def _validate_message(choice):
    message = choice.get("message") if isinstance(choice, dict) else None
    if not isinstance(message, dict) or message.get("role") != "assistant":
        raise ModelError("model endpoint returned no assistant message")
    calls = message.get("tool_calls")
    if calls is not None:
        if not isinstance(calls, list):
            raise ModelError("invalid tool call list")
        for call in calls:
            function = call.get("function") if isinstance(call, dict) else None
            if (
                not isinstance(function, dict)
                or not isinstance(function.get("name"), str)
                or not function["name"]
                or not isinstance(function.get("arguments"), (str, dict))
                or not isinstance(call.get("id"), str)
                or not call["id"]
            ):
                raise ModelError("invalid tool call")
    content = message.get("content")
    if not isinstance(content, str) and not (calls and content is None):
        raise ModelError("invalid assistant content")


class ChatClient:
    def __init__(
        self,
        base_url: str,
        model: str,
        api_key: str | None = None,
        timeout_seconds: float = 30.0,
    ):
        if not isinstance(base_url, str) or not base_url.lower().startswith(
            ("http://", "https://")
        ):
            raise ModelError("model base_url must be an http(s) URL")
        if not model:
            raise ModelError("model name must not be empty")
        self.base_url = base_url.rstrip("/")
        self.model = model
        self.api_key = api_key
        self.timeout_seconds = float(timeout_seconds)

    def complete(
        self,
        messages: list[dict[str, Any]],
        tools: list[dict[str, Any]] | None = None,
        max_tokens: int = 256,
    ) -> dict[str, Any]:
        body: dict[str, Any] = {
            "model": self.model,
            "messages": messages,
            "max_tokens": int(max_tokens),
            "temperature": 0,
        }
        if tools:
            body["tools"] = tools
            body["tool_choice"] = "auto"
        payload = json.dumps(body).encode("utf-8")
        request = urllib.request.Request(
            f"{self.base_url}/chat/completions",
            data=payload,
            method="POST",
        )
        request.add_header("Content-Type", "application/json")
        request.add_header("Accept", "application/json")
        if self.api_key:
            request.add_header("Authorization", f"Bearer {self.api_key}")
        try:
            with open_endpoint(request, timeout=self.timeout_seconds) as response:
                raw = response.read(MAX_RESPONSE_BYTES + 1)
        except urllib.error.HTTPError as exc:
            raise ModelError(f"model endpoint returned HTTP {exc.code}") from None
        except (
            urllib.error.URLError,
            TimeoutError,
            OSError,
            http.client.HTTPException,
        ) as exc:
            raise ModelError(
                f"model endpoint unavailable: {type(exc).__name__}"
            ) from None
        if len(raw) > MAX_RESPONSE_BYTES:
            raise ModelError("model endpoint returned an oversized response")
        try:
            parsed = json.loads(raw)
        except (json.JSONDecodeError, UnicodeDecodeError):
            raise ModelError("model endpoint returned invalid JSON") from None
        if not isinstance(parsed, dict):
            raise ModelError("model endpoint returned a non-object response")
        choices = parsed.get("choices")
        if not isinstance(choices, list) or not choices:
            raise ModelError("model endpoint returned no choices")
        _validate_message(choices[0])
        return parsed
