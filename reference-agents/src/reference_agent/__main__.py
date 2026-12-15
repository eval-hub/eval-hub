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

Job file resolution precedence (first set wins):

1. ``--job-file`` (explicit flag)
2. ``EVALHUB_JOB_SPEC_PATH`` (exported per run by the EvalHub local runtime;
   the file both runtimes write)
3. ``JOB_FILE``
4. ``/meta/job.json`` (the Kubernetes mount default)

Two document shapes are accepted as the job file. The reference-agent job
(``evalhub.reference-agent.job/v1``) carries the schema marker and the
permitted fields directly. A dispatched EvalHub JobSpec — the document both
runtimes write to the job file — is translated before validation:
``model.url`` becomes ``model.base_url``, ``model.name`` becomes ``model.name``,
``parameters.max_steps`` and ``parameters.max_tokens`` become ``max_steps`` and
``max_tokens``. Lookup URL overrides are rejected, and everything else
(``id``, ``provider_id``, ``auth``, ``callback_url``, ``exports``,
``primary_score``, ``num_examples``, experiment metadata, ``test_data_ref``) is
ignored — it is never recorded in the result document. After translation the
document carries the reference-agent schema marker and only the permitted
fields. See the README job file contract for the resulting format.

The job file carries no credentials. The model API key is read from the
``MODEL_API_KEY`` environment variable, and the optional bearer token for the
approved lookup service from ``LOOKUP_SERVICE_TOKEN``.
"""

from __future__ import annotations

import argparse
import json
import logging
import os
import signal
import sys
from urllib.parse import urlsplit

from . import BENCHMARK_IDS, BENCHMARK_REMOTE_LOOKUP, JOB_SCHEMA, __version__
from .agent import run_benchmark
from .benchmarks import DEFAULT_FIXTURE, get_tasks, is_remote, list_benchmarks
from .client import ChatClient, ModelError
from .result import build_result, dumps_bounded
from .tools import LocalLookupTool, RemoteLookupTool

RUN_TIMEOUT_SECONDS = 300
MAX_JOB_FILE_BYTES = 64 * 1024
DEFAULT_K8S_JOB_FILE = "/meta/job.json"
EXIT_OK = 0
EXIT_USAGE = 2
EXIT_INVALID_JOB = 3
EXIT_MODEL_FAILURE = 4
EXIT_INTERNAL = 5

logger = logging.getLogger("reference_agent")


class JobError(ValueError):
    """The job file is missing, unreadable, or fails validation."""


def resolve_job_file_path(cli_path: str | None, env) -> str:
    """Resolve which job file to load.

    Precedence: --job-file > EVALHUB_JOB_SPEC_PATH (exported per run by the
    EvalHub local runtime) > JOB_FILE > /meta/job.json (Kubernetes default).
    Empty values are treated as unset.
    """
    for candidate in (
        cli_path,
        env.get("EVALHUB_JOB_SPEC_PATH"),
        env.get("JOB_FILE"),
    ):
        if isinstance(candidate, str) and candidate.strip():
            return candidate
    return DEFAULT_K8S_JOB_FILE


def translate_dispatched_job(document: dict) -> dict:
    """Translate a dispatched EvalHub JobSpec into the reference-agent job.

    The document both runtimes write to the job file carries the run
    identifier, the model reference (url/name/auth), benchmark parameters and
    the callback URL. Only what the benchmark consumes is carried over; the
    result is a reference-agent job document, which is then validated like
    any other job file. Fields outside the whitelist — authentication, the
    callback URL, exports, the experiment name and tags — are dropped and can
    never reach the result document or the logs.
    """
    benchmark_id = document.get("benchmark_id")
    if not isinstance(benchmark_id, str) or not benchmark_id.strip():
        raise JobError("dispatched job spec must carry a non-empty 'benchmark_id'")
    model = document.get("model")
    if not isinstance(model, dict):
        raise JobError("dispatched job spec must carry a 'model' object")
    url = model.get("url")
    name = model.get("name")
    if not isinstance(url, str) or not url.strip():
        raise JobError("dispatched job spec model must carry a 'url'")
    if not isinstance(name, str):
        raise JobError("dispatched job spec model must carry a 'name'")
    parameters = document.get("parameters")
    if parameters is None:
        parameters = {}
    if not isinstance(parameters, dict):
        raise JobError("dispatched job spec 'parameters' must be an object")
    translated = {
        "schema": JOB_SCHEMA,
        "benchmark_id": benchmark_id,
        "model": {"base_url": url, "name": name},
    }
    if "lookup_url" in parameters or "lookup_url" in document:
        raise JobError("lookup_url is controlled by the installation")
    for field in ("max_steps", "max_tokens"):
        value = parameters.get(field)
        if value is not None:
            # Booleans are ints in Python but never valid bounds here.
            if isinstance(value, bool) or not isinstance(value, int):
                raise JobError(
                    f"dispatched job spec parameters.{field} must be an integer"
                )
            translated[field] = value
    return translated


def normalize_job(document):
    """Return the reference-agent job document for either accepted shape."""
    if not isinstance(document, dict):
        raise JobError("job file must contain a JSON object")
    if "schema" in document:
        # Reference-agent job (or an unknown schema): validated as-is.
        return document
    # No schema marker: treat as a dispatched EvalHub JobSpec.
    return translate_dispatched_job(document)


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
    return validate_job(normalize_job(job))


def _http_url(raw, field):
    """Validate a user-supplied http(s) endpoint URL.

    Requires an http or https scheme and a non-empty hostname. Anything
    incomplete ('https://', 'https://host with spaces/', 'ftp://…') is
    rejected through the handled CLI error path. Trailing slashes are
    removed before comparing bindings.
    """
    if not isinstance(raw, str):
        raise JobError(f"{field} must be a string")
    if any(character.isspace() or not character.isprintable() for character in raw):
        raise JobError(f"{field} must not contain whitespace or control characters")
    try:
        parts = urlsplit(raw)
        port = parts.port
    except ValueError:
        raise JobError(f"{field} is not a valid URL") from None
    if parts.scheme.lower() not in ("http", "https"):
        raise JobError(f"{field} must use the http or https scheme")
    if not parts.hostname:
        raise JobError(f"{field} must include a non-empty hostname")
    if parts.username is not None or port == 0 or "?" in raw or "#" in raw:
        raise JobError(
            f"{field} must be a base URL without credentials, query or fragment"
        )
    return raw.rstrip("/")


def _bound_endpoint(binding, credential, requested_url=None):
    """Only attach a process credential to its installation-bound base URL."""
    token = os.environ.get(credential)
    if token and any(not "!" <= char <= "~" for char in token):
        raise JobError(f"{credential} must contain only visible ASCII without spaces")
    approved = os.environ.get(binding)
    if not approved:
        if requested_url is None or token:
            raise JobError(f"{binding} is required")
        return requested_url
    url = _http_url(approved, binding)
    if requested_url is not None and requested_url != url:
        raise JobError(f"endpoint does not match {binding}")
    if token:
        parts = urlsplit(url)
        if parts.scheme != "https" and parts.hostname not in {"127.0.0.1", "::1"}:
            raise JobError(f"{binding} requires HTTPS outside loopback")
    return url


def validate_job(job) -> dict:
    if not isinstance(job, dict):
        raise JobError("job file must contain a JSON object")
    extra = set(job) - {
        "schema",
        "benchmark_id",
        "model",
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
    base_url = _http_url(base_url, "model.base_url")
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
    base_url = _bound_endpoint("REFERENCE_AGENT_MODEL_URL", "MODEL_API_KEY", base_url)
    lookup_url = None
    if is_remote(benchmark_id):
        lookup_url = _bound_endpoint(
            "REFERENCE_AGENT_LOOKUP_URL", "LOOKUP_SERVICE_TOKEN"
        )
    return {
        "benchmark_id": benchmark_id,
        "model": {"base_url": base_url, "name": name.strip()},
        "lookup_url": lookup_url,
        "max_steps": max_steps,
        "max_tokens": max_tokens,
    }


def _deadline_expired(signum, frame):
    raise ModelError("benchmark deadline exceeded")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="reference_agent", description=__doc__)
    parser.add_argument(
        "--job-file",
        default=None,
        help=(
            "path to the job file "
            "(default: $EVALHUB_JOB_SPEC_PATH, then $JOB_FILE, then /meta/job.json)"
        ),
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
    job_file = resolve_job_file_path(args.job_file, os.environ)
    try:
        job = load_job(job_file)
        tasks = get_tasks(job["benchmark_id"], fixture_path)
    except JobError as exc:
        logger.error("job file rejected: %s", exc)
        return EXIT_INVALID_JOB
    except (ValueError, OSError) as exc:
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
    # Bound even a stalled stream on the Linux sandbox, where socket
    # timeouts alone only cap the gap between successive reads.
    if hasattr(signal, "SIGALRM"):
        previous = signal.signal(signal.SIGALRM, _deadline_expired)
        signal.alarm(RUN_TIMEOUT_SECONDS)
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
    except Exception as exc:  # noqa: BLE001 - keep private exception text out of logs
        logger.error("unexpected benchmark failure (%s)", type(exc).__name__)
        return EXIT_INTERNAL
    finally:
        if hasattr(signal, "SIGALRM"):
            signal.alarm(0)
            signal.signal(signal.SIGALRM, previous)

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
