# UDB application and display worker

The public `udb` command runs UDB Core, the application that brings configuration, plugins, datasources, boards, scheduling, rendering, and management together. An executable boundary is warranted when a component needs permissions, lifecycle, or fault isolation beyond what Core can provide cleanly. For displays, the reason is that device setup can require different privileges or change process credentials.

## Components and source layout

- `cmd/udb-core` builds the application and contains the compiled-in plugin imports. Core reads the single `config.json` and controls the display session.
- `cmd/udb-display` builds the display worker. It registers HUB75, HTTP preview, and stub. It owns rendering a frame onto the selected output, brightness, power operations, and cleanup. HTTP preview is a display output, while web management belongs to Core.
- `cmd/udb` builds the Linux startup bootstrap. It resolves a runtime account, starts Core with that account's credentials, and can start a hardware worker on Core's behalf. The bootstrap links neither the device drivers nor the plugin registry. On macOS the public `udb` executable is Core directly.
- Shared display contracts, the private transport, and backend implementations live under `internal/display`. The components remain in one repository and ship together. A new display protocol is a worker backend. A future isolated plugin host would need its own design and a specific isolation requirement.

Core owns one display session at a time. The worker owns one backend and receives the settings for that backend. Its protocol carries frames and optional operations such as brightness and sleep/wake. Core keeps the scheduling decisions and the software blanking fallback. Only the selected worker sees its display settings. No display implementation is loaded into Core.

## Permission model

Core runs with its intended credentials from process startup. With ordinary `./udb`, Core starts `udb-display` under its own account. The worker checks its own registry before opening a device. For a driver that declares elevated startup, an ordinary worker can report that requirement and exit before touching hardware.

With `sudo ./udb`, the Linux bootstrap uses the invoking non-root account from sudo. A root-started systemd service supplies the desired account through `--run-as`. The bootstrap sets Core's UID, GID, and supplementary groups before executing it. This covers package initializers as well as ordinary application startup. [Go initialization](https://go.dev/ref/spec#Program_initialization) · [Child credentials](https://pkg.go.dev/syscall#Credential) · [sudo environment](https://man7.org/linux/man-pages/man8/sudo.8.html#ENVIRONMENT)

If Core needs elevated display setup, it uses the bootstrap's one-time launch channel to request the fixed sibling `udb-display` executable. The bootstrap does not read the configuration, select drivers, or accept executable paths or arbitrary commands from Core. The worker validates the selected driver and settings; it accepts elevated mode only for a driver that declares that requirement. For HTTP and stub, Core starts the normal worker and closes the unused bootstrap channel. In both cases the bootstrap drops its own elevation once startup is settled. The elevated worker is a child of the bootstrap at the OS level, and Core still owns the display session over its private connection.

For HUB75, the worker prepares its real-time priority limit and opens the matrix on every startup. This allows Core to enable off-hours at runtime and still wake the panel after the worker drops its startup privileges. The worker verifies its credentials before accepting frames and stays alive through sleep and wake. Core can request one privileged worker launch per run. If the worker fails, the launch exits with a clear error. A new foreground invocation or a systemd restart can start the hardware again. [HUB75 hardware access](https://github.com/hzeller/rpi-rgb-led-matrix#running-as-root) · [Real-time priority limits](https://man7.org/linux/man-pages/man7/sched.7.html)

For a root-started service, install the executable bundle in an operator-controlled directory and use a separate working directory for the one writable `config.json`. Both workers run under the selected non-root account after startup. A separate worker account or a sandbox would require a concrete isolation goal and its own design.

## Build and verification

Build and transfer matched executable bundles. Use `make package` for the current platform, `make package-pi` for 64-bit Raspberry Pi OS, and `make package-pi-zero` for ARMv6. Archives include executable files, the example config, and launch instructions. The manual workflow remains one foreground command; systemd is optional.

Exercise ordinary startup with stub and HTTP, worker selection and startup failures, a closed or stalled transport, and subprocess cleanup. On a Pi, compare Core's UID, groups, and config access with HTTP and HUB75, and verify HUB75 startup, post-initialization credentials, brightness, off-hours sleep/wake, Ctrl+C, and systemd stop/restart using the packaged artifacts.
