# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Per-spec UI test rule: one test target per Playwright spec file.

Each spec gets its own Bazel target so the test results are per spec and
--flaky_test_attempts retries only the failing spec. Per-spec configuration
(flaky, size, tags, etc.) is set directly on each rule in BUILD.bazel and
preserved by the Gazelle plugin across re-runs.

Every spec target runs the same :ui-test-binary go_test. The spec targets carry
no-remote/no-cache tags, and Bazel copies target tags onto every action the
target builds. Linking in the untagged :ui-test-binary keeps those tags off the
link, so it runs once remotely instead of once per spec on the local machine.
"""

load("@rules_shell//shell:sh_test.bzl", "sh_test")

# Shared data dependencies for all UI spec tests.
# Uses absolute labels since this .bzl is in a sub-package of ui-test.
_DATA = [
    "//ui-test:playwright_files",
    "//ui-test:tsconfig_bin",
    "//ui-test:node_modules/@playwright/test",
    "@playwright//:chromium",
    "//:maestro",
    "//ui-test:ui_test_config.toml",
    "//sdk/staticfiles:frontend",
]

# Platform-specific Node.js binary data.
NODEJS_DATA = select({
    "//platforms/configs:linux_amd64": ["@nodejs_linux_amd64//:bin/node"],
    "//platforms/configs:linux_arm64": ["@nodejs_linux_arm64//:bin/node"],
    "//platforms/configs:macos_amd64": ["@nodejs_darwin_amd64//:bin/node"],
    "//platforms/configs:macos_arm64": ["@nodejs_darwin_arm64//:bin/node"],
}) + ["//ui-test:node_modules/@playwright/test/dir"]

# Platform-specific Node.js env vars.
NODEJS_ENV = select({
    "//platforms/configs:linux_amd64": {"NODEJS_BINARY": "$(rlocationpath @nodejs_linux_amd64//:bin/node)"},
    "//platforms/configs:linux_arm64": {"NODEJS_BINARY": "$(rlocationpath @nodejs_linux_arm64//:bin/node)"},
    "//platforms/configs:macos_amd64": {"NODEJS_BINARY": "$(rlocationpath @nodejs_darwin_amd64//:bin/node)"},
    "//platforms/configs:macos_arm64": {"NODEJS_BINARY": "$(rlocationpath @nodejs_darwin_arm64//:bin/node)"},
}) | {"PLAYWRIGHT_NODE_MODULES_DIR": "$(rlocationpath //ui-test:node_modules/@playwright/test/dir)"}

# On Linux, the shared libraries and the fonts that Chromium loads. The Chromium
# archive does not contain them.
CHROMIUM_SYSROOT_DATA = select({
    "@platforms//os:linux": ["//rules/playwright:chromium_sysroot"],
    "//conditions:default": [],
})

CHROMIUM_SYSROOT_ENV = select({
    "@platforms//os:linux": {"CHROMIUM_SYSROOT": "$(rlocationpath //rules/playwright:chromium_sysroot)"},
    "//conditions:default": {},
})

_EXTRA_ENV = {
    "CHROMIUM_BROWSER": "$(rlocationpath @playwright//:chromium)",
    "LLM_API_KEY": "ui-test-token",
    "UI_TEST_CONFIG": "$(rlocationpath //ui-test:ui_test_config.toml)",
    "FRONTEND_STATIC_DIR": "$(rlocationpath //sdk/staticfiles:frontend)",
    "FORCE_COLOR": "true",
}

_DEFAULT_TAGS = [
    "external",
    "no-cache",
    "no-remote",
    "no-remote-cache",
    "no-sandbox",
]

def ui_spec_test(
        name,
        spec_file,
        srcs,
        size = "large",
        flaky = False,
        tags = None,
        timeout = None,
        shard_count = None,
        visibility = None):
    """Generate a single test for one Playwright spec file.

    Args:
        name: Target name (e.g., "monitor-ui-test"). Maintained by gazelle.
        spec_file: Spec file name (e.g., "monitor.spec.ts"). Maintained by gazelle.
        srcs: Test binary the spec runs (e.g., [":ui-test-binary"]). Maintained by gazelle.
        size: Test size (default: "large"). Per-spec override.
        flaky: Whether this test is flaky (default: False). Per-spec override.
        tags: Test tags. Defaults to standard UI test tags if None.
        timeout: Test timeout override (default: None, uses size-based default).
        shard_count: Number of shards (default: None).
        visibility: Visibility.
    """
    kwargs = {}
    if timeout != None:
        kwargs["timeout"] = timeout
    if shard_count != None:
        kwargs["shard_count"] = shard_count

    sh_test(
        name = name,
        size = size,
        flaky = flaky,
        srcs = srcs,
        data = _DATA + NODEJS_DATA + CHROMIUM_SYSROOT_DATA,
        env = NODEJS_ENV | CHROMIUM_SYSROOT_ENV | _EXTRA_ENV | {
            # go_test sets this itself to run the binary from its package directory.
            "GO_TEST_RUN_FROM_BAZEL": "1",
            "UI_TEST_SPEC_FILE": spec_file,
        },
        tags = _DEFAULT_TAGS + (tags if tags != None else []),
        visibility = visibility,
        **kwargs
    )
