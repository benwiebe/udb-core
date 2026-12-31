# Setup Guide

## Hardware Requirements

| Component | Requirement |
|-----------|-------------|
| Raspberry Pi | Pi Zero 2 W or Pi 3B+ for simple boards. A Pi 4 or Pi 5 provides more headroom for heavier plugins. |
| LED Matrix | Hub75-compatible RGB panel (32×64, 64×64, 64×128, etc.) |
| Power supply | 5V, sufficient amperage for your panel size (typically 4–10A) |
| HAT (optional) | [Adafruit RGB Matrix Bonnet](https://www.adafruit.com/product/3211) or HAT simplifies wiring |
| OS | Raspberry Pi OS (64-bit recommended), Bookworm or later |

## Development (No Hardware)

Use the `http` display type to preview boards in a browser without a matrix panel. Build with `GOWORK=off make build`. The default plugins are compiled into the binary on macOS and Linux.

Set your display config to:

```json
"display": {
  "type": "http",
  "width": 64,
  "height": 32,
  "scale": 8,
  "listen": "127.0.0.1:8080"
}
```

Then open `http://localhost:8080` in a browser after starting UDB. The `scale` field multiplies each LED pixel to better simulate the blocky appearance of real hardware.

The preview is local by default. To share it on a trusted network, set
`display.listen` to the intended interface address and port. Anyone who can
reach the preview listener can see the same frames as the panel. Management
authentication applies only to the management UI and API.

## Building from Source

### Native build on a Pi Zero 2 W

These commands assume 64-bit Raspberry Pi OS. Install Go 1.27.5 or later for Linux ARM64 from [go.dev/dl](https://go.dev/dl/), and make sure `go version` reports the installed version. Install Git and the C/C++ toolchain, then build from the checkout.

```bash
sudo apt update
sudo apt install git build-essential

git clone https://github.com/benwiebe/udb-core
cd udb-core
GOWORK=off make build
```

On Linux, `make build` produces `udb`, `udb-core`, and `udb-display`. On macOS, it produces `udb` and `udb-display`. Keep the matched executables in the same directory and run `udb`. On Linux, the display worker builds against a pinned revision of [rpi-rgb-led-matrix](https://github.com/hzeller/rpi-rgb-led-matrix). Core contains the [compiled-in plugins](../cmd/udb-core/plugin_imports.go). `GOWORK=off` uses the published plugin versions pinned in `go.mod`.

### Transfer a build

Use `zip`, Python 3, and Node.js 22.12 or newer with npm on the build machine, and `unzip` on the target. Cross builds also require Zig. The package targets build the web UI into Core.

| Target | Build command | Archive in `build/packages/` |
| --- | --- | --- |
| 64-bit Raspberry Pi OS | `GOWORK=off make package-pi` | `udb-linux-arm64.zip` |
| 32-bit Pi Zero or Pi Zero W | `GOWORK=off make package-pi-zero` | `udb-linux-armv6.zip` |
| The build machine's platform | `GOWORK=off make package` | `udb-<os>-<arch>.zip` |

Copy the archive to the target and extract it into a directory. The archive includes executables with their final names, an example configuration, and `START_HERE.txt`. Keep your existing `config.json` when upgrading. For a new install, use the supplied example. Cross-build targets `make build-pi` and `make build-pi-zero` also produce separate binaries if you need to inspect them individually.

The bundle includes third-party notices and build metadata. For an ARM64
release, build the matching source archive from the same committed revision
with `GOWORK=off make package-source SOURCE_REF=<tag>`. The archive includes
the pinned matrix source, Go module archives, and web runtime packages. To build
from the extracted source, run `GOWORK=off make package-pi` there. To use the
included Go module archives, set `GOPROXY="file://$PWD/release-sources/go-proxy"`
before building. npm uses the checked-in lockfile to install build dependencies.

### Install, upgrade, and roll back a matched bundle

Keep each release's `udb`, `udb-core`, and `udb-display` together. They use a
private protocol and must come from the same bundle. Keep your working
`config.json` in a separate directory. The non-root Core account needs to read
the file; browser saves also require write access to its directory so Core can
replace the file. The service example below uses `/home/pi/udb-config` for that
directory and `/opt/udb` for the executables.

For an upgrade, first check the release notes and the new configuration and
plugin requirements. Save a private backup of the current `config.json` and
retain the complete currently working bundle. Backups can contain credentials;
restrict their permissions and do not put them in a release archive. Stop the
service or running process, then extract the new bundle to a **new** directory
and inspect it before changing the service to point at its `udb` executable.
Keep the existing configuration as the service's working directory; do not
overwrite it with the new example. If the service unit changes, run
`sudo systemctl daemon-reload`, then start the service and check its logs,
panel, and management UI. For manual startup, change into the configuration
directory and launch the new bundle's `udb` by its absolute path.

If the upgrade fails, stop UDB and point the service back to the previous
complete bundle, or start that bundle manually from the configuration
directory. Restore the saved configuration if the new release or an operator
changed it incompatibly with the old release. Restore its original ownership
and permissions as well, reload the service manager if its unit changed, and
restart. Check the logs and display before removing any backup. Downgrades can
require the previous configuration even when upgrades accept the existing one;
do not assume an older binary understands newly saved fields or plugin settings.

### Management access

The management UI is enabled on all interfaces at port 8081 by default. Any
client that can reach it can operate UDB. Disable it with `"management": {"enabled": false}`
or bind it to a specific address, for example `"listen": "127.0.0.1:8081"` or a
private VPN address.

For a local DNS name or HTTPS reverse proxy, add the browser-facing origin, for
example `"allowedOrigins": ["http://scoreboard.home.arpa:8081"]`. Requests must
use the matching Host and origin. A reverse proxy must preserve the browser-facing
Host. If the proxy provides authentication, bind Core to loopback and protect
both the UI and API at the proxy.

Add `http://localhost:8081` or `http://raspberrypi.local:8081` explicitly when
using those hostnames. An unlisted hostname gets HTTP 421. You can also open
the management UI using the Pi's IP address.

To enable the browser's Basic Auth prompt, add `"basicAuth": {"username":
"operator", "password": "replace-with-a-private-password"}` under `management`
in your local config. Keep that file private (for example, mode 600); these
credentials are not editable through the UI. Basic Auth over plain HTTP exposes
the credentials and traffic to network observers. Use HTTPS or an encrypted
tunnel on less trusted networks. Management settings require a restart.

### Plugin stalls

Core calls plugin rendering synchronously. A plugin that hangs inside a call
can stall board rotation, delay manual sleep and scheduled off-hours, and keep
Core from shutting down cleanly. Core logs errors that plugins return. A call
that never returns can prevent Core from recording a failure for that visit.

### Web UI development

Set `display.type` to `stub` and `management.listen` to `127.0.0.1:8081` in your local `config.json`. Run `make build` and start `./udb` from the config directory. In a second terminal, run `npm --prefix web ci` followed by `npm --prefix web run dev`. Open `http://127.0.0.1:5173`. Vite proxies `/api` to Core. To try the packaged site locally, build with `make package` and open `http://127.0.0.1:8081` once that copy of UDB is running.

### Custom plugin builds

UDB loads the plugins linked into its Core executable. To add a plugin, choose
a version compatible with your Core release and rebuild with it in `PLUGINS`.

1. Check out the Core release you want to run in a separate directory. Choose
   plugin versions that support the version of `udb-plugin-library` in that
   checkout's `go.mod`. The [README example](../README.md#add-plugins-to-a-build)
   pins Samples, Temporal, and Flights for Core `v1.0.0-rc.1`.
2. Pass every plugin you want in `PLUGINS` as a space-separated list of
   `module@version` entries. This list replaces the current imports, so
   include Samples and Temporal if you use their boards or datasources.
   `GOWORK=off` makes Go resolve the published versions even if you have a
   local `go.work`.
3. Use `make build` for the current machine or one of the [package targets](#transfer-a-build)
   for a transferable bundle with the management UI. They accept the same
   `PLUGINS` list. For example, with `plugins` set as in the README, run
   `GOWORK=off make package-pi PLUGINS="$plugins"` for 64-bit Raspberry Pi OS.
4. Add the plugin's boards, datasources, and any required settings to your
   `config.json` using the IDs and fields from its own documentation.

The build regenerates `cmd/udb-core/plugin_imports.go` and can update `go.mod`
and `go.sum`. A later build with `PLUGINS` omitted uses the imports already in
that checkout. To get the release's default set again, build from a fresh
checkout of that release.

**Module paths and config IDs.** Go modules at major version 2 or higher
include the major version in the import path. Temporal v2 changed its Go API,
so its build entry is `github.com/benwiebe/udb-plugin-temporal/v2@v2.0.0-rc.1`.
In `config.json`, use `"plugin": "udb-plugin-temporal"`. Temporal's Go module
and UDB Core have independent versions.
[Go module versioning](https://go.dev/ref/mod#major-version-suffixes)

**Private repositories.** Configure Git access to the repository and set
`GOPRIVATE` to its module path before building. Go will use direct access for
that module under its default proxy settings.
[Go private modules](https://go.dev/ref/mod#private-modules)

**Local plugin development.** Add the plugin checkout to Core's `go.work` and
add a blank import for its registration package in
`cmd/udb-core/plugin_imports.go`. With the workspace active, `make build` uses
those imports and local sources. See the [plugin authoring guide](PLUGIN_AUTHORING.md)
for the library contract and registration example.

## Wiring

### Using an Adafruit RGB Matrix Bonnet (recommended)

The Bonnet routes all required GPIO pins to the Hub75 connector and handles power distribution. Slot it onto the Pi's GPIO header, connect your panel's data cable to the Bonnet's output connector, and power the panel separately via the Bonnet's barrel jack or screw terminals.

Set `"gpio_mapping": "adafruit-hat"` for a stock Bonnet or HAT. Use `"adafruit-hat-pwm"` if you have applied the [anti-flicker hardware modification](https://github.com/hzeller/rpi-rgb-led-matrix#improving-flicker-hardware-patch).

### Direct GPIO Wiring

If wiring directly to the Pi's GPIO header, follow the hzeller library's [wiring guide](https://github.com/hzeller/rpi-rgb-led-matrix/blob/master/wiring.md). Use `"gpio_mapping": "regular"` (or omit the field — it's the default).

## Running UDB

For a new installation, copy the example configuration from the checkout. It rotates between the Samples rainbow and the Temporal clock and date using the Pi's local time. Adjust `display.width`, `display.height`, and `display.gpio_mapping` in `config.json` to match your panel and wiring. The example assumes a 64×32 panel with a stock Adafruit Bonnet or HAT.

```bash
cp config.json.example config.json
```

Start UDB from the directory containing `config.json`. Run `sudo ./udb` on the Pi so the `hub75` backend can initialize the GPIO hardware. For an `http` preview, run `./udb`. Stop the program with `Ctrl+C`.

Core runs under your normal account, including when Linux `udb` is invoked with `sudo`. It starts `udb-display` to run the selected output. HTTP and stub use ordinary user permissions. For HUB75, the Linux bootstrap can start the worker with hardware access. The worker gives up its startup privileges after opening the panel. The account running Core needs read access to `config.json`. When launching from an already-root shell, supply a non-root account with `./udb --run-as YOUR_USER`.

The HUB75 worker raises its real-time priority limit at startup if needed so it can wake after a sleep, including when off-hours are first enabled by a live config edit. The standard `sudo ./udb` launch and the root-started service below both support this. If a service restricts UDB's ability to raise the limit, set `LimitRTPRIO=99` in the unit's `[Service]` section.

## Running as a Service

To start UDB automatically on boot with HUB75 hardware, create a systemd service. Install the three Linux executables together in a root-owned directory and keep `config.json` in a working directory readable by the chosen runtime user. In the example, replace `pi` and the paths for your installation. The bootstrap starts as root for GPIO initialization and runs Core under the account given to `--run-as`.

```ini
# /etc/systemd/system/udb.service
[Unit]
Description=Universal Display Board
After=network.target

[Service]
Type=simple
WorkingDirectory=/home/pi/udb-config
ExecStart=/opt/udb/udb --run-as pi
KillMode=mixed
TimeoutStopSec=60s
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
```

Enable and start it:

```bash
sudo systemctl daemon-reload
sudo systemctl enable udb
sudo systemctl start udb
```

View logs:

```bash
journalctl -u udb -f
```

## Optional: CPU Core Isolation

The hzeller library uses busy-polling on a CPU core to refresh the panel. Isolating core 3 for this thread prevents OS scheduling interference, reducing flicker under load:

Add `isolcpus=3` to `/boot/firmware/cmdline.txt` (on Bookworm; `/boot/cmdline.txt` on older releases). The file is a single line — append the parameter to the end:

```
... rootwait isolcpus=3
```

Reboot for it to take effect. This is optional but worth doing for a stable deployment.

## Audio Note

The hzeller library uses the same hardware subsystem as the Pi's onboard audio (`snd_bcm2835`). They cannot coexist. If you need audio output (e.g. for goal horn sounds from a plugin), use a USB audio device.
