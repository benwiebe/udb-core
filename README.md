# UDB — Universal Display Board

UDB is a plugin-based runtime for driving LED matrix displays (Hub75 RGB panels on Raspberry Pi). It decouples data sources from display rendering: boards define how to render, datasources define how to fetch data, and neither needs to know about the other.

## Features

- **Statically linked plugins** — plugins are normal Go packages compiled directly into the binary
- **Decoupled** — swap a broken data source without touching the display code, and vice versa
- **Fast** — written in Go
- **Extensible** — build and publish plugins as normal Go modules
- **Dev-friendly** — HTTP preview display for developing without hardware attached
- **Cross-compilable** — build for Raspberry Pi from macOS via `make build-pi`

## Quick Start

The default build includes Samples and Temporal. For a fresh checkout, build and copy the example configuration.

```bash
GOWORK=off make build
cp config.json.example config.json
```

Adjust the panel dimensions and GPIO mapping for your hardware, then run `sudo ./udb` on the Pi. To preview in a browser, set `display.type` to `http`, run `./udb`, and open `http://localhost:8080`. See the [setup guide](docs/SETUP.md) for the native Pi Zero 2 W build and wiring instructions.

Keep the built executables together and launch `udb`. Core runs under your normal account and uses `udb-display` for panel output or browser preview. To transfer a matched build to a 64-bit Pi, run `make package-pi` and copy the zip from `build/packages/`. See the [package instructions](docs/SETUP.md#transfer-a-build) for other targets.

## Configuration

UDB reads `config.json` from the working directory. The [example config](config.json.example) rotates between a rainbow and a local clock and date.

UDB configures plugins referenced by entries in `datasources`, `boards`, or `alert_boards`. Use the optional `plugins` array to supply settings such as API keys for those plugins.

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

- **Hardware**: Raspberry Pi with a HUB75 LED matrix panel. See the supported models in the [setup guide](docs/SETUP.md#hardware-requirements).
- **OS**: Raspberry Pi OS (64-bit recommended)
- **Go**: 1.26.1 or later (for building from source)
- **Development** (no hardware): macOS or Linux with Go installed; use the `http` display type to preview output in a browser

## License

GPL-3.0 - See [LICENSE](LICENSE) for full license text.
