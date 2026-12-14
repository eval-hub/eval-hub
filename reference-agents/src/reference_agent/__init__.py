"""Reference agent benchmarks for the EvalHub OpenShell Phase 1 pilot.

Implements two reproducible agent benchmarks used to qualify sandboxed agent
evaluations:

- ``agent-local-lookup``: the agent loop runs inside the sandbox and answers
  from a bundled fixture via a ``lookup`` tool. Never touches the network.
- ``agent-remote-lookup``: identical loop and scoring, but the ``lookup`` tool
  queries an administrator-approved remote lookup service over HTTP(S).

Scoring is deterministic (normalized exact match against bundled expected
answers) and stdout carries a single bounded JSON result document. See the
package README for the result schema and the job-file contract.
"""

__version__ = "0.1.0"

BENCHMARK_LOCAL_LOOKUP = "agent-local-lookup"
BENCHMARK_REMOTE_LOOKUP = "agent-remote-lookup"
BENCHMARK_IDS = (BENCHMARK_LOCAL_LOOKUP, BENCHMARK_REMOTE_LOOKUP)

RESULT_SCHEMA = "evalhub.reference-agent.result/v1"
JOB_SCHEMA = "evalhub.reference-agent.job/v1"
FIXTURE_SCHEMA = "evalhub.reference-agent.fixture/v1"
