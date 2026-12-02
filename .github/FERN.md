# Fern documentation publishing

The canonical guides remain in `docs/docs/`, Helm manuals in `helm/`, and API
documentation in Go source. GitHub Pages continues to render them with
Docusaurus during the transition. `bazel run //docs:sync` exports the same
public inputs into `fern/pages/`, updates `fern/index.yml`, and refreshes the
REST API specification. Commit those generated outputs; edit their sources.

The Fern overview and navigation template are authored in `fern/overview.mdx`
and `fern/index.template.yml`. Shared branding and the legal footer come from
`global-theme: nvidia`. Custom reference components live in `fern/components/`.

## Validation

From the standalone repository root:

```sh
bazel run //docs:sync
npm install -g "fern-api@$(node -p "require('./fern/fern.config.json').version")"
bash docs/check-fern.sh
```

The Documentation workflow checks both Pages and Fern, including whether the
committed export is current. Validation and publication use the pinned CLI with
organization version redirection disabled.

The path gate checks YAML scalar values, including page frontmatter, as file
inputs for agent text overrides, assets and integrations. Only known URL routes
(`href`, `slug`, and top-level redirect entries) can use absolute URL paths. Recheck the pinned CLI's
file inputs when upgrading Fern.

Publishing uses separate hosted runners. Generation runs the selected revision's
Bazel graph without an environment, OIDC permission, private policy, or publishing
credentials. Validation compares the transferred artifact's file list and bytes
with the selected revision's committed `fern/` tree using a fresh trusted checkout.
It rejects hidden runtime inputs, dependencies, symlinks and unexpected files,
checks module pages and URL hosts against the current public scope, and scans the
actual publication bytes with the current approved disclosure snapshot. A separate
publishing job consumes the validated artifact by immutable ID, verifies it again,
and runs the pinned Fern checks before the final step receives a publishing token.
The private disclosure catalog exists only in the validation job.
Check the NVIDIA organization's supported CLI range with `fern org get` before
updating the pinned version. Verify components in both light and dark themes.

## Local theme preview

From the application root, install the pinned CLI as above, then authenticate
with an account that can access the configured Fern organization before starting
the preview:

```sh
fern login
fern docs dev --port 3001
```

Open `http://localhost:3001/remediation-orchestrator/getting-started`. If the
preview was already running before login, stop and restart it. Confirm the log
says `Applied global theme "nvidia"`. Without authentication, Fern skips the
shared theme and shows default branding, which can include purple accents and
a text logo. A successful `fern check` does not verify the rendered theme.

