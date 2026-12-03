#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Unified Playwright report viewer: merges per-spec blob reports if needed,
# then opens the HTML report (skips browser open in CI).
#
# Usage: bazel run //ui-test:show-report [-- --flaky]
set -euo pipefail

SHOW_FLAKY=false
if [ "${1:-}" = "--flaky" ]; then
	SHOW_FLAKY=true
fi

# --- begin runfiles.bash initialization ---
# Copy-pasted from https://github.com/bazelbuild/bazel/blob/master/tools/bash/runfiles/runfiles.bash
if [[ ! -d "${RUNFILES_DIR:-/dev/null}" && ! -f "${RUNFILES_MANIFEST_FILE:-/dev/null}" ]]; then
	if [[ -f "$0.runfiles_manifest" ]]; then
		export RUNFILES_MANIFEST_FILE="$0.runfiles_manifest"
	elif [[ -f "$0.runfiles/MANIFEST" ]]; then
		export RUNFILES_MANIFEST_FILE="$0.runfiles/MANIFEST"
	elif [[ -f "$0.runfiles/bazel_tools/tools/bash/runfiles/runfiles.bash" ]]; then
		export RUNFILES_DIR="$0.runfiles"
	fi
fi
if [[ -f "${RUNFILES_DIR:-/dev/null}/bazel_tools/tools/bash/runfiles/runfiles.bash" ]]; then
	source "${RUNFILES_DIR}/bazel_tools/tools/bash/runfiles/runfiles.bash"
elif [[ -f "${RUNFILES_MANIFEST_FILE:-/dev/null}" ]]; then
	source "$(grep -m1 "^bazel_tools/tools/bash/runfiles/runfiles.bash " \
		"$RUNFILES_MANIFEST_FILE" | cut -d ' ' -f 2-)"
else
	echo >&2 "ERROR: cannot find @bazel_tools//tools/bash/runfiles:runfiles.bash"
	exit 1
fi
# --- end runfiles.bash initialization ---

if [ -z "${BUILD_WORKSPACE_DIRECTORY:-}" ]; then
	echo "Error: This script must be run via 'bazel run //ui-test:show-report'"
	exit 1
fi

# Resolve paths using runfiles
NODE_BIN="$(rlocation "$NODEJS_BINARY")"
PLAYWRIGHT_PKG_DIR="$(rlocation "$PLAYWRIGHT_NODE_MODULES_DIR")"
PLAYWRIGHT_CLI="$PLAYWRIGHT_PKG_DIR/cli.js"

if [ ! -x "$NODE_BIN" ]; then
	echo "Error: Node.js binary not found at $NODE_BIN"
	exit 1
fi

if [ ! -f "$PLAYWRIGHT_CLI" ]; then
	echo "Error: Playwright CLI not found at $PLAYWRIGHT_CLI"
	exit 1
fi

TESTLOGS_BASE="$BUILD_WORKSPACE_DIRECTORY/out/testlogs/ui-test"
# Write merged report to playwright-report/ at workspace root.
MERGED_REPORT_DIR="$BUILD_WORKSPACE_DIRECTORY/playwright-report"
FLAKY_REPORT_DIR="$BUILD_WORKSPACE_DIRECTORY/playwright-report-flaky"

TEMP_DIRS=()
trap 'rm -rf "${TEMP_DIRS[@]}"' EXIT

