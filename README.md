# UDB — Universal Display Board

UDB is a plugin-based runtime for driving LED matrix displays (Hub75 RGB panels on Raspberry Pi). It decouples data sources from display rendering: boards define how to render, datasources define how to fetch data, and neither needs to know about the other.

## Features

- **Statically linked plugins** — plugins are normal Go packages compiled directly into the binary; no `.so` files, no dynamic loading
- **Decoupled** — swap a broken data source without touching the display code, and vice versa
- **Fast** — written in Go
- **Extensible** — build and publish plugins as normal Go modules
- **Dev-friendly** — HTTP MJPEG preview display for developing without hardware attached
- **Cross-compilable** — build for Raspberry Pi from macOS via `make build-pi`

## Quick Start

```bash
# 1. Add plugins via blank import in plugin_imports.go, e.g.:
#    import _ "github.com/benwiebe/udb-plugin-samples"

# 2. Build
make build

# 3. Configure your setup (see docs/CONFIGURATION.md)
cp config.json.example config.json
#    On macOS or without hardware, set display.type to "http" in config.json

# 4. Run
./udb
```

To build with plugins from the command line without editing `plugin_imports.go`:

```bash
make build PLUGINS="github.com/benwiebe/udb-plugin-samples@v0.4.0"
```

For hardware setup and Raspberry Pi configuration, see [docs/SETUP.md](docs/SETUP.md).

## Configuration

UDB is configured via `config.json` in the working directory. A minimal example:

```json
{
  "display": {
    "height": 32,
    "width": 64
  },
  "plugins": [
    { "id": "my-plugin" }
  ],
  "boards": [
    {
      "plugin": "my-plugin",
      "boardId": "my-board",
      "durationSeconds": 30
    }
  ]
}
```

The `plugins` array is only needed for plugins that require configuration (API keys, settings). Plugins with no configuration can be omitted entirely.

Full configuration reference: [docs/CONFIGURATION.md](docs/CONFIGURATION.md)

## Documentation

| Doc | Description |
|-----|-------------|
| [docs/SETUP.md](docs/SETUP.md) | Hardware requirements, Raspberry Pi setup, running as a service |
| [docs/CONFIGURATION.md](docs/CONFIGURATION.md) | Full `config.json` reference |
| [docs/PLUGIN_AUTHORING.md](docs/PLUGIN_AUTHORING.md) | How to write your own boards and datasources |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | How UDB works internally |
| [docs/ROADMAP.md](docs/ROADMAP.md) | Planned post-MVP enhancements |

## Repository Structure

| Repo | Purpose |
|------|---------|
| [`udb-core`](https://github.com/benwiebe/udb-core) | This repo — the runtime |
| [`udb-plugin-library`](https://github.com/benwiebe/udb-plugin-library) | Interface contracts every plugin must implement |
| [`udb-plugin-samples`](https://github.com/benwiebe/udb-plugin-samples) | Sample boards and datasources for reference and testing |

## Requirements

- **Hardware**: Raspberry Pi 4 (2 GB RAM minimum; 4 GB recommended) with a Hub75 LED matrix panel
- **OS**: Raspberry Pi OS (64-bit recommended)
- **Go**: 1.21 or later (for building from source)
- **Development** (no hardware): macOS or Linux with Go installed; use the `http` display type to preview output in a browser

## License

GPL-3.0 - See [LICENSE](LICENSE) for full license text.
