# UDB Architecture

## Overview

UDB is structured around three concerns: **configuration**, **plugins** (boards + datasources), and **display**. The core runtime wires them together and drives a display loop.

```
config.json
    │
    ▼
ConfigLoader ──► RootConfig
                     │
          ┌──────────┼──────────┐
          ▼          ▼          ▼
    DisplayConfig  PluginsConfig  BoardsConfig / DatasourcesConfig
          │          │                    │
          ▼          ▼                    ▼
      Display    LoadPlugins()     LoadDatasources()
      (hub75 /   (registry)   └──► StartDatasources()
       http /                 └──► LoadBoards()
       stub)                  └──► WireDatasources()
          │                   └──► InitBoards()
          │                            │
          └────────────────────────────┘
                        │
                        ▼
                  Scheduler.Run()
                  (round-robin loop)
```

## Components

### Config

`internal/config` parses `config.json` into a `RootConfig` struct. The config file is the single source of truth. Core watches its parent directory so it can reopen the file after an editor replaces it. Core compiles accepted scheduling edits against the existing board instances and a snapshot of datasource field catalogs. A candidate that changes startup settings stays pending for restart.

### Plugin System

UDB uses a **statically-linked plugin model**. Plugins are normal Go packages compiled into the binary at build time. There are no `.so` files, no runtime dynamic loading, and no ABI compatibility requirements.

Core and plugins both depend on `udb-plugin-library`. The library owns the registry, interfaces, optional capabilities, and shared rendering helpers. Plugins and the library must never depend on Core. Core links concrete plugins through the blank imports in `cmd/udb-core/plugin_imports.go`.

#### How plugins register

Plugins call `udb_plugin_library.Register()` from their `init()` function:

```go
// In the plugin package
func init() {
    udb_plugin_library.Register(&MyPlugin{})
}
```

The default binary includes Samples and Temporal via blank imports in `plugin_imports.go`:

```go
import (
    _ "github.com/benwiebe/udb-plugin-samples"
    _ "github.com/benwiebe/udb-plugin-temporal"
)
```

A blank import triggers the package's `init()`, which calls `Register()`. By the time `main()` runs, the registry contains all included plugins.

#### How the core loads them

Core selects the registered plugins named by `plugin` fields in `datasources`, `boards`, or `alert_boards` and passes them to `LoadPlugins()`. The loader calls `Configure()` once for each selected plugin with the settings matched by `GetId()`, or with `nil` if no settings are supplied. It builds the `PluginData` map before Core creates datasource, board, or alert board instances.

The `plugins` config block supplies credentials and settings. A referenced plugin without settings can omit its entry. Core skips `Configure()` for unreferenced plugins even if they have a settings entry.

#### Distribution and custom builds

