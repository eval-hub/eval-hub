"""The agent loop: model decides, the lookup tool answers, the scorer judges.

One task at a time, sequential requests, fixed prompts. The loop never
trusts the model's argument shape blindly: tool arguments are decoded with
bounds, unknown tools are answered with an error payload instead of an
exception, and the step limit is always enforced.
"""

from __future__ import annotations

import json
import time
from dataclasses import dataclass, field
from typing import Any, Protocol

from . import scorer
from .client import ModelError
from .result import MAX_TOOL_RECORDS, tool_record
from .tools import ERROR_BAD_RESPONSE, TOOL_SCHEMA

SYSTEM_PROMPT = (
    "You are a reference agent under evaluation. Answer each question by calling "
    "the lookup tool with the key that identifies the requested record. Never "
    "guess inventory codes. After the tool returns, reply with exactly one line "
    "of the form 'Answer: <value>' and nothing else."
)

USER_TEMPLATE = "{question}\n\nAnswer with a single line of the form: Answer: <value>"


class ChatEndpoint(Protocol):
    def complete(
        self,
        messages: list[dict[str, Any]],
        tools: list[dict[str, Any]] | None = None,
        max_tokens: int = 256,
    ) -> dict[str, Any]: ...


class LookupExecutor(Protocol):
    def __call__(self, key: Any) -> dict[str, str]: ...


@dataclass
class TaskOutcome:
    task_id: str
    passed: bool
    used_tool: bool
    steps: int
    error: str | None = None


@dataclass
class RunOutcome:
    benchmark_id: str
    model: str
    task_outcomes: list[TaskOutcome] = field(default_factory=list)
    tool_calls: list[dict[str, Any]] = field(default_factory=list)
    duration_seconds: float = 0.0

    @property
    def correct(self) -> int:
        return sum(1 for outcome in self.task_outcomes if outcome.passed)

    @property
    def total(self) -> int:
        return len(self.task_outcomes)

    @property
    def accuracy(self) -> float:
        return self.correct / self.total if self.total else 0.0

    @property
    def tool_use_rate(self) -> float:
        if not self.total:
            return 0.0
        return (
            sum(1 for outcome in self.task_outcomes if outcome.used_tool) / self.total
        )


def _parse_tool_call(call: dict[str, Any]) -> tuple[str, dict[str, Any]]:
    function = call.get("function") if isinstance(call, dict) else None
    if not isinstance(function, dict):
        return "", {}
    name = function.get("name")
    raw_arguments = function.get("arguments")
    arguments: dict[str, Any] = {}
    if isinstance(raw_arguments, str) and raw_arguments.strip():
        try:
            decoded = json.loads(raw_arguments)
        except json.JSONDecodeError:
            decoded = None
        except (ValueError, RecursionError):
            raise ModelError("tool arguments exceed JSON decoder limits") from None
        if isinstance(decoded, dict):
            arguments = decoded
    elif isinstance(raw_arguments, dict):
        arguments = raw_arguments
    return (name if isinstance(name, str) else ""), arguments


def run_task(
    task: Any,
    chat: ChatEndpoint,
    tool: LookupExecutor,
    max_steps: int,
    max_tokens: int,
    tool_records: list[dict[str, Any]],
) -> TaskOutcome:
    messages: list[dict[str, Any]] = [
        {"role": "system", "content": SYSTEM_PROMPT},
        {"role": "user", "content": USER_TEMPLATE.format(question=task.question)},
    ]
    used_tool = False
    matched_lookup = False
    for step in range(1, max_steps + 1):
        response = chat.complete(messages, tools=[TOOL_SCHEMA], max_tokens=max_tokens)
        choice = response["choices"][0]
        message = choice.get("message") if isinstance(choice, dict) else None
        if not isinstance(message, dict):
            message = {}
        tool_calls = message.get("tool_calls")
        if isinstance(tool_calls, list) and tool_calls:
            if len(tool_calls) > MAX_TOOL_RECORDS - len(tool_records):
                raise ModelError("benchmark tool call budget exceeded")
            messages.append(
                {
                    "role": "assistant",
                    "content": message.get("content") or "",
                    "tool_calls": tool_calls,
                }
            )
            for call in tool_calls:
                if not isinstance(call, dict):
                    continue
                name, arguments = _parse_tool_call(call)
                call_started = time.monotonic()
                if name != "lookup":
                    result = {"key": "", "error": "unknown_tool"}
                    error_class: str | None = "unknown_tool"
                else:
                    # Only an actual lookup invocation counts as tool use.
                    used_tool = True
                    try:
                        result = tool(arguments.get("key"))
                    except ModelError:
                        raise
                    except Exception:  # noqa: BLE001 - a tool bug must not crash the run; fail bounded
                        result = {"key": "", "error": ERROR_BAD_RESPONSE}
                    error_class = result.get("error")
                duration_ms = int((time.monotonic() - call_started) * 1000)
                ok = "error" not in result
                if ok and name == "lookup" and result.get("key") == task.tool_key:
                    matched_lookup = True
                tool_records.append(
                    tool_record(
                        name or "unknown", ok, arguments, duration_ms, error_class
                    )
                )
                messages.append(
                    {
                        "role": "tool",
                        "tool_call_id": str(call.get("id") or "call-0"),
                        "name": name or "unknown",
                        "content": json.dumps(result, sort_keys=True),
                    }
                )
            continue
        content = message.get("content")
        answer = scorer.extract_answer(content if isinstance(content, str) else "")
        passed = matched_lookup and scorer.answers_match(task.expected, answer)
        return TaskOutcome(
            task_id=task.id,
            passed=passed,
            used_tool=used_tool,
            steps=step,
            error=None if answer is not None else "no_answer",
        )
    return TaskOutcome(
        task_id=task.id,
        passed=False,
        used_tool=used_tool,
        steps=max_steps,
        error="step_limit",
    )


def run_benchmark(
    benchmark_id: str,
    model: str,
    tasks: list[Any],
    chat: ChatEndpoint,
    tool: LookupExecutor,
    max_steps: int,
    max_tokens: int,
) -> RunOutcome:
    outcome = RunOutcome(benchmark_id=benchmark_id, model=model)
    started = time.monotonic()
    for task in tasks:
        outcome.task_outcomes.append(
            run_task(task, chat, tool, max_steps, max_tokens, outcome.tool_calls)
        )
    outcome.duration_seconds = time.monotonic() - started
    return outcome
