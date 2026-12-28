# Package publication

Generated update workflows publish the prepared package in one commit after
package generation, Manifest reconciliation, cache generation and lint. They
require G2 v0.0.116 or later. The default configuration uses native Git and
requires no additional settings.

## Configuration

Add these optional directives to a package's configuration alongside its
other `Feature` directives:

| Directive | Values | Default |
| --- | --- | --- |
| `Feature Publication Git Backend => git` | `git`, `go-git` | `git` |
| `Feature Publication Retry Nonoverlap` | `true`, `false` (no value means `true`) | `false` |

Use `git` for the checkout's configured Git credentials. Use `go-git` to
publish through G2's Go Git HTTPS transport with the workflow's GitHub token.
Both modes validate and publish the same package changes.

By default, an update fails if the remote branch changes after checkout.
Enable non-overlapping retry if independent package updates commonly run
concurrently. Up to two retries are allowed when the remote changes do not
touch the package or its cache entries. Conflicting changes and remote history
rewrites are rejected.

## What gets published

A package update includes its recipe directory and associated metadata cache
entries, including authorized deletions. Unrelated changes and cache deletions
for retained recipes are rejected. An unchanged package produces no commit.

If a workflow reports unrelated changes from overlay initialization, configure
the overlay first and rerun the updater. If publication fails due to a changed
base, rerun against the new checkout after reviewing any conflicting package
changes. Neither mode rewrites existing remote history.
