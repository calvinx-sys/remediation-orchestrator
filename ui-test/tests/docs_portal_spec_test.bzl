# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Per-spec Playwright rule for the statically built docs portal."""

load("//rules/go:defs.bzl", "go_test")
load(":ui_spec_test.bzl", "CHROMIUM_SYSROOT_DATA", "CHROMIUM_SYSROOT_ENV", "NODEJS_DATA", "NODEJS_ENV")

_DATA = [
    "//ui-test:playwright_files",
    "//ui-test:tsconfig_bin",
    "//ui-test:node_modules/@playwright/test",
    "//docs:build",
    "@playwright//:chromium",
]

_EXTRA_ENV = {
    "CHROMIUM_BROWSER": "$(rlocationpath @playwright//:chromium)",
    "DOCS_BUILD_DIR": "$(rlocationpath //docs:build)",
    "FORCE_COLOR": "true",
}

_DEFAULT_TAGS = [
    "external",
    "no-cache",
    "no-remote",
    "no-remote-cache",
    "no-sandbox",
]

def docs_portal_spec_test(
        name,
        spec_file,
        size = "large",
        flaky = False,
        tags = None,
        timeout = None,
        visibility = None):
    """Generates a Bazel test for a docs portal Playwright spec."""
    kwargs = {}
    if timeout != None:
        kwargs["timeout"] = timeout

    go_test(
        name = name,
        size = size,
        flaky = flaky,
        srcs = ["docs_portal_integration_test.go"],
        data = _DATA + NODEJS_DATA + CHROMIUM_SYSROOT_DATA,
        env = NODEJS_ENV | CHROMIUM_SYSROOT_ENV | _EXTRA_ENV | {
            "UI_TEST_SPEC_FILE": spec_file,
        },
        tags = tags if tags != None else _DEFAULT_TAGS,
        use_default_xunit_viewer = True,
        deps = [
            "@com_github_neilotoole_slogt//:slogt",
            "@rules_go//go/runfiles",
        ],
        visibility = visibility,
        **kwargs
    )
