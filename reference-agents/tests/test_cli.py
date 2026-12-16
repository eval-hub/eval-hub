import json
import os
import subprocess
import sys

from conftest import REPO_ROOT

SRC = REPO_ROOT / "src"


def run_cli(args, env_extra=None, cwd=None):
    env = dict(os.environ)
    env["PYTHONPATH"] = str(SRC)
    env.pop("REFERENCE_AGENT_LOOKUP_URL", None)
    env.pop("REFERENCE_AGENT_MODEL_URL", None)
    env.pop("MODEL_API_KEY", None)
    env.pop("LOOKUP_SERVICE_TOKEN", None)
    env.pop("EVALHUB_JOB_SPEC_PATH", None)
    env.pop("JOB_FILE", None)
    if env_extra:
        env.update(env_extra)
    return subprocess.run(
        [sys.executable, "-m", "reference_agent", *args],
        check=False,
        capture_output=True,
        timeout=60,
        env=env,
        cwd=cwd or REPO_ROOT,
    )


def write_job(tmp_path, job):
    path = tmp_path / "job.json"
    path.write_text(json.dumps(job))
    return str(path)


def local_job(base_url):
    return {
        "schema": "evalhub.reference-agent.job/v1",
        "benchmark_id": "agent-local-lookup",
        "model": {"base_url": base_url, "name": "mock-model"},
        "max_steps": 4,
        "max_tokens": 128,
    }


def dispatched_job_spec(base_url, benchmark_id="agent-local-lookup", parameters=None):
    """The document both EvalHub runtimes write to the job file."""
    spec = {
        "id": "job-123",
        "provider_id": "reference-agent",
        "benchmark_id": benchmark_id,
        "benchmark_index": 0,
        "model": {
            "url": base_url,
            "name": "mock-model",
            "auth": {"secret_ref": "model-auth"},
        },
        "parameters": parameters or {"max_steps": 4, "max_tokens": 128},
        "callback_url": "https://callback.example.test/hook",
        "experiment_name": "exp",
        "exports": {"oci": {"coordinates": {"repository": "r", "tag": "t"}}},
    }
    return spec


def remote_job(base_url):
    job = local_job(base_url)
    job["benchmark_id"] = "agent-remote-lookup"
    return job


def test_version():
    completed = run_cli(["--version"])
    assert completed.returncode == 0
    assert json.loads(completed.stdout)["version"]


def test_list_benchmarks():
    completed = run_cli(["--list-benchmarks"])
    assert completed.returncode == 0
    assert json.loads(completed.stdout) == {
        "benchmarks": ["agent-local-lookup", "agent-remote-lookup"]
    }


def test_missing_job_file(tmp_path):
    completed = run_cli(["--job-file", str(tmp_path / "absent.json")])
    assert completed.returncode == 3
    assert completed.stdout == b""


def test_excessive_json_nesting_rejected_at_startup(tmp_path):
    nested = tmp_path / "nested.json"
    nested.write_text("[" * 10_000 + "]" * 10_000)
    job = write_job(tmp_path, local_job("http://127.0.0.1:9/v1"))
    for path in (str(nested), job):
        result = run_cli(["--job-file", path], {"REFERENCE_AGENT_FIXTURE": str(nested)})
        assert result.returncode == 3
        assert not result.stdout and b"Traceback" not in result.stderr


def test_invalid_job_schema(tmp_path):
    job_file = write_job(tmp_path, {"schema": "nope"})
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 3
    assert completed.stdout == b""


def test_job_file_with_unknown_keys_rejected(tmp_path):
    job = local_job("http://127.0.0.1:9/v1")
    job["temperature"] = 0.0
    job_file = write_job(tmp_path, job)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 3


def test_local_benchmark_end_to_end(tmp_path, mock_model_factory):
    model = mock_model_factory("perfect")
    job_file = write_job(tmp_path, local_job(model.base_url))
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 0
    result = json.loads(completed.stdout)
    assert result["schema"] == "evalhub.reference-agent.result/v1"
    assert result["benchmark_id"] == "agent-local-lookup"
    assert result["overall_score"] == 1.0
    assert result["num_examples_evaluated"] == 3
    metrics = {m["name"]: m["value"] for m in result["metrics"]}
    assert metrics == {"accuracy": 1.0, "tool_use_rate": 1.0}
    assert len(completed.stdout) <= 16 * 1024
    # stdout carries nothing but the result document
    assert completed.stdout.count(b"\n") == 1


