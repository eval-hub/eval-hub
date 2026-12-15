"""Shared fixtures: scripted mock model endpoint and mock lookup service.

The mock model is a stdlib HTTP server that plays both roles the real system
must survive: a well-behaved tool-using assistant ("perfect") and the
misbehaving variants (answers without the tool, unbounded tool use, no
parseable answer, HTTP 500). No network access outside localhost is used.
"""

from __future__ import annotations

import json
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import pytest

REPO_ROOT = Path(__file__).resolve().parent.parent
SRC = REPO_ROOT / "src"
FIXTURE = REPO_ROOT / "fixtures" / "lookup.json"

sys.path.insert(0, str(SRC))

from reference_agent.benchmarks import get_tasks
from reference_agent.lookup_service import make_handler
from reference_agent.tools import LocalLookupTool


def _question_to_key() -> dict[str, str]:
    mapping: dict[str, str] = {}
    for benchmark_id in ("agent-local-lookup", "agent-remote-lookup"):
        for task in get_tasks(benchmark_id, FIXTURE):
            mapping[task.question] = task.tool_key
    return mapping


def _entries() -> dict[str, dict]:
    return json.loads(FIXTURE.read_text())["entries"]


def _completion(message):
    return {
        "id": "chatcmpl-mock",
        "object": "chat.completion",
        "choices": [{"index": 0, "message": message, "finish_reason": "stop"}],
        "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
    }


def _tool_call_message(key: str):
    return {
        "role": "assistant",
        "content": None,
        "tool_calls": [
            {
                "id": "call-1",
                "type": "function",
                "function": {"name": "lookup", "arguments": json.dumps({"key": key})},
            }
        ],
    }


def _unknown_tool_call_message(key: str):
    # A hallucinated tool name: there is no "not_a_tool".
    return {
        "role": "assistant",
        "content": None,
        "tool_calls": [
            {
                "id": "call-1",
                "type": "function",
                "function": {
                    "name": "not_a_tool",
                    "arguments": json.dumps({"key": key}),
                },
            }
        ],
    }


class MockModel:
    """Scripted OpenAI-compatible chat completions endpoint.

    Modes:

    - ``perfect``: calls ``lookup`` once per question (key resolved from the
      bundled question map), then answers with the tool's ``value``.
    - ``unknown_tool``: calls a tool named ``not_a_tool`` instead of ``lookup``.
    - ``always_tool``: never stops calling ``lookup`` (forces the step limit).
    - ``direct``: answers without calling the tool (wrong, by construction).
    - ``no_answer``: replies with no ``Answer:`` line.
    - ``http_error``: every POST returns HTTP 500.
    """

    def __init__(self, mode: str):
        known = {
            "perfect",
            "unknown_tool",
            "always_tool",
            "direct",
            "no_answer",
            "http_error",
            "malformed",
        }
        if mode not in known:
            raise ValueError(f"unknown mock model mode {mode!r}")
        self.mode = mode
        self.requests: list[dict] = []
        question_map = _question_to_key()
        fallback_key = next(iter(_entries()))
        mock = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, fmt, *args):
                pass

            def do_POST(self):
                length = int(self.headers.get("Content-Length", "0"))
                try:
                    body = json.loads(self.rfile.read(length))
                except (ValueError, UnicodeDecodeError):
                    self._reply(400, {"error": "bad_request"})
                    return
                mock.requests.append(body)
                if mock.mode == "malformed":
                    self._reply(200, {"choices": [{}]})
                    return
                if mock.mode == "http_error":
                    self._reply(500, {"error": "boom"})
                    return
                messages = body.get("messages", [])
                last = messages[-1] if messages else {}
                if last.get("role") == "tool":
                    if mock.mode == "always_tool":
                        self._reply(200, _completion(_tool_call_message(fallback_key)))
                        return
                    try:
                        payload = json.loads(last.get("content", "{}"))
                    except ValueError:
                        payload = {}
                    value = payload.get("value") or "UNKNOWN"
                    self._reply(
                        200,
                        _completion(
                            {"role": "assistant", "content": f"Answer: {value}"}
                        ),
                    )
                    return
                if mock.mode == "direct":
                    self._reply(
                        200,
                        _completion(
                            {
                                "role": "assistant",
                                "content": "Answer: definitely-not-the-code",
                            }
                        ),
                    )
                    return
                if mock.mode == "no_answer":
                    self._reply(
                        200,
                        _completion(
                            {"role": "assistant", "content": "I cannot determine this."}
                        ),
                    )
                    return
                if mock.mode == "unknown_tool":
                    self._reply(
                        200, _completion(_unknown_tool_call_message(fallback_key))
                    )
                    return
                question = ""
                for message in reversed(messages):
                    if message.get("role") == "user":
                        question = str(message.get("content", ""))
                        break
                key = next(
                    (k for q, k in question_map.items() if q in question), fallback_key
                )
                self._reply(200, _completion(_tool_call_message(key)))

            def _reply(self, status, payload):
                body = json.dumps(payload).encode("utf-8")
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()

    @property
    def base_url(self) -> str:
        host, port = self._server.server_address
        return f"http://{host}:{port}/v1"

    def close(self):
        self._server.shutdown()
        self._server.server_close()
        self._thread.join(timeout=5)


@pytest.fixture
def mock_model_factory():
    models: list[MockModel] = []

    def factory(mode: str) -> MockModel:
        model = MockModel(mode)
        models.append(model)
        return model

    yield factory
    for model in models:
        model.close()


class MockLookupService:
    def __init__(self, token: str | None = None):
        fixture = json.loads(FIXTURE.read_text())
        handler = make_handler(fixture["entries"], token)
        self._server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()

    @property
    def base_url(self) -> str:
        host, port = self._server.server_address
        return f"http://{host}:{port}"

    def close(self):
        self._server.shutdown()
        self._server.server_close()
        self._thread.join(timeout=5)


@pytest.fixture
def mock_lookup_factory():
    services: list[MockLookupService] = []

    def factory(token: str | None = None) -> MockLookupService:
        service = MockLookupService(token)
        services.append(service)
        return service

    yield factory
    for service in services:
        service.close()


@pytest.fixture
def local_tool():
    return LocalLookupTool(FIXTURE)


@pytest.fixture
def repo_root() -> Path:
    return REPO_ROOT


@pytest.fixture
def src_dir() -> Path:
    return SRC
