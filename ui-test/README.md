<a id="maestro-ui-tests"></a>

# Remediation Orchestrator UI Tests

This directory contains Playwright end-to-end tests for the Remediation Orchestrator UI. Our test harness for Playwright consists of shared go code that orchestrates spinning up an embedded PostgreSQL server with other mocked dependencies (the same way our go integration tests work) in a way that's Bazel compatible. As a result of this, please note that this is not as simple as running Playwright the way you may be used to. Please read on to understand how to actually work with Playwright in our setup.

This harness will spin up a new (mocked) Remediation Orchestrator environment for each Playwright spec file. Each spec gets its own Bazel target (`ui_spec_test` macro in `tests/ui_spec_test.bzl`), providing isolation, parallelism, and per-spec pass/fail granularity in CI. The Gazelle plugin (`gazelle_plugin/uitest_split.go`) automatically maintains these targets.

Note: This harness sadly _does not_ support running Playwright via `playwright test --ui` due to limitations of Bazel and how our go harness works.

## Writing Tests

See [tests](./tests) directory for Playwright files. One thing to note is that this harness supports writing a `.go` file that lets you set up Remediation Orchestrator however you want for the test itself. See [tests/monitor.spec.ts](./tests/monitor.spec.ts) and [monitor.spec.ts.go](./monitor.spec.ts.go) for examples of how to set that up.

When you add a new spec file, run `bazel run //tools/gazelle` to generate the corresponding `ui_spec_test` target in `tests/BUILD.bazel`.

Beyond that, please see [the official Playwright docs](https://playwright.dev/docs/writing-tests) for writing tests (though ignore anything calling out "VSCode plugins or UI mode" since those won't work for us).

## Running Tests

To run the Playwright tests:

```bash
# Run all UI specs
bazel test //ui-test/tests:ui-test --test_output=streamed

# Run a single spec
bazel test //ui-test/tests:monitor-ui-test --test_output=streamed
```

## Filtering Tests

You can pass arbitrary arguments to the underlying Playwright executable via the `PLAYWRIGHT_EXTRA_ARGS` environment variable:

```bash
# Run only tests matching "theme"
bazel test //ui-test/tests:theme-ui-test \
  --test_output=streamed \
  --test_env=PLAYWRIGHT_EXTRA_ARGS="--grep 'some test name'"
```

I recommend aliasing this command or creating a bash function if you will working with Playwright tests often.

## Viewing Test Reports

After running tests via `bazel test`, view the merged HTML report with:

```bash
bazel run //ui-test:show-report
```

This single command handles everything: it detects per-spec blob reports, merges them into a unified HTML report with a combined screenshot gallery, and opens it in your browser.

The trace/report it generates is immensely useful and should be used frequently when debugging failed tests.

## Visual Regression Tests

Visual regression tests compare page screenshots against saved baselines. Existing tests that call the `takeScreenshot` helper in `tests/utils/fixtures.ts` automatically run `toHaveScreenshot` assertions when `VISUAL_SNAPSHOT=1` is set.

**Step 1 — Generate baselines**

Pass `--update-snapshots` via `PLAYWRIGHT_EXTRA_ARGS` to write snapshots into the directory specified by `SNAPSHOT_DIR`. The resulting `.png` files serve as the new baseline for comparison.

```bash
bazel test //ui-test/tests:ui-test \
  --local_test_jobs=4 \
  --test_output=errors \
  --test_env=VISUAL_SNAPSHOT=1 \
  --test_env=SNAPSHOT_DIR=/tmp/nve-visual-baselines \
  --test_env='PLAYWRIGHT_EXTRA_ARGS=--workers=1 --update-snapshots --grep=screenshot.test --pass-with-no-tests' \
  --nocache_test_results \
  --flaky_test_attempts=1
```

If you don't need to run the full test suite you can swap `ui-test` for a more specific target, like `monitor-ui-test`.

**Step 2 — Compare against the baseline**

Run the same target _without `--update-snapshots`_. Playwright diffs each screenshot against the saved baseline and fails the test on any pixel difference above the threshold.

```bash
bazel test //ui-test/tests:ui-test \
  --local_test_jobs=4 \
  --test_output=errors \
  --test_env=VISUAL_SNAPSHOT=1 \
  --test_env=SNAPSHOT_DIR=/tmp/nve-visual-baselines \
  --test_env='PLAYWRIGHT_EXTRA_ARGS=--workers=1 --grep=screenshot.test --pass-with-no-tests' \
  --nocache_test_results \
  --flaky_test_attempts=1
```

**Step 3 — View the report**

```bash
bazel run //ui-test:show-report
```

The merged report includes a screenshot gallery with Actual/Diff/Expected toggles for any failing visual comparisons (use `1` and `3` on your keyboard to easily toggle back and forth).