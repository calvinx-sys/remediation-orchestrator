# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Build and supervise a disposable, local breakfix demonstration."""

import argparse
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid


BASE_URL = "http://127.0.0.1:6787"
PORTS = (2223, 5432, 5433, 6787, 7233, 8080, 8081, 8090, 10443)
TARGETS = {
    "nro": "//cmd/maestro",
    "bcm": "//integration/sim/bcmsim/cmd/bcmsim",
    "slurm": "//third_party/slurm/cmd:cmd",
    "frontend": "//sdk/staticfiles:frontend",
    "compose": "//:docker-compose.quickstart",
}


def child_environment():
    # Let each Bazel-built program discover its own runfiles rather than
    # inheriting this Python launcher's runfiles directory.
    excluded = {"RUNFILES_DIR", "RUNFILES_MANIFEST_FILE", "JAVA_RUNFILES", "PYTHON_RUNFILES"}
    return {key: value for key, value in os.environ.items() if key not in excluded}


def module_root(workspace):
    root = Path(workspace)
    if (root / "remediation-orchestrator" / "MODULE.bazel").is_file():
        root /= "remediation-orchestrator"
    if not (root / "examples/starlark/breakfix/example_entrypoint.star").is_file():
        raise RuntimeError("Run this target from an NVIDIA Remediation Orchestrator (NRO) checkout.")
    return root


def preflight():
    missing = [name for name in ("LLM_BASE_URL", "LLM_API_KEY", "LLM_MODEL") if not os.environ.get(name)]
    if missing:
        raise RuntimeError("Export the LLM prerequisites first: " + ", ".join(missing))
    parsed = urllib.parse.urlparse(os.environ["LLM_BASE_URL"])
    if parsed.scheme not in ("http", "https") or not parsed.hostname:
        raise RuntimeError("LLM_BASE_URL must be an HTTP or HTTPS URL.")
    bazel = shutil.which("bazelisk") or shutil.which("bazel")
    if not bazel or not shutil.which("docker"):
        raise RuntimeError("Install Bazelisk and Docker with Compose and Buildx first.")
    for port in PORTS:
        with socket.socket() as listener:
            try:
                listener.bind(("127.0.0.1", port))
            except OSError as error:
                raise RuntimeError(f"Local port {port} is in use; stop the conflicting service and retry.") from error
    return bazel


def request(path, payload=None):
    data = None if payload is None else json.dumps(payload).encode()
    req = urllib.request.Request(BASE_URL + path, data=data, headers={"Content-Type": "application/json"})
    # Local evaluation traffic must not be sent through an inherited HTTP proxy.
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with opener.open(req, timeout=5) as response:
        return json.load(response)


def workflow_path(script, workflow_id):
    query = urllib.parse.urlencode({"workflow_id": workflow_id})
    return f"/api/v1/script/{script}/workflow/status?{query}"


class WaitTimeout(RuntimeError):
    """A bounded readiness or monitoring wait expired."""


class WorkflowFailed(RuntimeError):
    """Temporal reported a terminal workflow failure."""


class WorkflowSubmissionFailed(RuntimeError):
    """A workflow submission did not return a confirmed workflow ID."""


def completed(status):
    if status == "WORKFLOW_EXECUTION_STATUS_COMPLETED":
        return True
    if status == "WORKFLOW_EXECUTION_STATUS_RUNNING":
        return False
    raise WorkflowFailed(f"Workflow ended with {status}; see the retained nro.log for details.")


