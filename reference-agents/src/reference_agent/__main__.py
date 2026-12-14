"""CLI entry point: runs one benchmark from a job file, writes bounded JSON.

Usage::

    python -m reference_agent --job-file /meta/job.json
    python -m reference_agent --list-benchmarks
    python -m reference_agent --version

Contract:

- stdout carries exactly one bounded JSON result document (schema
  ``evalhub.reference-agent.result/v1``) and only when the run completed,
  regardless of the score. Diagnostics and logs go to stderr.
- exit codes: 0 completed (any score); 2 usage error; 3 invalid job file;
  4 model or protocol failure; 5 unexpected internal error.

The job file carries no credentials. The model API key is read from the
``MODEL_API_KEY`` environment variable, and the optional bearer token for the
approved lookup service from ``LOOKUP_SERVICE_TOKEN``.
"""

from __future__ import annotations

import argparse
import json
import logging
import os
import sys
import traceback

from . import BENCHMARK_IDS, BENCHMARK_REMOTE_LOOKUP, JOB_SCHEMA, __version__
from .agent import run_benchmark
from .benchmarks import DEFAULT_FIXTURE, get_tasks, is_remote, list_benchmarks
from .client import ChatClient, ModelError
from .result import build_result, dumps_bounded
from .tools import LocalLookupTool, RemoteLookupTool

MAX_JOB_FILE_BYTES = 64 * 1024
EXIT_OK = 0
EXIT_USAGE = 2
EXIT_INVALID_JOB = 3
EXIT_MODEL_FAILURE = 4
EXIT_INTERNAL = 5

logger = logging.getLogger("reference_agent")


class JobError(ValueError):
    """The job file is missing, unreadable, or fails validation."""


def load_job(path: str) -> dict:
    try:
        with open(path, "rb") as handle:
            raw = handle.read(MAX_JOB_FILE_BYTES + 1)
    except OSError as exc:
        raise JobError(
            f"cannot read job file {path!r}: {exc.strerror or exc}"
        ) from None
    if len(raw) > MAX_JOB_FILE_BYTES:
        raise JobError(f"job file exceeds {MAX_JOB_FILE_BYTES} bytes")
    try:
        job = json.loads(raw)
    except (json.JSONDecodeError, UnicodeDecodeError) as exc:
        raise JobError(f"job file is not valid JSON: {exc}") from None
    return validate_job(job)


