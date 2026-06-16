# Static Plugin Migration Plan

## Context

Go's `plugin` package (dynamic `.so` loading) is too fragile for UDB: plugins must be compiled with the exact same Go version and toolchain as the host, Linux-only, and the builds are already coupled. This plan migrates UDB to statically-linked plugins compiled into a single binary.

**Do not commit this file.**

---

## Core Principle

Single statically-linked binary, config-driven. Plugins are compiled-in Go packages that call `udb_plugin_library.Register()` from their `init()` function. Core does blank imports to trigger registration. All ABI mismatch problems disappear.

---

## Repos Involved

| Repo | Local path |
|------|------------|
| `udb-core` | `/Users/bwiebe/Documents/Git/udb-core` |
| `udb-plugin-library` | `/Users/bwiebe/Documents/Git/udb-plugin-library` |
| `udb-plugin-samples` | `/Users/bwiebe/Documents/Git/udb-plugin-samples` |

---

## Step 1 — `udb-plugin-library`: Add Registry

**New file: `registry.go`**

```go
package udb_plugin_library

var registry []UdbPlugin

// Register adds a plugin to the global registry. Call from init().
func Register(p UdbPlugin) {
	registry = append(registry, p)
}

// Registered returns all registered plugins. Called by udb-core at startup.
func Registered() []UdbPlugin {
	out := make([]UdbPlugin, len(registry))
	copy(out, registry)
	return out
}
```

No mutex needed — `init()` functions run sequentially in Go.

---

## Step 2 — `udb-plugin-samples`: Refactor to Library

### 2a. Fix module name

**`go.mod`** — change:
```
module github.com/benwiebe/udb-core
```
to:
```
module github.com/benwiebe/udb-plugin-samples
```

### 2b. Refactor `udb_sample_plugin.go`

- Change `package main` → `package udb_plugin_samples`
- Remove `var Plugin udb_plugin_library.UdbPlugin = &UdbSamplePlugin{}`
- Add `func init() { udb_plugin_library.Register(&UdbSamplePlugin{}) }`
- Fix self-imports:
  - `"github.com/benwiebe/udb-core/boards"` → `"github.com/benwiebe/udb-plugin-samples/boards"`
  - `"github.com/benwiebe/udb-core/datasources"` → `"github.com/benwiebe/udb-plugin-samples/datasources"`

Full file result:

```go
package udb_plugin_samples

import (
	udb_plugin_library "github.com/benwiebe/udb-plugin-library"
	"github.com/benwiebe/udb-plugin-library/types"

	"github.com/benwiebe/udb-plugin-samples/boards"
	"github.com/benwiebe/udb-plugin-samples/datasources"
)

func init() {
	udb_plugin_library.Register(&UdbSamplePlugin{})
}

type UdbSamplePlugin struct{}

func (p *UdbSamplePlugin) GetId() string                             { return "udb-plugin-samples" }
func (p *UdbSamplePlugin) GetName() string                           { return "UDB Sample Plugin" }
func (p *UdbSamplePlugin) GetPluginType() types.PluginType           { return types.PluginTypeCombined }
func (p *UdbSamplePlugin) Configure(config types.PluginConfig) error { return nil }

func (p *UdbSamplePlugin) GetBoardMap() map[string]types.Board[any] {
	return map[string]types.Board[any]{
		"single-colour":  boards.NewSingleColourBoard("single-colour"),
		"digital-clock":  boards.NewDigitalClockBoard("digital-clock"),
		"gradient":       boards.NewGradientBoard("gradient"),
		"rainbow":        boards.NewRainbowBoard("rainbow"),
		"sprite":         boards.NewSpriteBoard("sprite"),
		"gif":            boards.NewGifBoard("gif"),
		"scrolling-text": boards.NewScrollingTextBoard("scrolling-text"),
	}
}

func (p *UdbSamplePlugin) GetAllBoards() []types.Board[any] {
	m := p.GetBoardMap()
	result := make([]types.Board[any], 0, len(m))
	for _, b := range m {
		result = append(result, b)
	}
	return result
}

func (p *UdbSamplePlugin) GetDatasourceMap() map[string]types.Datasource[any] {
	return map[string]types.Datasource[any]{
		"current-time": &datasources.CurrentTimeDatasource{},
	}
}

func (p *UdbSamplePlugin) GetAllDatasources() []types.Datasource[any] {
	m := p.GetDatasourceMap()
	result := make([]types.Datasource[any], 0, len(m))
	for _, ds := range m {
		result = append(result, ds)
	}
	return result
}
```

