# Bazel network use

Use this page when you plan a firewall allowlist or a mirror. It lists what the `nro_helm`
module, its tests, and its artifact rules fetch or contact, and how to
[build through a mirror](#networks-that-need-a-mirror).

## Network use

Find the activity in the first column to see its network use:

| Activity | Network |
| --- | --- |
| Fetching modules, tools, and upstream chart archives | Downloads inputs that are not cached |
| Every `nro_helm` test | None outside the host. The publish test pushes to an in-memory loopback registry |
| Chart packaging, chart layouts, and bundles | None. The actions request the `block-network` tag. They read declared inputs plus the default shell `PATH`, which the Python bootstrap uses. A first build still downloads the inputs above |
| `//:charts_with_image_bundle` in the application source root | What the image build fetches when not cached, such as Go modules and base images. The bundle action is offline |
| `oras cp`, `oras login`, and `helm pull` commands that you run | Your chosen network and credentials |
| `bazel run` of an `nro_oci_attest` target | The services your Cosign signing options name. Without `--signing-config`, Cosign's default Sigstore services (refer to **Signing and verification** after this table) |
| Cosign verification | The services your verification options and trust material need. A local-key verification with `--insecure-ignore-tlog` needs none |
| `bazel run` of an `nro_oci_publish` target | The registries you name. With `--sign`, also the Cosign services above. `--dry-run` contacts no registry and signs nothing. Building the target still fetches uncached inputs |
| Helmfile's update check | Off: the tests set `HELMFILE_UPGRADE_NOTICE_DISABLED` |

- **Downloads:** Bazel checks each download against its recorded checksum. This module's
  tool and chart locks use sha256.
- **Tests:** the module builds its tests to use downloaded inputs and no outside
  network. The `block-network` execution tag requests blocking under sandboxed
  execution. The module's `.bazelrc` also sets `--sandbox_default_allow_network=false`.
  These settings do not create a network boundary for unsandboxed or externally
  configured execution.
- **Signing and verification:** a KMS key needs the KMS. Keyless signing uses an OIDC
  identity and Sigstore services. The default signing configuration uses Sigstore
  services even with a key file. Verifying a logged signature without `--trusted-root`
  needs Sigstore's trust root. A key file with a signing configuration that names no
  services needs none.

The Helm module's `.bazelrc` and CI flags name no remote cache. They also turn off
build-event uploads (`--bes_backend`), remote cache writes, and remote execution. Flags
from your own `~/.bazelrc`, a `user.bazelrc`, or the root module of a consuming repository
still apply. Check whether those name a remote service.

## Networks that need a mirror

By default, Bazel fetches modules from the Bazel Central Registry and tools from their
publishers. On a network that reaches the internet only through a mirror, point Bazel at
the mirror. Do this in a `user.bazelrc` at the Helm module root. The Helm module's
`.bazelrc` imports that file when it exists, and Git ignores it. Builds from the
application source root do not read it.

Bazel requests these hosts:

| Host | What `nro_helm` fetches from it |
| --- | --- |
| `bcr.bazel.build` | Module metadata from the Bazel Central Registry |
| `mirror.bazel.build` | Bazel 9.3.3's own coverage tools (`@remote_coverage_tools`). Coverage-enabled test runs use them, including `bazel coverage` and `bazel test --collect_code_coverage`. An explicit repository fetch, such as `bazel fetch --all`, can also download them without coverage. The lockfile names no module source on this host |
| `github.com` | Helmfile, jq, yq, ORAS, and Cosign; the upstream chart archives; the Python interpreter; module source archives |
| `get.helm.sh` | Helm |
| `dl.k8s.io` | kubectl |

`github.com` and `dl.k8s.io` redirect download requests to other download hosts. A
firewall allowlist must also permit those hosts. A rewrite to a mirror avoids the
redirects.

For example, this `user.bazelrc` points Bazel at a registry mirror and a
`--downloader_config` file:

```text
# user.bazelrc
common --registry=https://bcr-mirror.example.org/
common --downloader_config=/path/to/downloader_config.txt
common --lockfile_mode=off
```

The `--downloader_config` file rewrites three download hosts to the mirror and blocks
every host except the mirrors and their subdomains. The blocked hosts include
`mirror.bazel.build`, so add a rewrite for it before a run that collects coverage. Bazel
does not apply these rules to redirects, so use mirrors that serve the files directly:

```text
# downloader_config.txt
rewrite (github.com)/(.*) https://mirror.example.org/github/$2
rewrite (get.helm.sh)/(.*) https://mirror.example.org/helm/$2
rewrite (dl.k8s.io)/(.*) https://mirror.example.org/kubernetes/$2
allow bcr-mirror.example.org
allow mirror.example.org
block *
```

Bazel checks `allow` and `block` against the rewritten URL. It checks registry fetches
too, so each mirror host needs its own `allow` line. An `allow` line overrides `block *`
wherever it appears in the file.

Use a registry mirror you trust. `--lockfile_mode=off` keeps mirror URLs out of the
committed `MODULE.bazel.lock`, and Bazel then stops updating the lockfile. Bazel 9.3.3
still uses the registry hashes it records for URLs it already lists. A mirror's URLs have
no recorded hashes, so the mirror's metadata supplies the module source hashes. Bazel
still checks tool and chart archives against the sha256 values in this module's locks.

Credentials for the mirror belong in `~/.netrc` or a credential helper, never in these
files. If your module depends on `nro_helm`, set the same flags in its own configuration.

These mirror settings cover Bazel downloads only. Native Helmfile still contacts its chart
repositories unless its caches already hold the charts and you skip the repository
refresh, for example with `--skip-refresh`
([Install native tools](tools.md#install-native-tools)).

## Next steps

- Add `nro_helm` to your module: [Add the module](../../BAZEL.md#add-the-module).
- Run the cluster-free test suites: [Validation](../../VALIDATION.md).