The shared theme provides NVIDIA Sans, the light and dark NVIDIA logos, a green
accent (`#76B900`) in both modes, white and black page backgrounds, and the legal
footer. Its page, sidebar, and content widths are 1376, 248, and 812 pixels.
Compare the header, search, navigation, page actions, and table of contents with
the published [Infra Controller](https://docs.nvidia.com/infra-controller/documentation/home),
[NemoClaw](https://docs.nvidia.com/nemoclaw/user-guide/openclaw/home), and
[Dynamo](https://docs.nvidia.com/dynamo/) sites. Keep shared branding in the
global theme; do not copy its assets or add local color overrides.

## Authenticated staging

The upstream repository inherits `FERN_TOKEN_AUTHED` and `FERN_TOKEN` from the
GitHub organization. Staging uses `FERN_TOKEN_AUTHED` for `nvidia-authed`;
production uses `FERN_TOKEN` for `nvidia`. Confirm access to these existing
organization secrets with the documentation team during onboarding.

Create a `docs-preview` GitHub environment and allow only default-branch runs.
The final publishing step passes `FERN_TOKEN_AUTHED` to the CLI as `FERN_TOKEN`.
Set the repository variable `DOCS_FERN_PREVIEW_ENABLED=true` after this setup is
complete.

Publishing also requires the existing `guardwords` environment and its read-only
policy App configuration (`GUARDWORDS_APP_ID`, `GUARDWORDS_APP_PRIVATE_KEY`, and
`GUARDWORDS_POLICY_REPOSITORY`). The default branch's locked policy snapshot must
already be independently reviewed and published in the private policy repository.
A missing snapshot or a failed disclosure scan blocks preview and production.

Default-branch pushes then update one stable preview named
`remediation-orchestrator-staging`. Manual preview runs use the same ID. These
runs retain `organization: nvidia-authed`; viewers must authenticate. The Fern
CLI prints the preview URL in the job log. The `--preview` flag alone does not
provide authentication; the target organization does.

GitHub Pages has its own visibility settings and remains controlled by
`DOCS_PAGES_ENABLED`. Changing Fern settings does not alter Pages access.

## Production activation

Production publishing makes the Fern origin publicly readable before the
`docs.nvidia.com` route is activated. The shared NVIDIA theme's "Preview
environment" banner on Fern hostnames does not restrict access. Keep using
authenticated staging until GitHub is public.

Production is disabled unless `DOCS_FERN_PRODUCTION_ENABLED` is exactly `true`.
Before setting it:

1. Obtain the documentation owners' review and arrange the
   `docs.nvidia.com/remediation-orchestrator` route to the Fern origin.
2. Verify the NVIDIA theme, content structure, generated references, downloads,
   redirects, and authenticated staging. Account for private documentation
   separately; it must not be added to the public export.
3. Create the `docs-production` environment with required reviewers and allow
   only default-branch workflow runs. After environment approval, the final
   publishing step uses the inherited `FERN_TOKEN` organization secret.
4. Enable production after GitHub is public and the product's public release is
   approved.

Run **Publish Fern documentation** from the default branch, select
`production`, and leave `release_tag` blank to publish the `main` revision captured
when the workflow starts. Review that commit and the validation results before
approving its `docs-production` deployment. Documentation can be published
independently of the application release; no tag is needed for this path.

To publish a tagged revision instead, enter a reviewed stable release or docs-only
tag such as `v1.2.3` or `docs-v1.2.3-1`. Three- and four-component release versions
are accepted; prerelease tags such as `v1.2.3-rc.1` are rejected. The tagged commit
must belong to default-branch history and contain the Fern migration and
committed `fern/` export. The `docs-production` environment allows only `main`,
where the trusted workflow runs, for both tagged and untagged publication.

The validation job's summary shows the publishing target and links to the
independently verified commit before the production deployment is approved.

Generation and freshness checks use the selected commit. Independent validation
uses the current default branch's checkers and disclosure policy. Production file
links point to `blob/<selected SHA>/` so developer manuals and repository files
match the published documentation. Preview
keeps default-branch links. If the default branch changes during validation or
environment approval, start a new workflow dispatch from `main` with the current
checkers; rerunning the original run retains its original workflow revision.
Deployments to each destination are serialized. Neither a merge nor a tag push
automatically publishes production.

Only the publishing step receives the Fern token. Production runs `fern generate
--docs` for the configured instance with `organization: nvidia`. Organization and
CLI settings are prepared before disclosure scanning. Fern hosts the build; NVIDIA's routing
serves it through the approved custom domain.

At launch, publish the captured `main` revision without a tag:

```sh
gh variable set DOCS_FERN_PRODUCTION_ENABLED --body true \
  --repo dsx-ai-factory/remediation-orchestrator
gh workflow run fern.yml \
  --repo dsx-ai-factory/remediation-orchestrator \
  --ref main \
  -f target=production
```

Verify the [published Fern origin](https://nvidia-remediation-orchestrator.docs.buildwithfern.com/remediation-orchestrator)
first, then have the documentation team activate and verify the
[canonical NVIDIA URL](https://docs.nvidia.com/remediation-orchestrator).
The run summary links both destinations. Keep Pages until the NVIDIA URL is accepted.

## Retire Pages after launch

Once the production URL is verified, update documentation links and disable
`DOCS_PAGES_ENABLED`. Replace or unpublish the existing Pages deployment through
the repository settings; disabling a workflow does not remove deployed content.
Remove the Pages workflow in a follow-up change. Keep the Docusaurus build,
Docusynx plugin and publishing targets until consuming workspaces have verified
and accepted replacements for their internal documentation. Retire shared build
support and dependencies only after those consumers no longer need them. Keep
the source guides and Fern generation inputs.