### 2c. Update `go.work` in `udb-plugin-samples`

Change absolute path to relative:
```
go 1.26.1

use (
    .
    ../udb-plugin-library
)
```

---

## Step 3 — `udb-core`: Replace Plugin Loader

### 3a. Update `go.work`

```
go 1.26.1

use (
    .
    ../udb-plugin-library
    ../udb-plugin-samples
)
```

(Switch from absolute to relative paths, add samples.)

### 3b. Remove `path` from `PluginConfig`

**`internal/config/pluginsconfig.go`** — remove the `Path` field:

```go
package config

import plugintypes "github.com/benwiebe/udb-plugin-library/types"

type PluginsConfig = []PluginConfig

type PluginConfig struct {
	ID     string                   `json:"id"`
	Config plugintypes.PluginConfig `json:"config,omitempty"`
}
```

### 3c. Rewrite `internal/plugins/pluginloader.go`

Replace the entire file:

```go
package plugins

import (
	"log/slog"

	"github.com/benwiebe/udb-core/internal/config"
	udb_plugin_library "github.com/benwiebe/udb-plugin-library"
)

type PluginList = []*udb_plugin_library.UdbPlugin
type PluginMap = map[string]*udb_plugin_library.UdbPlugin
type PluginData struct {
	List PluginList
	ById PluginMap
}

// LoadPlugins wires registered plugins to their config blocks.
// All plugins registered via init() are available; the plugins config block
// provides credentials and settings for those that need it.
func LoadPlugins(pluginsConfig config.PluginsConfig) PluginData {
	configByID := make(map[string]config.PluginConfig, len(pluginsConfig))
	for _, pc := range pluginsConfig {
		configByID[pc.ID] = pc
	}

	registered := udb_plugin_library.Registered()
	pluginList := make(PluginList, 0, len(registered))
	pluginMap := make(PluginMap, len(registered))

	for _, plg := range registered {
		plg := plg // avoid loop variable capture
		id := plg.GetId()

		var cfg udb_plugin_library.PluginConfig // nil/zero — fine for plugins that need no config
		if pc, ok := configByID[id]; ok {
			cfg = pc.Config
		}

		if err := plg.Configure(cfg); err != nil {
			slog.Error("failed to configure plugin", "plugin", id, "err", err)
			continue
		}

		pluginList = append(pluginList, &plg)
		pluginMap[id] = &plg
		slog.Info("plugin registered", "plugin", id)
	}

	return PluginData{List: pluginList, ById: pluginMap}
}
```

Note: `udb_plugin_library.PluginConfig` is actually `types.PluginConfig` re-exported. Check the actual type used in `Configure()` — it is `types.PluginConfig` from `github.com/benwiebe/udb-plugin-library/types`. The import alias handles it. The zero value of `json.RawMessage` (which is what `PluginConfig` likely is) is `nil`, which is safe.

**Check `types/config.go`** to confirm the exact type of `PluginConfig` — it may be `json.RawMessage` or a struct. Adjust the zero value accordingly.

### 3d. New file: `plugin_imports.go`

