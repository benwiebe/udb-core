# Core and plugin boundary

`udb-plugin-library` owns the public API shared by Core and plugins. Define all plugin-facing interfaces, optional capabilities, factory signatures, events, callbacks, and reusable rendering helpers there. Core owns runtime wiring, configuration, scheduling, and display policy. Keep importable Core implementation packages under `internal/`.

Plugins must never import or depend on `udb-core`, directly or transitively. The plugin library must also be independent of Core. Core links concrete plugins only through blank imports in `cmd/udb-core/plugin_imports.go` and uses their library interfaces at runtime.

For a contract change, implement it in the sibling plugin library and use `go.work` for coordinated development. Verify that a standalone plugin module can use the contract with only the library as its UDB dependency. Land the Core change with a published library version that contains the contract, pin that version in `go.mod`, and verify it with `GOWORK=off make test`.

# Plugin imports

Keep the default plugin set lightweight: `plugin_imports.go` contains only the blank imports for `github.com/benwiebe/udb-plugin-samples` and `github.com/benwiebe/udb-plugin-temporal/v2` as a starting point. Users can add other plugins to their own builds. Do not commit additional default plugin imports, such as the hockey plugin, without explicit user approval for those specific additions.

Temporary local edits to `plugin_imports.go` are allowed for testing. Before committing, verify that only the approved default plugin set is staged. A file move does not authorize staging local plugin additions.

# Application and companion executables

Core is UDB's primary orchestrator. It owns application startup, configuration, plugins, datasources, boards, scheduling, rendering policy, and management interfaces. Use internal packages to organize those responsibilities. Add a companion executable only when a concrete requirement for separate permissions, lifecycle, or fault isolation cannot be handled cleanly inside Core. Document that requirement and give the companion a narrow interface. Keep executables that share a private protocol in this repository and build and ship matching versions together.

Core selects and controls the display session. `udb-display` hosts all display backends, including HTTP preview and stub. Add display protocols to its registry. The worker owns device or transport setup and cleanup. Core owns when and what to show. The display protocol is internal to UDB.

Run Core under its intended non-root account before its Go package initializers run. Display setup must leave Core's credentials and config access independent of the selected backend. Core starts ordinary display workers itself. A plugin-free Linux bootstrap can authorize one startup of the fixed display executable on Core's behalf when the backend needs elevated hardware setup. The worker drops its startup privileges before accepting frames, and the bootstrap drops its own privileges after startup. Keep account and device permission handling out of the application and scheduler.

# Build and test

Use `go.work` for development across sibling repositories. The default plugins must resolve from published versions pinned in `go.mod`. Run `GOWORK=off make test` when changing plugin imports or Go module dependencies to verify that a standalone checkout builds and passes the tests.

Use `make build` without `PLUGINS` for ordinary builds. Setting `PLUGINS` regenerates `plugin_imports.go` and runs `go get`, which can change `go.mod` and `go.sum`. Check the staged diff for unintended build changes and keep local configs, backups, and scratch plans out of commits.

Use `make package`, `make package-pi`, or `make package-pi-zero` for transferable bundles. Include companion executables and example configuration. Keep local configuration, credentials, and backup files out of archives.

# Configuration and plugin contracts

When changing a JSON config field or public plugin interface, update the affected examples and docs in the same change. Check config fields against the JSON tags in `internal/config` and plugin contracts against the version of `udb-plugin-library` pinned in `go.mod`.

# Project guidance

Preserve existing uncommitted changes and local configuration. `config.json` and `go.work` are local, ignored files; sibling plugin repositories may also contain independent work.

Run tests appropriate to the change, starting with affected packages. Use `make test` for the full suite. On Linux, that target runs the LED matrix library setup; hardware-specific builds require the native C library.

For scheduler changes, cover relevant timing boundaries, cancellation, and display or datasource lifecycle behavior. Prefer controllable clocks or synchronization where practical over long sleeps in tests. The HTTP and stub displays allow local preview without a physical panel; report hardware-specific behavior that could not be verified.

The main code lives in `internal/config`, `internal/plugins`, `internal/scheduler`, and `internal/display`. See `docs/ARCHITECTURE.md`, `docs/PLUGIN_AUTHORING.md`, and `docs/SETUP.md` for architecture, plugin, and hardware context; verify details against the code when relevant.

# Agent entry points

Keep shared project instructions in this file. Junie reads the root `AGENTS.md` unless a higher-priority guidelines file or custom path is configured. Claude Code v2.1.277 and later can read it directly; `CLAUDE.md` imports it for compatibility with older versions. `.github/copilot-instructions.md` tells Copilot to read it for modes that do not load `AGENTS.md` directly; this pointer is not an automatic import.

# Management UI design

Start with a scannable overview that shows identity, meaningful status, and distinguishing values. Reveal detailed editing fields on demand. Organize by task: use focused views for named objects and sub-navigation for distinct peer categories, but avoid unnecessary navigation for simple forms.

For substantial editable lists, default existing entries to collapsed, open new entries for editing, and provide expand-all and collapse-all controls. Keep applicable reorder and remove actions available when collapsed, and explain disabled actions and dependencies in the visible summary. Short lists with only a few fields may be clearer without disclosure.

Preserve drafts across internal navigation, clearly show save scope and status, and warn before discarding edits. Surface errors and dependencies where users can find them, and reveal the affected fields when validation fails. Support keyboard and assistive technology with labeled controls, exposed disclosure state, sensible focus, and actions that do not depend on hover.
