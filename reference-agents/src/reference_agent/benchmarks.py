"""Task registry: the two reference agent benchmarks and their fixture.

The bundled fixture is the single source of truth. Both benchmarks draw
their task list and expected answers from it, which keeps runs reproducible
on any machine and any model. The fixture is validated strictly on load:
unknown task sets, missing fields, duplicate task IDs or empty expectations
are load-time errors, not scoring-time surprises.
"""

from __future__ import annotations

import json
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from . import (
    BENCHMARK_IDS,
    BENCHMARK_REMOTE_LOOKUP,
    FIXTURE_SCHEMA,
)
from .tools import MAX_KEY_LENGTH, MAX_VALUE_LENGTH, validate_key

MAX_FIXTURE_BYTES = 4 << 20
# The fixture ships inside the package (see reference_agent/fixtures/), so an
# installed distribution resolves it the same way a source checkout does.
DEFAULT_FIXTURE = Path(__file__).resolve().parent / "fixtures" / "lookup.json"
MAX_TASKS = 64
MAX_QUESTION_LENGTH = 1024


def _validate_fixture_key(key: Any) -> str | None:
    """Return the canonical fixture key, or None when unusable.

    Fixture keys must round-trip through the same validation the lookup
    tool applies: the cleaned key must equal the raw key. Keys that are
    padded with whitespace or otherwise noncanonical are rejected, so a
    REFERENCE_AGENT_FIXTURE override cannot carry keys the tool could
    never return.
    """
    if not isinstance(key, str):
        return None
    cleaned = validate_key(key)
    if cleaned is None or cleaned != key:
        return None
    return cleaned


@dataclass(frozen=True)
class Task:
    id: str
    question: str
    tool_key: str
    expected: str


def load_fixture(path: str | Path = DEFAULT_FIXTURE) -> dict[str, Any]:
    fixture_path = Path(path)
    with fixture_path.open("rb") as handle:
        raw = handle.read(MAX_FIXTURE_BYTES + 1)
    if len(raw) > MAX_FIXTURE_BYTES:
        raise ValueError(f"fixture exceeds {MAX_FIXTURE_BYTES} bytes")
    try:
        document = json.loads(raw)
    except (json.JSONDecodeError, UnicodeDecodeError) as exc:
        raise ValueError(f"fixture is not valid JSON: {exc}") from None
    validate_fixture(document)
    return document


def validate_fixture(document: Any) -> None:
    if not isinstance(document, dict):
        # validation failures are raised as ValueError throughout this package
        # (callers catch ValueError); the type mismatch is a subset of them.
        raise ValueError("fixture must be a JSON object")  # noqa: TRY004
    if document.get("schema") != FIXTURE_SCHEMA:
        raise ValueError(f"fixture schema must be {FIXTURE_SCHEMA!r}")
    entries = document.get("entries")
    if not isinstance(entries, dict) or not entries:
        raise ValueError("fixture must contain a non-empty 'entries' object")
    for key, record in entries.items():
        validated_key = _validate_fixture_key(key)
        if validated_key is None:
            raise ValueError(
                f"fixture entry key {key!r} is not a usable lookup key "
                f"(empty, padded or longer than {MAX_KEY_LENGTH} characters)"
            )
        if not isinstance(record, dict):
            raise ValueError(f"fixture entry {key!r} must be an object")  # noqa: TRY004
        value = record.get("value")
        if not isinstance(value, str) or not value.strip():
            raise ValueError(f"fixture entry {key!r} must have a non-empty value")
        if len(value) > MAX_VALUE_LENGTH:
            raise ValueError(
                f"fixture entry {key!r} value exceeds {MAX_VALUE_LENGTH} characters"
            )
    tasks = document.get("tasks")
    if not isinstance(tasks, dict):
        raise ValueError("fixture must contain a 'tasks' object")  # noqa: TRY004
    unknown = set(tasks) - set(BENCHMARK_IDS)
    if unknown:
        raise ValueError(f"fixture declares unknown benchmarks: {sorted(unknown)}")
    for benchmark_id in BENCHMARK_IDS:
        items = tasks.get(benchmark_id)
        if not isinstance(items, list) or not items:
            raise ValueError(
                f"fixture must declare a non-empty task list for {benchmark_id}"
            )
        if len(items) > MAX_TASKS:
            raise ValueError(
                f"fixture declares more than {MAX_TASKS} tasks for {benchmark_id}"
            )
        seen: set[str] = set()
        for index, item in enumerate(items):
            if not isinstance(item, dict):
                raise ValueError(f"{benchmark_id} task {index} must be an object")  # noqa: TRY004
            task_id = item.get("id")
            question = item.get("question")
            tool_key = item.get("tool_key")
            expected = item.get("expected")
            if not isinstance(task_id, str) or not task_id:
                raise ValueError(
                    f"{benchmark_id} task {index} must have a non-empty id"
                )
            if task_id in seen:
                raise ValueError(
                    f"{benchmark_id} declares duplicate task id {task_id!r}"
                )
            seen.add(task_id)
            if not isinstance(question, str) or not question.strip():
                raise ValueError(
                    f"{benchmark_id} task {task_id!r} must have a question"
                )
            if len(question) > MAX_QUESTION_LENGTH:
                raise ValueError(
                    f"{benchmark_id} task {task_id!r} question is too long"
                )
            validated_tool_key = _validate_fixture_key(tool_key)
            if validated_tool_key is None:
                raise ValueError(
                    f"{benchmark_id} task {task_id!r} tool_key is not a usable lookup key"
                )
            if validated_tool_key not in entries:
                raise ValueError(
                    f"{benchmark_id} task {task_id!r} tool_key is missing from entries"
                )
            if not isinstance(expected, str) or not expected.strip():
                raise ValueError(
                    f"{benchmark_id} task {task_id!r} must have an expected answer"
                )
            if entries[tool_key]["value"] != expected:
                raise ValueError(
                    f"{benchmark_id} task {task_id!r} expected value disagrees with the fixture entry"
                )


def get_tasks(
    benchmark_id: str, fixture_path: str | Path = DEFAULT_FIXTURE
) -> list[Task]:
    if benchmark_id not in BENCHMARK_IDS:
        raise ValueError(
            f"unknown benchmark {benchmark_id!r}; expected one of {BENCHMARK_IDS}"
        )
    document = load_fixture(fixture_path)
    return [
        Task(
            id=item["id"],
            question=item["question"],
            tool_key=item["tool_key"],
            expected=item["expected"],
        )
        for item in document["tasks"][benchmark_id]
    ]


def list_benchmarks() -> list[str]:
    return list(BENCHMARK_IDS)


def is_remote(benchmark_id: str) -> bool:
    if benchmark_id not in BENCHMARK_IDS:
        raise ValueError(f"unknown benchmark {benchmark_id!r}")
    return benchmark_id == BENCHMARK_REMOTE_LOOKUP