```go
package main

// plugin_imports.go — add blank imports here to include plugins in the binary.
//
// udb-builder manages this file automatically when building a custom binary.
// To add plugins manually for local development or testing:
//
//	_ "github.com/benwiebe/udb-plugin-samples"
//
// Each import triggers the plugin's init() function, which calls
// udb_plugin_library.Register() to make it available at runtime.

import (
	_ "github.com/benwiebe/udb-plugin-samples"
)
```

### 3e. Disable CI workflows

**`.github/workflows/main.yaml`** — comment out or remove the `on:` triggers so it never fires:

```yaml
# Disabled: release build flow is being reworked for static plugin architecture.
# See docs/STATIC_PLUGIN_MIGRATION_PLAN.md
name: Build and Test Main UDB Go App

on:
  workflow_dispatch: # manual only until build flow is reworked
```

Remove `push` and `pull_request` triggers.

**`.github/workflows/release.yaml`** — similarly disable automatic triggers (it's already `workflow_dispatch` only, so just add a comment noting it's disabled until udb-builder exists):

```yaml
# Disabled: release binaries now require plugin selection at build time.
# Re-enable once udb-builder (separate repo) is operational.
name: Release for Raspberry Pi

on: {} # disabled
```

### 3f. Update `config.json.example`

Remove `path` from plugin entries. Example:

```json
{
  "plugins": [
    {
      "id": "udb-plugin-samples"
    }
  ],
  ...
}
```

---

## Step 4 — Update Docs

### 4a. `docs/ARCHITECTURE.md`

Replace the "Plugin Loading" section. Key changes:
- Remove `.so` / `plugin.Open()` references
- Describe registry pattern: `init()` → `Register()` → `Registered()`
- Explain `plugin_imports.go` as the blank-import file
- Update the design decisions section: remove `.so` rationale, add static linking rationale
- Add udb-builder note under distribution

### 4b. `docs/PLUGIN_AUTHORING.md`

Complete rewrite. Key changes:
- Remove all `package main`, `var Plugin`, `buildmode=plugin`, `.so`, Linux-only references
- New entry point: `package <yourplugin>`, `func init()`, `udb_plugin_library.Register()`
- No build step section — plugin authors publish a Go package; udb-builder compiles it in
- Update config wiring: remove `path` from plugin config example
- Update checklist

### 4c. `docs/ROADMAP.md`

- Add **udb-builder** section (new CLI tool, separate repo, Zig for CGO cross-compile, downloads toolchain, user picks plugins + target hardware, outputs binary)
- Add **Web management UI** section (binary upload, atomic swap, systemd restart — planned post-stability)
- Remove or update "Plugin hot-reload" (no longer meaningful with static linking — replace with "binary swap via web UI")
- Remove "Plugin sandboxing" and "Plugin versioning" (no longer relevant)

---

## Verification Steps

After all changes:

```bash
# From udb-core (go.work provides udb-plugin-library and udb-plugin-samples)
go build ./...
go test ./...

# Should see at startup:
# plugin registered    plugin=udb-plugin-samples
# plugins loaded
```

Run with the sample plugin wired in config.json and verify boards initialize.

---

## What This Does NOT Change

- `Board[T]` and `Datasource[T]` interfaces — unchanged
- `boards.go` and `datasources.go` — unchanged (work against same `PluginData` type)
- `scheduler.go` — unchanged
- `display/` — unchanged
- Config schema for `boards` and `datasources` — unchanged
- `GetId()`, `GetName()`, `GetPluginType()`, `Configure()` on `UdbPlugin` — unchanged

---

## Future Work (Out of Scope)

- **udb-builder** (separate repo): CLI tool that generates `plugin_imports.go` with chosen plugins, downloads Go toolchain + Zig for CGO cross-compile, builds binary for target Pi hardware
- **Web management UI**: binary upload endpoint, atomic `os.Rename` swap, `systemctl restart udb`, config hot-reload
- **GitHub Actions rework**: once udb-builder exists, CI can use it; official plugin set TBD
- **Official plugin repos**: `udb-plugin-nhl`, etc. — deferred until architecture is stable
