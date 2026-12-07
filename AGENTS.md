# Core and plugin boundary

`udb-plugin-library` owns the public API shared by Core and plugins. Define all plugin-facing interfaces, optional capabilities, factory signatures, events, callbacks, and reusable rendering helpers there. Core owns runtime wiring, configuration, scheduling, and display policy. Keep importable Core implementation packages under `internal/`.

Plugins must never import or depend on `udb-core`, directly or transitively. The plugin library must also be independent of Core. Core links concrete plugins only through blank imports in `plugin_imports.go` and uses their library interfaces at runtime.

For a contract change, implement it in the sibling plugin library and use `go.work` for coordinated development. Verify that a standalone plugin module can use the contract with only the library as its UDB dependency. Land the Core change with a published library version that contains the contract, pin that version in `go.mod`, and verify it with `GOWORK=off make test`.

# Plugin imports

Keep the default plugin set lightweight: `plugin_imports.go` contains only the blank imports for `github.com/benwiebe/udb-plugin-samples` and `github.com/benwiebe/udb-plugin-temporal` as a starting point. Users can add other plugins to their own builds. Do not commit additional default plugin imports, such as the hockey plugin, without explicit user approval for those specific additions.

Temporary local edits to `plugin_imports.go` are allowed for testing. Before committing, check the staged diff and exclude this file unless the user has explicitly approved committing those specific changes.

# Build and test

Use `go.work` for development across sibling repositories. The default plugins must resolve from published versions pinned in `go.mod`. Run `GOWORK=off make test` when changing plugin imports or Go module dependencies to verify that a standalone checkout builds and passes the tests.

Use `make build` without `PLUGINS` for ordinary builds. Setting `PLUGINS` regenerates `plugin_imports.go` and runs `go get`, which can change `go.mod` and `go.sum`. Check the staged diff for unintended build changes and keep local configs, backups, and scratch plans out of commits.

# Configuration and plugin contracts

When changing a JSON config field or public plugin interface, update the affected examples and docs in the same change. Check config fields against the JSON tags in `internal/config` and plugin contracts against the version of `udb-plugin-library` pinned in `go.mod`.

# Project guidance

Preserve existing uncommitted changes and local configuration. `config.json` and `go.work` are local, ignored files; sibling plugin repositories may also contain independent work.

Run tests appropriate to the change, starting with affected packages. Use `make test` for the full suite. On Linux, that target runs the LED matrix library setup; hardware-specific builds require the native C library.

For scheduler changes, cover relevant timing boundaries, cancellation, and display or datasource lifecycle behavior. Prefer controllable clocks or synchronization where practical over long sleeps in tests. The HTTP and stub displays allow local preview without a physical panel; report hardware-specific behavior that could not be verified.

The main code lives in `internal/config`, `internal/plugins`, `internal/scheduler`, and `internal/display`. See `docs/ARCHITECTURE.md`, `docs/PLUGIN_AUTHORING.md`, and `docs/SETUP.md` for architecture, plugin, and hardware context; verify details against the code when relevant.

# Agent entry points

Keep shared project instructions in this file. Junie reads the root `AGENTS.md` unless a higher-priority guidelines file or custom path is configured. Claude Code v2.1.277 and later can read it directly; `CLAUDE.md` imports it for compatibility with older versions. `.github/copilot-instructions.md` tells Copilot to read it for modes that do not load `AGENTS.md` directly; this pointer is not an automatic import.
