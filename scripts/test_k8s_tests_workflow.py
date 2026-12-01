"""Regression tests for .github/workflows/k8s-tests.yml.

The workflow runs the k8s-tests suite for an admitted pull request and publishes
one commit status, "k8s-tests gate", on the pull request head, which branch
protection can require. A comment event cannot report a check on the pull
request, so that status is the only result a reviewer and the merge gate see,
and it has to be right in both directions.

These tests pull the workflow's own shell out of the file and run it against a
stub ``gh``, with no network and no cluster, pinning:

  1. an authorized run whose suite passed publishes ``success`` and exits 0;
  2. one whose suite failed publishes ``failure`` and exits 1, so the required
     status cannot be satisfied by a run that did not pass;
  3. a run that was **cancelled** publishes nothing and exits 0. A superseded
     run is cancelled by ``concurrency`` and the replacement owns the result for
     that head, so publishing ``failure`` here turned a plain "run it again"
     into a red required check for the replacement's whole duration. A run that
     hits ``timeout-minutes`` is also reported as cancelled, which is why the
     cancelled case must not be published as ``pending`` or ``success`` either;
  4. the in-flight status is ``pending`` under the same context, so a head whose
     run was superseded or timed out stays visibly unresolved instead of keeping
     a stale result or falling back to "Expected";
  5. the status context is exactly ``k8s-tests gate`` wherever it is posted: a
     renamed context silently drops the branch-protection requirement;
  6. no event payload is interpolated into a ``run:`` block, where it would
     become shell rather than data - ``github.event.*`` belongs in ``env:``, as
     the authorize and summary steps already do.

The blocks are read out of the workflow by marker rather than through a YAML
parser: ``make test-scripts`` discovers these tests with the standard library
only, and pyyaml is not available there.
"""

import os
import pathlib
import re
import subprocess
import tempfile
import unittest

SCRIPTS_DIR = pathlib.Path(__file__).resolve().parent
WORKFLOW = SCRIPTS_DIR.parent / ".github" / "workflows" / "k8s-tests.yml"

WORKFLOW_NAME = "k8s-tests.yml"
CONTEXT = "k8s-tests gate"

GATE_STEP = "- name: Publish the gate result on the pull request head"
PENDING_STEP = "- name: Publish the in-flight status on the pull request head"

HEAD_SHA = "8dd0d7e9a2e4b1d1c8c1f1a5a2b3c4d5e6f70819"
RUN_URL = "https://github.com/eval-hub/eval-hub/actions/runs/1234"

# Records the arguments of every gh call in $GH_LOG, so a test can assert both
# what was published and that nothing was published at all.
GH_STUB = """#!/usr/bin/env bash
printf '%s\\n' "$*" >> "${GH_LOG}"
"""


def _dedent(lines):
    """The block with its YAML indentation removed."""
    indents = [len(line) - len(line.lstrip()) for line in lines if line.strip()]
    cut = min(indents) if indents else 0
    return "\n".join(line[cut:] if line.strip() else "" for line in lines) + "\n"


def _block_at(lines, run_line):
    """The script of the `run:` block whose header is lines[run_line]."""
    base = len(lines[run_line]) - len(lines[run_line].lstrip())
    body = []
    for line in lines[run_line + 1 :]:
        if line.strip() and (len(line) - len(line.lstrip())) <= base:
            break
        body.append(line)
    return _dedent(body)


def run_block(marker):
    """The script of the step whose `- name:` contains `marker`."""
    lines = WORKFLOW.read_text().splitlines()
    start = next((i for i, line in enumerate(lines) if marker in line), None)
    if start is None:
        raise AssertionError(f"{marker!r} is not a step in {WORKFLOW_NAME}")
    run_line = next(
        (i for i in range(start, len(lines)) if lines[i].strip().startswith("run:")),
        None,
    )
    if run_line is None:
        raise AssertionError(f"the step {marker!r} runs no script")
    return _block_at(lines, run_line)


