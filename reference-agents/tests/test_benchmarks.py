import json

import pytest

from reference_agent import BENCHMARK_IDS, FIXTURE_SCHEMA
from reference_agent.benchmarks import (
    get_tasks,
    list_benchmarks,
    load_fixture,
    validate_fixture,
)

from conftest import FIXTURE


def test_list_benchmarks():
    assert list_benchmarks() == ["agent-local-lookup", "agent-remote-lookup"]


def test_fixture_validates():
    document = load_fixture(FIXTURE)
    assert document["schema"] == FIXTURE_SCHEMA


def test_both_benchmarks_have_three_tasks():
    for benchmark_id in BENCHMARK_IDS:
        tasks = get_tasks(benchmark_id, FIXTURE)
        assert len(tasks) == 3
        assert all(task.expected for task in tasks)


def test_expected_answers_match_fixture_entries():
    document = load_fixture(FIXTURE)
    for benchmark_id in BENCHMARK_IDS:
        for task in get_tasks(benchmark_id, FIXTURE):
            assert document["entries"][task.tool_key]["value"] == task.expected


def test_questions_do_not_leak_tool_keys():
    # A model that guesses the key from the question text alone must not exist:
    # keys are hyphenated identifiers absent from the natural-language question.
    for benchmark_id in BENCHMARK_IDS:
        for task in get_tasks(benchmark_id, FIXTURE):
            assert task.tool_key not in task.question


def test_unknown_benchmark_rejected():
    with pytest.raises(ValueError):
        get_tasks("agent-sideways-lookup", FIXTURE)


def test_validate_fixture_rejects_unknown_benchmark():
    document = load_fixture(FIXTURE)
    broken = dict(document)
    broken["tasks"] = {**document["tasks"], "agent-sideways-lookup": []}
    with pytest.raises(ValueError):
        validate_fixture(broken)


def test_validate_fixture_rejects_mismatched_expected():
    document = load_fixture(FIXTURE)
    broken = json.loads(json.dumps(document))
    broken["tasks"]["agent-local-lookup"][0]["expected"] = "NOT-THE-VALUE"
    with pytest.raises(ValueError):
        validate_fixture(broken)


def test_validate_fixture_rejects_duplicate_task_ids():
    document = load_fixture(FIXTURE)
    broken = json.loads(json.dumps(document))
    broken["tasks"]["agent-local-lookup"].append(
        dict(broken["tasks"]["agent-local-lookup"][0])
    )
    with pytest.raises(ValueError):
        validate_fixture(broken)