def test_remote_benchmark_end_to_end(tmp_path, mock_model_factory, mock_lookup_factory):
    model = mock_model_factory("perfect")
    service = mock_lookup_factory()
    job_file = write_job(tmp_path, remote_job(model.base_url))
    completed = run_cli(
        ["--job-file", job_file], {"REFERENCE_AGENT_LOOKUP_URL": service.base_url}
    )
    assert completed.returncode == 0
    result = json.loads(completed.stdout)
    assert result["benchmark_id"] == "agent-remote-lookup"
    assert result["overall_score"] == 1.0


def test_remote_benchmark_missing_lookup_url_rejected(tmp_path, mock_model_factory):
    model = mock_model_factory("perfect")
    job = local_job(model.base_url)
    job["benchmark_id"] = "agent-remote-lookup"
    job_file = write_job(tmp_path, job)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 3


def test_model_failure_exits_4_without_stdout(tmp_path):
    job_file = write_job(tmp_path, local_job("http://127.0.0.1:1/v1"))
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 4
    assert completed.stdout == b""


def test_model_http_error_exits_4(tmp_path, mock_model_factory):
    model = mock_model_factory("http_error")
    job_file = write_job(tmp_path, local_job(model.base_url))
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 4
    assert completed.stdout == b""


def test_job_file_env_var_is_respected(tmp_path, mock_model_factory, monkeypatch):
    model = mock_model_factory("perfect")
    job_file = write_job(tmp_path, local_job(model.base_url))
    completed = run_cli([], env_extra={"JOB_FILE": job_file})
    assert completed.returncode == 0


def test_remote_benchmark_with_bearer_token(
    tmp_path, mock_model_factory, mock_lookup_factory
):
    model = mock_model_factory("perfect")
    service = mock_lookup_factory(token="secret-token")
    job_file = write_job(tmp_path, remote_job(model.base_url))
    binding = {"REFERENCE_AGENT_LOOKUP_URL": service.base_url}
    without = run_cli(["--job-file", job_file], binding)
    assert without.returncode == 0
    assert json.loads(without.stdout)["overall_score"] == 0.0
    with_token = run_cli(
        ["--job-file", job_file],
        env_extra={**binding, "LOOKUP_SERVICE_TOKEN": "secret-token"},
    )
    assert with_token.returncode == 0
    assert json.loads(with_token.stdout)["overall_score"] == 1.0


def test_runaway_agent_completes_with_zero(tmp_path, mock_model_factory):
    model = mock_model_factory("always_tool")
    job = local_job(model.base_url)
    job["max_steps"] = 2
    job_file = write_job(tmp_path, job)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 0
    result = json.loads(completed.stdout)
    assert result["overall_score"] == 0.0


def test_evalhub_job_spec_path_env_var_is_respected(tmp_path, mock_model_factory):
    # the local runtime exports EVALHUB_JOB_SPEC_PATH per run; the CLI must
    # find the job file through it without any --job-file flag
    job_file = write_job(tmp_path, local_job(mock_model_factory("perfect").base_url))
    completed = run_cli([], env_extra={"EVALHUB_JOB_SPEC_PATH": job_file})
    assert completed.returncode == 0
    assert json.loads(completed.stdout)["benchmark_id"] == "agent-local-lookup"


def test_evalhub_job_spec_path_takes_precedence_over_job_file(
    tmp_path, mock_model_factory
):
    model = mock_model_factory("perfect")
    good = write_job(tmp_path, local_job(model.base_url))
    completed = run_cli(
        [],
        env_extra={
            "EVALHUB_JOB_SPEC_PATH": good,
            "JOB_FILE": str(tmp_path / "absent.json"),
        },
    )
    assert completed.returncode == 0


def test_job_file_flag_takes_precedence_over_evalhub_job_spec_path(
    tmp_path, mock_model_factory
):
    model = mock_model_factory("perfect")
    good = write_job(tmp_path, local_job(model.base_url))
    completed = run_cli(
        ["--job-file", good],
        env_extra={"EVALHUB_JOB_SPEC_PATH": str(tmp_path / "absent.json")},
    )
    assert completed.returncode == 0


