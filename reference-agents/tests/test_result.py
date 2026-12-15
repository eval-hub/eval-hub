import json

import pytest
from reference_agent import RESULT_SCHEMA
from reference_agent.result import (
    MAX_RESULT_BYTES,
    ResultTooLarge,
    build_result,
    digest_args,
    dumps_bounded,
    tool_record,
)


def make_result(tool_calls):
    return build_result(
        benchmark_id="agent-local-lookup",
        model="test-model",
        metrics=[
            {"name": "accuracy", "value": 1.0},
            {"name": "tool_use_rate", "value": 1.0},
        ],
        overall_score=1.0,
        num_examples_evaluated=3,
        tool_calls=tool_calls,
        duration_seconds=1.25,
    )


def test_build_result_schema_keys():
    result = make_result([])
    assert set(result) == {
        "schema",
        "benchmark_id",
        "model",
        "num_examples_evaluated",
        "metrics",
        "overall_score",
        "tool_calls",
        "duration_seconds",
    }
    assert result["schema"] == RESULT_SCHEMA


def test_tool_record_has_no_raw_values():
    record = tool_record("lookup", True, {"key": "harbour-north-beacon"}, 12)
    assert record["args_sha256"] == digest_args({"key": "harbour-north-beacon"})
    assert "harbour-north-beacon" not in json.dumps(record)
    assert record["ok"] is True
    assert record["duration_ms"] == 12


def test_tool_record_rejects_extra_keys():
    with pytest.raises(ValueError):
        build_result(
            benchmark_id="b",
            model="m",
            metrics=[{"name": "accuracy", "value": 1.0}],
            overall_score=1.0,
            num_examples_evaluated=1,
            tool_calls=[
                {
                    "name": "lookup",
                    "ok": True,
                    "args_sha256": "0" * 16,
                    "duration_ms": 1,
                    "raw_output": "leak",
                }
            ],
            duration_seconds=0.1,
        )


def test_metric_value_out_of_range_rejected():
    with pytest.raises(ValueError):
        build_result(
            benchmark_id="b",
            model="m",
            metrics=[{"name": "accuracy", "value": 1.5}],
            overall_score=1.0,
            num_examples_evaluated=1,
            tool_calls=[],
            duration_seconds=0.1,
        )


def test_tool_calls_capped_at_16():
    records = [tool_record("lookup", True, {"key": f"k{i}"}, 1) for i in range(30)]
    result = make_result(records)
    assert len(result["tool_calls"]) == 16


def test_dumps_bounded_short_document():
    payload = dumps_bounded(make_result([]))
    assert len(payload) <= MAX_RESULT_BYTES
    parsed = json.loads(payload)
    assert parsed["schema"] == RESULT_SCHEMA


def test_dumps_bounded_drops_overflowing_tool_records():
    # Tool records that individually pass build_result's checks but together
    # balloon the document past the cap must be replaced by the overflow
    # marker: the payload stays within the cap and carries result_overflow.
    records = [
        {
            "name": "lookup",
            "ok": True,
            "args_sha256": f"{i:016x}",
            "duration_ms": 1,
            "error_class": "x" * 2000,
        }
        for i in range(16)
    ]
    assert sum(len(r["error_class"]) for r in records) > MAX_RESULT_BYTES
    result = make_result(records)
    payload = dumps_bounded(result)
    assert len(payload) <= MAX_RESULT_BYTES
    parsed = json.loads(payload)
    assert parsed["tool_calls"][0]["error_class"] == "result_overflow"
    assert len(parsed["tool_calls"]) == 1


def test_dumps_bounded_rejects_unknown_top_level_keys():
    with pytest.raises(ValueError):
        dumps_bounded({"schema": RESULT_SCHEMA, "unexpected": 1})


def test_full_result_stays_bounded_with_many_records():
    records = [
        tool_record("lookup", False, {"key": f"key-{i}"}, 5, "not_found")
        for i in range(16)
    ]
    result = make_result(records)
    payload = dumps_bounded(result)
    assert len(payload) <= MAX_RESULT_BYTES


def test_result_too_large_is_raised_only_after_shrink():
    # Force a document that exceeds the cap even with shrunk tool records by
    # inflating a string field beyond the cap.
    result = make_result([])
    result["benchmark_id"] = "x" * (MAX_RESULT_BYTES + 1)
    with pytest.raises(ResultTooLarge):
        dumps_bounded(result)


def test_digest_args_is_stable_and_canonical():
    assert digest_args({"a": 1, "b": 2}) == digest_args({"b": 2, "a": 1})
    assert digest_args({"a": 1}) != digest_args({"a": 2})
