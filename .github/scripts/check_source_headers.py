#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check (and optionally fix) NVIDIA SPDX source headers.

Ported from NICo's check_source_headers.py
(https://github.com/NVIDIA/infra-controller/blob/main/rest-api/scripts/check_source_headers.py),
tuned to this repo's extensions. The adjacent provenance census selects the
project license: Apache-2.0 for the distributable module, or the default
LicenseRef-NvidiaProprietary for private source. Apache headers contain the
NVIDIA copyright and SPDX identifier; proprietary headers also require the
complete proprietary notice. Third-party attribution is preserved in both.

Default (no args) is a check: exit 1 listing offenders. `--fix` inserts or
normalizes headers in place and, following the pre-commit formatter convention,
exits 1 when it rewrites anything so the commit is blocked until the fixed files
are re-staged. `--staged` scopes the candidate set to staged files
(git diff --cached --name-only) for the pre-commit hook.

`--staged` restricts candidates to staged files instead of the whole tree.
Candidate files are read once in full so long leading license notices are not
mistaken for NVIDIA-owned source.
"""

from __future__ import annotations

import argparse
import datetime
import fnmatch
import hashlib
import json
import os
import re
import subprocess
import sys
from pathlib import Path

PROJECT_LICENSE_ID = "LicenseRef-NvidiaProprietary"
APACHE_ID = "Apache-2.0"
APACHE_LONG_MARKER = "Licensed under the Apache License, Version 2.0"


def default_copyright(year: int) -> str:
    # New-file default only; existing copyrights are preserved verbatim so
    # their original creation year remains intact.
    return f"Copyright (c) {year} NVIDIA CORPORATION & AFFILIATES. All rights reserved."


BLOCK_COMMENT_EXTENSIONS = {
    ".c",
    ".cc",
    ".cjs",
    ".cpp",
    ".cts",
    ".cxx",
    ".go",
    ".h",
    ".hpp",
    ".java",
    ".js",
    ".jsx",
    ".mjs",
    ".mts",
    ".proto",
    ".rs",
    ".s",  # Go assembler (including upstream starlark runtime sentinel).
    ".ts",
    ".tsx",
    ".y",  # goyacc grammar; comments before %{ are skipped.
}
HASH_COMMENT_EXTENSIONS = {
    ".bazel",
    ".bazelrc",
    ".bash",
    ".bzl",
    ".conf",
    ".env",
    ".patch",
    ".py",
    ".sh",
    ".star",
    ".toml",
    ".yaml",
    ".yml",
    ".zsh",
}
DASH_COMMENT_EXTENSIONS = {".sql"}
CSS_COMMENT_EXTENSIONS = {".css"}
HTML_COMMENT_EXTENSIONS = {".html", ".svg", ".xml"}
GO_TEMPLATE_COMMENT_EXTENSIONS = {".tpl", ".gotmpl"}
XML_DECLARATION_EXTENSIONS = {".svg", ".xml"}
GIT_FORMAT_PATCH_ENVELOPE_RE = re.compile(r"From [0-9a-fA-F]{40,64} Mon Sep 17 00:00:00 2001")

EXCLUDED_DIRS = {
    ".bazel",
    ".cache",
    ".git",
    ".ruff_cache",
    "__pycache__",
    "build",
    "dist",
    "node_modules",
    "out",
    "target",
}
# In a distributable tree, names like build/dist/target may be real source.
# Only tool caches/dependency installs remain outside strict scans.
STRICT_EXCLUDED_DIRS = EXCLUDED_DIRS - {".bazel", "build", "dist", "out", "target"}

# Non-comment / fixture / generated-output suffixes that must never be stamped,
# even when carried by a shebang-bearing or otherwise-candidate file.
EXCLUDED_FILE_SUFFIXES = {
    ".example",
    ".expected",
    ".golden",
    ".json",
    ".md",
    ".out",
    ".partial",
    ".tst",
}
HASH_COMMENT_FILE_NAMES = {
    ".bazelrc",
    ".bazelignore",
    ".gitattributes",
    ".gitignore",
    ".dockerignore",
    ".helmignore",
    ".npmrc",
    ".prettierignore",
    "BUILD",
    "BUILD.in",
    "BUILD.out",
    "BUILD.consumer",
    "WORKSPACE",
    "Dockerfile",
    "Containerfile",
    "CODEOWNERS",
}
BLOCK_COMMENT_FILE_NAMES = {"go.mod", "go.work"}

# Strict projection scans require an explicit disposition for every format.
# These are data/documentation formats, not a fallback for unknown source.
NON_SOURCE_SUFFIXES = {
    ".json": "JSON data has no comment syntax",
    ".md": "Markdown documentation (MDX implementation is checked separately)",
    ".mdc": "Cursor rule Markdown",
    ".mmd": "Mermaid diagram documentation",
    ".txt": "Plain-text documentation, notices or fixture data",
    ".png": "PNG binary image",
    ".fds": "Serialized protobuf descriptor fixture",
    ".golden": "Exact-output fixture data",
}
NON_SOURCE_NAMES = {
    "LICENSE": "Standalone license text",
    "README": "Plain-text documentation",
    "CNAME": "Exact-value domain configuration",
    ".nvmrc": "Exact-value Node version pin",
    ".bazelversion": "Exact-value Bazel version pin",
    ".swcrc": "JSON configuration has no comment syntax",
    ".gitkeep": "Empty directory placeholder",
    "go.sum": "Go dependency checksums",
    "MODULE.bazel.lock": "Bazel module resolution JSON",
    "pnpm-lock.yaml": "pnpm lockfile, rewritten whole by pnpm",
    "MANIFEST.sha256": "Projection content hashes",
}

# Exact data assets whose bytes cannot carry a source header.
NON_SOURCE_PATHS = {
    # Preserve the official binary artwork.
    "docs/static/img/nvidia-favicon.ico",
    "sdk/htmlutil/templates/nvidia-favicon.ico",
    # DCGM parser vectors include malformed JSON and exact diagnostic output.
    # Stamping a comment would change the parser inputs; other .tst files still
    # require an explicit reviewed disposition.
    "modules/runbooks/testdata/dcgm_diag/dcgmi_bad_json.tst",
    "modules/runbooks/testdata/dcgm_diag/dcgmi_eud_skip.tst",
    "modules/runbooks/testdata/dcgm_diag/dcgmi_memtest_fail.tst",
    "modules/runbooks/testdata/dcgm_diag/dcgmi_mult_dep_fail.tst",
    "modules/runbooks/testdata/dcgm_diag/dcgmi_mult_diag_fail.tst",
    "modules/runbooks/testdata/dcgm_diag/dcgmi_mult_diag_warn.tst",
    "modules/runbooks/testdata/dcgm_diag/dcgmi_mult_run.tst",
    "modules/runbooks/testdata/dcgm_diag/dcgmi_pass.tst",
    "modules/runbooks/testdata/dcgm_diag/dcgmi_small_json.tst",
}


def named_comment_style(path: Path) -> str | None:
    if path.name in BLOCK_COMMENT_FILE_NAMES:
        return "block"
    if path.name in HASH_COMMENT_FILE_NAMES or path.name.startswith(("Dockerfile.", "Containerfile.")):
        return "hash"
    return None


def unclassified_file_types(repo: Path, paths: list[Path], *, include_mdx: bool) -> list[Path]:
    """Never guess a comment syntax for a new format or silently stamp data."""
    unknown = []
    for path in paths:
        if any(part in STRICT_EXCLUDED_DIRS for part in path.parts) or not (repo / path).is_file():
            continue
        if is_candidate(repo, path, include_mdx=include_mdx, strict_file_types=True):
            continue
        if path.name in NON_SOURCE_NAMES or path.suffix in NON_SOURCE_SUFFIXES or path.as_posix() in NON_SOURCE_PATHS:
            continue
        # Empty files have no material to license (e.g. an assembler sentinel).
        if (repo / path).stat().st_size == 0:
            continue
        unknown.append(path)
    return unknown


# A copyright *statement* (as opposed to prose using the word): the word
# "copyright" followed by a (c)/© marker or a year, or an SPDX tag.
COPYRIGHT_STATEMENT_RE = re.compile(r"(?i)SPDX-FileCopyrightText:|copyright\s*(?:\(c\)|©|[0-9]{4})")
LICENSE_ID_RE = re.compile(r"SPDX-License-Identifier:\s*(.+)")
SIMPLE_SPDX_ID_RE = re.compile(r"[A-Za-z0-9][A-Za-z0-9.+-]*")
CANONICAL_ENTITY = "NVIDIA CORPORATION & AFFILIATES. All rights reserved."
PROPRIETARY_NOTICE_LINES = (
    "NVIDIA CORPORATION, its affiliates and licensors retain all intellectual",
    "property and proprietary rights in and to this material, related",
    "documentation and any modifications thereto. Any use, reproduction,",
    "disclosure or distribution of this material and related documentation",
    "without an express license agreement from NVIDIA CORPORATION or",
    "its affiliates is strictly prohibited.",
)
CANONICAL_COPYRIGHT_RE = re.compile(
    r"SPDX-FileCopyrightText:\s*(Copyright \(c\) [0-9]{4}(?:-[0-9]{4})? NVIDIA CORPORATION & AFFILIATES\. All rights reserved\.)$"
)
NVIDIA_ONLY_COPYRIGHT_RE = re.compile(
    r"(?:SPDX-FileCopyrightText:\s*)?Copyright\s*\(c\)\s*"
    r"(?:"
    r"[0-9]{4}(?:-[0-9]{4})?\s*,?\s*NVIDIA CORPORATION(?:\s*&\s*AFFILIATES)?"
    r"|NVIDIA CORPORATION(?:\s*&\s*AFFILIATES)?(?:\s*,?\s*[0-9]{4}(?:-[0-9]{4})?)?"
    r")"
    r"\.?\s*(?:All rights reserved\.)?$",
    re.IGNORECASE,
)
NVIDIA_YEAR_RE = re.compile(r"(?i)copyright\s*(?:\(c\))?[, ]*([0-9]{4}(?:-[0-9]{4})?)")
GO_TEMPLATE_DEFINE_RE = re.compile(r"\A{{-?\s*define(?:\s+[^{}\n]+)}}[ \t]*\n?")
GO_TEMPLATE_COMMENT_OPEN_RE = re.compile(r"{{(?:-\s+)?/\*")
GO_TEMPLATE_COMMENT_CLOSE_RE = re.compile(r"\*/(?:\s+-)?}}")


def repository_files(repo: Path) -> list[Path]:
    """Return tracked and untracked, non-ignored files in the working tree.

    Including untracked files keeps the fix and check paths aligned for newly
    created source files before their first `git add`.
    """
    output = subprocess.check_output(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard"],
        cwd=repo,
        text=True,
    )
    return [Path(line) for line in output.splitlines()]


def staged_files(repo: Path) -> list[Path]:
    output = subprocess.check_output(
        ["git", "diff", "--cached", "--name-only", "--diff-filter=ACMR"],
        cwd=repo,
        text=True,
    )
    return [Path(line) for line in output.splitlines()]


def walk_files(root: Path, *, strict_file_types: bool = False) -> list[Path]:
    """Discover files by sorted filesystem walk, for trees that are not git
    repositories (e.g. the maestro-oss projection output)."""
    excluded_dirs = STRICT_EXCLUDED_DIRS if strict_file_types else EXCLUDED_DIRS
    results: list[Path] = []
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = sorted(d for d in dirnames if d not in excluded_dirs)
        for name in sorted(filenames):
            full = Path(dirpath) / name
            if full.is_symlink():
                continue
            results.append(full.relative_to(root))
    return results


def has_shebang(path: Path) -> bool:
    try:
        with path.open("rb") as handle:
            return handle.read(2) == b"#!"
    except OSError:
        return False


def has_foreign_copyright(header: str) -> bool:
    """True when the header carries a copyright statement attributed to
    someone other than NVIDIA. Such files keep their original header text
    untouched — third-party notices do not necessarily use the SPDX format,
    and replacing (or normalizing) someone else's copyright would
    misattribute the work. Per OSRB guidance the NVIDIA header is added
    below the original instead; see fix_text_foreign."""
    for payload in header_payloads(header):
        # Only comment payloads count; executable copyright-like strings do not.
        if payload is not None and COPYRIGHT_STATEMENT_RE.search(payload) and "nvidia" not in payload.lower():
            return True
    return False


FOREIGN_ALLOWLIST = Path(__file__).resolve().parent / "foreign_source_files.json"


def load_provenance() -> tuple[dict[str, str], dict[str, dict[str, object]], dict[str, str]]:
    """Load NVIDIA-modified files, third-party provenance, and exact header exclusions.

    A missing file means empty metadata, so foreign and third-party paths fail
    closed instead of being silently stamped or skipped.
    """
    if not FOREIGN_ALLOWLIST.is_file():
        return {}, {}, {}
    data = json.loads(FOREIGN_ALLOWLIST.read_text(encoding="utf-8"))
    return data.get("files", {}), data.get("third_party", {}), data.get("header_exclusions", {})


def foreign_allowlist_key(path: Path) -> str:
    """Allowlist entries use repository-relative paths."""
    return path.as_posix()


def comment_payload(raw_line: str) -> str | None:
    """Normalize comment markers from one line in a leading comment region."""
    value = raw_line.strip()
    for opener, closer in (("{/*", "*/}"), ("<!--", "-->"), ("/*", "*/"), ("//", ""), ("#", ""), ("--", ""), ("*", "")):
        if not value.startswith(opener):
            continue
        value = value[len(opener) :].strip()
        if closer and value.endswith(closer):
            value = value[: -len(closer)].strip()
        return value
    return None


def header_payloads(header: str) -> list[str | None]:
    """Read native Go-template comments, including unprefixed block bodies."""
    payloads: list[str | None] = []
    in_template_comment = False
    for raw_line in header.splitlines():
        value = raw_line.strip()
        opener = GO_TEMPLATE_COMMENT_OPEN_RE.match(value)
        if opener is not None:
            in_template_comment = True
            value = value[opener.end() :].strip()
        if in_template_comment:
            closer = GO_TEMPLATE_COMMENT_CLOSE_RE.search(value)
            if closer is not None:
                value = value[: closer.start()].strip()
                in_template_comment = False
            payloads.append(value.removeprefix("*").strip())
        else:
            payloads.append(comment_payload(raw_line))
    return payloads


def canonical_nvidia_license(header: str) -> str | None:
    """Return the license from a complete NVIDIA header, rejecting mixed terms."""
    payloads = header_payloads(header)
    for index, copyright_line in enumerate(payloads):
        if index + 1 >= len(payloads):
            break
        license_line = payloads[index + 1]
        if copyright_line is None or license_line is None:
            continue
        if CANONICAL_COPYRIGHT_RE.fullmatch(copyright_line) is None:
            continue
        match = LICENSE_ID_RE.fullmatch(license_line)
        if match is None:
            continue
        license_id = match.group(1).strip()
        if license_id == APACHE_ID:
            if any(payload in PROPRIETARY_NOTICE_LINES for payload in payloads):
                return None
            return license_id
        if index + 8 >= len(payloads) or payloads[index + 2] != "":
            continue
        if tuple(payloads[index + 3 : index + 9]) == PROPRIETARY_NOTICE_LINES:
            return license_id
    return None


def is_third_party_path(path: Path) -> bool:
    return "third_party" in path.parts


def normalized_policy_path(path: Path) -> str:
    return foreign_allowlist_key(path)


def validate_header_exclusions(all_paths: list[Path], exclusions: dict[str, str]) -> list[str]:
    problems: list[str] = []
    present = {normalized_policy_path(path) for path in all_paths}
    for path, reason in sorted(exclusions.items()):
        if path not in present:
            problems.append(f"{path}: stale source-header exclusion (path does not exist)")
        if not isinstance(reason, str) or not reason.strip():
            problems.append(f"{path}: source-header exclusion has no review reason")
    return problems


def matching_provenance_rule(
    path: Path, rules: dict[str, dict[str, object]]
) -> tuple[str, dict[str, object], str] | None:
    rel = normalized_policy_path(path)
    matches: list[tuple[str, dict[str, object], str]] = []
    for unit, rule in rules.items():
        if rel == unit:
            matches.append((unit, rule, ""))
        elif rel.startswith(unit.rstrip("/") + "/"):
            matches.append((unit, rule, rel[len(unit.rstrip("/")) + 1 :]))
    if not matches:
        return None
    return max(matches, key=lambda item: len(item[0]))


def matches_owned_pattern(relative: str, patterns: list[str]) -> bool:
    return any(fnmatch.fnmatchcase(relative, pattern) for pattern in patterns)


def third_party_classification(path: Path, rules: dict[str, dict[str, object]]) -> str | None:
    match = matching_provenance_rule(path, rules)
    if match is None:
        return None
    _, rule, relative = match
    classification = rule.get("classification")
    patterns = rule.get("nvidia_owned_patterns", [])
    if not isinstance(patterns, list) or not all(isinstance(pattern, str) for pattern in patterns):
        return None
    if classification == "unmodified" and matches_owned_pattern(relative, patterns):
        return "nvidia-authored"
    return classification if isinstance(classification, str) else None


def is_reviewed_third_party_overlay(path: Path, rules: dict[str, dict[str, object]]) -> bool:
    """Whether path is an explicitly listed NVIDIA overlay on pinned upstream.

    A unit classified as NVIDIA-authored is not enough to waive the per-file
    foreign-source census: finding a foreign copyright there contradicts that
    classification. Overlay patterns on an unmodified unit, however, are the
    file-level human review record.
    """
    match = matching_provenance_rule(path, rules)
    if match is None:
        return False
    _, rule, relative = match
    patterns = rule.get("nvidia_owned_patterns", [])
    return (
        rule.get("classification") == "unmodified"
        and isinstance(patterns, list)
        and all(isinstance(pattern, str) for pattern in patterns)
        and matches_owned_pattern(relative, patterns)
    )


def third_party_overlay_license(path: Path, rules: dict[str, dict[str, object]]) -> str | None:
    """Return the reviewed unit license for an exact NVIDIA overlay path."""
    if not is_reviewed_third_party_overlay(path, rules):
        return None
    match = matching_provenance_rule(path, rules)
    if match is None:
        return None
    license_id = match[1].get("license")
    return license_id if isinstance(license_id, str) and SIMPLE_SPDX_ID_RE.fullmatch(license_id) else None


def provenance_unit_path(repo: Path, unit: str) -> Path | None:
    direct = repo / Path(unit)
    if direct.exists():
        return direct
    return None


def hash_unmodified_unit(root: Path, patterns: list[str]) -> str:
    """Hash the path names and bytes owned by the third-party upstream.

    NVIDIA-owned overlay paths are excluded. The framing makes path/content
    boundaries unambiguous and keeps the value stable in private and projected
    trees.
    """
    paths = [root] if root.is_file() else sorted(path for path in root.rglob("*") if path.is_file())
    digest = hashlib.sha256()
    for path in paths:
        relative = "" if root.is_file() else path.relative_to(root).as_posix()
        if matches_owned_pattern(relative, patterns):
            continue
        data = path.read_bytes()
        digest.update(relative.encode("utf-8"))
        digest.update(b"\0")
        digest.update(str(len(data)).encode("ascii"))
        digest.update(b"\0")
        digest.update(data)
    return digest.hexdigest()


def validate_provenance(repo: Path, rules: dict[str, dict[str, object]]) -> list[str]:
    problems: list[str] = []
    for unit, rule in sorted(rules.items()):
        classification = rule.get("classification")
        reason = rule.get("reason")
        if classification not in {"unmodified", "nvidia-authored"}:
            problems.append(f"{unit}: unknown third-party classification {classification!r}")
            continue
        if not isinstance(reason, str) or not reason.strip():
            problems.append(f"{unit}: provenance rule has no review reason")
        root = provenance_unit_path(repo, unit)
        if root is None:
            problems.append(f"{unit}: stale provenance rule (path does not exist)")
            continue
        patterns = rule.get("nvidia_owned_patterns", [])
        if not isinstance(patterns, list) or not all(isinstance(pattern, str) for pattern in patterns):
            problems.append(f"{unit}: nvidia_owned_patterns must be a list of strings")
            continue
        if classification != "unmodified":
            if patterns:
                problems.append(f"{unit}: nvidia-authored units cannot set nvidia_owned_patterns")
            continue
        license_id = rule.get("license")
        if license_id is not None and (
            not isinstance(license_id, str) or SIMPLE_SPDX_ID_RE.fullmatch(license_id) is None
        ):
            problems.append(f"{unit}: license must be a single valid SPDX identifier")
        expected = rule.get("sha256")
        if not isinstance(expected, str) or not re.fullmatch(r"[0-9a-f]{64}", expected):
            problems.append(f"{unit}: unmodified provenance rule needs a lowercase SHA-256 digest")
            continue
        try:
            actual = hash_unmodified_unit(root, patterns)
        except OSError as error:
            problems.append(f"{unit}: cannot hash third-party source: {error}")
            continue
        if actual != expected:
            problems.append(
                f"{unit}: third-party source changed (expected {expected}, got {actual}); "
                "review provenance before updating the digest or classifying the changed path as NVIDIA-owned"
            )
    return problems


def detect_license(header: str) -> str | None:
    """Best-effort license of a third-party header, or None when unclear.

    None means fail closed: without a recognizable license there is no
    correct combined SPDX identifier, so the file is left for a human."""
    match = LICENSE_ID_RE.search(header)
    if match:
        ident = match.group(1).split("*/")[0].split("-->")[0].strip()
        if ident:
            return ident
    if APACHE_LONG_MARKER in header or "Apache License" in header:
        return APACHE_ID
    if "The MIT License" in header or "Permission is hereby granted, free of charge" in header:
        return "MIT"
    return None


def is_candidate(repo: Path, path: Path, *, include_mdx: bool = False, strict_file_types: bool = False) -> bool:
    excluded_dirs = STRICT_EXCLUDED_DIRS if strict_file_types else EXCLUDED_DIRS
    if any(part in excluded_dirs for part in path.parts):
        return False
    full_path = repo / path
    if not full_path.is_file():
        return False
    # Exact source-language fixture names override suffix-wide exclusions.
    # BUILD.out is Bazel source used as a golden file, not arbitrary generated
    # output, and supports the same hash comments as BUILD and BUILD.bazel.
    if named_comment_style(path) is not None:
        return True
    if path.suffix in EXCLUDED_FILE_SUFFIXES or path.name in NON_SOURCE_NAMES:
        return False
    return (
        path.suffix in BLOCK_COMMENT_EXTENSIONS
        or path.suffix in HASH_COMMENT_EXTENSIONS
        or path.suffix in DASH_COMMENT_EXTENSIONS
        or path.suffix in CSS_COMMENT_EXTENSIONS
        or path.suffix in HTML_COMMENT_EXTENSIONS
        or path.suffix in GO_TEMPLATE_COMMENT_EXTENSIONS
        or (include_mdx and path.suffix == ".mdx")
        or has_shebang(full_path)
    )


def is_git_format_patch(path: Path, text: str) -> bool:
    if path.suffix != ".patch":
        return False
    first_line, _, _ = text.partition("\n")
    return GIT_FORMAT_PATCH_ENVELOPE_RE.fullmatch(first_line) is not None


def comment_style(path: Path) -> str:
    named = named_comment_style(path)
    if named is not None:
        return named
    if path.suffix == ".mdx":
        return "mdx"
    if path.suffix in GO_TEMPLATE_COMMENT_EXTENSIONS:
        return "go_template"
    if path.suffix in BLOCK_COMMENT_EXTENSIONS:
        return "block"
    if path.suffix in DASH_COMMENT_EXTENSIONS:
        return "dash"
    if path.suffix in CSS_COMMENT_EXTENSIONS:
        return "css"
    if path.suffix in HTML_COMMENT_EXTENSIONS:
        return "html"
    return "hash"


def copyright_text(path: Path, text: str, default: str) -> str:
    header = leading_comment_text(path, text)
    for payload in header_payloads(header):
        if payload is None:
            continue
        match = CANONICAL_COPYRIGHT_RE.fullmatch(payload)
        if match:
            return match.group(1)
    for raw_line in header.splitlines():
        if "nvidia" not in raw_line.lower():
            continue
        match = NVIDIA_YEAR_RE.search(raw_line)
        if match:
            return f"Copyright (c) {match.group(1)} {CANONICAL_ENTITY}"
    return default


def line_header(marker: str, copyright: str) -> str:
    payloads = [
        f"SPDX-FileCopyrightText: {copyright}",
        f"SPDX-License-Identifier: {PROJECT_LICENSE_ID}",
        *(["", *PROPRIETARY_NOTICE_LINES] if PROJECT_LICENSE_ID != APACHE_ID else []),
    ]
    return "".join(f"{marker}{' ' + payload if payload else ''}\n" for payload in payloads) + "\n"


def block_header(copyright: str) -> str:
    return line_header("//", copyright)


def hash_header(copyright: str) -> str:
    return line_header("#", copyright)


def dash_header(copyright: str) -> str:
    return line_header("--", copyright)


def css_header(copyright: str) -> str:
    payloads = [
        f"SPDX-FileCopyrightText: {copyright}",
        f"SPDX-License-Identifier: {PROJECT_LICENSE_ID}",
        *(["", *PROPRIETARY_NOTICE_LINES] if PROJECT_LICENSE_ID != APACHE_ID else []),
    ]
    body = "\n".join(f" *{' ' + payload if payload else ''}" for payload in payloads)
    return f"/*\n{body}\n */\n\n"


def html_header(copyright: str) -> str:
    payloads = [
        f"SPDX-FileCopyrightText: {copyright}",
        f"SPDX-License-Identifier: {PROJECT_LICENSE_ID}",
        *(["", *PROPRIETARY_NOTICE_LINES] if PROJECT_LICENSE_ID != APACHE_ID else []),
    ]
    return "".join(f"<!--{' ' + payload + ' ' if payload else ' '}-->\n" for payload in payloads) + "\n"


def mdx_header(copyright: str) -> str:
    return "{" + css_header(copyright).rstrip("\n") + "}\n\n"


def go_template_header(copyright: str) -> str:
    return "{{" + css_header(copyright).rstrip("\n") + "}}\n\n"


def header_for(style: str, copyright: str) -> str:
    headers = {
        "block": block_header,
        "dash": dash_header,
        "hash": hash_header,
        "css": css_header,
        "html": html_header,
        "mdx": mdx_header,
        "go_template": go_template_header,
    }
    return headers[style](copyright)


_LINE_MARKERS = {"block": "//", "hash": "#", "dash": "--"}
_BLOCK_DELIMITERS = {"block": ("/*", "*/"), "css": ("/*", "*/"), "html": ("<!--", "-->"), "mdx": ("{/*", "*/}")}


def _next_comment_block(text: str, pos: int, style: str) -> tuple[str, int] | None:
    """Find the comment block starting exactly at text[pos], or None.

    A block is either a single delimited comment (/* ... */ or <!-- ... -->)
    or a maximal contiguous run of line-comment lines (//, #, or --) unbroken
    by blanks. Returns (block_text, end_pos) where end_pos is just past the
    terminating newline.
    """
    n = len(text)
    if pos >= n:
        return None

    if style == "go_template":
        opener = GO_TEMPLATE_COMMENT_OPEN_RE.match(text, pos)
        if opener is None:
            return None
        closer = GO_TEMPLATE_COMMENT_CLOSE_RE.search(text, opener.end())
        if closer is None:
            return None
        end = closer.end()
        while end < n and text[end] in " \t":
            end += 1
        if end < n and text[end] == "\n":
            end += 1
        return text[pos:end], end

    delimiters = _BLOCK_DELIMITERS.get(style)
    if delimiters is not None and text.startswith(delimiters[0], pos):
        opener, closer = delimiters
        close = text.find(closer, pos + len(opener))
        if close == -1:
            return None
        end = close + len(closer)
        while end < n and text[end] in " \t":
            end += 1
        if end < n and text[end] == "\n":
            end += 1
        return text[pos:end], end

    line_marker = _LINE_MARKERS.get(style)
    if line_marker is not None and text.startswith(line_marker, pos):
        end = pos
        while end < n and text.startswith(line_marker, end):
            newline = text.find("\n", end)
            if newline == -1:
                end = n
                break
            end = newline + 1
        return text[pos:end], end

    return None


def strip_existing_apache_header(text: str, style: str) -> str:
    """Remove leading comment blocks containing the long-form Apache marker.

    Walks the leading comment region one block at a time, dropping blocks that
    contain APACHE_LONG_MARKER (with the blank lines before them) and preserving
    others (e.g. "Code generated" markers, doc comments). Stops at the first
    non-comment, non-blank line.
    """
    n = len(text)
    if n == 0:
        return text

    pos = 0
    kept: list[str] = []
    stripped_any = False

    while pos < n:
        blank_start = pos
        while pos < n and text[pos] == "\n":
            pos += 1
        blanks = text[blank_start:pos]

        if pos >= n:
            kept.append(blanks)
            break

        block = _next_comment_block(text, pos, style)
        if block is None:
            kept.append(blanks)
            break

        block_text, end_pos = block
        if APACHE_LONG_MARKER in block_text:
            stripped_any = True
        else:
            kept.append(blanks + block_text)
        pos = end_pos

    if not stripped_any:
        return text
    return "".join(kept) + text[pos:]


def strip_existing_nvidia_header(text: str, style: str) -> str:
    """Remove only an NVIDIA header, including a legacy proprietary notice.

    Other lines in the same comment block can be package documentation or
    third-party attribution and must survive normalization verbatim.
    """
    if style in {"css", "mdx", "go_template"}:
        pos = 0
        kept: list[str] = []
        removed_any = False
        remove_following_license = False
        while pos < len(text):
            blank_start = pos
            while pos < len(text) and text[pos] == "\n":
                pos += 1
            blanks = text[blank_start:pos]
            block = _next_comment_block(text, pos, style)
            if block is None:
                kept.append(blanks)
                break
            block_text, end_pos = block
            block_payloads = header_payloads(block_text)
            has_nvidia = any(
                payload is not None and NVIDIA_ONLY_COPYRIGHT_RE.fullmatch(payload) for payload in block_payloads
            )
            has_license_id = any(
                payload is not None and LICENSE_ID_RE.fullmatch(payload) is not None for payload in block_payloads
            )
            if has_nvidia or (remove_following_license and has_license_id):
                removed_any = True
                remove_following_license = has_nvidia and not has_license_id
                if style == "go_template":
                    # Documentation can share a line with either delimiter.
                    # Retain only the comment interior so wrapping it below
                    # never duplicates an opener or leaves a rendered closer.
                    opener = GO_TEMPLATE_COMMENT_OPEN_RE.match(block_text)
                    closer = GO_TEMPLATE_COMMENT_CLOSE_RE.search(block_text)
                    if opener is not None and closer is not None:
                        interior = block_text[opener.end() : closer.start()]
                        retained = []
                        for line in interior.splitlines(keepends=True):
                            payload = line.strip().removeprefix("*").strip()
                            if (
                                payload
                                and NVIDIA_ONLY_COPYRIGHT_RE.fullmatch(payload) is None
                                and LICENSE_ID_RE.fullmatch(payload) is None
                                and payload not in PROPRIETARY_NOTICE_LINES
                            ):
                                retained.append(line)
                        if retained:
                            kept.append(
                                blanks
                                + block_text[: opener.end()]
                                + "\n"
                                + "".join(retained)
                                + block_text[closer.start() :]
                            )
            else:
                kept.append(blanks + block_text)
                remove_following_license = False
            pos = end_pos
        if removed_any:
            return "".join(kept) + text[pos:]

    region_end = leading_header_end(text, style)
    lines = text[:region_end].splitlines(keepends=True)
    payloads = header_payloads(text[:region_end])
    remove: set[int] = set()

    for index, payload in enumerate(payloads):
        if payload is None or NVIDIA_ONLY_COPYRIGHT_RE.fullmatch(payload) is None:
            continue
        remove.add(index)
        following = index + 1
        while following < len(lines) and (payloads[following] is None or not payloads[following]):
            following += 1
        if following < len(lines) and payloads[following] is not None:
            if LICENSE_ID_RE.fullmatch(payloads[following]):
                remove.add(following)
                notice_blank = following + 1
                if notice_blank < len(lines) and payloads[notice_blank] == "":
                    notice_end = notice_blank + 1 + len(PROPRIETARY_NOTICE_LINES)
                    if tuple(payloads[notice_blank + 1 : notice_end]) == PROPRIETARY_NOTICE_LINES:
                        remove.update(range(notice_blank, notice_end))

    if not remove:
        return text
    return "".join(line for index, line in enumerate(lines) if index not in remove) + text[region_end:]


def split_preamble(path: Path, text: str) -> tuple[str, str]:
    """Preserve interpreter, XML, and Go-template declarations that must stay first."""
    if path.name.startswith(("Dockerfile", "Containerfile")):
        # Docker parser directives must precede ordinary comments. Moving a
        # syntax/escape/check directive below the license changes its meaning.
        match = re.match(r"\A(?:[ \t]*#[ \t]*(?:syntax|escape|check)[ \t]*=[^\n]*(?:\n|$))+", text, re.IGNORECASE)
        if match is not None:
            return match.group(0).rstrip("\n") + "\n\n", text[match.end() :].lstrip("\n")
    if path.suffix == ".mdx" and text.startswith("---\n"):
        match = re.match(r"\A---\n.*?\n(?:---|\.\.\.)(?:\n|$)", text, re.DOTALL)
        if match is not None:
            return match.group(0).rstrip("\n") + "\n\n", text[match.end() :].lstrip("\n")
    if text.startswith("#!"):
        first, separator, body = text.partition("\n")
        return first + (separator or "\n"), body.lstrip("\n")
    if path.suffix in XML_DECLARATION_EXTENSIONS and text.startswith("<?xml"):
        end = text.find("?>")
        if end != -1:
            end += 2
            if end < len(text) and text[end] == "\n":
                end += 1
            return text[:end], text[end:].lstrip("\n")
    if path.suffix == ".html":
        match = GO_TEMPLATE_DEFINE_RE.match(text)
        if match is not None:
            # Put the header on its own line even when the definition's first
            # action was originally inline. This keeps Prettier output stable.
            preamble = match.group(0).rstrip(" \t\n") + "\n"
            return preamble, text[match.end() :].lstrip("\n")
    return "", text


def has_long_apache_header(text: str, style: str) -> bool:
    return strip_existing_apache_header(text, style) != text


def fix_text(path: Path, text: str, default: str) -> str:
    copyright = copyright_text(path, text, default)
    style = comment_style(path)

    # Interpreter and XML declarations must stay ahead of comments.
    preamble, body = split_preamble(path, text)

    body = strip_existing_apache_header(body, style)
    body = strip_existing_nvidia_header(body, style)
    body = body.lstrip("\n")

    # A previous checker version could stamp an HTML comment before a leading
    # Go-template definition. That comment becomes root-template content and
    # can make later Parse calls fail with "multiple definition". Re-split
    # after removing the old header so --fix also repairs existing files.
    nested_preamble, body = split_preamble(path, body)
    preamble += nested_preamble
    rendered_header = header_for(style, copyright)
    if not body:
        rendered_header = rendered_header.rstrip("\n") + "\n"
    return preamble + rendered_header + body


def has_misplaced_go_template_header(path: Path, text: str, style: str) -> bool:
    """Return true when a leading NVIDIA header hides a Go-template define."""
    if path.suffix != ".html":
        return False
    definition = GO_TEMPLATE_DEFINE_RE.match(text)
    if definition is not None:
        return not definition.group(0).endswith("\n")
    without_header = strip_existing_nvidia_header(text, style).lstrip("\n")
    return without_header != text and GO_TEMPLATE_DEFINE_RE.match(without_header) is not None


def leading_header_end(text: str, style: str) -> int:
    """Position just past the last comment block of the leading comment
    region (comment blocks separated only by blank lines)."""
    pos = 0
    end_of_last_block = 0
    n = len(text)
    while pos < n:
        while pos < n and text[pos] == "\n":
            pos += 1
        block = _next_comment_block(text, pos, style)
        if block is None:
            break
        _, pos = block
        end_of_last_block = pos
    return end_of_last_block


def leading_comment_text(path: Path, text: str) -> str:
    """Return only the leading comment region, excluding any preamble."""
    _, body = split_preamble(path, text)
    return body[: leading_header_end(body, comment_style(path))]


def foreign_notice_end(path: Path, text: str) -> int:
    """Keep Go package documentation attached to its package declaration."""
    region_end = leading_header_end(text, comment_style(path))
    if path.suffix != ".go":
        return region_end
    offset = 0
    for line in text[:region_end].splitlines(keepends=True):
        if line.startswith("// Package "):
            return offset
        offset += len(line)
    return region_end


def fix_text_foreign(path: Path, text: str, default: str) -> str:
    """Add the NVIDIA header below a third-party header, keeping the original
    verbatim (OSRB guidance for NVIDIA-modified third-party files)."""
    style = comment_style(path)
    copyright = copyright_text(path, text, default)

    preamble, body = split_preamble(path, text)

    body = strip_existing_nvidia_header(body, style)
    insert_at = foreign_notice_end(path, body)
    head, rest = body[:insert_at], body[insert_at:]
    separator = "\n" if head and not head.endswith("\n\n") else ""
    return preamble + head + separator + header_for(style, copyright) + rest.lstrip("\n")


def scan(
    repo: Path,
    candidates: list[Path],
    *,
    all_paths: list[Path],
    fix: bool,
    default: str,
    exit_zero: bool,
    foreign_allowlist: dict[str, str],
    third_party_rules: dict[str, dict[str, object]],
    header_exclusions: dict[str, str],
    check_stale_allowlist: bool,
) -> int:
    missing: dict[Path, str] = {}
    long_form: list[Path] = []
    fixed: list[Path] = []
    unreadable: list[Path] = []
    unrecognized: list[Path] = []
    unlisted: list[Path] = []
    unsupported_git_patches: list[Path] = []
    unclassified_third_party = sorted(
        path
        for path in all_paths
        if is_third_party_path(path) and third_party_classification(path, third_party_rules) is None
    )
    used_allowlist: set[str] = set()

    provenance_problems = validate_provenance(repo, third_party_rules) if check_stale_allowlist else []
    exclusion_problems = validate_header_exclusions(all_paths, header_exclusions) if check_stale_allowlist else []

    for path in candidates:
        full_path = repo / path

        if normalized_policy_path(path) in header_exclusions:
            continue

        if is_third_party_path(path):
            classification = third_party_classification(path, third_party_rules)
            if classification is None:
                # This path was already reported from the complete in-scope
                # file set, including files that cannot carry source headers.
                continue
            if classification == "unmodified":
                # Exact path-based metadata plus the unit digest proves these
                # files remain as received. Never assert NVIDIA ownership.
                continue
        try:
            text = full_path.read_text(encoding="utf-8", errors="surrogateescape")
        except OSError:
            unreadable.append(path)
            continue

        if is_git_format_patch(path, text):
            unsupported_git_patches.append(path)
            continue

        header = leading_comment_text(path, text)
        nvidia_license = canonical_nvidia_license(header)

        if has_foreign_copyright(header):
            # NVIDIA-modified third-party file: keep its header verbatim and
            # add the NVIDIA header below it (OSRB guidance) — but only for
            # files a human has explicitly listed in the census. Fail closed
            # on anything unlisted or with an unrecognizable license: the
            # file stays untouched and the run fails.
            key = foreign_allowlist_key(path)
            reviewed_overlay = is_third_party_path(path) and is_reviewed_third_party_overlay(path, third_party_rules)
            if key not in foreign_allowlist and not reviewed_overlay:
                unlisted.append(path)
                continue
            if key in foreign_allowlist:
                used_allowlist.add(key)
            original_header = strip_existing_nvidia_header(header, comment_style(path))
            license_id = detect_license(original_header)
            if license_id is None and reviewed_overlay:
                license_id = third_party_overlay_license(path, third_party_rules)
            if license_id is None:
                unrecognized.append(path)
                continue
            if nvidia_license == PROJECT_LICENSE_ID:
                continue
            missing[path] = "NVIDIA-modified third-party file lacks the complete stacked NVIDIA project-license header"
            if fix:
                full_path.write_text(
                    fix_text_foreign(path, text, default),
                    encoding="utf-8",
                    errors="surrogateescape",
                )
                fixed.append(path)
            continue

        style = comment_style(path)
        needs_fix = False
        if nvidia_license != PROJECT_LICENSE_ID:
            missing[path] = (
                "missing canonical SPDX-FileCopyrightText for NVIDIA CORPORATION & AFFILIATES. "
                f"or SPDX-License-Identifier: {PROJECT_LICENSE_ID}"
            )
            needs_fix = True
        else:
            if has_misplaced_go_template_header(path, text, style):
                missing[path] = "SPDX header must follow the leading Go-template definition"
                needs_fix = True
            if APACHE_LONG_MARKER in header:
                if has_long_apache_header(text, style):
                    long_form.append(path)
                    needs_fix = True

        if fix and needs_fix:
            full_path.write_text(fix_text(path, text, default), encoding="utf-8", errors="surrogateescape")
            fixed.append(path)

    # Errors are never masked by --exit-zero, which only suppresses the
    # rewrite-blocks-commit convention below.
    problems = False
    if unreadable:
        print(f"Files that could not be read: {len(unreadable)}")
        for path in unreadable:
            print(f"  {path}")
        problems = True
    if unrecognized:
        print(f"Files with a third-party copyright but no recognizable license: {len(unrecognized)}")
        print("Add an SPDX-License-Identifier or license text next to the third-party copyright, or exclude the file.")
        for path in unrecognized:
            print(f"  {path}")
        problems = True
    census = os.path.relpath(FOREIGN_ALLOWLIST, repo)
    if unlisted:
        print(f"Files with a third-party copyright not listed in {census}: {len(unlisted)}")
        print("As-received third-party code belongs in third_party/; NVIDIA-modified files must be added to the list.")
        for path in unlisted:
            print(f"  {path}")
        problems = True
    if unsupported_git_patches:
        print(f"Git format-patch files without reviewed source-header exclusions: {len(unsupported_git_patches)}")
        print(f"Add an exact path and review reason to header_exclusions in {census}.")
        for path in unsupported_git_patches:
            print(f"  {path}")
        problems = True
    if unclassified_third_party:
        print(f"Third-party paths with no reviewed provenance classification: {len(unclassified_third_party)}")
        print(f"Classify each unit in {census} before stamping or excluding it.")
        for path in unclassified_third_party:
            print(f"  {path}: no matching third_party provenance rule")
        problems = True
    if provenance_problems:
        print(f"Third-party provenance validation problems: {len(provenance_problems)}")
        for problem in provenance_problems:
            print(f"  {problem}")
        problems = True
    if exclusion_problems:
        print(f"Invalid source-header exclusions: {len(exclusion_problems)}")
        for problem in exclusion_problems:
            print(f"  {problem}")
        problems = True
    if check_stale_allowlist:
        stale = sorted(set(foreign_allowlist) - used_allowlist)
        if stale:
            print(f"Stale entries in {census} (no matching foreign-copyright file): {len(stale)}")
            for key in stale:
                print(f"  {key}")
            problems = True

    if fixed:
        print(f"Updated source headers in {len(fixed)} files.")
        if exit_zero:
            return 1 if problems else 0
        # Fail like black/isort: rewrites land in the worktree but not the index, so block the commit until they are re-staged.
        return 1

    if problems:
        return 1

    if missing or long_form:
        if missing:
            print(f"Files missing {PROJECT_LICENSE_ID} source headers: {len(missing)}")
            for path, reason in missing.items():
                print(f"  {path}: {reason}")
        if long_form:
            print(f"Files with legacy long-form {APACHE_ID} headers (rerun with --fix to replace): {len(long_form)}")
            for path in long_form:
                print(f"  {path}")
        return 1

    print("All checked source files have expected headers.")
    return 0


def within_paths(path: Path, roots: list[Path]) -> bool:
    if not roots:
        return True
    return any(path == root or root in path.parents for root in roots)


def main() -> int:
    global PROJECT_LICENSE_ID
    if FOREIGN_ALLOWLIST.is_file():
        policy = json.loads(FOREIGN_ALLOWLIST.read_text(encoding="utf-8"))
        PROJECT_LICENSE_ID = policy.get("project_license", PROJECT_LICENSE_ID)
    if PROJECT_LICENSE_ID not in {"LicenseRef-NvidiaProprietary", APACHE_ID}:
        print(f"Unsupported project_license in {FOREIGN_ALLOWLIST}: {PROJECT_LICENSE_ID!r}", file=sys.stderr)
        return 1
    parser = argparse.ArgumentParser(
        description=f"Check NVIDIA source files for canonical {PROJECT_LICENSE_ID} SPDX headers."
    )
    parser.add_argument(
        "--strict-file-types",
        action="store_true",
        help="Fail on unclassified file formats before checking or fixing headers (projection policy).",
    )
    parser.add_argument("--fix", action="store_true", help="Insert or normalize SPDX source headers.")
    parser.add_argument(
        "--include-mdx", action="store_true", help="Include MDX source in the projected repository's header policy."
    )
    parser.add_argument(
        "--staged",
        action="store_true",
        help="Scope the candidate set to staged files (git diff --cached).",
    )
    parser.add_argument(
        "--root",
        help="Scan this directory with a filesystem walk instead of git ls-files "
        "in the script's own repo (for generated trees that are not git repos).",
    )
    parser.add_argument(
        "--git-root",
        help="Scan this directory's tracked and untracked, non-ignored files (git ls-files), "
        "so Git-ignored local files in a source checkout stay out of the scan.",
    )
    parser.add_argument(
        "--copyright-year",
        type=int,
        help="Year for newly synthesized copyright lines (default: current year).",
    )
    parser.add_argument(
        "--exit-zero",
        action="store_true",
        help="With --fix, exit 0 even when files were rewritten (for callers that expect rewrites). "
        "Errors such as unreadable or unclassifiable files still exit non-zero.",
    )
    parser.add_argument(
        "paths",
        nargs="*",
        help="Optional repo-relative path(s) to scope the scan to (files or directories). Defaults to the whole tree.",
    )
    args = parser.parse_args()

    if args.exit_zero and not args.fix:
        parser.error("--exit-zero requires --fix")

    if args.root is not None and args.staged:
        parser.error("--root and --staged are mutually exclusive")
    if args.git_root is not None and (args.root is not None or args.staged):
        parser.error("--git-root cannot be combined with --root or --staged")
    if args.root is not None:
        repo = Path(args.root).resolve()
        if not repo.is_dir():
            parser.error(f"--root {args.root} is not a directory")
        files = walk_files(repo, strict_file_types=args.strict_file_types)
    elif args.git_root is not None:
        repo = Path(args.git_root).resolve()
        if not repo.is_dir():
            parser.error(f"--git-root {args.git_root} is not a directory")
        try:
            files = repository_files(repo)
        except subprocess.CalledProcessError:
            parser.error(f"--git-root {args.git_root} is not in a Git work tree")
    else:
        repo = Path(__file__).resolve().parents[1]
        files = staged_files(repo) if args.staged else repository_files(repo)
    roots = [Path(p) for p in args.paths]
    in_scope_paths = [path for path in files if within_paths(path, roots)]
    if args.strict_file_types:
        unknown = unclassified_file_types(repo, in_scope_paths, include_mdx=args.include_mdx)
        if unknown:
            print("Files without a reviewed source-header file-type classification:")
            for path in unknown:
                print(f"  {path}")
            print(
                "Add a supported comment style or a documented non-source disposition to the checker; no files changed."
            )
            return 1
    candidates = [
        path
        for path in in_scope_paths
        if is_candidate(repo, path, include_mdx=args.include_mdx, strict_file_types=args.strict_file_types)
    ]
    year = args.copyright_year if args.copyright_year is not None else datetime.date.today().year
    foreign_allowlist, third_party_rules, header_exclusions = load_provenance()
    return scan(
        repo,
        candidates,
        all_paths=in_scope_paths,
        fix=args.fix,
        default=default_copyright(year),
        exit_zero=args.exit_zero,
        foreign_allowlist=foreign_allowlist,
        third_party_rules=third_party_rules,
        header_exclusions=header_exclusions,
        # Scoped runs (--staged, positional paths) see only a slice of the
        # tree, so absence there proves nothing about staleness.
        check_stale_allowlist=not args.staged and not args.paths,
    )


if __name__ == "__main__":
    sys.exit(main())
