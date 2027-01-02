# arrans_overlay_workflow_builder_generator

This is a generator for some of the github actions in [my gentoo overlay](https://github.com/arran4/arrans_overlay/tree/main/.github/workflows)'s
workflow directory. - Which check for updates to various applications then generates ebuilds for them. 

## Installation

To install this application, run the following command:
```bash
go install github.com/arran4/arrans_overlay_workflow_builder@latest
```
This will install the `arrans_overlay_workflow_builder` binary in your `$GOPATH/bin` directory.

The purpose of this application is (currently) to quickly generate binary ebuild files for 2 use cases:
* Github repositories with AppImage binary releases
* Github repositories with normal elf binaries releases (such as those generated with `goreleaser`)

The general idea is that this is to be used to quickly get specific binary apps.

Some considerations:
* alternative executables (such as with `hugo` and it's `extended` version which comes up as a use flag to switch between them.)
* manual pages
* documents
* shell completion scripts (bash, zsh, fish and powershell)

## Usage:

The basic flow of using the app is that:
* Find a list of github URLs for applicable programs that you want to generate ebuilds for in your overlay
* Feed the URL to the appropriate `config generation` step (See the appropriate section below)
* Modify the configuration as appropriate
* Run the `generate workflows` step
* Install the `./output/*.yaml` files in your overlay's github repo's `./github/workflows` directory
* Commit and push. Staggered to 1 at a time with a 1-minute wait between each commit & push.
* Watch the ebuilds (or errors) come through
* Install your tools

## Config generation

The configuration files sections look as follows: (See [mine here](https://github.com/arran4/arrans_overlay/blob/main/current.config) for more)

For AppImages released on GitHub:
```
Type Github AppImage Release
GithubProjectUrl https://github.com/anyproto/anytype-ts
Category app-text
EbuildName anytype-ts-appimage
Description Official Anytype client for MacOS, Linux, and Windows
Workaround Semantic Version Prerelease Hack 1
Homepage https://anytype.io
License Other
ProgramName Anytype
DesktopFile anytype.desktop
Icons hicolor-apps root
Dependencies sys-libs/glibc sys-libs/zlib
Binary amd64=>Anytype-${VERSION}.AppImage > Anytype.AppImage
```

For other binary files being released on GitHub:

```
Type Github Binary Release
GithubProjectUrl https://github.com/twpayne/chezmoi
EbuildName chezmoi-bin
Category app-admin
Description Manage your dotfiles across multiple diverse machines, securely.
Homepage https://www.chezmoi.io/
License MIT License
Workaround Programs as Alternatives => amd64:glibc amd64:loong64 arm64:android ppc64:le
ProgramName android
Binary arm64=>chezmoi_${VERSION}_android_arm64.tar.gz > chezmoi > chezmoi
ProgramName chezmoi
Dependencies sys-libs/glibc
Binary amd64=>chezmoi_${VERSION}_linux-musl_amd64.tar.gz > chezmoi > chezmoi
Binary arm=>chezmoi_${VERSION}_linux_arm.tar.gz > chezmoi > chezmoi
Binary arm64=>chezmoi_${VERSION}_linux_arm64.tar.gz > chezmoi > chezmoi
Binary ppc64=>chezmoi_${VERSION}_linux_ppc64.tar.gz > chezmoi > chezmoi
Binary riscv=>chezmoi_${VERSION}_linux_riscv64.tar.gz > chezmoi > chezmoi
Binary s390=>chezmoi_${VERSION}_linux_s390x.tar.gz > chezmoi > chezmoi
Binary x86=>chezmoi_${VERSION}_linux_i386.tar.gz > chezmoi > chezmoi
ProgramName glibc
Dependencies sys-libs/glibc
Binary amd64=>chezmoi_${VERSION}_linux-glibc_amd64.tar.gz > chezmoi > chezmoi
ProgramName le
Binary ppc64=>chezmoi_${VERSION}_linux_ppc64le.tar.gz > chezmoi > chezmoi
ProgramName loong64
Binary amd64=>chezmoi_${VERSION}_linux_loong64.tar.gz > chezmoi > chezmoi
```

Ideally you would have 1 file, with multiple of these entries in it. See [mine here](https://github.com/arran4/arrans_overlay/blob/main/current.config)

### Config Generation for an AppImage binary in a GitHub Release

There are 2 commands to generate the AppImage section, one outputs to STDOUT and the other outputs to a specified config file

#### STDOUT version:

You need to provide a github URL as such:

```bash
go run github.com/arran4/arrans_overlay_workflow_builder@latest config view github-release-appimage -github-url https://github.com/anyproto/anytype-ts
```

#### Append to config file version

You will need to provide the GitHub URL for the target project, and optionally the input file which defaults to `input.config`

```bash
go run github.com/arran4/arrans_overlay_workflow_builder@latest config add github-release-appimage -github-url https://github.com/anyproto/anytype-ts -to input.config
```

### Config Generation for a binary in a GitHub Release

There are 2 commands to generate the AppImage section, one outputs to STDOUT and the other outputs to a specified config file

#### STDOUT version:

You need to provide a github URL as such:

```bash
go run github.com/arran4/arrans_overlay_workflow_builder@latest config view github-release-binary -github-url https://github.com/goreleaser/goreleaser
```

#### Append to config file version

You will need to provide the GitHub URL for the target project, and optionally the input file which defaults to `input.config`

```bash
go run github.com/arran4/arrans_overlay_workflow_builder@latest config add github-release-binary -github-url https://github.com/goreleaser/goreleaser -to input.config
```

## `ebuild` Generator GitHub Action Generator

To generate the workflows from an `input.config` file run:

```bash
go run github.com/arran4/arrans_overlay_workflow_builder@latest generate workflows -input-file input.config
```

Look in the `output/` directory for the generated file(s) these should be copied to your github overlay's `./.github/workflows` 
directory after being modified. Remember to add: `Category` with the appropriate Gentoo ebuild [category](https://packages.gentoo.org/categories).


## Direct artifact downloads

By default, generated ebuilds retain normal Gentoo mirror behavior. For an
overlay that should fetch its direct download URLs from their upstream sites,
generate workflows with:

```bash
arrans_overlay_workflow_builder generate workflows -input-file current.config --upstream-only
```

Set `Feature Upstream Only => false` in a package's configuration to keep
normal mirror behavior even with that option. Alternatively use
`Feature Upstream Only` (or `=> true`) to enable the policy for one package.

Direct HTTP(S)/FTP sources receive `RESTRICT="mirror"`; AppImages retain
their existing `strip` restriction. Explicit named mirrors or selective
`mirror+`/`fetch+` URI exceptions are left alone, as are packages without
a direct source. This policy does not change the URLs or Manifest contents.

## Package publication

Generated update workflows publish each package and its cache entries together
using G2 v0.0.116 or later. Native Git is the default. Optionally select Go Git
or enable retries for independent concurrent updates in the package configuration.

See [Package publication](doc/package-publication.md) for the directives,
credentials and conflict behaviour.


### Release selection and generation failures

A required release asset that cannot be downloaded, verified or added to the
Manifest fails the updater (`FAILED_RELEASE_ASSET`). An invalid candidate or
other failed G2 install also fails (`FAILED_CANDIDATE`). The generation step
restores the package directory to its original state on failure and does not
emit a successful generation output, so later publication cannot run.

Matching existing recipes report `NO_CHANGE`. A tag rejected by the configured
version prefix or Gentoo version regular expression reports
`SKIPPED_UNSUPPORTED_RELEASE`; candidates superseded by a newer selected release
report `SKIPPED_SUPERSEDED_RELEASE`. These are successful selection outcomes,
not a way to ignore missing assets of a matching release.

## Configuration Variables

When defining URLs or filenames in directives like `Binary`, `Custom Download URL`, or `DownloadBaseUrl`, you can use the following variables, which the generator will automatically replace with appropriate bash variables during workflow generation:

* `${TAG}` - Replaced by `${tag}` in the generated bash script. Used to represent the original release tag string.
* `${VERSION}` - Replaced by `${version}` or `\${PV}` (in `SRC_URI`), depending on the context. Used to represent the version string (e.g. `1.2.3`).
* `${GITHUB_OWNER}` - Replaced by `${{ env.github_owner }}`.
* `${GITHUB_REPO}` - Replaced by `${{ env.github_repo }}`.
* `${KEYWORD}` - Replaced by `\${ARCH}` in the ebuild `SRC_URI`.

## Additional options and work-arounds

There are a couple workarounds. At the moment the application assumes semantic versions, and using GitHub releases. Some will be automatically detected, some won't.

In some cases, multiple workarounds are supported.

### Version doesn't have a `v` preceding it:

The program will automatically detect this.

Add `Workaround Semantic Version Without V` to the config after `License`

### Version is semantic and doesn't match Gentoo version requirements

This mostly impacts projects that have releases like `alpha` `beta` etc. The program will automatically detect this.

Add `Workaround Semantic Version Prerelease Hack 1` to the config after `License`

### Multiple applications are in one repo using a tag prefix to distinguish between them

The program will NOT detect this, you will have to craft a config to match this, or attempt to use the appropriate commandline flag.

The work around is:
```
Workaround Tag Prefix => prefix-
```

Such as in Ente's Auth:

```
Type Github AppImage Release
GithubProjectUrl https://github.com/ente-io/ente
EbuildName ente-auth-appimage
Description Ente's 2FA solution
Homepage https://ente.io/blog/auth/
License GNU Affero General Public License v3.0
Workaround Semantic Version Prerelease Hack 1
Workaround Tag Prefix => auth-
ProgramName ente_auth
DesktopFile ente_auth.desktop
Icons hicolor-apps root
Dependencies sys-libs/glibc sys-libs/zlib
Binary amd64=>ente-${TAG}-x86_64.AppImage > ente_auth.AppImage
```

The flag for this is `-tag-prefix` used as such:

```bash
go run github.com/arran4/arrans_overlay_workflow_builder@latest config view github-release-appimage -github-url https://github.com/anyproto/anytype-ts -tag-prefix auth-
```

Due to assumption in the program you WILL have to modify the `EbuildName`, `Description`, `Homepage` and `Category` at minimum.

#### The application uses some other system for versioning

This is not really supported but you can manually specify the tag to base the configuration off with `-version-tag` this is used in cases such as: https://github.com/probonopd/go-appimage 
itself, as currently it uses a snapshot system where the snapshot tag is `continuous` which is hard to work with.

If it was working this is what it would look like. 
```
Type Github AppImage
GithubProjectUrl https://github.com/probonopd/go-appimage
EbuildName go-appimage
Description Go implementation of AppImage tools
License MIT License
Workaround Nightly Build in 'Continuous' With Build Number as version with offset '646'
ProgramName appimaged-838
DesktopFile appimaged.desktop
InstalledFilename appimaged-838.AppImage
ReleasesFilename amd64=>appimaged-838-x86_64.AppImage
ReleasesFilename arm=>appimaged-838-armhf.AppImage
ReleasesFilename arm64=>appimaged-838-aarch64.AppImage
ReleasesFilename x86=>appimaged-838-i686.AppImage
ProgramName appimagetool-838
DesktopFile appimagetool.desktop
InstalledFilename appimagetool-838.AppImage
ReleasesFilename amd64=>appimagetool-838-x86_64.AppImage
ReleasesFilename arm=>appimagetool-838-armhf.AppImage
ReleasesFilename arm64=>appimagetool-838-aarch64.AppImage
ReleasesFilename x86=>appimagetool-838-i686.AppImage
ProgramName mkappimage-838
DesktopFile mkappimage.desktop
InstalledFilename mkappimage-838.AppImage
ReleasesFilename amd64=>mkappimage-838-x86_64.AppImage
ReleasesFilename arm=>mkappimage-838-armhf.AppImage
ReleasesFilename arm64=>mkappimage-838-aarch64.AppImage
ReleasesFilename x86=>mkappimage-838-i686.AppImage
```

Please note: `838` should be the `${TAG}` and this removed from the program name. `'646'` is specified as though we could
grab the current build number, which we don't. This will remain unsupported for the mean time.

# Notes

* The program has been extended without being refactored beyond its original purpose, I am keen to get someone who has a better design to weigh in, create a PR, or a discussion
* this tool is for VERY specific use cases. You will have to be prepared to modify it for yours if not included
* This program is provided under the "good enough for my itch" philosophy. You're welcome to fork, create pull requests and extend as needed.
* I will be concerned mostly with the apps of my interest, the list can be found here: https://github.com/arran4/arrans_overlay/blob/main/current.config
* The entire `main.go` is to completely rebuilt with generated code. But until then do what is necessary but in a way which is compatible with that idea
* I am considering generating more files such as the metadata.xml file too
## Custom Web Extractors (Web AppImage / Web Binary)

For non-GitHub releases, the generator supports the `Web AppImage` and `Web Binary` types. By default, these rely on HTML scraping or static URLs, but can be highly customized to extract dynamic versions and downloads from index pages, JSON APIs, or RSS feeds.

### Pipeline Directives

Instead of using Bash-dependent tools, you can use the built-in python extraction pipeline. You define pipelines in your configuration for version parsing and download resolution.

* `VersionPipeline` (Web Binary only) - A chained command string used to extract all release versions from the web. Web AppImage derives versions dynamically via AppImage artifact names or `CustomVersionSource`.
* `DownloadPipeline` - A chained command string used to extract the specific binary download URL for a given tag.
* `Download Redirect` (AppImages only) - Resolves AppImage URLs by following `HTTP 302` redirects natively, bypassing HTML scraping.
* `DownloadRegex` (Legacy fallback) - Equivalent to `get(URL) | html_links | regex(PATTERN) | last`.
* `DownloadXPath` (Legacy fallback) - Not recommended, use `VersionPipeline` and `DownloadPipeline` instead.

### Pipeline Syntax

The extraction pipeline supports piping commands (`|`) to incrementally parse data (like jq or sed, but using python standard libraries).

Available commands:
* `get(url)` - Fetches data from a URL using `urllib`. Note: URL should be plain text, variables like `${TAG}` are injected.
* `rss` or `atom` - Parses XML and returns a list of items/entries.
* `json(path.to.key)` - Parses JSON data and navigates down to the specified key.
* `html_links` - Extracts `href` attributes from HTML `<a>` tags and automatically resolves them against the fetching URL using `urljoin`.
* `regex(pattern)` - Applies a regex pattern to extract a matching group. If applied to a list, it filters the list.
* `link` - Extracts the `<link>` target (from RSS/Atom).
* `url.basename` - Extracts the file path basename from a URL string.
* `replace('search', 'replace')` - Simple string replacement using `ast.literal_eval` for parsing tuple arguments.
* `xml` - Parses XML inputs natively for xpath extraction.
* `xpath(query)` - Executes standard ElementTree xpath subset queries on parsed XML.
* `first` / `last` - Grabs the first or last element of a list. When an ambiguous count matches, exactly `1` element is selected depending on orientation.
* `exactly_one` / `single` - Selects exactly one element. Throws a clear fatal error if ambiguous (multiple matches) or missing (zero matches) are found, enforcing a strict cardinality constraint instead of selecting an arbitrary element.

### Pipeline Substitutions
The pipeline supports native templating substitutions during workflow execution for precise resource fetching. Note that substitutions are heavily restricted depending on configuration type to enforce correct lifecycle resolution:
* `${VERSION}`: Supported unconditionally in `Web Binary` to access the current mapped iteration version. In `Web AppImage`, it is **only** supported if `CustomVersionSource` is explicitly specified.
* `${TAG}`: Supported natively in `Web Binary` iteration loops. **Unsupported** in `Web AppImage` pipeline generation.
* `${RELEASE_FILENAME}`: Replaced with the evaluated architecture-specific resource filename mapping within `ExternalResources`. **Unsupported** in `Web AppImage` generation.

### Example: RSS Feed Extraction

For a project updating its versions via an RSS feed, you can easily extract the version by chaining `get`, `rss`, `first` and `regex`.

```
Type Web Binary
EbuildName example-bin
Category app-misc
Description Example using Web Binary and RSS extraction
Homepage https://example.com
License MIT
DownloadBaseUrl https://example.com/downloads/example-${VERSION}.tar.gz
VersionPipeline get(https://example.com/feed.xml) | rss | first | link | url.basename | regex(v(.*))
ProgramName example
Binary amd64=>example-${VERSION}.tar.gz > example > example
```

### Example: Strict Ordinary-HTTP HTML Extraction

For a static site where you are extracting versions from the index path strings, it is highly recommended to use `exactly_one` to immediately catch regressions instead of quietly returning arbitrary components from upstream HTML changes. If there are no matches, it will fail gracefully with `exactly_one/single expected 1 item, got 0`. If there are multiple releases published simultaneously, it will fail with `exactly_one/single expected 1 item, got X`.

```
Type Web Binary
EbuildName which-browser-bin
Category www-client
Description Example which_browser implementation
Homepage https://which-browser.site
License MIT
DownloadBaseUrl https://which-browser.site/downloads/v${VERSION}/
VersionPipeline get(https://which-browser.site/downloads/) | html_links | regex(which_browser-([^/]+)-linux[.]deb$) | exactly_one
DownloadPipeline get(https://which-browser.site/downloads/) | html_links | regex(.*/downloads/v[^/]+/which_browser-[^/]+-linux[.]deb$) | exactly_one
Workaround Version Replacement => s/\+/_p/g
ProgramName which-browser
Binary amd64=>which_browser-${TAG}-linux.deb > which_browser > which-browser
```

## Testing

This repository includes a deterministic, hermetic smoke test suite in `smoke_test.go`. The test harness renders the actual workflow templates, parses the yaml, substitutes github environment bindings, and executes the generated bash scripts natively within a stubbed shell context (`$PATH` is overridden). This proves that the templated paths function accurately from ebuild synthesis up through metadata and commit generation. When adding new template workflows or complicated edge conditions, consider adding a new scenario block to the smoke harness.

Batch workflow output safety and failure recovery are documented in
[Batch workflow publication](doc/batch-publication.md).

### Workflow size budgets

The generator validates the complete rendered batch before writing any workflow file. The internal limits leave headroom below GitHub Actions' documented 21,000-character `run` and 500 KB workflow limits:

| Metric | Advisory warning | Hard limit |
| --- | ---: | ---: |
| Decoded `run` scalar (Unicode characters, CRLF allowance) | 16,000 | 18,000 |
| Serialized UTF-8 workflow (bytes) | 250,000 | 400,000 |

The YAML parser decodes quoted, folded and literal scalars; each LF in the decoded command is conservatively counted as CRLF (existing CRLF pairs are counted once). Runtime `${{ ... }}` expressions are counted as emitted, because their final values are not known at generation time. File length is the actual serialized byte count. The limits are inclusive: exceeding an advisory threshold warns, exceeding a hard limit rejects the entire batch. Diagnostics identify the workflow, source configuration/package, job and step. Reduce or split oversized commands rather than overriding the budget. Legacy combinations such as asset size checks with many binary variants or custom downloads may exceed the budget even when the standard native install fits; use the reported job and step to identify the necessary split. Batch generation reports the five largest runs and workflow files; the pinned downstream CI validates these alongside its existing deterministic generation, actionlint and shell checks.

## Global Flags

*   `--gentoo-authors` / `--generated-ebuild-gentoo-authors`: Emit Gentoo Authors copyright header instead of generic SPDX MIT (default `false`).
*   `--source-license` / `--generated-ebuild-source-license`: Source-level license to emit in headers (e.g., `MIT`) (default `""`).

## Configuration directives

*   `GentooAuthors <boolean>` / `GeneratedEbuildGentooAuthors <boolean>`: Toggles the generated source header copyright attribution for a single package.
    *   If unset, inherits the global `--gentoo-authors` default.
    *   If explicitly `true`, generates Gentoo copyright + GPL-2 distribution line.
    *   If explicitly `false`, generates an SPDX-License-Identifier string without Gentoo attribution.
*   `SourceLicense <string>` / `GeneratedEbuildSourceLicense <string>`: Explicit license string for the source header (e.g., `Apache-2.0`).
    *   If `GentooAuthors` is off and this is unset, defaults to `MIT`.
    *   Overrides the `GPL-2` distribution line if `GentooAuthors` is on but an explicit source license is set.

## Contributing and engineering guidance

Before changing public behaviour, tests, parsers or generation rules, see [repository-specific agent/contributor guidance](AGENTS.md). The applicable rationale is collected in [Suggested Coding Standards](https://arran4.github.io/blog/post/2026/055-suggested-coding-standards-for-repositories-and-agents/); this is selective guidance, not a blanket rewrite policy. The [standards adoption issue](https://github.com/arran4/arrans_overlay_workflow_builder/issues/177) tracks the required implementation/test audit separately from documentation.

### Real-g2 integration boundary

CI resolves the latest published G2 release once, installs that release, and
verifies the executable's embedded Go module version and linker version stamp
against the resolved tag before running `TestRealG2_*`. This catches downstream
regressions with new G2 releases without requiring a Builder version bump.
A missing dependency fails CI; a missing local executable explicitly skips the
integration tests. Local testing accepts any stable version-stamped G2 release;
set `G2_EXPECTED_VERSION` to require a specific tag. Development builds,
module replacements and mismatched version stamps fail. The official release
may include `+dirty` in its module version. Install the released executable
rather than substituting a mock.

These tests execute generated updater scripts against controlled HTTP assets,
then run real g2 cache generation and lint. Their disposable overlay contains
synthetic license files and minimal eclass stubs. They establish generated
metadata/parser compatibility, **not** real Gentoo license compliance, full eclass
compatibility, Portage metadata evaluation, or fetch/build/install validation.
Package-license normalization remains #173; ebuild/Manifest publication remains
#155. The MIT/SPDX source-header policy is preserved. PG0802 (the generated
provenance comment's width) is explicitly disabled in these fixture lint runs;
other source-width assertions require list expressions to wrap at token boundaries
and allow only isolated indivisible tokens or complete long scalar descriptions
to exceed the advisory 80 columns. A generated metadata field is assigned once:
short fields use ordinary quoted assignments, long list expressions use a
tab-indented multiline quoted value. Scalar bytes and whitespace-delimited
list tokens retain their existing meaning; approved ebuild expansions remain
intact. Tests compare actual Bash values, G2 cache and Manifest DIST names.

### Generated ebuild provenance

Every generated ebuild keeps its source licensing header and records three
separate identities: the workflow builder's repository, version and immutable
generator commit; the upstream repository and selected release tag (for web
inputs, the configured public origin and discovered release/version); and the
overlay repository, workflow commit and workflow path that produced the candidate.
The generator commit is taken from the released binary's build stamp, or a clean
Go VCS build when available. Library callers may pass `OptGeneratorCommit`.
An unavailable revision is explicitly `unknown`, not the overlay's commit.
No job timestamp, resolved temporary/signed URL, query string or credentials
are included in this provenance header. A web origin is not a claim about
upstream source ownership or the exact downloaded asset; the ebuild's
`SRC_URI` and Manifest establish the actual artifact identity.

### Metadata cache generation and master repository context

Generated updater workflows include a `Generate md5-cache` step before `Lint output`.
Metadata cache generation complies with PMS Chapter 14 and `g2` authoritative reconciliation:

* **Ordinary binary packages** (which do not inherit external eclasses) authoritatively generate
  and verify `metadata/md5-cache` directly on standard CI runners without requiring master repositories
  or Portage.
* **Multi-master repositories** (e.g., `masters = gentoo guru hyproverlay` in `metadata/layout.conf`)
  are parsed and resolved against available local paths:
  * Environment mappings via `G2_MASTER_REPOS` (comma-separated `name=path` pairs).
  * Portage configuration via `PORTAGE_REPOS_CONF` or `/etc/portage/repos.conf`.
  * Standard repository directories in `/var/db/repos/<name>`, `${G2_MASTER_REPO_DIR}/<name>`,
    `../<name>`, or `${RUNNER_TEMP}/repos/<name>`.
* **Missing master repositories and Portage evaluation in CI**:
  * When an ebuild inherits external eclasses (e.g., AppImages with desktop files inheriting `xdg-utils`)
    and the runner lacks master repository trees, cache generation is skipped with an explicit notice
    per G2's CI policy (`Authoritative md5-cache generation requires unavailable master repository context (...)`).
    No partial, unverified, or fabricated cache files are staged or committed.
  * When master repositories are provided but an eclass contains PMS control flow requiring dynamic
    Portage evaluation (such as `case ${EAPI} in` in `xdg-utils.eclass`), the step detects whether
    `portageq` is available. If unavailable, it skips cache generation with an explicit notice rather
    than producing non-authoritative metadata.
  * Genuine ebuild defects, Manifest mismatches, or missing dependencies still fail closed under
    `g2 lint -fail-severity error` and prevent publication.

### Transactional GitHub binary candidates

Normal GitHub binary release workflows for an existing overlay use the released
G2 installer (v0.0.115 or newer). Each candidate is staged outside its package
directory with the actual ebuild filename, then installed by
`g2 ebuild install --mode apply`. G2 resolves the rendered `SRC_URI`, selects
the revision, verifies the package and reconciles its Manifest together.
An unchanged candidate emits no release tag; an unavailable artifact with a
clean failure leaves the existing package intact. Unstructured failures or
partial writes stop publication. Final package deduplication, native cache
generation, lint and the existing prepared-checkout Git publication remain
separate steps.

Custom download/build commands, overlay initialization and the asset-size
revision replacement workaround retain their existing paths until their
distinct semantics can be migrated without changing behavior.

### Ebuild deduplication and Manifest consistency lifecycle

Generated updater workflows include an `Ebuild deduplicate` step before `Generate md5-cache` and `Lint output`.
Package deduplication and Manifest reconciliation maintain transactional consistency:

* **Transactional snapshot**: Before invoking deduplication, the workflow snapshots the package directory
  and matching `metadata/md5-cache` / `metadata/cache` entries to an isolated temporary backup directory.
* **Authoritative deduplication**: For packages where all referenced distfiles can be evaluated authoritatively
  (such as binary packages with static `SRC_URI`), `g2 ebuild deduplicate` removes superseded ebuilds, their
  obsolete cache entries, and prunes obsolete distfiles from `Manifest`.
* **Uncertain sources**: G2 defers the whole package when retained ebuild source
  lists cannot be evaluated authoritatively (for example, inherited eclasses
  without the required Portage/master context). Existing ebuilds, cache entries
  and Manifest records remain unchanged so the package can be retried later.
* **Fail-closed error handling**: If `g2 ebuild deduplicate` or `g2 manifest verify` fails (exits non-zero),
  both the package directory and cache entries are restored from the snapshot before failing closed, ensuring
  that no partially deleted or inconsistent package state is committed.