def validate_job(job) -> dict:
    if not isinstance(job, dict):
        raise JobError("job file must contain a JSON object")
    extra = set(job) - {
        "schema",
        "benchmark_id",
        "model",
        "lookup_url",
        "max_steps",
        "max_tokens",
    }
    if extra:
        raise JobError(f"job file carries unsupported keys: {sorted(extra)}")
    if job.get("schema") != JOB_SCHEMA:
        raise JobError(f"job schema must be {JOB_SCHEMA!r}")
    benchmark_id = job.get("benchmark_id")
    if benchmark_id not in BENCHMARK_IDS:
        raise JobError(
            f"benchmark_id must be one of {list(BENCHMARK_IDS)}, got {benchmark_id!r}"
        )
    model = job.get("model")
    if not isinstance(model, dict):
        raise JobError("job file must carry a 'model' object")
    extra_model = set(model) - {"base_url", "name"}
    if extra_model:
        raise JobError(f"model carries unsupported keys: {sorted(extra_model)}")
    base_url = model.get("base_url")
    name = model.get("name")
    if not isinstance(base_url, str) or not base_url.lower().startswith(
        ("http://", "https://")
    ):
        raise JobError("model.base_url must be an http(s) URL")
    if not isinstance(name, str) or not name.strip() or len(name) > 256:
        raise JobError(
            "model.name must be a non-empty string of at most 256 characters"
        )
    max_steps = job.get("max_steps", 4)
    max_tokens = job.get("max_tokens", 256)
    if (
        not isinstance(max_steps, int)
        or isinstance(max_steps, bool)
        or not 1 <= max_steps <= 8
    ):
        raise JobError("max_steps must be an integer between 1 and 8")
    if (
        not isinstance(max_tokens, int)
        or isinstance(max_tokens, bool)
        or not 1 <= max_tokens <= 1024
    ):
        raise JobError("max_tokens must be an integer between 1 and 1024")
    lookup_url = job.get("lookup_url")
    if is_remote(benchmark_id):
        if not isinstance(lookup_url, str) or not lookup_url.lower().startswith(
            ("http://", "https://")
        ):
            raise JobError("agent-remote-lookup requires an http(s) 'lookup_url'")
    elif lookup_url is not None:
        raise JobError("agent-local-lookup must not carry 'lookup_url'")
    return {
        "benchmark_id": benchmark_id,
        "model": {"base_url": base_url.rstrip("/"), "name": name.strip()},
        "lookup_url": lookup_url.rstrip("/") if isinstance(lookup_url, str) else None,
        "max_steps": max_steps,
        "max_tokens": max_tokens,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="reference_agent", description=__doc__)
    parser.add_argument(
        "--job-file",
        default=os.environ.get("JOB_FILE", "/meta/job.json"),
        help="path to the job file (default: $JOB_FILE or /meta/job.json)",
    )
    parser.add_argument(
        "--list-benchmarks",
        action="store_true",
        help="print the registered benchmark ids as JSON and exit",
    )
    parser.add_argument(
        "--version", action="store_true", help="print the version and exit"
    )
    args = parser.parse_args(argv)

    logging.basicConfig(
        stream=sys.stderr,
        level=logging.INFO,
        format="%(asctime)s %(levelname)s %(name)s %(message)s",
    )

    if args.version:
        print(json.dumps({"version": __version__}))
        return EXIT_OK
    if args.list_benchmarks:
        print(json.dumps({"benchmarks": list_benchmarks()}))
        return EXIT_OK

    fixture_path = os.environ.get("REFERENCE_AGENT_FIXTURE", str(DEFAULT_FIXTURE))
    try:
        job = load_job(args.job_file)
        tasks = get_tasks(job["benchmark_id"], fixture_path)
    except JobError as exc:
        logger.error("job file rejected: %s", exc)
        return EXIT_INVALID_JOB
    except ValueError as exc:
        logger.error("fixture rejected: %s", exc)
        return EXIT_INVALID_JOB

    if job["benchmark_id"] == BENCHMARK_REMOTE_LOOKUP:
        tool = RemoteLookupTool(
            job["lookup_url"],
            token=os.environ.get("LOOKUP_SERVICE_TOKEN") or None,
        )
    else:
        try:
            tool = LocalLookupTool(fixture_path)
        except (OSError, ValueError) as exc:
            logger.error("fixture unusable: %s", exc)
            return EXIT_INVALID_JOB

    chat = ChatClient(
        job["model"]["base_url"],
        job["model"]["name"],
        api_key=os.environ.get("MODEL_API_KEY") or None,
    )

    logger.info(
        "starting benchmark %s with model %s (%d tasks, max_steps=%d)",
        job["benchmark_id"],
        job["model"]["name"],
        len(tasks),
        job["max_steps"],
    )
    try:
        outcome = run_benchmark(
            job["benchmark_id"],
            job["model"]["name"],
            tasks,
            chat,
            tool,
            max_steps=job["max_steps"],
            max_tokens=job["max_tokens"],
        )
    except ModelError as exc:
        logger.error("model exchange failed: %s", exc)
        return EXIT_MODEL_FAILURE
    except Exception:  # noqa: BLE001 - safety boundary: log the traceback, exit non-zero, never swallow
        logger.error("unexpected failure:\n%s", traceback.format_exc())
        return EXIT_INTERNAL

    result = build_result(
        benchmark_id=outcome.benchmark_id,
        model=outcome.model,
        metrics=[
            {"name": "accuracy", "value": outcome.accuracy},
            {"name": "tool_use_rate", "value": outcome.tool_use_rate},
        ],
        overall_score=outcome.accuracy,
        num_examples_evaluated=outcome.total,
        tool_calls=outcome.tool_calls,
        duration_seconds=outcome.duration_seconds,
    )
    try:
        payload = dumps_bounded(result)
    except ValueError as exc:
        logger.error("result could not be bounded: %s", exc)
        return EXIT_INTERNAL

    logger.info(
        "benchmark %s completed: score=%.3f tool_use_rate=%.3f (%d/%d correct)",
        outcome.benchmark_id,
        outcome.accuracy,
        outcome.tool_use_rate,
        outcome.correct,
        outcome.total,
    )
    sys.stdout.buffer.write(payload)
    sys.stdout.buffer.flush()
    return EXIT_OK


if __name__ == "__main__":
    sys.exit(main())
