# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Module extension that downloads the Chromium builds that Playwright runs."""

# From https://unpkg.com/playwright-core@1.58.2/browsers.json
# x64 and mac builds use Chrome for Testing (CfT) URLs; linux arm64 uses legacy format.
_CHROMIUM_BUILDS = {
    "chromium-linux-amd64": {
        "path": "builds/cft/145.0.7632.6/linux64/chrome-linux64.zip",
        "integrity": "sha256-teMZUEGvNFpmjREPXa9VgZYfo2CGJupYjJfdD+gcTjg=",
    },
    "chromium-linux-arm64": {
        "path": "builds/chromium/1208/chromium-linux-arm64.zip",
        "integrity": "sha256-cLRiBSGxraNgR14QWd/p1UmmRhp5uTQvhbfUfkQSMHc=",
    },
    "chromium-mac-amd64": {
        "path": "builds/cft/145.0.7632.6/mac-x64/chrome-mac-x64.zip",
        "integrity": "sha256-Dej4dq9TqT+IMuVEkP995BqbZkghFZAoDLUCie1F8kA=",
    },
    "chromium-mac-arm64": {
        "path": "builds/cft/145.0.7632.6/mac-arm64/chrome-mac-arm64.zip",
        "integrity": "sha256-Pb8E4ooCB5FI6cdBeECgwdOQM2Hs7u5+frWe93AhvbI=",
    },
}

playwright_repo = tag_class({
    "name": attr.string(
        doc = "Base name for generated repositories",
        default = "playwright",
    ),
})

def _extension_impl(module_ctx):
    for mod in module_ctx.modules:
        for repo in mod.tags.repo:
            _playwright_repository(
                name = repo.name,
            )

