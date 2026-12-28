# Prepared package publication

The five generated workflows capture the checkout's exact branch and HEAD
before their candidate loop. After the existing deduplication, cache generation
and package lint, they call one shared `g2 package publish` step. This requires
G2 v0.0.116 or newer. The installer remains a separate operation; no change to
recipe retention, Manifest generation or cache generation is implied.

Publication validates the whole dirty worktree before staging. The prepared
package's changes (including tracked deletions and its exact recipe-associated
cache entries) are published together. Cache scope is determined by G2, not a
shell wildcard or the cache-generation feature. No unrelated repository changes
or cache deletions for retained recipes are accepted. Overlay-initialization
changes outside the package must be handled separately, not silently committed.
No-op is successful; errors fail the workflow rather than being swallowed.

## Transport and retry

Native Git is the default: it uses the checkout's configured Git credentials
and the same package guard as Go Git. For a GitHub workflow using Go Git instead:

```
Feature Publication Git Backend => go-git
```

Only the final publication step supplies the existing GitHub token via an
environment variable. No token is put on the command line. G2 uses its scoped
HTTPS transport without changing the checkout's configured remote.

Strict publication is the default; any changed remote base fails. To
explicitly allow at most two independent fast-forward replay attempts:

```
Feature Publication Retry Nonoverlap
```

Use `=> false` or omit that feature for strict behavior. The replay is performed
in disposable checkouts; neither the source checkout nor existing remote
history is rewritten. A changed package, cache scope, branch deletion, rewind,
unexpected local HEAD, or rejected push fails closed.

CI runs the real released G2 on isolated bare repositories, including the nine
original publication guard scenarios. Ordinary unit tests cover the generated
configuration and complete workflow fixtures.
