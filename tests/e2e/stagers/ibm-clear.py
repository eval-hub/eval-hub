"""Stage a minimal IBM CLEAR trace bundle for the curated airgap test."""

import json
from pathlib import Path

ROOT = Path("/test_data")
ROOT.mkdir(parents=True, exist_ok=True)

# Minimal MLflow trace in the format CLEAR's agentic evaluation expects.
# This is a single-span LangGraph agent trace derived from the public
# CLEAR sample_data/agentic/research_agent_traces/mlflow examples.
# It contains the required info.trace_id, info.trace_location,
# info.trace_metadata and data.spans with mlflow.spanType AGENT.
# The mock judge endpoint will score it; the smoke test only verifies
# that the adapter reaches completion and emits metrics.

trace = {
    "info": {
        "trace_id": "tr-00000000000000000000000000000001",
        "trace_location": {
            "type": "MLFLOW_EXPERIMENT",
            "mlflow_experiment": {"experiment_id": "0"},
        },
        "request_time": "2026-12-11T00:00:00.000Z",
        "state": "OK",
        "trace_metadata": {
            "mlflow.traceInputs": "{\"question\": \"What is 2+2?\"}",
            "mlflow.traceOutputs": "{\"answer\": \"The answer is 4.\"}",
            "mlflow.trace_schema.version": "3",
        },
        "tags": {
            "mlflow.traceName": "test_agent_case",
            "agent": "test-agent",
            "mlflow.artifactLocation": "mlflow-artifacts:/0/traces/tr-00000000000000000000000000000001/artifacts",
        },
        "request_preview": "{\"question\": \"What is 2+2?\"}",
        "response_preview": "{\"answer\": \"The answer is 4.\"}",
        "execution_duration_ms": 1000,
    },
    "data": {
        "spans": [
            {
                "trace_id": "AAAAAAAAAAAAAAAAAAAAAA==",
                "span_id": "BBBBBBBBBBB=",
                "parent_span_id": None,
                "name": "test_agent_case",
                "start_time_unix_nano": 1700000000000000000,
                "end_time_unix_nano": 1700000001000000000,
                "events": [],
                "status": {"code": "STATUS_CODE_OK", "message": ""},
                "attributes": {
                    "mlflow.traceRequestId": "\"tr-00000000000000000000000000000001\"",
                    "mlflow.spanType": "\"AGENT\"",
                    "mlflow.spanInputs": "{\"question\": \"What is 2+2?\"}",
                    "mlflow.spanOutputs": "{\"answer\": \"The answer is 4.\"}",
                },
            },
            {
                "trace_id": "AAAAAAAAAAAAAAAAAAAAAA==",
                "span_id": "CCCCCCCCCCC=",
                "parent_span_id": "BBBBBBBBBBB=",
                "name": "call_tool",
                "start_time_unix_nano": 1700000000100000000,
                "end_time_unix_nano": 1700000000200000000,
                "events": [],
                "status": {"code": "STATUS_CODE_OK", "message": ""},
                "attributes": {
                    "mlflow.traceRequestId": "\"tr-00000000000000000000000000000001\"",
                    "mlflow.spanType": "\"TOOL\"",
                    "mlflow.spanInputs": "{\"tool\": \"calculator\", \"input\": \"2+2\"}",
                    "mlflow.spanOutputs": "{\"output\": \"4\"}",
                },
            },
        ]
    },
}

# Write the trace as a single file directly under /test_data. The CLEAR adapter
# scans the staged data directory recursively; a single file is sufficient for
# the five curated occurrences which share the same PVC.
# Also write a copy under a subdirectory to cover adapters that expect a
# traces/ folder layout (mirrors the public sample_data/mlflow layout).
destinations = [
    ROOT / "tr-00000000000000000000000000000001.json",
    ROOT / "traces" / "tr-00000000000000000000000000000001.json",
]
for dest in destinations:
    dest.parent.mkdir(parents=True, exist_ok=True)
    dest.write_text(json.dumps(trace))
    print(f"Staged CLEAR trace at {dest}", flush=True)

# Create a second trace with distinct ID to give the adapter more than one
# sample while still being tiny. CLEAR aggregates across traces, so two
# slightly different traces exercise clustering without heavy data.
trace2 = json.loads(json.dumps(trace))
trace2["info"]["trace_id"] = "tr-00000000000000000000000000000002"
trace2["info"]["trace_metadata"]["mlflow.traceInputs"] = "{\"question\": \"What is the capital of France?\"}"
trace2["info"]["trace_metadata"]["mlflow.traceOutputs"] = "{\"answer\": \"Paris is the capital of France.\"}"
trace2["info"]["tags"]["mlflow.traceName"] = "test_agent_case_2"
trace2["info"]["request_preview"] = "{\"question\": \"What is the capital of France?\"}"
trace2["info"]["response_preview"] = "{\"answer\": \"Paris is the capital of France.\"}"
for span in trace2["data"]["spans"]:
    span["attributes"]["mlflow.traceRequestId"] = "\"tr-00000000000000000000000000000002\""
    if span["span_id"] == "BBBBBBBBBBB=":
        span["attributes"]["mlflow.spanInputs"] = "{\"question\": \"What is the capital of France?\"}"
        span["attributes"]["mlflow.spanOutputs"] = "{\"answer\": \"Paris is the capital of France.\"}"
for dest in [
    ROOT / "tr-00000000000000000000000000000002.json",
    ROOT / "traces" / "tr-00000000000000000000000000000002.json",
]:
    dest.parent.mkdir(parents=True, exist_ok=True)
    dest.write_text(json.dumps(trace2))
    print(f"Staged CLEAR trace at {dest}", flush=True)

print("CURATED_ASSETS_READY", flush=True)