# Collect and merge blob reports for each variant (main pass, then flaky retries).
for BLOB_SUBDIR in blob-report flaky-blob-report; do
	if [ "$BLOB_SUBDIR" = "blob-report" ]; then
		TARGET_DIR="$MERGED_REPORT_DIR"
	else
		TARGET_DIR="$FLAKY_REPORT_DIR"
	fi

	# Collect blob reports from per-spec test runs (searches recursively for subpackages)
	blob_count=0
	MERGE_INPUT_DIR=$(mktemp -d)
	TEMP_DIRS+=("$MERGE_INPUT_DIR")

	while IFS= read -r -d '' blob_file; do
		cp "$blob_file" "$MERGE_INPUT_DIR/"
		blob_count=$((blob_count + 1))
	done < <(find "$TESTLOGS_BASE" -path "*/test.outputs/${BLOB_SUBDIR}/*.zip" -print0 2>/dev/null)

	if [ "$blob_count" -gt 0 ]; then
		# --- Merge per-spec blob reports into unified HTML ---
		echo "Found $blob_count ${BLOB_SUBDIR} report(s), merging..."

		# Each per-spec test runs in an isolated temp directory, so blob reports
		# record different testDir paths. Create a merge config that points testDir
		# to the actual tests location so merge-reports can reconcile them.
		MERGE_CONFIG=$(mktemp "${MERGE_INPUT_DIR}/merge-config.XXXXXX.json")
		cat >"$MERGE_CONFIG" <<-EOF
			{
			  "testDir": "$BUILD_WORKSPACE_DIRECTORY/ui-test/tests"
			}
		EOF

		rm -rf "$TARGET_DIR"

		# Playwright merge-reports writes to playwright-report/ in CWD by default.
		# Set PLAYWRIGHT_HTML_REPORT to control the output location directly.
		PLAYWRIGHT_HTML_REPORT="$TARGET_DIR" PLAYWRIGHT_HTML_OPEN=never \
			"$NODE_BIN" "$PLAYWRIGHT_CLI" merge-reports \
			-c "$MERGE_CONFIG" \
			--reporter="html" \
			"$MERGE_INPUT_DIR"

		if [ ! -d "$TARGET_DIR" ]; then
			echo "Warning: Could not locate merged report output"
		fi

		if [ "$BLOB_SUBDIR" = "blob-report" ]; then
			# Merge screenshot galleries from per-spec test runs
			MERGE_SCREENSHOTS="$(rlocation "$MERGE_SCREENSHOTS_SCRIPT")"
			if [ -f "$MERGE_SCREENSHOTS" ]; then
				echo "Merging screenshot galleries..."
				"$NODE_BIN" "$MERGE_SCREENSHOTS" \
					--output-dir "$TARGET_DIR" \
					--testlogs-base "$TESTLOGS_BASE"

				# Inject a floating link to screenshots.html into the Playwright report SPA.
				# Playwright's show-report server routes unknown paths to index.html (SPA mode),
				# so screenshots.html must be opened via a link rendered inside index.html itself.
				INDEX_HTML="$TARGET_DIR/index.html"
				if [ -f "$INDEX_HTML" ] && [ -f "$TARGET_DIR/screenshots.html" ]; then
					LINK_SNIPPET='<div style="position:fixed;top:12px;right:16px;z-index:9999"><a href="screenshots.html" target="_blank" style="background:#1a73e8;color:#fff;padding:6px 12px;border-radius:4px;text-decoration:none;font-family:sans-serif;font-size:13px">Screenshots Gallery</a></div>'
					perl -pi -e "s|</body>|${LINK_SNIPPET}</body>|" "$INDEX_HTML"
				fi
			else
				echo "Warning: merge-screenshots script not found, skipping screenshot gallery merge"
			fi

			REPORT_DIR="$TARGET_DIR"
			echo ""
			echo "Merged report: $REPORT_DIR"
		else
			echo "Flaky traces report: $TARGET_DIR"
		fi
	fi
done

# --- Single report fallback (no blob reports found, local dev only) ---
if [ -z "${REPORT_DIR:-}" ]; then
	SINGLE_REPORT=$(find "$TESTLOGS_BASE" -type d -name "playwright-report" -path "*/test.outputs/*" 2>/dev/null | head -1 || true)
	SOURCE_REPORT_DIR="$BUILD_WORKSPACE_DIRECTORY/ui-test/playwright-report"

	if [ -n "$SINGLE_REPORT" ] && [ -d "$SINGLE_REPORT" ]; then
		REPORT_DIR="$SINGLE_REPORT"
		echo "Using report from bazel testlogs: $REPORT_DIR"
	elif [ -d "$SOURCE_REPORT_DIR" ]; then
		REPORT_DIR="$SOURCE_REPORT_DIR"
		echo "Using report from source tree: $REPORT_DIR"
		echo "(Note: This may be stale. Run 'bazel test //ui-test/tests:ui-test' for fresh results)"
	else
		echo "Error: No report found."
		echo ""
		echo "Run tests first:"
		echo "  bazel test //ui-test/tests:ui-test --test_output=streamed"
		exit 1
	fi
fi

if [ -n "${CI:-}" ]; then
	echo "CI detected, skipping browser open."
else
	if [ "$SHOW_FLAKY" = true ] && [ -d "$FLAKY_REPORT_DIR" ]; then
		echo "Opening flaky report..."
		exec "$NODE_BIN" "$PLAYWRIGHT_CLI" show-report "$FLAKY_REPORT_DIR"
	else
		echo "Opening report..."
		exec "$NODE_BIN" "$PLAYWRIGHT_CLI" show-report "${REPORT_DIR:-$MERGED_REPORT_DIR}"
	fi
fi