class Quickstart:
    def __init__(self, root, bazel, state, timeout):
        self.root = root
        self.bazel = bazel
        self.state = state
        self.timeout = timeout
        self.name = "nro-quickstart-" + uuid.uuid4().hex[:12]
        # The MiniSlurm launcher detects existing resources by name prefix.
        # Its prefix must not match this run's Compose dependency containers.
        self.slurm_name = self.name + "-slurm"
        self.processes = []
        self.compose = None
        self.compose_started = False
        self.execution_root = None

    def run(self, args, log="setup", capture=False, timeout=1800):
        with (self.state / f"{log}.log").open("ab") as output:
            result = subprocess.run(
                args,
                cwd=self.root,
                check=False,
                timeout=timeout,
                env=child_environment(),
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE if capture else output,
                stderr=output,
            )
        if result.returncode:
            raise RuntimeError(f"{args[0]} failed ({result.returncode}); see {self.state / (log + '.log')}")
        return result.stdout.decode().strip() if capture else None

    def start(self, name, args, env=None):
        with (self.state / f"{name}.log").open("ab") as output:
            process = subprocess.Popen(
                args,
                cwd=self.root,
                env=env if env is not None else child_environment(),
                stdin=subprocess.DEVNULL,
                stdout=output,
                stderr=output,
                start_new_session=True,
            )
        self.processes.append((name, process))

    def check_processes(self):
        for name, process in self.processes:
            if process.poll() is not None:
                raise RuntimeError(f"{name} exited ({process.returncode}); see {self.state / (name + '.log')}")

    def wait(self, description, predicate):
        print(f"Waiting for {description}...", flush=True)
        deadline = time.monotonic() + self.timeout
        while time.monotonic() < deadline:
            self.check_processes()
            try:
                if predicate():
                    return
            except urllib.error.HTTPError as error:
                if error.code not in (404, 503):
                    raise RuntimeError(f"HTTP {error.code} while waiting for {description}") from error
            except (urllib.error.URLError, TimeoutError, ConnectionError):
                pass
            time.sleep(2)
        raise WaitTimeout(f"Timed out waiting for {description}; see logs in {self.state}")

    def artifact(self, target):
        # Query output paths rather than relying on rules_go's output layout.
        if self.execution_root is None:
            self.execution_root = Path(self.run([self.bazel, "info", "execution_root"], capture=True))
        output = self.run([self.bazel, "cquery", target, "--output=files"], capture=True)
        files = output.splitlines()
        if len(files) != 1:
            raise RuntimeError(f"Expected one build artifact for {target}, got {files!r}")
        return str(self.execution_root / files[0])

    def boot(self):
        print(f"Logs: {self.state}", flush=True)
        for args in (["docker", "info"], ["docker", "compose", "version"], ["docker", "buildx", "version"]):
            self.run(args, timeout=30)
        print("Building NRO, frontend, and simulators with Bazel...", flush=True)
        self.run([self.bazel, "build", *TARGETS.values()])
        artifacts = {name: self.artifact(target) for name, target in TARGETS.items()}
        print("Building the MiniSlurm image (the first build can take several minutes)...", flush=True)
        self.run(
            [
                "docker",
                "buildx",
                "build",
                "--load",
                "--tag",
                "minislurm:quickstart",
                "--file",
                "third_party/slurm/Dockerfile",
                "third_party/slurm",
            ],
            log="image",
        )
        self.compose = ["docker", "compose", "--project-name", self.name, "--file", artifacts["compose"]]
        self.compose_started = True
        print("Starting PostgreSQL and Temporal...", flush=True)
        self.run(
            [
                *self.compose,
                "up",
                "--detach",
                "--wait",
                "--wait-timeout",
                str(self.timeout),
                "maestro-postgresql",
                "temporal",
                "temporal-ui",
            ],
            timeout=self.timeout + 60,
        )
        # Complete search-attribute initialization before any script schedules start.
        self.run([*self.compose, "run", "--rm", "temporal-admin-tools"], timeout=self.timeout)
        slurm_env = child_environment()
        if not slurm_env.get("DOCKER_HOST") or slurm_env.get("DOCKER_CONTEXT"):
            # The Docker CLI reads contexts; the Go Docker client uses DOCKER_HOST.
            slurm_env["DOCKER_HOST"] = self.run(
                [
                    "docker",
                    "context",
                    "inspect",
                    "--format",
                    "{{.Endpoints.docker.Host}}",
                ],
                capture=True,
                timeout=30,
            )
        self.start(
            "minislurm",
            [
                artifacts["slurm"],
                "-image=minislurm:quickstart",
                "-workers=4",
                "-name=" + self.slurm_name,
                "-known-hosts-file=" + str(self.state / "known_hosts"),
            ],
            slurm_env,
        )
        self.start("bcm", [artifacts["bcm"]])
        # The launcher writes the host key only after all workers are ready.
        self.wait("MiniSlurm workers and trusted SSH host key", lambda: (self.state / "known_hosts").is_file())
        # Use a run-local copy so manual example configuration remains reusable.
        config = (self.root / "config_files/examples/workflows.toml").read_text()
        if 'known_hosts_file = "{env:HOME}/.config/maestro/minislurm_known_hosts"' not in config:
            raise RuntimeError("Example SSH configuration changed; cannot select the run-local host key file.")
        config = config.replace(
            'known_hosts_file = "{env:HOME}/.config/maestro/minislurm_known_hosts"',
            'known_hosts_file = "{env:QUICKSTART_KNOWN_HOSTS}"',
        )
        (self.state / "config.toml").write_text(config)
        env = {key: value for key, value in child_environment().items() if not key.startswith("MAESTRO_")}
        env.update(
            {
                "BUILD_WORKSPACE_DIRECTORY": str(self.root),
                "MAESTRO_CONFIG_FILE": str(self.state / "config.toml"),
                "MAESTRO_STATIC_DIR": str(Path(artifacts["frontend"]).parent),
                "MAESTRO_FRONTEND_DEV_SERVER_PORT": "0",
                "MAESTRO_LISTEN_ADDRESS": "127.0.0.1",
                "MAESTRO_AGENT_CALL_HOME_LISTEN_ADDRESS": "127.0.0.1",
                "MINISLURM_SSH_PASSWORD": "minislurm",
                "QUICKSTART_KNOWN_HOSTS": str(self.state / "known_hosts"),
            }
        )
        self.start(
            "nro",
            [
                artifacts["nro"],
                "--load-scripts-from-folder=" + str(self.root / "examples/starlark/breakfix"),
            ],
            env,
        )
        self.wait("NRO core health", lambda: request("/status")["status"] == "ok")
        # The normal reconciler runs every three minutes. Bootstrap this fresh
        # database now so inventory discovery does not wait for that cadence.
        self.run(
            [
                *self.compose,
                "exec",
                "-T",
                "temporal",
                "temporal",
                "--address",
                "temporal:7233",
                "schedule",
                "trigger",
                "--schedule-id",
                "moduleloader_sync_module_schedules",
            ],
            timeout=30,
        )
        self.wait(
            "worker-1 in NRO's Slurm inventory",
            lambda: any(
                node["node_id"] == "worker-1"
                for node in request("/api/v1/slurm/node_state?clusterID=example")["nodes"] or []
            ),
        )
        self.demonstrate()

    def temporal(self, *args):
        return self.run(
            [*self.compose, "exec", "-T", "temporal", "temporal", "--address", "temporal:7233", *args],
            capture=True,
            timeout=30,
        )

    def pause_poller(self):
        schedule_id = "schedule_example_poller-example-remediation-poller"

        def schedule_exists():
            try:
                self.temporal("schedule", "describe", "--schedule-id", schedule_id)
                return True
            except RuntimeError:
                # Reconciliation may not have created the script schedule yet.
                # Command errors remain available in setup.log if this times out.
                return False

        self.wait("the example poller schedule", schedule_exists)
        self.temporal(
            "schedule", "toggle", "--schedule-id", schedule_id, "--pause", "--reason", "Quickstart manual run"
        )
        # Pausing prevents new scheduled runs, but does not stop a run already
        # in flight. Settle those empty runs before creating the drain request.
        self.wait(
            "scheduled pollers to finish before draining worker-1",
            lambda: (
                not json.loads(self.temporal("schedule", "describe", "--schedule-id", schedule_id, "--output", "json"))[
                    "info"
                ].get("runningWorkflows")
            ),
        )

    def demonstrate(self):
        self.pause_poller()
        try:
            self.run_demonstration()
        except (WaitTimeout, WorkflowFailed, WorkflowSubmissionFailed) as error:
            print(f"Workflow monitoring stopped: {error}", flush=True)
            print(
                "Stack and Temporal history remain available for inspection; Ctrl-C stops and deletes them.", flush=True
            )
        while True:
            self.check_processes()
            time.sleep(2)

    def run_demonstration(self):
        entrypoint = "example_entrypoint.star"
        workflow_id = request(
            f"/api/v1/script/{entrypoint}/request_remediation",
            {
                "hostname": "worker-1",
                "summary": "quickstart health check failed",
            },
        )["workflow_id"]
        self.show_workflow("Drain request", workflow_id)
        self.wait(
            "the drain request to complete",
            lambda: completed(request(workflow_path(entrypoint, workflow_id))["status"]),
        )
        poller = "example_poller.star"
        poller_run = {}

        def submit_poller():
            try:
                poller_run.update(request(f"/api/v1/script/{poller}/poll_remediation_requests", {}))
                return True
            except urllib.error.HTTPError as error:
                # A 429 rejects the start. Other failures must not inherit the
                # retry policy used for read-only readiness and status requests.
                if error.code == 429:
                    return False
                raise WorkflowSubmissionFailed(
                    f"Remediation poller submission returned HTTP {error.code}; not retrying."
                ) from error
            except (urllib.error.URLError, TimeoutError, ConnectionError) as error:
                # NRO may have accepted the request before the connection failed.
                raise WorkflowSubmissionFailed(
                    "Remediation poller submission was not confirmed; not retrying. Check Temporal for an existing run."
                ) from error

        self.wait("an available remediation poller slot", submit_poller)
        poller_id = poller_run["workflow_id"]
        self.show_workflow("Remediation poller", poller_id)

        def poller_visible():
            completed(request(workflow_path(poller, poller_id))["status"])
            return True

        self.wait("the remediation poller to be visible in Temporal", poller_visible)
        print("NRO: http://localhost:6787\nTemporal: http://localhost:8080", flush=True)
        print(
            "Follow remediate_node and agent child workflows in Temporal; inspect tools at /system/agents.", flush=True
        )
        print("Keep this command running. Ctrl-C stops the stack and deletes its disposable databases.", flush=True)
        # Monitor the poller beyond HTTP acceptance so a failed workflow is reported.
        self.wait(
            "the remediation poller to complete", lambda: completed(request(workflow_path(poller, poller_id))["status"])
        )
        print(
            "Poller completed. Check its result: resolved returns worker-1 to service; needs_attention leaves it drained.",
            flush=True,
        )

    @staticmethod
    def show_workflow(label, workflow_id):
        encoded = urllib.parse.quote(workflow_id, safe="")
        print(f"{label}: {workflow_id}\n  http://localhost:8080/namespaces/default/workflows/{encoded}", flush=True)

    def cleanup(self):
        # Repeated interrupts must not abandon teardown halfway through.
        handlers = {sig: signal.signal(sig, signal.SIG_IGN) for sig in (signal.SIGINT, signal.SIGTERM)}
        try:
            self.cleanup_owned_resources()
        finally:
            for sig, handler in handlers.items():
                signal.signal(sig, handler)

    def cleanup_owned_resources(self):
        # Stop NRO before simulators, allowing MiniSlurm's own cleanup to run.
        errors = []
        for _, process in reversed(self.processes):
            if process.poll() is None:
                try:
                    os.killpg(process.pid, signal.SIGTERM)
                    try:
                        process.wait(timeout=45)
                    except subprocess.TimeoutExpired:
                        os.killpg(process.pid, signal.SIGKILL)
                        process.wait()
                        errors.append(
                            f"Process {process.pid} required SIGKILL; inspect its log for incomplete cleanup."
                        )
                except ProcessLookupError:
                    process.wait()
                except OSError as error:
                    errors.append(str(error))
        if self.compose_started:
            try:
                self.run([*self.compose, "logs", "--no-color"], log="compose", timeout=30)
            except (RuntimeError, OSError, subprocess.TimeoutExpired) as error:
                errors.append(str(error))
            try:
                self.run([*self.compose, "down", "--volumes", "--remove-orphans"], log="cleanup", timeout=120)
            except (RuntimeError, OSError, subprocess.TimeoutExpired) as error:
                errors.append(str(error))
        if errors:
            raise RuntimeError("Cleanup needs attention: " + "; ".join(errors))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--timeout", type=int, default=1200, help="Readiness/workflow timeout in seconds (default: 1200)"
    )
    args = parser.parse_args()
    if args.timeout <= 0:
        parser.error("--timeout must be positive")
    quickstart = None
    try:
        root = module_root(os.environ.get("BUILD_WORKSPACE_DIRECTORY", os.getcwd()))
        bazel = preflight()
        state = Path(tempfile.mkdtemp(prefix="nro-quickstart-"))
        quickstart = Quickstart(root, bazel, state, args.timeout)
        signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
        quickstart.boot()
    except KeyboardInterrupt:
        print("\nStopping quickstart...", flush=True)
    except (RuntimeError, OSError, subprocess.TimeoutExpired) as error:
        print(f"Quickstart failed: {error}", file=sys.stderr)
        return 1
    finally:
        if quickstart:
            try:
                quickstart.cleanup()
            except RuntimeError as error:
                print(str(error), file=sys.stderr)
                return 1
            finally:
                print(f"Logs retained in {quickstart.state}", flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
