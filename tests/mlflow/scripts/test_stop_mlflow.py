"""Regression tests for the port-scoped MLflow server shutdown script.

Run from the repository root with `make test-scripts`, or directly:

    python3 -m unittest discover -s tests/mlflow/scripts -v

stop_mlflow.sh talks to the operating system only through `ps`, `lsof`, `kill`,
`pgrep` and `pkill`, so every test puts stand-ins for those commands first on
`PATH` and feeds the script a synthetic process table. The matching rules are
therefore deterministic and no MLflow install or real server is needed.

The case that motivated these tests: `mlflow server` forks an ASGI worker
(`python -m uvicorn … mlflow.server.fastapi_app:app`) that names the port only in
its own command line. Once the parent exits the worker is reparented, so the
ancestor chain can no longer identify it and the script used to report it as a
foreign process and leave it listening (exit 1). It is now recognised and
stopped, while processes that merely mention MLflow are still left alone.
"""

import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPTS_DIR = Path(__file__).resolve().parent
MLFLOW_DIR = SCRIPTS_DIR.parent
STOP_SCRIPT = SCRIPTS_DIR / "stop_mlflow.sh"

# The layout the tests describe; only the process command lines matter.
VENV = "/repo/tests/mlflow/.venv-3.18.0"


def server_command(port, workers=1):
    """Return the command line of an `mlflow server` parent process."""
    return (
        f"{VENV}/bin/python {VENV}/bin/mlflow server --host 127.0.0.1 "
        f"--port {port} --workers {workers} "
        f"--backend-store-uri sqlite:///bin/mlflow_{port}.db"
    )


def worker_command(port):
    """Return the command line of the uvicorn worker `mlflow server` forks."""
    return (
        f"{VENV}/bin/python -m uvicorn --host 127.0.0.1 --port {port} "
        "--workers 1 mlflow.server.fastapi_app:app"
    )


# Stand-ins for the OS commands stop_mlflow.sh uses. Each one reads the synthetic
# process table from $FAKE_STATE: commands/<pid> holds a command line, ppids/<pid>
# a parent PID, listeners the PIDs owning the port, and signals receives a line per
# signalled PID. Signalling a PID removes it from the table so the script's wait
# loop observes the shutdown.
FAKE_TOOLS = {
    "ps": """#!/bin/sh
pid=""
field=""
while [ "$#" -gt 0 ]; do
    case "$1" in
        -p) pid="$2"; shift 2 ;;
        -o) field="$2"; shift 2 ;;
        *) shift ;;
    esac
done
case "$field" in
    command=)
        if [ -f "$FAKE_STATE/commands/$pid" ]; then
            cat "$FAKE_STATE/commands/$pid"
            exit 0
        fi
        ;;
    ppid=)
        if [ -f "$FAKE_STATE/ppids/$pid" ]; then
            cat "$FAKE_STATE/ppids/$pid"
            exit 0
        fi
        ;;
esac
exit 1
""",
    "lsof": """#!/bin/sh
cat "$FAKE_STATE/listeners" 2>/dev/null
exit 0
""",
    "kill": """#!/bin/sh
signal="-TERM"
targets=""
for arg in "$@"; do
    case "$arg" in
        -0) signal="-0" ;;
        -*) signal="$arg" ;;
        *) targets="$targets $arg" ;;
    esac
done

forget_pid() {
    rm -f "$FAKE_STATE/commands/$1" "$FAKE_STATE/ppids/$1"
    grep -vx -- "$1" "$FAKE_STATE/listeners" > "$FAKE_STATE/listeners.tmp" 2>/dev/null || true
    mv "$FAKE_STATE/listeners.tmp" "$FAKE_STATE/listeners" 2>/dev/null || true
}

status=0
for pid in $targets; do
    if [ "$signal" = "-0" ]; then
        if [ -f "$FAKE_STATE/commands/$pid" ]; then
            status=0
        else
            status=1
        fi
        continue
    fi
    echo "$signal $pid" >> "$FAKE_STATE/signals"
    forget_pid "$pid"
done
exit $status
""",
    "pgrep": """#!/bin/sh
regex=""
while [ "$#" -gt 0 ]; do
    case "$1" in
        -f) regex="$2"; shift 2 ;;
        *) shift ;;
    esac
done
status=1
for file in "$FAKE_STATE"/commands/*; do
    [ -f "$file" ] || continue
    if grep -Eq -- "$regex" "$file"; then
        basename "$file"
        status=0
    fi
done
exit $status
""",
    "pkill": """#!/bin/sh
mode=""
arg=""
while [ "$#" -gt 0 ]; do
    case "$1" in
        -f|-P) mode="$1"; arg="$2"; shift 2 ;;
        *) shift ;;
    esac
done

forget_pid() {
    echo "pkill $mode $1" >> "$FAKE_STATE/signals"
    rm -f "$FAKE_STATE/commands/$1" "$FAKE_STATE/ppids/$1"
    grep -vx -- "$1" "$FAKE_STATE/listeners" > "$FAKE_STATE/listeners.tmp" 2>/dev/null || true
    mv "$FAKE_STATE/listeners.tmp" "$FAKE_STATE/listeners" 2>/dev/null || true
}

case "$mode" in
    -f)
        for file in "$FAKE_STATE"/commands/*; do
            [ -f "$file" ] || continue
            if grep -Eq -- "$arg" "$file"; then
                forget_pid "$(basename "$file")"
            fi
        done
        ;;
    -P)
        for file in "$FAKE_STATE"/ppids/*; do
            [ -f "$file" ] || continue
            if [ "$(cat "$file")" = "$arg" ]; then
                forget_pid "$(basename "$file")"
            fi
        done
        ;;
esac
exit 0
""",
}

