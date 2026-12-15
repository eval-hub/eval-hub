import json

from conftest import FIXTURE
from reference_agent.agent import run_benchmark
from reference_agent.benchmarks import get_tasks
from reference_agent.client import ChatClient
from reference_agent.tools import RemoteLookupTool


def make_chat(model):
    return ChatClient(model.base_url, "mock-model", timeout_seconds=5.0)


def run(benchmark_id, model, tool, max_steps=4):
    tasks = get_tasks(benchmark_id, FIXTURE)
    return run_benchmark(
        benchmark_id,
        "mock-model",
        tasks,
        make_chat(model),
        tool,
        max_steps=max_steps,
        max_tokens=128,
    )


def test_perfect_agent_local_scores_full_marks(mock_model_factory, local_tool):
    model = mock_model_factory("perfect")
    outcome = run("agent-local-lookup", model, local_tool)
    assert outcome.accuracy == 1.0
    assert outcome.tool_use_rate == 1.0
    assert outcome.correct == outcome.total == 3
    assert len(outcome.tool_calls) == 3
    for record in outcome.tool_calls:
        assert set(record) <= {
            "name",
            "ok",
            "args_sha256",
            "duration_ms",
            "error_class",
        }
        assert record["ok"] is True
        assert record["name"] == "lookup"


def test_perfect_agent_remote_scores_full_marks(
    mock_model_factory, mock_lookup_factory
):
    model = mock_model_factory("perfect")
    service = mock_lookup_factory()
    outcome = run("agent-remote-lookup", model, RemoteLookupTool(service.base_url))
    assert outcome.accuracy == 1.0
    assert outcome.tool_use_rate == 1.0


def test_agent_without_tool_scores_zero_but_completes(mock_model_factory, local_tool):
    model = mock_model_factory("direct")
    outcome = run("agent-local-lookup", model, local_tool)
    assert outcome.accuracy == 0.0
    assert outcome.tool_use_rate == 0.0
    assert outcome.tool_calls == []
    # the model answers with a parseable but wrong line, so no error is set
    assert all(o.error is None for o in outcome.task_outcomes)
    # run completed: every task produced an outcome
    assert outcome.total == 3


def test_agent_runaway_tool_calls_hit_step_limit(mock_model_factory, local_tool):
    model = mock_model_factory("always_tool")
    outcome = run("agent-local-lookup", model, local_tool, max_steps=3)
    assert outcome.accuracy == 0.0
    assert all(o.error == "step_limit" for o in outcome.task_outcomes)
    assert all(o.steps == 3 for o in outcome.task_outcomes)


def test_agent_without_answer_line_scores_zero(mock_model_factory, local_tool):
    model = mock_model_factory("no_answer")
    outcome = run("agent-local-lookup", model, local_tool)
    assert outcome.accuracy == 0.0
    assert all(o.error == "no_answer" for o in outcome.task_outcomes)


def test_tool_records_are_bounded_and_digested(mock_model_factory, local_tool):
    model = mock_model_factory("perfect")
    outcome = run("agent-local-lookup", model, local_tool)
    expected_arguments = [
        {"key": task.tool_key} for task in get_tasks("agent-local-lookup", FIXTURE)
    ]
    blob = json.dumps(outcome.tool_calls)
    for arguments in expected_arguments:
        assert arguments["key"] not in blob


def test_tool_use_requires_lookup_not_other_names(mock_model_factory, local_tool):
    # a model that calls a name other than "lookup" must not score via tool_use_rate
    model = mock_model_factory("unknown_tool")
    outcome = run("agent-local-lookup", model, local_tool)
    assert outcome.tool_use_rate == 0.0
    assert all(not o.used_tool for o in outcome.task_outcomes)
    assert outcome.tool_calls  # the calls were recorded, under the fixed label
    assert all(record["name"] == "unknown" for record in outcome.tool_calls)
    assert all(record["error_class"] == "unknown_tool" for record in outcome.tool_calls)