def test_dispatched_job_spec_local_lookup(tmp_path, mock_model_factory):
    # what the local and Kubernetes runtimes actually write to the job file
    model = mock_model_factory("perfect")
    spec = dispatched_job_spec(model.base_url)
    job_file = write_job(tmp_path, spec)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 0, completed.stderr.decode()
    result = json.loads(completed.stdout)
    assert result["schema"] == "evalhub.reference-agent.result/v1"
    assert result["benchmark_id"] == "agent-local-lookup"
    assert result["overall_score"] == 1.0


def test_dispatched_job_spec_remote_lookup(
    tmp_path, mock_model_factory, mock_lookup_factory
):
    model = mock_model_factory("perfect")
    service = mock_lookup_factory()
    spec = dispatched_job_spec(
        model.base_url,
        benchmark_id="agent-remote-lookup",
        parameters={"max_steps": 4, "max_tokens": 128},
    )
    job_file = write_job(tmp_path, spec)
    completed = run_cli(
        ["--job-file", job_file], {"REFERENCE_AGENT_LOOKUP_URL": service.base_url}
    )
    assert completed.returncode == 0, completed.stderr.decode()
    result = json.loads(completed.stdout)
    assert result["benchmark_id"] == "agent-remote-lookup"
    assert result["overall_score"] == 1.0


def test_dispatched_job_spec_max_steps_from_parameters(tmp_path, mock_model_factory):
    # always_tool calls the tool every step; honoring parameters.max_steps=2
    # means exactly 2 calls per task, i.e. 3 tasks x 2 steps = 6 records
    model = mock_model_factory("always_tool")
    spec = dispatched_job_spec(
        model.base_url, parameters={"max_steps": 2, "max_tokens": 64}
    )
    job_file = write_job(tmp_path, spec)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 0, completed.stderr.decode()
    result = json.loads(completed.stdout)
    assert len(result["tool_calls"]) == 6
    assert result["overall_score"] == 0.0


def test_dispatched_job_spec_without_callback_or_auth_recorded(
    tmp_path, mock_model_factory
):
    model = mock_model_factory("perfect")
    spec = dispatched_job_spec(model.base_url)
    job_file = write_job(tmp_path, spec)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 0
    # the dispatched fields must not leak into the result document
    assert b"callback.example.test" not in completed.stdout
    assert b"secret_ref" not in completed.stdout


def test_dispatched_job_spec_missing_model_url_rejected(tmp_path):
    spec = dispatched_job_spec("http://127.0.0.1:9/v1")
    del spec["model"]["url"]
    job_file = write_job(tmp_path, spec)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 3
    assert completed.stdout == b""


def test_dispatched_job_spec_bad_max_steps_rejected(tmp_path, mock_model_factory):
    model = mock_model_factory("perfect")
    spec = dispatched_job_spec(model.base_url, parameters={"max_steps": 99})
    job_file = write_job(tmp_path, spec)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 3


def test_incomplete_base_url_rejected(tmp_path):
    job = local_job("https://")
    job_file = write_job(tmp_path, job)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 3


def test_trailing_slash_base_url_accepted(tmp_path, mock_model_factory):
    model = mock_model_factory("perfect")
    job = local_job(model.base_url.rstrip("/") + "/")
    job_file = write_job(tmp_path, job)
    completed = run_cli(["--job-file", job_file])
    assert completed.returncode == 0


def test_dispatched_lookup_override_rejected_before_inference(
    tmp_path, mock_model_factory
):
    model = mock_model_factory("perfect")
    job = dispatched_job_spec(
        model.base_url, "agent-remote-lookup", {"lookup_url": "https://other.invalid"}
    )
    result = run_cli(
        ["--job-file", write_job(tmp_path, job)],
        {
            "REFERENCE_AGENT_LOOKUP_URL": "https://approved.invalid",
            "LOOKUP_SERVICE_TOKEN": "test",
        },
    )
    assert result.returncode == 3
    assert not result.stdout
    assert not model.requests


