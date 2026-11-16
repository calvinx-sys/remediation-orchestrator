# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Aspect for auto-collecting data binaries from Go targets into OCI images.

This module provides an aspect that traverses go_library dependency graphs and
collects executable binaries from `data` attributes for inclusion in OCI images.

Only executable targets are collected (those with DefaultInfo.files_to_run.executable).
Non-executable data deps like config files, databases, and test fixtures are ignored.

Executable data dependencies are packaged into /bin/{basename}.

Usage:
  1. Add executable binaries to a go_library's data attribute:
       go_library(
           name = "mylib",
           data = [
               "@multitool//tools/ty",        # Executable -> /bin/ty
               "config.toml",                 # Non-executable -> ignored
               "@embedded_postgres",          # Non-executable -> ignored
           ],
       )

  2. The go_image macro automatically applies this aspect via data_binaries_tar.

  3. To exclude a target's executables from collection, add the "no-data-deps" tag:
       go_library(
           name = "mylib",
           data = ["//some:binary"],
           tags = ["no-data-deps"],
       )
"""

GoDataBinariesInfo = provider(
    doc = "Collects data binaries from go_library targets for OCI image bundling",
    fields = {
        "binaries": "depset of regular binary files for /bin/",
    },
)

def _collect_data_binaries_aspect_impl(target, ctx):
    """Aspect that collects data binaries from go targets."""
    direct_binaries = []
    transitive_binaries = []

    # Skip data collection for targets tagged with "no-data-deps"
    if hasattr(ctx.rule.attr, "tags") and "no-data-deps" in ctx.rule.attr.tags:
        pass
    elif hasattr(ctx.rule.attr, "data"):
        for data_target in ctx.rule.attr.data:
            # Non-executable data such as configuration files stays out of the image layer.
            info = data_target[DefaultInfo]
            if info.files_to_run and info.files_to_run.executable:
                direct_binaries.append(info.files_to_run.executable)

    # Collect from dependencies (deps) and embedded libraries (embed).
    # We need embed because go_binary embeds go_library, and data deps often live on the go_library.
    for attr_name in ["deps", "embed"]:
        if hasattr(ctx.rule.attr, attr_name):
            for dep in getattr(ctx.rule.attr, attr_name):
                if GoDataBinariesInfo in dep:
                    transitive_binaries.append(dep[GoDataBinariesInfo].binaries)

    return [GoDataBinariesInfo(
        binaries = depset(direct_binaries, transitive = transitive_binaries),
    )]

collect_data_binaries_aspect = aspect(
    implementation = _collect_data_binaries_aspect_impl,
    attr_aspects = ["deps", "embed"],
    doc = "Collects data binaries from Go targets for OCI image bundling.",
)

def _data_binaries_tar_impl(ctx):
    """Rule that creates a tar from collected data binaries using symlinks."""
    tar = ctx.executable._tar

    info = ctx.attr.target[GoDataBinariesInfo]
    binaries = info.binaries.to_list()

    if not binaries:
        # Create empty tar if no binaries
        ctx.actions.run_shell(
            outputs = [ctx.outputs.out],
            tools = [tar],
            command = "{tar} -cf {out} --files-from /dev/null".format(
                tar = tar.path,
                out = ctx.outputs.out.path,
            ),
            mnemonic = "EmptyDataBinariesTar",
        )
        return [DefaultInfo(files = depset([ctx.outputs.out]))]

    package_dir = ctx.attr.package_dir.lstrip("/")
    symlinks = []
    seen_outputs = {}  # Track output paths to deduplicate

    # Create README explaining where these binaries came from
    readme = ctx.actions.declare_file("_staging/DATA_BINARIES.txt")
    ctx.actions.write(
        output = readme,
        content = """These binaries were auto-collected by the data_binaries aspect.

Source: {label}
Aspect: //rules/go/private:data_binaries.bzl

Binaries in /bin/ come from executable data deps of go_library targets.

See the aspect file for details on how collection works.
""".format(label = ctx.attr.target.label),
    )
    symlinks.append(readme)

    # Regular binaries -> package_dir (typically /bin/)
    for b in binaries:
        out_path = "{}/{}".format(package_dir, b.basename)
        if out_path in seen_outputs:
            continue
        seen_outputs[out_path] = True
        link = ctx.actions.declare_file("_staging/" + out_path)
        ctx.actions.symlink(output = link, target_file = b)
        symlinks.append(link)

    # Get the staging directory path from the first symlink
    # Path is like: bazel-out/.../bin/pkg/_staging/bin/file -> we want up to _staging
    first_link_path = symlinks[0].path
    staging_dir = first_link_path[:first_link_path.find("/_staging/") + len("/_staging")]

    # Create tar from symlinks, following them with -h
    ctx.actions.run_shell(
        outputs = [ctx.outputs.out],
        inputs = symlinks,
        tools = [tar],
        command = "{tar} --owner=0 --group=0 --mode=755 -chf {out} -C {staging} .".format(
            tar = tar.path,
            out = ctx.outputs.out.path,
            staging = staging_dir,
        ),
        mnemonic = "DataBinariesTar",
        progress_message = "Creating data binaries tar for %s" % ctx.label,
    )

    return [DefaultInfo(files = depset([ctx.outputs.out]))]

data_binaries_tar = rule(
    implementation = _data_binaries_tar_impl,
    attrs = {
        "target": attr.label(
            aspects = [collect_data_binaries_aspect],
            mandatory = True,
            doc = "The target to collect data binaries from.",
        ),
        "package_dir": attr.string(
            default = "/bin",
            doc = "Directory in the tar to place regular binaries.",
        ),
        "_tar": attr.label(
            # Hermetic ape tar by default; see //tools/tar for the
            # --//tools/tar:use_system_tar opt-out on 64 KiB-page aarch64 hosts.
            default = "//tools/tar",
            executable = True,
            cfg = "exec",
        ),
    },
    outputs = {"out": "%{name}.tar"},
    doc = "Creates a tar archive from collected data binaries using symlinks.",
)