The [package targets](SETUP.md#transfer-a-build) produce matched executable bundles for transfer to a Pi. Build with the defaults or provide `PLUGINS` to choose which plugins go into Core. See [ROADMAP.md](ROADMAP.md) for the planned standalone udb-builder workflow.

Setting `PLUGINS` invokes `scripts/build-with-plugins.sh`, which runs `go get` for the listed modules and regenerates `cmd/udb-core/plugin_imports.go`. Developers can also edit the file manually; builds without `PLUGINS` use its existing imports.

### Datasource Initialization

`LoadDatasources()` walks the `datasources` config block, looks up the corresponding plugin by ID from the `PluginData` map, retrieves the named datasource instance, and returns a map keyed by the user-defined datasource `id`. These IDs are how boards reference their data source in config.

### Board Setup and Wiring

`LoadBoards()` retrieves board instances from their respective plugins. `WireDatasources()` then attaches a datasource to each board using one of two strategies:

1. **Explicit**: the board config specifies a `datasource` ID — the previously-loaded datasource with that ID is used directly.
2. **Auto-match**: if no datasource ID is given, the core compares `board.GetDatasourceType()` against `datasource.GetType()` across all loaded datasources and picks the one that matches. A warning is logged if zero or multiple matches are found.

`StartDatasources()` calls `datasource.Start(ctx)` on each loaded datasource before wiring. Datasources that return an error from `Start()` are removed from the map so they cannot be wired to boards.

`InitBoards()` calls `board.Init(config, datasource, dimensions)` on each board, passing the display dimensions alongside the config and datasource. Boards receive dimensions here so they can pre-compute layout (font sizes, image buffers, etc.) once at startup rather than on every render call. Boards that fail to initialize are dropped with a warning.

### Scheduler

`internal/scheduler/scheduler.go` cycles through the active playlist or the initialized boards in fallback order.

| Board Type | Render Strategy |
|------------|----------------|
| **Static** | `Render()` called once; result held on display for `durationSeconds` |
| **Animated** | `Render()` returns a full `[]AnimationFrame`; frames are cycled in order until duration elapses, or played once if `durationSeconds` is 0 |
| **Dynamic** | `Render(ctx)` is called repeatedly; each call returns one `AnimationFrame` whose `.Duration`, measured from `ctx.Now`, controls when the next frame is rendered; continues until duration elapses |

Dynamic boards receive a `RenderContext` with the frame time (`Now`), the time since the visit began (`Elapsed`), and the configured slot length (`SlotDuration`, zero if unlimited). Boards use it for visit-relative behaviour without tracking scheduler state themselves; the scheduler remains the only component that decides which board is on screen and for how long.

Playlist entries reuse initialized board instances and can override the slot length for a visit. The scheduler resolves weekly windows in the configured timezone and cancels the current rotation when a different playlist wins. It starts that playlist at its first entry after any active render returns.

The scheduler accepts rotation and power changes from the same save together. Rotation changes take effect between visits, and a power-only brightness edit can redraw the current frame during a visit. The file watcher can validate more edits while the scheduler waits for a render to return.

For dynamic boards, the scheduler also listens on the datasource's `DataChanged()` channel. If the datasource signals a change, the board is re-rendered immediately rather than waiting for the frame timer to expire. Datasources that return `nil` from `DataChanged()` opt out of this — a nil channel blocks forever in a `select`, which is the correct no-op.

The scheduler respects context cancellation — when `SIGINT` or `SIGTERM` is received, the context is cancelled and the loop exits cleanly, allowing `Display.CloseDisplay()` to release hardware resources.

The display loop, alert admission, and sleep-aware datasources share one effective power policy. When that policy calls for sleep, the scheduler cancels the active rotation and waits for the active render to return before sleeping the display. It starts the selected rotation on wake. HUB75 closes its native matrix during sleep and opens a new matrix on wake. Datasources keep their normal process lifetime.

The brightness schedule uses the same weekly windows and timezone. While HUB75 is awake, the render loop applies each brightness change and redraws the current image. The board's visit and frame deadlines continue to run. On wake, the fresh rotation applies the current brightness before its first frame.

### Display

Core is the application launched by `udb`. Its entry point lives in `cmd/udb-core`. Core owns configuration, plugin initialization, rendering, scheduling, and management, and starts a display session when it needs output. The `udb-display` companion in `cmd/udb-display` registers and runs all the outputs, including HTTP preview and stub. Adding a backend extends the worker registry. The transport and display contracts are private to this repository.

Ordinary launches start the worker under Core's account. When Linux `udb` is started with `sudo` or as a root-started service, the separate bootstrap in `cmd/udb` starts Core with non-root credentials before its plugin initializers run. A backend that needs hardware privileges can ask, through Core, for a one-time elevated worker startup. The bootstrap starts the fixed `udb-display` executable on Core's behalf. The worker opens the hardware and drops privileges before receiving frames, and the bootstrap gives up its own elevation. Core controls the session and sends frames and optional sleep, wake, and brightness operations over an inherited Unix socket. See the [display privilege plan](DISPLAY_DRIVER_PRIVILEGE_PLAN.md).

`internal/display` defines a two-method interface:

```go
type Display interface {
    Render(img image.Image) error
    CloseDisplay()
}
```

Implementations are registered at init time via build tags and a registry map, so the correct implementation is selected based on the `type` field in config (defaulting to `hub75` on Linux, `stub` elsewhere).

| Type | Platform | Description |
|------|----------|-------------|
| `hub75` | Linux only | Real hardware via `tfk1410/go-rpi-rgb-led-matrix` CGo binding |
| `http` | Any | MJPEG stream at `http://localhost:8080`; useful for dev |
| `stub` | Any | No-op; logs render calls to stdout |

## Plugin Contract

Plugins are the extension point. The full interface contract is defined in `udb-plugin-library`. See [PLUGIN_AUTHORING.md](PLUGIN_AUTHORING.md) for a guide to writing one.

Regular boards use namespaced type strings of the form `"author/plugin-name/type-name"` for datasource auto-matching. A board declares the type it needs via `GetDatasourceType()`, and a datasource declares the type it provides via `GetType()`. Boards that depend on data should validate the datasource passed to `Init()`, since an explicit config binding is passed directly. Alert boards declare an event type, and Core checks it against the selected datasource's advertised types during startup.

## Data Flow at Runtime

```
startup
    │
    ▼
init() functions run (triggered by blank imports in plugin_imports.go)
    │  each plugin calls udb_plugin_library.Register()
    ▼
load config and open display → show core startup splash during active hours
    │
    ▼
select plugins referenced by configured datasources, boards, and alert boards
    │
    ▼
LoadPlugins() calls Configure() on each selected plugin
    │
    ▼
datasource.Start(ctx)          ← datasource launches its background fetch goroutine here;
    │                            goroutine exits when ctx is cancelled (SIGINT / SIGTERM)
    │
    ├── (periodic) fetch from network / file / etc. → cache internally
    │
    └── (optional) signal datasource.DataChanged()  ← triggers immediate re-render
            │
            ▼
board.Init(config, datasource, dimensions)  ← board pre-computes layout (font sizes,
    │                                          image buffers) using the display dimensions
    ▼
── render loop ──────────────────────────────────────────────────────
    │
    ▼
datasource.GetData()  ◄── called by board inside Render(); must return cached value instantly
    │
    ▼
board.Render(ctx)          ← dynamic boards get frame time + slot timing; layout comes from Init()
    │  constructs image.Image from cached data
    ▼
display.Render(img)
    │  pushes pixels to hardware / HTTP stream / stdout
    ▼
LED panel / browser / log
```

The scheduler shows startup progress at the current brightness until it can hand off to the first board. The total includes one item per selected registered plugin and one per configured datasource, board, or alert board. Several components can share a plugin and its single progress item. The count advances as Core processes each item, including failures and skips. The display stays blank during scheduled off-hours while initialization continues. Once the display worker opens, Core starts the management listener in parallel with this sequence. A management startup failure is logged independently of display progress.

Recoverable startup errors turn the progress bar yellow and replace **LOADING** with **ERROR** for two seconds. The count continues advancing and the bar stays yellow until the first board takes over. A fatal startup error such as an invalid playlist or no usable boards displays a red **ERROR / STOPPING** notice and exits with a failure status after three seconds. Startup errors detected before the display opens are reported in the logs.

Datasources are responsible for their own background fetch loop, started in `Start()`. `GetData()` must return a cached value immediately — it is called on the render path and must never block on I/O.

## Design Decisions

**Plugin-owned data.** A regular datasource exposes its cached value through `GetData() any` in the library contract. Boards interpret that value using their own data types. Core calls the library interfaces for runtime wiring and scheduling.

**Static linking over dynamic `.so` loading** — Go's `plugin` package requires plugins to be compiled with the exact same Go version and toolchain as the host binary, is Linux-only, and provides no real isolation. Since builds were already coupled in practice, we lean into that: everything is one build. ABI mismatch, toolchain pinning, and cross-compilation complexity all disappear. The tradeoff is that adding a new plugin requires a rebuild. The planned udb-builder is intended to automate custom builds.

**`plugin_imports.go` as the plugin manifest** — blank imports in a single file make the set of included plugins explicit and diffable. The build script generates this file when `PLUGINS` is set; developers can also edit it manually. The file is committed so the binary's plugin set is reproducible from source.

**`go.work` workspace** — `udb-core`, `udb-plugin-library`, and plugins under active development are linked via a Go workspace, avoiding the need to push and tag releases during development. Standalone builds use the module versions pinned in `go.mod`; the custom build script runs `go get` for the requested plugins.

**Alert scheduling.** The plugin library defines alert board factories, datasource event contracts, and rendering helpers. Alert boards consume snapshots from compatible datasource events. Core registers optional publishers before datasource startup and only accepts events once the display hands off from startup to scheduling. Events carry a plugin-defined expiry and duration. The scheduler serializes alerts with regular rendering, then re-evaluates playlist windows and override facts before resuming. Scheduled off-hours cancel the active visit and clear queued events.

**Data-driven scheduling.** Datasources can opt in to a catalog of named scheduling facts and a cached snapshot with per-field expiry. UDB validates conditions against that catalog and reads each referenced datasource once per evaluation while awake. Playlist conditions determine eligibility alongside weekly windows, and entry conditions filter the chosen rotation. Board overrides can take precedence over the rotation. Dynamic rendering can still respond to `DataChanged()` independently.
