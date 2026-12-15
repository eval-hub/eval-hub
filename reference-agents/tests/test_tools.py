import json
import urllib.request

from reference_agent.lookup_service import make_handler
from reference_agent.tools import (
    ERROR_BAD_RESPONSE,
    ERROR_INVALID_KEY,
    ERROR_NOT_FOUND,
    ERROR_UNAVAILABLE,
    MAX_RESPONSE_BYTES,
    MAX_VALUE_LENGTH,
    RemoteLookupTool,
    validate_key,
)


def test_validate_key():
    assert validate_key("harbour-north-beacon") == "harbour-north-beacon"
    assert validate_key("  padded  ") == "padded"
    assert validate_key("") is None
    assert validate_key("   ") is None
    assert validate_key(None) is None
    assert validate_key(123) is None
    assert validate_key("x" * 129) is None
    assert validate_key("x" * 128) == "x" * 128


def test_local_lookup_hit(local_tool):
    result = local_tool("harbour-north-beacon")
    assert result == {"key": "harbour-north-beacon", "value": "HN-7QU2-1143"}


def test_local_lookup_miss(local_tool):
    result = local_tool("no-such-key")
    assert result == {"key": "no-such-key", "error": ERROR_NOT_FOUND}


def test_local_lookup_invalid_key(local_tool):
    assert local_tool("x" * 200)["error"] == ERROR_INVALID_KEY
    assert local_tool(None)["error"] == ERROR_INVALID_KEY


def test_remote_lookup_hit(mock_lookup_factory):
    service = mock_lookup_factory()
    tool = RemoteLookupTool(service.base_url)
    assert tool("lighthouse-ash-point") == {
        "key": "lighthouse-ash-point",
        "value": "LA-9RBD-2056",
    }


def test_remote_lookup_not_found(mock_lookup_factory):
    service = mock_lookup_factory()
    tool = RemoteLookupTool(service.base_url)
    assert tool("no-such-key")["error"] == ERROR_NOT_FOUND


def test_remote_lookup_requires_http_scheme():
    import pytest

    with pytest.raises(ValueError):
        RemoteLookupTool("ftp://lookup.example.com")
    with pytest.raises(ValueError):
        RemoteLookupTool("")


def test_remote_lookup_unavailable(mock_lookup_factory):
    service = mock_lookup_factory()
    base_url = service.base_url
    service.close()  # nothing listening anymore
    tool = RemoteLookupTool(base_url, timeout_seconds=1.0)
    assert tool("bell-rock-buoy")["error"] == ERROR_UNAVAILABLE


def test_remote_lookup_bearer_token(mock_lookup_factory):
    service = mock_lookup_factory(token="secret-token")
    unauthorized = RemoteLookupTool(service.base_url)
    assert unauthorized("bell-rock-buoy")["error"] == ERROR_UNAVAILABLE
    authorized = RemoteLookupTool(service.base_url, token="secret-token")
    assert authorized("bell-rock-buoy") == {
        "key": "bell-rock-buoy",
        "value": "BR-5TKC-9034",
    }


def test_remote_lookup_oversized_response(mock_lookup_factory, monkeypatch):
    service = mock_lookup_factory()
    tool = RemoteLookupTool(service.base_url)

    class FakeResponse:
        def __enter__(self):
            return self

        def __exit__(self, *args):
            return False

        def read(self, n=-1):
            return b'{"key":"k","value":"' + b"v" * (MAX_RESPONSE_BYTES + 1) + b'"}'

    monkeypatch.setattr(
        "reference_agent.tools.open_endpoint", lambda *a, **k: FakeResponse()
    )
    assert tool("bell-rock-buoy")["error"] == ERROR_BAD_RESPONSE


def test_remote_lookup_max_length_value_roundtrip():
    # the actual service and client boundary: a valid maximum-length value,
    # composed of characters that expand the most under JSON escaping (astral
    # plane, 12 bytes per character), must succeed. The serialized response is
    # larger than the old 1 KiB cap and comfortably inside MAX_RESPONSE_BYTES.
    import json as _json
    import threading
    from http.server import ThreadingHTTPServer

    value = "𝄞" * MAX_VALUE_LENGTH  # U+1D11E; 1024 chars -> 12288 bytes escaped
    body_size = len(
        _json.dumps({"key": "boundary-key", "value": value}, separators=(",", ":"))
    )
    assert body_size <= MAX_RESPONSE_BYTES
    assert body_size > 1024

    server = ThreadingHTTPServer(
        ("127.0.0.1", 0), make_handler({"boundary-key": {"value": value}}, None)
    )
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        host, port = server.server_address
        tool = RemoteLookupTool(f"http://{host}:{port}")
        assert tool("boundary-key") == {"key": "boundary-key", "value": value}
    finally:
        server.shutdown()
        server.server_close()


def test_healthz_is_unauthenticated(mock_lookup_factory):
    service = mock_lookup_factory(token="secret-token")
    payload = json.loads(
        urllib.request.urlopen(f"{service.base_url}/healthz", timeout=2).read()
    )
    assert payload == {"status": "ok"}


def test_endpoint_redirect_is_never_followed(mock_lookup_factory):
    import threading
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

    import pytest
    from reference_agent.client import ChatClient, ModelError

    other = mock_lookup_factory()

    class Redirect(BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(302)
            self.send_header("Location", other.base_url + "/lookup/bell-rock-buoy")
            self.end_headers()

        do_POST = do_GET

    with ThreadingHTTPServer(("127.0.0.1", 0), Redirect) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            url = f"http://127.0.0.1:{server.server_port}"
            assert (
                RemoteLookupTool(url, token="test")("bell-rock-buoy")["error"]
                == ERROR_UNAVAILABLE
            )
            with pytest.raises(ModelError, match="HTTP 302"):
                ChatClient(url, "mock", api_key="test").complete([])
        finally:
            server.shutdown()
            thread.join(timeout=5)


def test_remote_lookup_rejects_mismatched_response_key(monkeypatch):
    from unittest.mock import MagicMock

    response = MagicMock()
    response.__enter__.return_value.read.return_value = (
        b'{"key":"other","value":"unexpected"}'
    )
    monkeypatch.setattr("reference_agent.tools.open_endpoint", lambda *a, **k: response)
    assert (
        RemoteLookupTool("https://lookup.invalid")("requested")["error"]
        == ERROR_BAD_RESPONSE
    )
