# Plugin Authoring Guide

A UDB plugin is a normal Go package that provides boards, datasources, or both. It is compiled directly into the UDB binary — there are no `.so` files, no special build modes, and no Linux requirement for development.

A plugin imports `udb-plugin-library` for its UDB interfaces, registry, and helpers. Keep `udb-core` out of the plugin's imports and module dependencies. Use Core separately to run an integration preview.

## Prerequisites

- Go 1.21 or later
- [`udb-plugin-library`](https://github.com/benwiebe/udb-plugin-library) as a dependency

## Concepts

**Board** — knows how to render a frame (or sequence of frames) as an `image.Image`. It receives data from a datasource.

**Datasource** — knows how to fetch and cache data from an external source. It exposes that data via `GetData() any`.

**Plugin** — a container that packages one or more boards and/or datasources, and exposes them to the core via a standard interface.

## Setting Up a Plugin Project

```bash
mkdir my-udb-plugin
cd my-udb-plugin
go mod init github.com/yourname/my-udb-plugin
go get github.com/benwiebe/udb-plugin-library
```

## Plugin Entry Point

Plugins register themselves by calling `udb_plugin_library.Register()` from an `init()` function. The blank import of your package in `cmd/udb-core/plugin_imports.go` triggers this automatically when Core starts.

```go
package my_udb_plugin

import (
    library "github.com/benwiebe/udb-plugin-library"
    "github.com/benwiebe/udb-plugin-library/types"
)

func init() {
    library.Register(&MyPlugin{})
}

type MyPlugin struct{}

func (p *MyPlugin) GetId() string                          { return "my-plugin" }
func (p *MyPlugin) GetName() string                        { return "My Plugin" }
func (p *MyPlugin) Configure(cfg types.PluginConfig) error { return nil }
```

`GetId()` must match the `plugin` field of each datasource, board, or alert board that uses the plugin and the `id` of any entry for the plugin in `plugins`. Core calls `Configure()` at startup only when at least one configured component references the plugin. It passes `nil` when the user omits the plugin settings.

To expose boards, implement `UdbBoardPlugin`. Return a `BoardFactory` (a `func() Board`) for each board type so the core can create a fresh instance per config entry — this is what enables multiple boards of the same type with different configs:

```go
func (p *MyPlugin) GetBoardMap() map[string]types.BoardFactory {
    return map[string]types.BoardFactory{
        "my-board": func() types.Board { return &MyBoard{} },
    }
}
```

To expose datasources, implement `UdbDatasourcePlugin`:

```go
func (p *MyPlugin) GetDatasourceMap() map[string]types.DatasourceFactory {
    return map[string]types.DatasourceFactory{
        "my-datasource": func() types.Datasource { return &MyDatasource{} },
    }
}
```

A plugin that implements both factory methods satisfies `UdbCombinedPlugin`.

## Implementing a Board

Every board implements the base `Board` interface plus one of the three render interfaces depending on how it animates.

### Board Interface

```go
type Board interface {
    GetId() string
    GetName() string
    GetSupportedDimensions() []BoardDimensions
    GetType() BoardType
    GetDatasourceType() string
    Init(config json.RawMessage, datasource Datasource, dimensions BoardDimensions) error
}
```

- **`GetSupportedDimensions()`** — return an empty slice to indicate the board handles any size. Otherwise list the panel dimensions you natively support (e.g. `{Width: 64, Height: 32}`). UDB uses this for future auto-scaling.
- **`GetDatasourceType()`** — return a type string matching your datasource's `GetType()`, or `""` if the board needs no datasource. See [Type String Convention](#type-string-convention).
- **`Init()`** — parse your board config from `config` (JSON), store the datasource for use in `Render()`, and use `dimensions` to pre-compute layout values such as font sizes and drawing coordinates. Core initializes each instance once. A live edit can initialize a replacement while the existing instance still renders. Return a non-nil error to decline initialization. At startup Core skips that instance. During a live edit Core rejects the candidate.

Core can ask a fresh regular board for its datasource type before calling
`Init()`. Keep configuration and render state on the instance, and release
temporary resources before returning from `Init()`. Board interfaces have
no teardown method, so a board removed from a live rotation must be able to
release its state when Core drops its references.

### Storing and Using a Datasource

`GetData()` returns `any`. The right pattern is to do the type assertion **once** in `Init()` and store the concrete type — not on every `Render()` call:

```go
type WeatherBoard struct {
    ds *WeatherDatasource // concrete type stored after Init
}

func (b *WeatherBoard) Init(_ json.RawMessage, ds types.Datasource, dims types.BoardDimensions) error {
    typed, ok := ds.(*WeatherDatasource)
    if !ok {
        return fmt.Errorf("expected *WeatherDatasource, got %T", ds)
    }
    b.ds = typed
    return nil
}

func (b *WeatherBoard) Render(ctx types.RenderContext) types.AnimationFrame {
    data := b.ds.GetData().(WeatherData) // typed — no repeated assertion on unknown interface
    // ...
}
```

If your board doesn't use a datasource, accept it but ignore it:

```go
func (b *MyBoard) Init(_ json.RawMessage, _ types.Datasource, dims types.BoardDimensions) error {
    // ...
}
```

### Board Types

#### Static Board

Renders once and holds the image for the configured duration.

```go
type MyStaticBoard struct {
    cachedImage image.Image
}

func (b *MyStaticBoard) GetType() types.BoardType { return types.BoardTypeStatic }

func (b *MyStaticBoard) Init(cfg json.RawMessage, _ types.Datasource, dims types.BoardDimensions) error {
    img := image.NewRGBA(image.Rect(0, 0, dims.Width, dims.Height))
    // draw to img using config values...
    b.cachedImage = img
    return nil
}

func (b *MyStaticBoard) Render() image.Image {
    return b.cachedImage
}
```

#### Animated Board

Returns a full pre-baked sequence of frames. UDB cycles through them, repeating until the board's duration elapses.

```go
func (b *MyAnimatedBoard) GetType() types.BoardType { return types.BoardTypeAnimated }

func (b *MyAnimatedBoard) Init(cfg json.RawMessage, _ types.Datasource, dims types.BoardDimensions) error {
    // pre-build all frames using dims
    return nil
}

func (b *MyAnimatedBoard) Render() types.Animation {
    // types.Animation is []AnimationFrame
    return []types.AnimationFrame{
        {Img: b.frame1, Duration: 100 * time.Millisecond},
        {Img: b.frame2, Duration: 100 * time.Millisecond},
    }
}
```

#### Dynamic Board

Called repeatedly on the render loop. Each call returns one frame; the frame's `Duration` controls how long to wait before calling again. Use this for live-updating data like scores or clocks.

```go
func (b *MyDynamicBoard) GetType() types.BoardType { return types.BoardTypeDynamic }

func (b *MyDynamicBoard) Init(cfg json.RawMessage, ds types.Datasource, dims types.BoardDimensions) error {
    typed, ok := ds.(*MyDatasource)
    if !ok {
        return fmt.Errorf("expected *MyDatasource, got %T", ds)
    }
    b.ds = typed
    b.width = dims.Width
    b.height = dims.Height
    return nil
}

func (b *MyDynamicBoard) Render(ctx types.RenderContext) types.AnimationFrame {
    data := b.ds.GetData().(MyData)
    img := image.NewRGBA(image.Rect(0, 0, b.width, b.height))
    // draw current state using data, ctx.Now, and pre-computed layout...
    return types.AnimationFrame{
        Img:      img,
        Duration: time.Second,
    }
}
```

`Render` receives a `types.RenderContext`:

| Field | Meaning |
|-------|---------|
| `Now` | The time the frame is rendered for. Use it instead of `time.Now()` so the frame is internally consistent and easy to test. |
| `Elapsed` | Time since the board's current visit began. Zero each time the board comes on screen; not reset by datasource changes. |
| `SlotDuration` | The configured `durationSeconds` for this visit, or zero if the board is shown indefinitely. |

The returned `Duration` is measured from `ctx.Now`, so time spent rendering does not delay the next frame. The scheduler re-renders sooner if the datasource signals `DataChanged()`, and stops when the slot ends. Use `Elapsed` and `SlotDuration` for visit-relative behaviour such as restarting a scroll on each visit or changing what is shown partway through a slot.

### Full Static Board Example

```go
package boards

import (
    "encoding/json"
    "image"
    "image/color"
    "image/draw"

    "github.com/benwiebe/udb-plugin-library/types"
)

type SingleColourBoard struct {
    colour      color.Color
    cachedImage image.Image
}

func NewSingleColourBoard() *SingleColourBoard {
    return &SingleColourBoard{colour: color.White}
}

func (b *SingleColourBoard) GetId() string   { return "single-colour" }
func (b *SingleColourBoard) GetName() string { return "Single Colour" }
func (b *SingleColourBoard) GetSupportedDimensions() []types.BoardDimensions { return nil }
func (b *SingleColourBoard) GetType() types.BoardType  { return types.BoardTypeStatic }
func (b *SingleColourBoard) GetDatasourceType() string { return "" }

func (b *SingleColourBoard) Init(cfg json.RawMessage, _ types.Datasource, dims types.BoardDimensions) error {
    if len(cfg) > 0 {
        var c struct{ Colour string `json:"colour"` }
        if err := json.Unmarshal(cfg, &c); err != nil {
            return err
        }
        if c.Colour != "" {
            b.colour = hexToColor(c.Colour)
        }
    }
    img := image.NewRGBA(image.Rect(0, 0, dims.Width, dims.Height))
    draw.Draw(img, img.Bounds(), &image.Uniform{b.colour}, image.Point{}, draw.Src)
    b.cachedImage = img
    return nil
}

func (b *SingleColourBoard) Render() image.Image {
    return b.cachedImage
}
```

## Implementing a Datasource

```go
type Datasource interface {
    GetId() string
    GetName() string
    GetType() string
    Init(config json.RawMessage) error
    GetData() any
    Start(ctx context.Context) error
    DataChanged() <-chan struct{}
}
```

- **`GetType()`** — uniquely identifies what data this datasource provides. Must match the `GetDatasourceType()` of any board that uses it. See [Type String Convention](#type-string-convention).
- **`Init(config)`** — called once after construction so the datasource can parse its JSON config. Validate config here and set up immutable state such as URLs, credentials, refresh intervals, or backend selection. Return a non-nil error to decline the datasource instance; it will be dropped before startup.
- **`GetData()`** — returns the current cached data as `any`. Must be non-blocking. Never do network I/O here.
- **`Start(ctx)`** — called once at startup before regular boards are initialized. Launch your background fetch goroutine here. Use `ctx` for cancellation — when the app shuts down (SIGINT/SIGTERM), the context is cancelled and your goroutine should exit. Return a non-nil error to signal that the datasource cannot start; it will be removed from the map and its board connections will be unavailable.
- **`DataChanged()`** — return a channel that your datasource sends to whenever new data arrives and an immediate re-render is warranted. The scheduler selects on this channel alongside the frame timer, so a signal causes the board to re-render without waiting for the next tick. Return `nil` if you don't need push notifications — a nil channel blocks forever in a `select`, which is the correct no-op.

### Optional sleep-aware datasources

Implement `types.SleepAwareDatasource` with `SetSleeping(bool)` to reduce background work during scheduled off-hours. The method must be prompt, concurrency-safe and idempotent and can be called before `Start`. When sleeping, poll less frequently and reduce push activity where appropriate. When set back to awake, refresh promptly while respecting server rate limits. Core wakes datasources five minutes before the display wakes; the datasource context and cached data remain in place. Datasources without this interface continue their usual activity.

### Optional scheduling facts

Implement `types.SchedulingDatasource` to expose facts for
[data-driven board overrides](CONFIGURATION.md#data-driven-board-overrides).
Declare stable field names and descriptions in `SchedulingFields()`. Set
`EnumValues` for an enum or `Numeric: true` and an optional `Unit` for a
number. A field with neither set is a boolean. Document the supported fields
and units for each datasource type.

`SchedulingFacts()` returns one consistent, concurrency-safe snapshot of
cached observations. Each value is a bool, enum string, or finite `float64` with
a `ValidUntil` deadline derived from the evidence that supports it. Omit unknown
values. Keep this method prompt and safe to call alongside board rendering.
`DataChanged()` continues to signal redraws.

### Optional alert events

Use the `types` package in `github.com/benwiebe/udb-plugin-library` for the
alert contracts. Implement `types.AlertDatasource` on your regular
datasource. In `AlertTypes()`, declare
the stable, namespaced event types the initialized datasource can emit. Core
calls `SetAlertPublisher` before `Start` for sources with configured alert
boards. Handle an unset publisher when the datasource runs without alerts.
The publisher returns whether Core queued the event and can be called safely
from concurrent datasource goroutines.

Publish a `types.AlertEvent` with its type, occurrence timestamp, expiry
deadline, positive requested duration, and optional JSON payload. Use the
original occurrence time after a reconnect. Build the payload from the data
for that event and keep its bytes stable until publishing returns. Configure
detection criteria, such as a flyover radius, on the datasource.

### Implementing an alert board

Implement `udb_plugin_library.UdbAlertBoardPlugin` with `GetAlertBoardMap()`
to expose alert board factories. Each `types.AlertBoard` declares the type it consumes through
`AlertType()`. Its `Init` receives presentation config and display
dimensions and can run during a live edit on a fresh instance. Its
`PrepareAlert` receives one event snapshot per visit. Decode
and validate the payload there and return a `types.AlertRenderer` that uses that snapshot.
Return an error if the payload cannot be rendered.

The renderer receives `types.RenderContext` and returns a
`types.AnimationFrame` with an image and a positive duration. Use
`render.StillAlert(detailsImage)` from the plugin library's `render` package
to hold a static image. To play an intro once and then show details, use:

```go
return render.IntroThenDetails(introFrames, render.StillAlert(detailsImage), 4*time.Second), nil
```

Use a single frame for a timed still intro. Pass a renderer function in place
of `render.StillAlert` for dynamic details. The helper reserves the requested
details time by shortening the intro when needed and provides the details
renderer with phase-relative `Elapsed` and `SlotDuration`.

### Datasource with Background Refresh

```go
type WeatherDatasource struct {
    mu      sync.RWMutex
    data    WeatherData
    changed chan struct{}
    city    string
}

func NewWeatherDatasource() *WeatherDatasource {
    return &WeatherDatasource{changed: make(chan struct{}, 1)}
}

func (d *WeatherDatasource) GetType() string { return "yourname/my-plugin/weather" }

func (d *WeatherDatasource) Init(cfg json.RawMessage) error {
    var parsed struct {
        City string `json:"city"`
    }
    if len(cfg) > 0 {
        if err := json.Unmarshal(cfg, &parsed); err != nil {
            return err
        }
    }
    if parsed.City == "" {
        return fmt.Errorf("weather datasource: city is required")
    }
    d.city = parsed.City
    return nil
}

func (d *WeatherDatasource) GetData() any {
    d.mu.RLock()
    defer d.mu.RUnlock()
    return d.data
}

func (d *WeatherDatasource) Start(ctx context.Context) error {
    go func() {
        ticker := time.NewTicker(5 * time.Minute)
        defer ticker.Stop()
        for {
            select {
            case <-ctx.Done():
                return
            case <-ticker.C:
                data, err := fetchWeatherFromAPI(d.city)
                if err != nil {
                    continue
                }
                d.mu.Lock()
                d.data = data
                d.mu.Unlock()
                // Non-blocking send: if the channel is already full, a re-render
                // is already pending and we don't need to queue another.
                select {
                case d.changed <- struct{}{}:
                default:
                }
            }
        }
    }()
    return nil
}

func (d *WeatherDatasource) DataChanged() <-chan struct{} { return d.changed }
```

`GetData()` always returns immediately with the most recently cached value — it is called on the render path and must never block. The background goroutine started in `Start()` handles all I/O and exits cleanly when `ctx` is cancelled.

### Datasource without Push Notifications

If your datasource's data is always fresh on demand (e.g. reading from an in-process clock), implement no-op versions:

```go
func (d *MyDatasource) Init(_ json.RawMessage) error   { return nil }
func (d *MyDatasource) Start(_ context.Context) error  { return nil }
func (d *MyDatasource) DataChanged() <-chan struct{}   { return nil }
```

## Type String Convention

Type strings connect boards to datasources. The convention is:

```
"author/plugin-name/type-name"
```

For example:
- `"benwiebe/nhl-plugin/game-data"`
- `"yourname/weather-plugin/current-conditions"`

This namespacing prevents collisions when multiple plugins are loaded. Use your GitHub username or organisation name as the author component.

A board that does not need a datasource returns `""` from `GetDatasourceType()`.

## Publishing Your Plugin

Publish your plugin as a normal Go module on GitHub (or any Go module proxy). Users include it by adding a blank import to their UDB binary:

```go
// In plugin_imports.go
import (
    _ "github.com/yourname/my-udb-plugin"
)
```

Users can also select plugins by module path with `make build PLUGINS="<module> [<module> ...]"`. This regenerates the import file and runs `go get` for those modules. The planned **udb-builder** aims to simplify custom builds; see the [roadmap](ROADMAP.md).

## Config.json Wiring

If your plugin needs configuration (API keys, settings), users add an entry to `plugins` in `config.json`. The `id` must match your plugin's `GetId()`:

```json
{
  "plugins": [
    { "id": "my-plugin", "config": { "api_key": "..." } }
  ],
  "boards": [
    {
      "plugin": "my-plugin",
      "boardId": "my-board",
      "durationSeconds": 15,
      "config": { "colour": "#FF6600" }
    }
  ]
}
```

If your plugin needs no configuration, the `plugins` entry can be omitted entirely.

If your board needs a datasource, declare it and reference it:

```json
{
  "datasources": [
    {
      "id": "my-data",
      "plugin": "my-plugin",
      "datasourceId": "my-datasource"
    }
  ],
  "boards": [
    {
      "plugin": "my-plugin",
      "boardId": "my-board",
      "durationSeconds": 30,
      "datasource": "my-data"
    }
  ]
}
```

## Checklist

- [ ] Normal Go package (not `package main`); exports nothing special
- [ ] `init()` calls `udb_plugin_library.Register(&MyPlugin{})`
- [ ] `GetId()` returns a stable, unique string (matches `id` in `config.json` if configuration is needed)
- [ ] Board `GetDatasourceType()` matches datasource `GetType()` exactly (or returns `""`)
- [ ] `Board.Init()` accepts `dimensions BoardDimensions` and pre-computes all layout values that depend on display size
- [ ] `Board.Init()` does the datasource type assertion once and stores the concrete type — not inside `Render()`
- [ ] `Render()` uses values pre-computed in `Init()`; dynamic boards take their time from `ctx.Now`, not `time.Now()`
- [ ] `Datasource.Start(ctx)` launches any background goroutine and returns immediately; goroutine exits when `ctx` is cancelled
- [ ] `Datasource.DataChanged()` returns a channel (buffered, size 1) if push notifications are needed, or `nil` otherwise
- [ ] `GetData()` never blocks — background goroutine handles fetching
- [ ] `Render()` only constructs images from cached data — no I/O on the render path
