# Plugin imports

The default `plugin_imports.go` contains only the blank imports for `github.com/benwiebe/udb-plugin-samples` and `github.com/benwiebe/udb-plugin-temporal`.

Temporary local edits to `plugin_imports.go` are allowed for testing. Before committing, check the staged diff and exclude this file unless the user has explicitly approved committing those specific changes.

# Build and test

Use `go.work` for development across sibling repositories. The default plugins must resolve from published versions pinned in `go.mod`. Run `GOWORK=off make test` when changing plugin imports or Go module dependencies to verify that a standalone checkout builds and passes the tests.

Use `make build` without `PLUGINS` for ordinary builds. Setting `PLUGINS` regenerates `plugin_imports.go` and runs `go get`, which can change `go.mod` and `go.sum`. Check the staged diff for unintended build changes and keep local configs, backups, and scratch plans out of commits.

# Configuration and plugin contracts

When changing a JSON config field or public plugin interface, update the affected examples and docs in the same change. Check config fields against the JSON tags in `internal/config` and plugin contracts against the version of `udb-plugin-library` pinned in `go.mod`.