class StopMLflowScriptTest(unittest.TestCase):
    """Runs stop_mlflow.sh against a synthetic process table."""

    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="stop-mlflow-test-"))
        self.state = self.tmp / "state"
        (self.state / "commands").mkdir(parents=True)
        (self.state / "ppids").mkdir(parents=True)
        (self.state / "listeners").write_text("")
        (self.state / "signals").write_text("")

        self.fake_bin = self.tmp / "fake-bin"
        self.fake_bin.mkdir()
        for name, source in FAKE_TOOLS.items():
            tool = self.fake_bin / name
            tool.write_text(source)
            tool.chmod(0o755)

        # `kill` is a bash builtin, so a stand-in earlier on PATH is never consulted.
        # BASH_ENV is sourced by the non-interactive shell that runs the script, so
        # defining a kill function there routes the script's signals to the stand-in.
        self.bash_env = self.tmp / "bash-env.sh"
        self.bash_env.write_text('kill() { "${FAKE_BIN}/kill" "$@"; }\n')

        self.pid_files = []
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.addCleanup(self.remove_pid_files)

    def remove_pid_files(self):
        for path in self.pid_files:
            path.unlink(missing_ok=True)

    def add_process(self, pid, command, ppid=None):
        (self.state / "commands" / str(pid)).write_text(command)
        if ppid is not None:
            (self.state / "ppids" / str(pid)).write_text(str(ppid))

    def add_listeners(self, *pids):
        current = (self.state / "listeners").read_text().split()
        current.extend(str(pid) for pid in pids)
        (self.state / "listeners").write_text("".join(f"{pid}\n" for pid in current))

    def stop(self, port, recorded_pid=None):
        """Run the script for PORT with a clean PID file, optionally pre-populated."""
        pid_file = MLFLOW_DIR / "bin" / f"mlflow_{port}.pid"
        pid_file.parent.mkdir(parents=True, exist_ok=True)
        pid_file.unlink(missing_ok=True)
        self.pid_files.append(pid_file)
        if recorded_pid is not None:
            pid_file.write_text(str(recorded_pid))

        env = dict(os.environ)
        env["PATH"] = f"{self.fake_bin}{os.pathsep}{env['PATH']}"
        env["FAKE_STATE"] = str(self.state)
        env["FAKE_BIN"] = str(self.fake_bin)
        env["BASH_ENV"] = str(self.bash_env)
        env["MLFLOW_PORT"] = str(port)
        return subprocess.run(
            ["bash", str(STOP_SCRIPT)],
            capture_output=True,
            text=True,
            env=env,
            timeout=120,
            check=False,
        )

    def signalled_pids(self):
        return [line.split()[-1] for line in (self.state / "signals").read_text().splitlines()]

    def assertStopped(self, completed, pid):
        output = completed.stdout + completed.stderr
        self.assertEqual(completed.returncode, 0, output)
        self.assertIn("stopped", completed.stdout, output)
        self.assertIn(str(pid), self.signalled_pids(), output)

    def assertLeftRunning(self, completed, pid):
        output = completed.stdout + completed.stderr
        self.assertEqual(completed.returncode, 1, output)
        self.assertIn("refusing to kill", completed.stdout, output)
        self.assertNotIn(str(pid), self.signalled_pids(), output)
        self.assertIn(str(pid), (self.state / "listeners").read_text().split(), output)

    def test_stops_an_orphaned_uvicorn_worker(self):
        # The regression: the parent is gone, so only the worker's own command line
        # identifies it as this port's MLflow server.
        self.add_process(4321, worker_command(5991))
        self.add_listeners(4321)

        self.assertStopped(self.stop(5991), 4321)

    def test_stops_a_worker_through_its_parent(self):
        self.add_process(4320, server_command(5992))
        self.add_process(4322, worker_command(5992), ppid=4320)
        self.add_listeners(4322)

        self.assertStopped(self.stop(5992), 4322)

    def test_stops_a_gunicorn_worker(self):
        # Releases whose `mlflow server` uses gunicorn report the FastAPI app too.
        self.add_process(
            4323,
            f"{VENV}/bin/python {VENV}/bin/gunicorn --bind 127.0.0.1:5993 "
            "mlflow.server.fastapi_app:app",
        )
        self.add_listeners(4323)

        self.assertStopped(self.stop(5993), 4323)

    def test_stops_a_bare_mlflow_server(self):
        self.add_process(4324, "mlflow server --host 127.0.0.1 --port 5994")
        self.add_listeners(4324)

        self.assertStopped(self.stop(5994), 4324)

    def test_stops_the_pid_file_process(self):
        # No listener: the recorded PID is what identifies the server.
        self.add_process(4325, server_command(5995))

        self.assertStopped(self.stop(5995, recorded_pid=4325), 4325)

    def test_leaves_an_unrelated_listener_running(self):
        self.add_process(4326, "/usr/local/bin/node /srv/app/server.js --port 5996")
        self.add_listeners(4326)

        self.assertLeftRunning(self.stop(5996), 4326)

    def test_leaves_a_command_that_merely_mentions_mlflow_running(self):
        self.add_process(
            4327,
            "/usr/bin/grep -rn mlflow.server.fastapi_app:app . --port 5997",
        )
        self.add_listeners(4327)

        self.assertLeftRunning(self.stop(5997), 4327)

    def test_leaves_a_worker_on_another_port_running(self):
        self.add_process(4328, worker_command(5999))
        self.add_listeners(4328)

        self.assertLeftRunning(self.stop(5998), 4328)

    def test_leaves_a_different_asgi_application_running(self):
        self.add_process(
            4329,
            f"{VENV}/bin/python -m uvicorn --host 127.0.0.1 --port 5992 myapp.main:app",
        )
        self.add_listeners(4329)

        self.assertLeftRunning(self.stop(5992), 4329)