def _playwright_repository_impl(ctx):
    # Download and extract browsers at repository rule time (not build time) so that:
    # 1. The browser location is stable across builds
    # 2. macOS only needs to code-sign the browser once (on first run)
    # 3. We avoid creating code_sign_bundle.${hash} files for every test

    browsers_dir = ctx.path("browsers")

    for browser_key, browser_info in _CHROMIUM_BUILDS.items():
        path = browser_info["path"]
        integrity = browser_info["integrity"]
        output_dir = browsers_dir.get_child(browser_key)

        # Playwright expects browsers in directories named "chromium-{revision}".
        # The revision "1208" is from browsers.json.
        # Structure: browsers/chromium-{platform}/chromium-1208/chrome-{os}/...
        chromium_subdir = output_dir.get_child("chromium-1208")

        # Download and extract the browser into the chromium-1208 subdirectory
        ctx.download_and_extract(
            url = ["https://cdn.playwright.dev/{}".format(path)],
            output = chromium_subdir,
            integrity = integrity,
        )

        # Create a marker file at the platform directory level (next to chromium-1208/).
        # The test uses $(rlocationpath ...) to get this file's path, then does:
        #   PLAYWRIGHT_BROWSERS_PATH = ${marker_path}/..
        # This gives the directory containing chromium-1208/, exactly what Playwright expects.
        #
        # Path structure:
        #   marker: browsers/chromium-{platform}/.chromium-marker
        #   PLAYWRIGHT_BROWSERS_PATH = browsers/chromium-{platform}/
        #   Playwright finds: browsers/chromium-{platform}/chromium-1208/ ✓
        marker_file = output_dir.get_child(".chromium-marker")
        ctx.file(marker_file, "# Marker for Playwright browser directory\n")

        # On macOS, remove quarantine attribute to avoid Gatekeeper prompts.
        # IMPORTANT: Do NOT re-sign the Chromium binary with codesign!
        # The original binary from Playwright has an adhoc linker-signed signature
        # with "Sealed Resources=none". Re-signing with --deep seals the resources,
        # which causes macOS to create temporary code_sign_clone directories on
        # every launch. The original signature works correctly without this overhead.
        if "mac" in browser_key:
            ctx.execute(
                ["xattr", "-cr", str(output_dir)],
                quiet = True,
            )

    # Generate browsers/BUILD.bazel - exports the browser directories and marker files
    # The marker file (.chromium-marker) is at the platform directory level, so when
    # the test uses $(rlocationpath :chromium-{platform}-marker), it gets a path like:
    #   .../browsers/chromium-linux-amd64/.chromium-marker
    # And PLAYWRIGHT_BROWSERS_PATH is set to ${path}/.. which gives:
    #   .../browsers/chromium-linux-amd64/
    # Which contains chromium-1208/ - exactly what Playwright needs
    browsers_build = """
package(default_visibility = ["//visibility:public"])

# Export marker files - single file targets for $(rlocationpath ...) usage
exports_files([
    "chromium-linux-amd64/.chromium-marker",
    "chromium-linux-arm64/.chromium-marker",
    "chromium-mac-amd64/.chromium-marker",
    "chromium-mac-arm64/.chromium-marker",
])

# Marker file aliases with clean names for use with $(rlocationpath ...)
alias(
    name = "chromium-linux-amd64-marker",
    actual = "chromium-linux-amd64/.chromium-marker",
)

alias(
    name = "chromium-linux-arm64-marker",
    actual = "chromium-linux-arm64/.chromium-marker",
)

alias(
    name = "chromium-mac-amd64-marker",
    actual = "chromium-mac-amd64/.chromium-marker",
)

alias(
    name = "chromium-mac-arm64-marker",
    actual = "chromium-mac-arm64/.chromium-marker",
)

# Browser file groups - include marker + all browser files as runtime dependencies
filegroup(
    name = "chromium-linux-amd64",
    srcs = ["chromium-linux-amd64/.chromium-marker"] + glob(["chromium-linux-amd64/chromium-1208/**"]),
)

filegroup(
    name = "chromium-linux-arm64",
    srcs = ["chromium-linux-arm64/.chromium-marker"] + glob(["chromium-linux-arm64/chromium-1208/**"]),
)

filegroup(
    name = "chromium-mac-amd64",
    srcs = ["chromium-mac-amd64/.chromium-marker"] + glob(["chromium-mac-amd64/chromium-1208/**"]),
)

filegroup(
    name = "chromium-mac-arm64",
    srcs = ["chromium-mac-arm64/.chromium-marker"] + glob(["chromium-mac-arm64/chromium-1208/**"]),
)
"""

    # Root BUILD.bazel with platform-specific filegroup
    # The chromium target is a filegroup with the marker file as srcs (for rlocationpath)
    # and all browser files as data dependencies.
    root_build = """
package(default_visibility = ["//visibility:public"])

# Platform-specific marker file selection for $(rlocationpath @playwright//:chromium)
# This ensures rlocationpath returns a single file path that can be used to derive
# PLAYWRIGHT_BROWSERS_PATH via dirname (${path}/..).
filegroup(
    name = "chromium",
    srcs = select({
        "@nv_maestro//platforms/configs:linux_x86_64": ["//browsers:chromium-linux-amd64-marker"],
        "@nv_maestro//platforms/configs:linux_arm64": ["//browsers:chromium-linux-arm64-marker"],
        "@nv_maestro//platforms/configs:macos_x86_64": ["//browsers:chromium-mac-amd64-marker"],
        "@nv_maestro//platforms/configs:macos_arm64": ["//browsers:chromium-mac-arm64-marker"],
    }),
    # Include all browser files as data so they're available at runtime
    data = select({
        "@nv_maestro//platforms/configs:linux_x86_64": ["//browsers:chromium-linux-amd64"],
        "@nv_maestro//platforms/configs:linux_arm64": ["//browsers:chromium-linux-arm64"],
        "@nv_maestro//platforms/configs:macos_x86_64": ["//browsers:chromium-mac-amd64"],
        "@nv_maestro//platforms/configs:macos_arm64": ["//browsers:chromium-mac-arm64"],
    }),
)
"""

    ctx.file("BUILD.bazel", root_build)
    ctx.file("browsers/BUILD.bazel", browsers_build)

_playwright_repository = repository_rule(
    implementation = _playwright_repository_impl,
)

playwright = module_extension(
    implementation = _extension_impl,
    tag_classes = {"repo": playwright_repo},
)