def run_blocks():
    """Every `run:` block in the workflow, in file order."""
    lines = WORKFLOW.read_text().splitlines()
    return [
        _block_at(lines, i)
        for i, line in enumerate(lines)
        if line.strip().startswith("run:")
    ]


def run_script(script, **environment):
    """Run `script` with a stub gh first on PATH; return the process and its calls."""
    with tempfile.TemporaryDirectory() as tmp:
        work = pathlib.Path(tmp)
        stub = work / "gh"
        stub.write_text(GH_STUB)
        stub.chmod(0o755)
        log = work / "gh.log"
        log.touch()
        executable = work / "step.sh"
        executable.write_text(script)
        env = {
            "PATH": f"{work}{os.pathsep}{os.environ.get('PATH', '')}",
            "GH_LOG": str(log),
            "GH_TOKEN": "stub-token",
            "REPO": "eval-hub/eval-hub",
            "HEAD_SHA": HEAD_SHA,
            "RUN_URL": RUN_URL,
            **environment,
        }
        proc = subprocess.run(
            ["bash", str(executable)], capture_output=True, text=True, env=env
        )
        return proc, log.read_text().splitlines()


class GateStatusTest(unittest.TestCase):
    """What the gate publishes for each result of the suite job."""

    def gate(self, suite_result):
        return run_script(run_block(GATE_STEP), SUITE_RESULT=suite_result)

    def assert_published(self, calls, state):
        self.assertEqual(len(calls), 1, f"expected one gh call, got {calls}")
        call = calls[0]
        self.assertIn(f"state={state}", call)
        self.assertIn(f"context={CONTEXT}", call)
        self.assertIn(HEAD_SHA, call)
        self.assertIn(RUN_URL, call)

    def test_a_passing_suite_publishes_success(self):
        proc, calls = self.gate("success")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assert_published(calls, "success")

    def test_a_failing_suite_publishes_failure(self):
        proc, calls = self.gate("failure")
        self.assertEqual(proc.returncode, 1, proc.stderr)
        self.assert_published(calls, "failure")

    def test_a_cancelled_run_publishes_nothing(self):
        # Superseded by a newer run, which publishes the result that stands; a run
        # that hit timeout-minutes is reported the same way, so publishing either
        # a pass or "still running" here would misreport a suite that never finished.
        proc, calls = self.gate("cancelled")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(calls, [], f"a cancelled run published {calls}")

    def test_a_skipped_suite_publishes_failure(self):
        proc, calls = self.gate("skipped")
        self.assertEqual(proc.returncode, 1, proc.stderr)
        self.assert_published(calls, "failure")


class InFlightStatusTest(unittest.TestCase):
    """The status that keeps a superseded or timed-out head from looking settled."""

    def test_the_run_announces_itself_as_pending(self):
        proc, calls = run_script(run_block(PENDING_STEP))
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(len(calls), 1, f"expected one gh call, got {calls}")
        call = calls[0]
        self.assertIn("state=pending", call)
        self.assertIn(f"context={CONTEXT}", call)
        self.assertIn(HEAD_SHA, call)

    def test_announcing_the_run_cannot_block_the_suite(self):
        text = WORKFLOW.read_text()
        start = text.index(PENDING_STEP)
        step = text[start : text.index("run:", start)]
        self.assertIn(
            "continue-on-error: true",
            step,
            "a status call must not fail the suite it announces",
        )


class ContractTest(unittest.TestCase):
    """Invariants of the file that no single script shows."""

    def test_the_context_is_exactly_the_required_one(self):
        found = re.findall(r'-f context=(?:"([^"]*)"|(\S+))', WORKFLOW.read_text())
        self.assertEqual([quoted or bare for quoted, bare in found], [CONTEXT, CONTEXT])

    def test_event_data_is_never_interpolated_into_a_run_block(self):
        for index, script in enumerate(run_blocks()):
            for expression in ("${{ github.event", "${{ inputs."):
                self.assertNotIn(
                    expression,
                    script,
                    f"run block {index} interpolates an event value into shell; "
                    "pass it through env:",
                )


if __name__ == "__main__":
    unittest.main()
