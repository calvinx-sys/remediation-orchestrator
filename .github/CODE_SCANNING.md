# Code scanning

The CodeQL workflow analyzes Go and JavaScript/TypeScript, including TSX, using
CodeQL's default security queries. Branch scans upload results to GitHub code
scanning. Repository-owned steps prepare generated Go sources and report
results for copied PR branches.

## Query suite and planned coverage

The baseline intentionally uses CodeQL's default security query suite for both
languages. The workflow and configuration do not add query packs or disable
default queries. Start with these high-precision queries to verify source
coverage, analysis runtime, uploads, and PR feedback, and establish a finding
baseline before expanding the query suite.

The standalone advanced workflow supports the repository-specific Go preparation
and build steps. NVIDIA's shared SAST workflow rejects manual builds and
recommends a standalone workflow for repositories that require them.

After the live canary passes, follow up with:

- GitHub Actions analysis using the `actions` language and `build-mode: none`.
  Add its language matrix entry and `/language:actions` analysis category, and
  update the PR reporter's expected analyses and tests together so it verifies
  all three languages for the scanned commit.
- Evaluation of `security-extended`, which includes the default queries plus
  additional queries with lower precision. Compare findings, false positives,
  and runtime against the baseline before changing the query policy.

Both changes extend scan coverage. Findings-based merge blocking remains a
separate policy decision.

## Events and coverage

The workflow runs on branch pushes, merge-queue entries, and manual dispatches.
Pushes to queue branches are excluded because `merge_group` handles them.
Managed runners use `copy-pr-bot` branches for approved PR commits. Draft PRs
are scanned once copied by the bot. Each default-branch commit keeps its scan;
newer commits cancel obsolete scans of other branches.

Merge-queue runs still extract code and execute all queries, but do not upload
SARIF results. GitHub can delete the temporary queue branch as soon as the PR
merges, before a scan finishes, causing an otherwise successful scan's upload
to fail with `ref not found`. Copied PR branch scans and the subsequent `main`
push scan publish findings against their own refs and commits.

Go extraction uses `go build -mod=readonly ./...` on Linux after generating
protobuf sources and embedded data with Bazel. The preparation step discovers
`go_proto_library` targets and Go libraries' and binaries' `embedsrcs`, including
Swagger, bundled JSON schemas, and embedded scripts. It copies generated files
into a disposable checkout. Bazel generation can use cached outputs and remote
execution; compilation through Bazel is not traced by CodeQL. The separate
Bazel CI remains the build/test gate. CodeQL uses a fresh Go compilation cache
and reuses downloaded modules.

Preparation also creates a temporary `go.work` that replaces patched Go
dependencies with the exact sources resolved by Bazel. This preserves SDK API
and behavior changes declared in `MODULE.bazel`; the unpatched releases from
`go.mod` alone are insufficient. The workspace is used only for the scan and
is not committed. Run preparation in a fresh checkout without an existing
`go.work`.

Go coverage follows the Linux build configuration; Go test files and files
requiring other platforms or build tags are outside that configuration.
JavaScript/TypeScript extraction reads sources directly without building the
frontend. Its configuration excludes the `out` Bazel output links, with no
repository-specific exclusion of source fixtures or tests.

The pinned JavaScript extractor parses all current JS, JSX, TS, and TSX source
files. Inline JavaScript containing Go template expressions has partial
coverage: it reports four parse diagnostics across
`internal/htmlutil/templates/table.html`,
`sdk/scriptindexer/templates/workflow-runs.html`, and
`modules/monitor/templates/node.html`. These templates remain in the scan;
review their inline scripts separately instead of treating a successful scan
as complete coverage of generated JavaScript.

## Findings and PR feedback

The two language checks fail on preparation, extraction, analysis, or enabled
upload errors. The Go step also checks the pinned CLI's tracing log for an
interrupted extractor: a successful compiler alone does not prove extraction succeeded.
Findings themselves do not fail these jobs. A successful job means the
analysis completed, not that the repository has no vulnerabilities.

For `pull-request/<number>` branches, a separate job updates one PR comment.
It verifies that the PR is open and its head matches the scanned commit, then
reads both language analyses for that exact commit. Counts are reported results,
not newly introduced findings. Missing, failed, or unreadable analyses produce
an explicit incomplete-results report. Code scanning retains the full finding
details and severity. The branch dashboard can advance when a newer scan runs;
the comment links the specific scanned commit and workflow run.

Repository maintainers own finding triage. Validate each finding, identify an
owner and remediation, and route vulnerability reports through [SECURITY.md](../SECURITY.md).
Agree on a baseline and a severity policy before adding a findings-based merge
gate. GitHub rulesets and required checks are configured separately.

## Rollout verification

Before enabling the workflow, confirm that Code Security is enabled for this
repository's visibility, the pinned actions and managed runners are available,
and the job's `id-token: write` permission lets generation use the remote cache.
CodeQL default setup must be disabled when this advanced workflow is used;
default setup blocks CodeQL SARIF uploads from other configurations.

Run the workflow on a trusted test branch and verify:

1. Both language analyses appear at the expected commit in code scanning.
2. Generated protobuf types and their agent-relay consumers are extracted.
3. Controlled Go and TSX findings in a temporary test change reach code scanning
   and the mapped original PR report. Remove the test change afterward.
4. A failing preparation or extraction step produces a failing analysis check
   and an incomplete-results PR report.
5. Main pushes upload results successfully. A merge-queue entry completes both
   language analyses without uploading, even if its temporary ref is deleted.

Keep the existing required checks until this verification passes. Additional
scanners can complement CodeQL once their exact-commit targeting, authentication,
and result-upload contracts have been verified.

References:

- [CodeQL query suites](https://docs.github.com/en/code-security/concepts/code-scanning/codeql/codeql-query-suites)
- [NVIDIA shared SAST workflow and manual-build guidance](https://github.com/NVIDIA/security-workflows/blob/c736f0454dc99764a66af6b906adfcdfbf621985/.github/workflows/sast-scan-codeql.yml)
- [CodeQL build options](https://docs.github.com/en/code-security/reference/code-scanning/codeql/build-options-for-compiled-languages)
- [Preparing code for analysis, including Bazel limitations](https://docs.github.com/en/code-security/tutorials/customize-code-scanning/prepare-code-for-analysis)
- [Default setup and SARIF uploads](https://docs.github.com/en/enterprise-cloud%40latest/code-security/reference/code-scanning/sarif-files/troubleshoot-sarif-uploads/default-setup-enabled)
