# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise native CNPG and PostgreSQL readiness gates without a live cluster.

Run this regression suite with fake kubectl and Helm to check deadlines and safe
diagnostics, then use real Helmfile scheduling to check presync dependency gates.
"""

import glob
import json
import os
from pathlib import Path
import sys
import time
from types import SimpleNamespace

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "tests"))

from nrotest.fake_cli import b64
from nrotest.helpers import (
    check,
    command,
    has,
    install_fake,
    lacks,
    mkdir,
    read_text,
    run,
    run_suite,
    temp_dir,
    test_env,
    write_text,
)


ROOT = os.getenv("NRO_HELM_ROOT", str(Path(__file__).resolve().parents[1]))
DEADLINE = "within the 5s readiness deadline (readiness.timeoutSeconds)"


def setup(credential=False, **overrides):
    """Fake kubectl and helm first on PATH; credential adds a valid owner Secret; overrides apply last."""
    env = test_env()
    directory = temp_dir(prefix="readiness fixture ")
    env["PATH"] = directory + os.pathsep + env["PATH"]
    env["GATE_FIXTURE_DIR"] = directory
    env["GATE_JSON_TRACE"] = directory + "/trace.jsonl"
    env["KUBECONFIG"] = directory + "/kube config"
    write_text(env["KUBECONFIG"], "apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\n")
    write_text(env["GATE_JSON_TRACE"], "")
    for tool in ["kubectl", "helm"]:
        install_fake(directory, tool)
    lock = json.loads(read_text(ROOT + "/helmfile/locks/upstream.lock.json"))
    env["GATE_HELM_VERSION"] = lock["tools"]["helm"]
    env["GATE_CNPG_IMAGE"] = lock["images"]["cnpgOperator"]
    if credential:
        env["FAKE_URI"] = b64("postgresql://x")
        env["FAKE_USERNAME"] = b64("remediation-orchestrator")
        env["FAKE_PASSWORD"] = b64("s3cret")
    env.update(overrides)
    return env


def gate(env, name, args, good, timeout=20):
    outcome = command([sys.executable, "-I", ROOT + "/scripts", name] + args, env=env, timeout=timeout)
    check.eq(outcome.returncode == 0, good, "\n" + outcome.stdout + outcome.stderr)
    return outcome


def database(env, good=False, deadline="5", timeout=20):
    owner = "remediation-orchestrator"
    result = gate(env, "wait-for-postgresql", [owner, "nro-db", "nro-db-app", owner, owner, deadline], good, timeout)
    for secret in ["s3cret", b64("s3cret")]:
        lacks(result.stdout + result.stderr, secret)
    return result


def test_no_postsync_hooks():
    for path in glob.glob(ROOT + "/helmfile/**/*.gotmpl", recursive=True) + glob.glob(
        ROOT + "/helmfile/**/*.yaml", recursive=True
    ):
        for line in read_text(path).splitlines():
            check.false("events:" in line and "postsync" in line, "postsync hooks found in " + path)


def test_operator_image_mismatch():
    env = setup()
    expected = env["GATE_CNPG_IMAGE"]
    env["GATE_CNPG_IMAGE"] = "ghcr.io/cloudnative-pg/cloudnative-pg:wrong-version"
    result = gate(env, "wait-for-cnpg-operator", ["cnpg-system", "cnpg", "30"], False)
    has(
        result.stderr,
        "CNPG operator image mismatch in Deployment cnpg-system/cnpg: found ghcr.io/cloudnative-pg/cloudnative-pg:wrong-version, expected "
        + expected,
    )


def test_operator_image_lookup_timeout():
    # Leave headroom for the six successful setup commands under build load.
    # The image lookup itself must still exceed the entire readiness budget.
    env = setup(GATE_IMAGE_DELAY="30")
    result = gate(env, "wait-for-cnpg-operator", ["cnpg-system", "cnpg", "15"], False, timeout=25)
    check.eq(result.returncode, 1)
    has(
        result.stderr,
        "CNPG operator gate: reading the image of Deployment cnpg-system/cnpg failed or did not finish within the 15s readiness deadline",
        result.stderr,
    )
    lacks(result.stderr, "main returned -1")


def test_operator_missing_crd():
    env = setup(FAKE_WAIT_ERROR="error: timed out waiting for the condition")
    result = gate(env, "wait-for-cnpg-operator", ["cnpg-system", "cnpg", "5"], False)
    has(result.stderr, "error: timed out waiting for the condition")
    has(
        result.stderr,
        "CNPG operator gate: CRD clusters.postgresql.cnpg.io becoming Established failed or did not finish " + DEADLINE,
    )


def test_operator_webhook_deadline():
    env = setup()
    started = time.monotonic()
    result = gate(env, "wait-for-cnpg-operator", ["cnpg-system", "cnpg", "8"], False)
    check.true(time.monotonic() - started < 20)
    has(
        result.stderr,
        "CNPG admission webhook was not ready within the 8s readiness deadline (readiness.timeoutSeconds); missing: a ready endpoint of Service cnpg-system/cnpg-webhook-service; a CA bundle in mutatingwebhookconfiguration",
    )


def test_database_unready_cluster():
    result = database(setup(FAKE_WAIT_ERROR="error: timed out waiting for the condition"))
    has(result.stderr, "PostgreSQL gate: CNPG Cluster remediation-orchestrator/nro-db did not become Ready " + DEADLINE)


def test_database_missing_credential():
    result = database(setup())
    has(
        result.stderr,
        "PostgreSQL gate: Secret remediation-orchestrator/nro-db-app needs base64 keys uri, username and password (CNPG writes it for Cluster nro-db)",
    )


def test_database_unexpected_owner():
    result = database(setup(credential=True, FAKE_USERNAME=b64("someone-else")))
    has(
        result.stderr,
        "PostgreSQL gate: Secret remediation-orchestrator/nro-db-app has a username other than the expected database owner remediation-orchestrator (Cluster nro-db)",
    )
    lacks(result.stdout + result.stderr, "someone-else")


def test_database_missing_primary():
    result = database(setup(credential=True, FAKE_NO_PRIMARY="1"))
    has(result.stderr, "CNPG Cluster remediation-orchestrator/nro-db is Ready but records no status.currentPrimary")


def test_database_silent_retry_keeps_safe_diagnostic():
    # A later attempt that fails without output keeps the SQL failure diagnostic. The
    # gate never reflects psql output, which can quote connection credentials.
    env = setup(
        credential=True,
        FAKE_EXEC_ERROR='psql: error: connection to server failed: FATAL:  password authentication failed for user "remediation-orchestrator"',
        FAKE_SILENT_RETRY_DIR=temp_dir(prefix="silent retry "),
    )
    result = database(env, deadline="8")
    check.true(
        read_text(env["FAKE_SILENT_RETRY_DIR"] + "/attempts").count("\n") >= 2,
        "the silent-retry fixture never reached a second exec",
    )
    has(
        result.stderr,
        "PostgreSQL gate: SELECT 1 as remediation-orchestrator on database remediation-orchestrator through Service remediation-orchestrator/nro-db-rw (run in pod db-1) did not succeed within the 8s readiness deadline (readiness.timeoutSeconds); last error: authenticated SELECT 1 failed or returned an unexpected result",
    )
    for untrusted in ["psql:", "password authentication failed", "no attempt ran before the deadline"]:
        lacks(result.stdout + result.stderr, untrusted)


def test_database_password_is_delivered_only_through_stdin():
    env = setup(credential=True)
    database(env, True)
    trace = read_text(env["GATE_JSON_TRACE"])
    lacks(trace, "s3cret")
    lacks(trace, b64("s3cret"))


def test_database_failover_refreshes_exec_target():
    env = setup(credential=True, FAKE_FAILOVER_DIR=temp_dir(prefix="failover "))
    database(env, True, "15")
    check.eq(read_text(env["FAKE_FAILOVER_DIR"] + "/targets"), "db-1\ndb-2\n")


def test_native_gate_inherits_credential_helper_environment():
    database(setup(credential=True, GATE_REQUIRE_HELPER_ENV="1", CREDENTIAL_HELPER_FIXTURE="operator-session"), True)


def test_missing_arguments_rejected():
    for name in ["wait-for-cnpg-operator", "wait-for-postgresql"]:
        gate(setup(), name, [], False)


def production(env=None):
    if env is None:
        env = setup()
    env["GATE_MODE"] = "production"
    directory = env["GATE_FIXTURE_DIR"]
    mkdir(directory + "/chart/templates")
    write_text(directory + "/chart/Chart.yaml", "apiVersion: v2\nname: gate-fixture\nversion: 0.1.0\n")
    state = run(["helmfile", "-f", ROOT + "/helmfile/helmfile.yaml.gotmpl", "-e", "local", "build"], env).stdout
    documents = run(["yq", "-o", "json", "select(.releases)"], env, stdin=state).stdout
    state = json.loads(documents)
    releases = []
    for release in state["releases"]:
        if release.get("installed") is False:
            continue
        release["chart"] = directory + "/chart"
        release.pop("version", None)
        release.pop("values", None)
        for hook in release.get("hooks", []):
            check.eq(hook["command"], "python3")
            task = (
                "wait-for-cnpg-operator" if release["name"] in ["nro-db", "nro-temporal-db"] else "wait-for-postgresql"
            )
            check.eq(hook["args"][:3], ["-I", "../scripts", task])
            # Helmfile evaluates production hooks from helmfile/. The synthetic
            # state lives elsewhere, so retain the exact task and arguments while
            # making its source directory explicit.
            hook["args"][1] = ROOT + "/scripts"
        releases.append(release)
    state = {"helmDefaults": state["helmDefaults"], "releases": releases}
    env["GATE_PRODUCTION_STATE"] = directory + "/production.yaml"
    write_text(
        env["GATE_PRODUCTION_STATE"], run(["yq", "-p", "json", "-o", "yaml"], env, stdin=json.dumps(state)).stdout
    )
    return env


def production_run(env, good=True, args=(), sync_args=()):
    write_text(env["GATE_JSON_TRACE"], "")
    helmfile = ["helmfile", "--helm-binary", env["GATE_FIXTURE_DIR"] + "/helm", "-f", env["GATE_PRODUCTION_STATE"]]
    result = command([*helmfile, *args, "sync", "--skip-deps", "--skip-refresh", *sync_args], env=env, timeout=90)
    check.eq(result.returncode == 0, good, "\n" + result.stdout + result.stderr)
    trace = [json.loads(line) for line in read_text(env["GATE_JSON_TRACE"]).splitlines() if line]
    # Map each upgraded release to its position in the combined helm/kubectl
    # trace so callers can assert gate ordering. Helmfile runs
    # "helm upgrade --install RELEASE CHART ...", so the release name sits two
    # arguments after "upgrade".
    upgraded = {}
    for index, call in enumerate(trace):
        if call["tool"] == "helm" and "upgrade" in call["args"]:
            release = call["args"][call["args"].index("upgrade") + 2]
            upgraded[release] = index
    return SimpleNamespace(result=result, trace=trace, upgraded=upgraded)


def flag(call, name):
    args = call["args"]
    return args[args.index(name) + 1] if name in args else ""


def production_sync(env, expected_context, args=()):
    outcome = production_run(env, args=args)
    upgrades = [call for call in outcome.trace if call["tool"] == "helm" and "upgrade" in call["args"]]
    gates = [call for call in outcome.trace if call["tool"] == "kubectl"]
    temporal_gate = next(
        i for i, call in enumerate(outcome.trace) if call["tool"] == "kubectl" and "nro-temporal-db-app" in call["args"]
    )
    check.eq(
        sorted(outcome.upgraded.keys()),
        sorted(
            [
                "cnpg",
                "nro-bootstrap",
                "nro-collector",
                "nro-db",
                "nro-temporal",
                "nro-temporal-db",
                "remediation-orchestrator",
            ]
        ),
    )
    check.true(
        outcome.upgraded["nro-db"] < outcome.upgraded["nro-bootstrap"]
        and outcome.upgraded["nro-bootstrap"] < outcome.upgraded["remediation-orchestrator"]
    )
    order = [outcome.upgraded[name] for name in ["nro-temporal-db", "nro-temporal", "nro-bootstrap"]]
    check.true(order == sorted(order), "Temporal ran out of order")
    check.true(outcome.upgraded["nro-temporal-db"] < temporal_gate < outcome.upgraded["nro-temporal"])
    for call in upgrades:
        check.true("--wait" in call["args"] and "--wait-for-jobs" in call["args"])
        check.eq(flag(call, "--kube-context") or call["contextEnv"], expected_context)
    check.true(len(gates) > 0)
    for call in gates:
        check.eq(flag(call, "--context"), expected_context)
    for argument in ["crd/clusters.postgresql.cnpg.io", "nro-db-app", "nro-temporal-db-app", "temporal_visibility"]:
        check.true(any(argument in arg for call in gates for arg in call["args"]), argument)


def test_production_python_path_with_spaces():
    env = setup()
    directory = env["GATE_FIXTURE_DIR"] + "/python executable with spaces"
    mkdir(directory)
    os.symlink(sys.executable, directory + "/python3")
    env["PATH"] = directory + os.pathsep + env["PATH"]
    env["HELM_KUBECONTEXT"] = "python-fixture-cluster"
    production_sync(production(env), "python-fixture-cluster")


def test_production_context_from_helm_environment():
    env = production()
    env["HELM_KUBECONTEXT"] = "helm-env-cluster"
    production_sync(env, "helm-env-cluster")


def test_production_explicit_context_preserves_spaces_and_slash():
    env = production()
    env["HELM_KUBECONTEXT"] = "helm-env-cluster"
    production_sync(env, "target cluster/review", ["--kube-context", "target cluster/review"])


def test_production_environment_context_precedence():
    env = production()
    env["HELM_KUBECONTEXT"] = "helm-env-cluster"
    state = read_text(env["GATE_PRODUCTION_STATE"])
    write_text(
        env["GATE_PRODUCTION_STATE"], "environments:\n  default:\n    kubeContext: configured-cluster\n---\n" + state
    )
    production_sync(env, "configured-cluster")


def test_failing_database_gate_blocks_dependents():
    for cluster, blocked in [
        ("nro-db", ["nro-bootstrap", "remediation-orchestrator"]),
        ("nro-temporal-db", ["nro-temporal", "nro-bootstrap", "remediation-orchestrator"]),
    ]:
        env = production()
        env["GATE_FAIL_CLUSTER"] = cluster
        outcome = production_run(env, False)
        has(
            outcome.result.stdout + outcome.result.stderr,
            "PostgreSQL gate: CNPG Cluster remediation-orchestrator/" + cluster + " did not become Ready",
        )
        gate_index = next(
            i
            for i, call in enumerate(outcome.trace)
            if call["tool"] == "kubectl" and "cluster.postgresql.cnpg.io/" + cluster in call["args"]
        )
        for name in blocked:
            check.false(name in outcome.upgraded, name + " upgraded after failed gate")
        check.true(outcome.upgraded[cluster] < gate_index)


def test_selected_runtime_sync_runs_the_database_only_with_transitive_needs():
    # Helmfile's selector contract: a selected release syncs alone unless
    # --include-transitive-needs adds what it needs, here the Temporal database, before the
    # servers.
    env = production()
    alone = production_run(env, args=["-l", "name=nro-temporal"])
    check.eq(sorted(alone.upgraded), ["nro-temporal"])
    chained = production_run(env, args=["-l", "name=nro-temporal"], sync_args=["--include-transitive-needs"])
    check.true(
        {"nro-temporal-db", "nro-temporal"} <= set(chained.upgraded)
        and not {"nro-db", "nro-bootstrap", "remediation-orchestrator"} & set(chained.upgraded),
        sorted(chained.upgraded),
    )
    check.true(
        chained.upgraded["nro-temporal-db"] < chained.upgraded["nro-temporal"],
        "selected sync ran nro-temporal before its database",
    )


def stack_command(env, command_name, state=None, selection=()):
    """Run the real Helmfile with the fake Helm; returns the result and the tool calls it made."""
    write_text(env["GATE_JSON_TRACE"], "")
    args = [
        "helmfile",
        "--helm-binary",
        env["GATE_FIXTURE_DIR"] + "/helm",
        "-f",
        ROOT + "/helmfile/helmfile.yaml.gotmpl",
    ]
    args += ["-e", "local"]
    if state is not None:
        path = env["GATE_FIXTURE_DIR"] + "/command state.json"
        write_text(path, json.dumps(state))
        args += ["--state-values-file", path]
    result = command([*args, *selection, command_name, "--skip-deps"], env=env, timeout=90)
    trace = [json.loads(line) for line in read_text(env["GATE_JSON_TRACE"]).splitlines() if line]
    return result, trace


def test_no_global_hook_precedes_release_operations():
    # Gates are release presync hooks only: the state declares no global hook (such as a
    # prepare hook) that could run before Helm diffs or changes a release.
    env = setup()
    for state in [None, {"temporal": {"values": {"serviceAccount": {"create": True}}}}]:
        args = ["helmfile", "-f", ROOT + "/helmfile/helmfile.yaml.gotmpl", "-e", "local"]
        if state is not None:
            path = env["GATE_FIXTURE_DIR"] + "/build state.json"
            write_text(path, json.dumps(state))
            args += ["--state-values-file", path]
        built = run([*args, "build"], env).stdout
        document = json.loads(run(["yq", "-o", "json", "select(.releases)"], env, stdin=built).stdout)
        check.false(document.get("hooks"), "the state declares global hooks: " + json.dumps(document.get("hooks")))


def test_diff_and_apply_reach_helm_diff_with_managed_and_external_temporal():
    for command_name, state in [
        ["diff", None],
        ["apply", None],
        ["apply", {"temporal": {"mode": "external", "address": "temporal.example.invalid:7233", "web": False}}],
    ]:
        result, trace = stack_command(setup(), command_name, state)
        check.eq(result.returncode, 0, command_name + "\n" + result.stdout + result.stderr)
        check.true(
            any(call["tool"] == "helm" and "diff" in call["args"] for call in trace),
            command_name + " did not reach helm-diff\n" + result.stdout + result.stderr,
        )


def test_hanging_exec_deadline_terminates_active_descendants():
    env = setup(credential=True, FAKE_HANG_EXEC_DIR=temp_dir(prefix="hanging exec "))
    started = time.monotonic()
    result = database(env, deadline="5", timeout=9)
    check.true(time.monotonic() - started < 9, "hanging exec overran deadline")
    has(result.stderr, "did not succeed " + DEADLINE)
    has(result.stderr, "last error: authenticated SELECT 1 command did not finish before the deadline")

    # The fake CLI starts a second runner that keeps updating this file.
    # Both the blocked fake and its active descendant must stop at the deadline.
    heartbeat = env["FAKE_HANG_EXEC_DIR"] + "/heartbeat"
    check.true(os.path.exists(heartbeat), "fixture never reached nested exec")
    last = read_text(heartbeat)
    time.sleep(0.5)
    check.eq(read_text(heartbeat), last, "gate left a descendant running")


def test_database_malformed_credential_encoding_is_quiet():
    for key in ["FAKE_URI", "FAKE_USERNAME", "FAKE_PASSWORD"]:
        result = database(setup(credential=True, **{key: "!invalid-secret-encoding!"}))
        has(result.stderr, "needs base64 keys uri, username and password")
        lacks(result.stdout + result.stderr, "!invalid-secret-encoding!")


if __name__ == "__main__":
    run_suite(globals())