def test_model_credentials_require_matching_binding(tmp_path, mock_model_factory):
    model = mock_model_factory("perfect")
    for approved in ("", "https://other.invalid/v1"):
        result = run_cli(
            ["--job-file", write_job(tmp_path, local_job(model.base_url))],
            {"REFERENCE_AGENT_MODEL_URL": approved, "MODEL_API_KEY": "test"},
        )
        assert result.returncode == 3
        assert not result.stdout
    assert not model.requests


def test_missing_assistant_message_is_protocol_failure(tmp_path, mock_model_factory):
    model = mock_model_factory("malformed")
    result = run_cli(["--job-file", write_job(tmp_path, local_job(model.base_url))])
    assert result.returncode == 4
    assert not result.stdout


def test_standalone_lookup_override_rejected(tmp_path, mock_model_factory):
    model = mock_model_factory("perfect")
    job = remote_job(model.base_url)
    job["lookup_url"] = "https://other.invalid"
    result = run_cli(
        ["--job-file", write_job(tmp_path, job)],
        {"REFERENCE_AGENT_LOOKUP_URL": "https://approved.invalid"},
    )
    assert result.returncode == 3
    assert not model.requests


def test_model_credentials_matching_binding(tmp_path, mock_model_factory):
    model = mock_model_factory("perfect")
    result = run_cli(
        ["--job-file", write_job(tmp_path, local_job(model.base_url))],
        {"REFERENCE_AGENT_MODEL_URL": model.base_url, "MODEL_API_KEY": "test"},
    )
    assert result.returncode == 0


def test_run_deadline_interrupts_benchmark(monkeypatch, tmp_path, capsys):
    import signal
    import time

    import pytest
    from reference_agent import __main__ as cli

    if not hasattr(signal, "SIGALRM"):
        pytest.skip("requires POSIX timers")
    monkeypatch.setattr(cli, "RUN_TIMEOUT_SECONDS", 1)
    monkeypatch.setattr(cli, "run_benchmark", lambda *a, **kw: time.sleep(3))
    job = write_job(tmp_path, local_job("https://model.invalid"))
    monkeypatch.delenv("MODEL_API_KEY", raising=False)
    monkeypatch.delenv("REFERENCE_AGENT_MODEL_URL", raising=False)
    assert cli.main(["--job-file", job]) == 4
    assert not capsys.readouterr().out


def test_lookup_token_requires_tls_outside_loopback(tmp_path, mock_model_factory):
    model = mock_model_factory("perfect")
    result = run_cli(
        ["--job-file", write_job(tmp_path, remote_job(model.base_url))],
        {
            "REFERENCE_AGENT_LOOKUP_URL": "http://lookup.invalid",
            "LOOKUP_SERVICE_TOKEN": "test",
        },
    )
    assert result.returncode == 3
    assert not result.stdout
    assert not model.requests


def test_malformed_bearer_credentials_are_rejected_without_logging(tmp_path):
    url = "https://127.0.0.1:1/v1"
    for credential, job in (
        ("MODEL_API_KEY", local_job(url)),
        ("LOOKUP_SERVICE_TOKEN", remote_job(url)),
    ):
        for invalid in ("canary\n", "ca\rnary", "canary\t", "canary☃"):
            result = run_cli(
                ["--job-file", write_job(tmp_path, job)],
                {
                    "REFERENCE_AGENT_MODEL_URL": url,
                    "REFERENCE_AGENT_LOOKUP_URL": "https://lookup.invalid",
                    credential: invalid,
                },
            )
            assert b"canary" not in result.stderr
            assert b"Traceback" not in result.stderr
            assert not result.stdout
            assert result.returncode == 3


def test_unexpected_error_text_is_private(monkeypatch, tmp_path, caplog):
    from reference_agent import __main__ as cli

    def fail(*args, **kwargs):
        raise ValueError("private-canary")

    monkeypatch.delenv("MODEL_API_KEY", raising=False)
    monkeypatch.delenv("REFERENCE_AGENT_MODEL_URL", raising=False)
    monkeypatch.setattr(cli, "run_benchmark", fail)
    job = write_job(tmp_path, local_job("https://model.invalid"))
    assert cli.main(["--job-file", job]) == 5
    assert "private-canary" not in caplog.text
