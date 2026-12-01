# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

load("@aspect_bazel_lib//lib:copy_to_bin.bzl", "copy_to_bin")
load("@aspect_rules_jest//jest:defs.bzl", "jest_test")
load("@aspect_rules_js//js:defs.bzl", "js_library")
load("@aspect_rules_ts//ts:defs.bzl", "ts_config", "ts_project")

ts_config(
    name = "tsconfig",
    src = "tsconfig.json",
    visibility = ["//visibility:public"],
    deps = ["//:tsconfig_base"],
)

ts_project(
    name = "web_components",
    srcs = [
        ":ts",
    ],
    args = ["--pretty"],
    out_dir = "tsbundle",
    transpiler = "tsc",
    tsconfig = ":tsconfig",
    visibility = ["//visibility:public"],
    deps = [
        "//:node_modules/@amplitude/analytics-browser",
    ],
)

filegroup(
    name = "ts",
    srcs = [
        "ampli.ts",
        "bulk_progress.ts",
        "css.d.ts",
        "custom-icons.ts",
        "english-utils.ts",
        "environment_switcher.ts",
        "expanded_timeline.ts",
        "file_size.ts",
        "html-utils.ts",
        "index.ts",
        "kui_combobox.ts",
        "maestro_agent_choice.ts",
        "maestro_agent_tool_tag.ts",
        "maestro_clamp.css",
        "maestro_clamp.ts",
        "maestro_global.ts",
        "maestro_latest_script_tag.ts",
        "maestro_slurm_scontrol_state_tag.ts",
        "maestro_system_node_id_tag.ts",
        "maestro_tag_with_tooltip.ts",
        "maestro_temporal_status_tag.ts",
        "maestro_ticket_status_tag.ts",
        "modal_types.d.ts",
        "platform-utils.ts",
        "rack_heatmap.ts",
        "shared-dropdown.ts",
        "shared-tooltips.ts",
        "slurm_bulk_actions.ts",
        "slurm_constants.ts",
        "table.ts",
        "tag_editor.ts",
        "temporal_button.ts",
        "tenant_fetch.ts",
        "tenant_switcher.ts",
        "time_range_picker.ts",
        "timeline_event.ts",
        "tiny_timeline.ts",
        "tsconfig.json",
        "types.ts",
        "tz_controls.ts",
        "waffle_chart.ts",
    ],
)

js_library(
    name = "tsconfig_bin",
    srcs = ["tsconfig.json"],
    visibility = ["//visibility:public"],
)

js_library(
    name = "eslint_files",
    srcs = [
        ":ts",
        ":ts_tests",
    ],
    visibility = ["//visibility:public"],
    deps = [
        "//:node_modules/@amplitude/analytics-browser",
        "//sdk/staticfiles:tailwind_srcs_js_library",
    ],
)

copy_to_bin(
    name = "ts_copy_to_bin",
    srcs = [
        ":ts",
    ],
    visibility = ["//visibility:public"],
)

filegroup(
    name = "ts_tests",
    srcs = [
        "bulk_progress.test.ts",
        "expanded_timeline.test.ts",
        "file_size.test.ts",
        "html-utils.test.ts",
        "maestro_global.test.ts",
        "maestro_system_node_id_tag.test.ts",
        "maestro_ticket_status_tag.test.ts",
        "shared-dropdown.test.ts",
        "shared-tooltips.test.ts",
        "slurm_bulk_actions.test.ts",
        "table.test.ts",
        "temporal_button.test.ts",
        "tenant_fetch.test.ts",
        "tenant_switcher.test.ts",
        "time_range_picker.test.ts",
        "timeline_event.test.ts",
        "tiny_timeline.test.ts",
        "tz_controls.test.ts",
        "waffle_chart.test.ts",
        ":ts",
    ],
)

ts_project(
    name = "web_components_tests",
    srcs = [
        ":ts_tests",
    ],
    args = ["--pretty"],
    transpiler = "tsc",
    tsconfig = ":tsconfig",
    deps = [
        "//:node_modules/@amplitude/analytics-browser",
        "//:node_modules/@jest/globals",
    ],
)

jest_test(
    name = "web_components_jest",
    config = "jest.config.mjs",
    data = [
        "package.json",
        ":web_components_tests",
        "//:node_modules/jest-environment-jsdom",
    ],
    node_modules = "//:node_modules",
    node_options = [
        "--experimental-vm-modules",
    ],
)

copy_to_bin(
    name = "modal_types",
    srcs = ["modal_types.d.ts"],
    visibility = ["//visibility:public"],
)

# The reusable React wrapper needs only this element and its escaping helper.
js_library(
    name = "frontend_components",
    srcs = [
        "html-utils.ts",
        "time_range_picker.ts",
    ],
    visibility = ["//visibility:public"],
)

# Consumers typecheck against declarations without importing sources across
# TypeScript project roots.
ts_project(
    name = "frontend_component_types",
    srcs = [
        "html-utils.ts",
        "time_range_picker.ts",
    ],
    declaration = True,
    emit_declaration_only = True,
    extends = ":tsconfig",
    transpiler = "tsc",
    tsconfig = {},
    visibility = ["//visibility:public"],
)
