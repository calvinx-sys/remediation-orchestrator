# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise quickstart ordering, failure detection, and resource ownership."""

import contextlib
import io
import os
from pathlib import Path
import signal
import subprocess
import tempfile
import unittest
from unittest import mock
import urllib.error

import quickstart


class QuickstartTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.app = quickstart.Quickstart(self.root, "bazel", self.root, 10)
        self.stdout = io.StringIO()
        self.output = contextlib.redirect_stdout(self.stdout)
        self.output.__enter__()
        self.addCleanup(self.output.__exit__, None, None, None)

    def test_missing_credentials_fail_before_any_command(self):
        with mock.patch.dict(os.environ, {}, clear=True), mock.patch("subprocess.run") as run:
            with self.assertRaisesRegex(RuntimeError, "LLM_BASE_URL, LLM_API_KEY, LLM_MODEL"):
                quickstart.preflight()
            run.assert_not_called()

    def test_boot_keeps_minislurm_resource_detection_away_from_compose(self):
        config = self.root / "config_files/examples/workflows.toml"
        config.parent.mkdir(parents=True)
        config.write_text('known_hosts_file = "{env:HOME}/.config/maestro/minislurm_known_hosts"')
        with (
            mock.patch.object(self.app, "run", return_value="unix:///docker.sock") as run,
            mock.patch.object(self.app, "artifact", return_value="/tmp/artifact"),
            mock.patch.object(self.app, "start") as start,
            mock.patch.object(self.app, "wait"),
            mock.patch.object(self.app, "demonstrate"),
        ):
            self.app.boot()
        slurm_args = next(call.args[1] for call in start.call_args_list if call.args[0] == "minislurm")
        prefix = next(arg.removeprefix("-name=") for arg in slurm_args if arg.startswith("-name="))
        for service in ("maestro-postgresql", "temporal-postgresql", "temporal", "temporal-ui"):
            compose_container = f"{self.app.name}-{service}-1"
            self.assertFalse(compose_container.startswith(prefix + "-"), compose_container)
        self.assertNotIn("-force", slurm_args)
        nro_call = next(call for call in start.call_args_list if call.args[0] == "nro")
        self.assertIn("--load-scripts-from-folder=" + str(self.root / "examples/starlark/breakfix"), nro_call.args[1])
        self.assertEqual(nro_call.args[2]["BUILD_WORKSPACE_DIRECTORY"], str(self.root))
        bootstrap = next(call.args[0] for call in run.call_args_list if "trigger" in call.args[0])
        self.assertEqual(bootstrap[: len(self.app.compose)], self.app.compose)
        self.assertEqual(bootstrap[-2:], ["--schedule-id", "moduleloader_sync_module_schedules"])

    def test_busy_port_is_reported_before_building(self):
        credentials = {"LLM_BASE_URL": "https://llm.example/v1", "LLM_API_KEY": "fixture", "LLM_MODEL": "fixture"}
        with (
            mock.patch.dict(os.environ, credentials),
            mock.patch("shutil.which", return_value="tool"),
            mock.patch("socket.socket") as socket,
        ):
            socket.return_value.__enter__.return_value.bind.side_effect = OSError("busy")
            with self.assertRaisesRegex(RuntimeError, "2223 is in use"):
                quickstart.preflight()

    def test_failed_process_aborts_readiness_wait(self):
        process = mock.Mock()
        process.poll.return_value = 7
        process.returncode = 7
        self.app.processes.append(("bcm", process))
        with self.assertRaisesRegex(RuntimeError, "bcm exited \\(7\\)"):
            self.app.wait("inventory", mock.Mock(return_value=False))

    def test_readiness_retries_connection_failure_then_succeeds(self):
        predicate = mock.Mock(side_effect=[urllib.error.URLError("not ready"), True])
        with mock.patch("time.sleep"):
            self.app.wait("health", predicate)
        self.assertEqual(predicate.call_count, 2)

    def test_readiness_timeout_is_bounded(self):
        with mock.patch("time.monotonic", side_effect=[0, 0, 11]), mock.patch("time.sleep"):
            with self.assertRaisesRegex(RuntimeError, "Timed out waiting for inventory"):
                self.app.wait("inventory", lambda: False)

    def test_artifact_paths_use_execroot_with_custom_symlink_prefix(self):
        with mock.patch.object(
            self.app,
            "run",
            side_effect=[
                "/tmp/bazel/execroot/_main",
                "bazel-out/darwin_arm64-fastbuild/bin/cmd/maestro/maestro_/maestro",
            ],
        ):
            artifact = self.app.artifact("//cmd/maestro")
        self.assertEqual(
            artifact, "/tmp/bazel/execroot/_main/bazel-out/darwin_arm64-fastbuild/bin/cmd/maestro/maestro_/maestro"
        )

    def test_drain_completes_before_poller_is_submitted(self):
        responses = [
            {"workflow_id": "http/drain"},
            {"status": "WORKFLOW_EXECUTION_STATUS_RUNNING"},
            {"status": "WORKFLOW_EXECUTION_STATUS_COMPLETED"},
            {"workflow_id": "http/poller"},
            {"status": "WORKFLOW_EXECUTION_STATUS_RUNNING"},
            {"status": "WORKFLOW_EXECUTION_STATUS_COMPLETED"},
        ]
        with (
            mock.patch.object(quickstart, "request", side_effect=responses) as request,
            mock.patch("time.sleep"),
            mock.patch.object(self.app, "pause_poller"),
            mock.patch.object(self.app, "check_processes", side_effect=[None] * 5 + [KeyboardInterrupt]),
        ):
            with self.assertRaises(KeyboardInterrupt):
                self.app.demonstrate()
        calls = request.call_args_list
        self.assertIn("request_remediation", calls[0].args[0])
        self.assertIn("workflow/status", calls[2].args[0])
        self.assertIn("poll_remediation_requests", calls[3].args[0])
        self.assertIn("workflow_id=http%2Fdrain", calls[2].args[0])

    def test_failed_drain_never_submits_poller(self):
        with mock.patch.object(
            quickstart,
            "request",
            side_effect=[
                {"workflow_id": "http/drain"},
                {"status": "WORKFLOW_EXECUTION_STATUS_FAILED"},
            ],
        ) as request:
            with self.assertRaisesRegex(RuntimeError, "WORKFLOW_EXECUTION_STATUS_FAILED"):
                self.app.run_demonstration()
        self.assertEqual(request.call_count, 2)

    def test_rejected_poller_submission_retries_without_replaying_drain(self):
        with (
            mock.patch.object(
                quickstart,
                "request",
                side_effect=[
                    {"workflow_id": "http/drain"},
                    {"status": "WORKFLOW_EXECUTION_STATUS_COMPLETED"},
                    urllib.error.HTTPError("http://localhost", 429, "busy", {}, None),
                    {"workflow_id": "http/poller"},
                    {"status": "WORKFLOW_EXECUTION_STATUS_FAILED"},
                ],
            ) as request,
            mock.patch("time.sleep"),
        ):
            with self.assertRaisesRegex(RuntimeError, "WORKFLOW_EXECUTION_STATUS_FAILED"):
                self.app.run_demonstration()
        posts = [call.args[0] for call in request.call_args_list if len(call.args) == 2]
        self.assertEqual(sum("request_remediation" in path for path in posts), 1)
        self.assertEqual(sum("poll_remediation_requests" in path for path in posts), 2)

    def test_poller_submission_failure_does_not_replay_post(self):
        failures = (
            urllib.error.HTTPError("http://localhost", 404, "not found", {}, io.BytesIO()),
            urllib.error.HTTPError("http://localhost", 503, "disabled", {}, io.BytesIO()),
            urllib.error.URLError("connection refused"),
            TimeoutError("response timed out"),
            ConnectionResetError("connection reset before response"),
        )
        for failure in failures:
            with (
                self.subTest(failure=failure),
                mock.patch.object(
                    quickstart,
                    "request",
                    side_effect=[
                        {"workflow_id": "http/drain"},
                        {"status": "WORKFLOW_EXECUTION_STATUS_COMPLETED"},
                        failure,
                        # A second POST would start a separate workflow.
                        {"workflow_id": "http/replayed-poller"},
                        {"status": "WORKFLOW_EXECUTION_STATUS_COMPLETED"},
                        {"status": "WORKFLOW_EXECUTION_STATUS_COMPLETED"},
                    ],
                ) as request,
                mock.patch("time.sleep"),
            ):
                with self.assertRaisesRegex(RuntimeError, "not retrying"):
                    self.app.run_demonstration()
                posts = [call.args[0] for call in request.call_args_list if len(call.args) == 2]
                self.assertEqual(sum("poll_remediation_requests" in path for path in posts), 1)

    def test_schedule_is_paused_and_inflight_run_settles_before_drain(self):
        events = []
        descriptions = iter(
            [
                '{"info":{"runningWorkflows":[{"workflowId":"existing-poller"}]}}',
                '{"info":{}}',
            ]
        )

        def temporal(*args):
            events.append(args)
            if "json" in args:
                return next(descriptions)
            return "schedule exists"

        with (
            mock.patch.object(self.app, "temporal", side_effect=temporal),
            mock.patch.object(self.app, "run_demonstration", side_effect=lambda: events.append("drain")),
            mock.patch("time.sleep"),
            mock.patch.object(self.app, "check_processes", side_effect=[None] * 3 + [KeyboardInterrupt]),
        ):
            with self.assertRaises(KeyboardInterrupt):
                self.app.demonstrate()
        self.assertEqual(events[1][:2], ("schedule", "toggle"))
        self.assertIn("--pause", events[1])
        self.assertEqual(events[2][-2:], ("--output", "json"))
        self.assertEqual(events[3][-2:], ("--output", "json"))
        self.assertEqual(events[4], "drain")

    def test_workflow_timeout_or_failure_keeps_stack_inspectable(self):
        for error in (
            quickstart.WaitTimeout("slow workflow"),
            quickstart.WorkflowFailed("failed workflow"),
            quickstart.WorkflowSubmissionFailed("poller submission not confirmed"),
        ):
            with (
                self.subTest(error=error),
                mock.patch.object(self.app, "pause_poller"),
                mock.patch.object(self.app, "run_demonstration", side_effect=error),
                mock.patch.object(self.app, "check_processes", side_effect=KeyboardInterrupt),
                mock.patch.object(self.app, "cleanup") as cleanup,
            ):
                with self.assertRaises(KeyboardInterrupt):
                    self.app.demonstrate()
                cleanup.assert_not_called()
        self.assertIn("Stack and Temporal history remain available", self.stdout.getvalue())

    def test_repeated_interrupts_do_not_skip_compose_teardown(self):
        process = mock.Mock(pid=123)
        process.poll.return_value = None
        process.wait.side_effect = lambda **_: os.kill(os.getpid(), signal.SIGINT)
        self.app.processes.append(("nro", process))
        self.app.compose = ["docker", "compose", "--project-name", self.app.name]
        self.app.compose_started = True
        previous = signal.getsignal(signal.SIGINT)
        with mock.patch("os.killpg"), mock.patch.object(self.app, "run") as run:
            self.app.cleanup()
        self.assertIn("down", run.call_args.args[0])
        self.assertEqual(signal.getsignal(signal.SIGINT), previous)

    def test_child_binaries_discover_their_own_runfiles(self):
        with mock.patch.dict(os.environ, {"RUNFILES_DIR": "/launcher.runfiles", "LLM_MODEL": "fixture"}, clear=True):
            self.assertEqual(quickstart.child_environment(), {"LLM_MODEL": "fixture"})

    def test_cleanup_stops_owned_processes_before_its_compose_project(self):
        process = mock.Mock(pid=123)
        process.poll.return_value = None
        self.app.processes.append(("nro", process))
        self.app.compose = ["docker", "compose", "--project-name", self.app.name]
        self.app.compose_started = True
        actions = mock.Mock()
        with mock.patch("os.killpg", actions.kill), mock.patch.object(self.app, "run", actions.run):
            self.app.cleanup()
        self.assertEqual(actions.mock_calls[0], mock.call.kill(123, signal.SIGTERM))
        command = actions.run.call_args_list[-1].args[0]
        self.assertEqual(command, [*self.app.compose, "down", "--volumes", "--remove-orphans"])
        process.wait.assert_called_once_with(timeout=45)

    def test_cleanup_removes_compose_even_if_log_collection_fails(self):
        self.app.compose = ["docker", "compose", "--project-name", self.app.name]
        self.app.compose_started = True
        with mock.patch.object(self.app, "run", side_effect=[RuntimeError("logs unavailable"), None]) as run:
            with self.assertRaisesRegex(RuntimeError, "logs unavailable"):
                self.app.cleanup()
        self.assertIn("down", run.call_args.args[0])

    def test_shutdown_escalates_only_for_owned_hung_process(self):
        process = mock.Mock(pid=321)
        process.poll.return_value = None
        process.wait.side_effect = [subprocess.TimeoutExpired("fixture", 30), 0]
        self.app.processes.append(("minislurm", process))
        with mock.patch("os.killpg") as kill:
            with self.assertRaisesRegex(RuntimeError, "required SIGKILL"):
                self.app.cleanup()
        self.assertEqual(kill.call_args_list, [mock.call(321, signal.SIGTERM), mock.call(321, signal.SIGKILL)])


if __name__ == "__main__":
    unittest.main()
