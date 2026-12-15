"""Bounded JSON result document for the reference agent benchmarks.

The evaluator writes exactly one result document per run. The document is
bounded so a launcher can validate it without schema archaeology and so a
misbehaving run can never flood the callback channel:

- the whole serialized document is at most ``MAX_RESULT_BYTES`` (16 KiB);
- ``tool_calls`` carries at most ``MAX_TOOL_RECORDS`` digests, never raw
  tool inputs or outputs (values are SHA-256 digests truncated to 16 hex
  characters) and never the task questions or expected answers;
- only the keys in ``RESULT_KEYS`` may appear.

When the document exceeds the byte cap the tool records are dropped and the
``tool_calls`` list is replaced by a single overflow marker. A document that
still exceeds the cap after shrinking is rejected by ``dumps_bounded``.
"""

from __future__ import annotations

import hashlib
import json
from typing import Any

from . import RESULT_SCHEMA

MAX_RESULT_BYTES = 16 * 1024
MAX_TOOL_RECORDS = 16
MAX_TOOL_ERROR_CLASS = 32
MAX_METRIC_NAME = 64
MAX_MODEL_NAME = 256
MAX_BENCHMARK_ID = 128

RESULT_KEYS = frozenset(
    {
        "schema",
        "benchmark_id",
        "model",
        "num_examples_evaluated",
        "metrics",
        "overall_score",
        "tool_calls",
        "duration_seconds",
    }
)

# Tool names the benchmarks actually support; anything else the model calls is
# recorded under a fixed label, never copied into the result.
SUPPORTED_TOOL_NAMES = frozenset({"lookup"})
UNKNOWN_TOOL_LABEL = "unknown"

_METRIC_KEYS = frozenset({"name", "value"})
_TOOL_KEYS = frozenset({"name", "ok", "args_sha256", "duration_ms", "error_class"})


class ResultTooLarge(ValueError):
    """Raised when a result document cannot be bounded to the byte cap."""


def digest_args(arguments: Any) -> str:
    """Return a stable short digest of tool-call arguments."""
    canonical = json.dumps(
        arguments, sort_keys=True, separators=(",", ":"), default=str
    )
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()[:16]


def tool_record(
    name: str,
    ok: bool,
    arguments: Any,
    duration_ms: int,
    error_class: str | None = None,
) -> dict[str, Any]:
    """Build one bounded tool-call record. Never contains raw values."""
    record: dict[str, Any] = {
        "name": name if name in SUPPORTED_TOOL_NAMES else UNKNOWN_TOOL_LABEL,
        "ok": bool(ok),
        "args_sha256": digest_args(arguments),
        "duration_ms": int(min(max(duration_ms, 0), 3_600_000)),
    }
    if error_class is not None:
        record["error_class"] = str(error_class)[:MAX_TOOL_ERROR_CLASS]
    # Defensive: the record must never carry anything outside _TOOL_KEYS.
    return {k: v for k, v in record.items() if k in _TOOL_KEYS}


def build_result(
    benchmark_id: str,
    model: str,
    metrics: list[dict[str, Any]],
    overall_score: float,
    num_examples_evaluated: int,
    tool_calls: list[dict[str, Any]],
    duration_seconds: float,
) -> dict[str, Any]:
    """Build a result document from trusted, bounded components."""
    bounded_metrics = [
        {
            "name": str(m.get("name", ""))[:MAX_METRIC_NAME],
            "value": float(m.get("value", 0.0)),
        }
        for m in metrics
    ]
    for metric in bounded_metrics:
        if not metric["name"]:
            raise ValueError("metric name must not be empty")
        if not (0.0 <= metric["value"] <= 1.0):
            raise ValueError(f"metric {metric['name']} out of range: {metric['value']}")
    if len(bounded_metrics) > 16:
        raise ValueError("at most 16 metrics are allowed")
    if len(tool_calls) > MAX_TOOL_RECORDS:
        tool_calls = tool_calls[:MAX_TOOL_RECORDS]
    for record in tool_calls:
        unknown = set(record) - _TOOL_KEYS
        if unknown:
            raise ValueError(f"tool record carries unsupported keys: {sorted(unknown)}")
    score = float(overall_score)
    if not (0.0 <= score <= 1.0):
        raise ValueError(f"overall_score out of range: {score}")
    return {
        "schema": RESULT_SCHEMA,
        "benchmark_id": str(benchmark_id)[:MAX_BENCHMARK_ID],
        "model": str(model)[:MAX_MODEL_NAME],
        "num_examples_evaluated": int(num_examples_evaluated),
        "metrics": bounded_metrics,
        "overall_score": score,
        "tool_calls": [dict(r) for r in tool_calls],
        "duration_seconds": round(float(duration_seconds), 3),
    }


def dumps_bounded(result: dict[str, Any]) -> bytes:
    """Serialize ``result`` enforcing the byte cap.

    First tries the document as built; on overflow the tool records are
    replaced by a single ``{"name": "<truncated>", ...}`` marker; failing that,
    raises ``ResultTooLarge``. The returned bytes are guaranteed to parse as
    JSON and to expose exactly ``RESULT_KEYS``.
    """
    unknown = set(result) - RESULT_KEYS
    if unknown:
        raise ValueError(f"result carries unsupported keys: {sorted(unknown)}")

    def _dump(doc: dict[str, Any]) -> bytes:
        return (
            json.dumps(doc, sort_keys=True, separators=(",", ":")).encode("utf-8")
            + b"\n"
        )

    payload = _dump(result)
    if len(payload) <= MAX_RESULT_BYTES:
        return payload
    shrunk = dict(result)
    shrunk["tool_calls"] = [
        {
            "name": "<truncated>",
            "ok": False,
            "args_sha256": "0000000000000000",
            "duration_ms": 0,
            "error_class": "result_overflow",
        }
    ]
    payload = _dump(shrunk)
    if len(payload) <= MAX_RESULT_BYTES:
        return payload
    raise ResultTooLarge(f"result document exceeds {MAX_RESULT_BYTES} bytes")
