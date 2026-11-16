# Roadmap

This document covers planned post-MVP enhancements. The MVP scope is a simple round-robin display loop on a fixed display size — enough to validate the full plugin contract end-to-end and build useful real-world boards.

---

## udb-builder (separate repo)

A CLI tool that lets users build a custom UDB binary with their chosen plugins without installing Go or Zig.

**How it works:**

1. User picks plugins (by Go module path), target hardware (Pi Zero, Pi 4, Pi 5, etc.), and output location
2. udb-builder downloads and caches the Go toolchain (like rustup) and Zig (for CGO cross-compilation of the LED matrix library)
3. It generates `plugin_imports.go` with the appropriate blank imports, runs `go build` with the right `GOOS`/`GOARCH`/`CGO_ENABLED` settings, and outputs a ready-to-run binary
4. The Pi never compiles anything

**Binary update flow (on-device):**

1. User builds a new binary via udb-builder (or GitHub Actions fork)
2. Uploads it via the UDB web UI
3. Core writes it to a temp path, `os.Rename`s it over the current binary (atomic on Linux)
4. Core calls `systemctl restart udb`; systemd starts the new binary

Config changes (which boards to show, timings, datasource settings) hot-reload without a restart. Plugin changes require a new binary.

---

## On-Device Web Management UI

An embedded LAN-only web server for managing UDB without SSH.

**Planned features:**
- Live config editing with hot-reload (no restart needed for config-only changes)
- Binary upload for plugin updates (triggers atomic swap + systemd restart)
- Display preview (MJPEG stream, already partially implemented via `http` display type)
- Board/datasource status and logs

One `NOPASSWD` sudoers entry is needed for `systemctl restart udb`.

---

## Multi-Size Display Support & Auto-Scaling

Displays come in many sizes (32×64, 64×64, 64×128, chained panels, etc.). The planned strategy:

- **Plugin-handled**: if the active display matches one of the board's `GetSupportedDimensions()` entries, call `Render()` and use the result directly — the board drew at native resolution.
- **Core auto-scaling fallback**: if the display size is not in the board's supported list, UDB core renders at the nearest supported size and scales the output image to fit. Default: nearest-neighbor (correct for pixel-art LED panels). Bilinear available as an opt-in.
- Boards authored for a "canonical" size (e.g. 64×32) get reasonable auto-scale on other panels for free.

**Config addition needed:** `display.scaling_mode` — `"nearest"` | `"bilinear"` | `"none"` (default `"nearest"`).

---

## Advanced Scheduling

The MVP uses round-robin rotation. Post-MVP, the scheduler becomes significantly smarter.

### Time-Based Scheduling

Boards (or rotation groups) can declare operating hours:

```json
{
  "board_id": "clock",
  "schedule": { "active_hours": "07:00-23:00" }
}
```

Scheduled display sleep and off-hours are managed through the centralized Power Management engine (see below).

### Conditional Rotation Groups

The config defines multiple **rotations** (ordered lists of boards), each with an activation condition. A condition is evaluated by the datasource — it returns a named state string. The scheduler picks the highest-priority rotation whose condition is currently true, falling back to the default rotation.

```json
{
  "rotations": [
    {
      "id": "default",
      "boards": ["clock", "weather", "flights"],
      "condition": null
    },
    {
      "id": "nhl-intermission",
      "boards": ["clock", "weather", "nhl-stats"],
      "condition": { "datasource_id": "nhl-live", "state": "intermission" }
    },
    {
      "id": "nhl-live-period",
      "boards": ["nhl-scoreboard"],
      "condition": { "datasource_id": "nhl-live", "state": "in_period" },
      "priority": 10
    }
  ]
}
```

This requires **state reporting** in the datasource interface: an optional `GetState() string` method the scheduler can call to evaluate conditions. This is lightweight — a status string, not the full data payload — and distinct from `GetData()`.

---

## Power Management & Display Sleep

Global power management allows UDB to turn off or dim the display during scheduled off-hours, after periods of inactivity, or in response to sensor inputs (PIR motion, Home Assistant presence).

### Display Sleep Levels

1. **Software Blanking (Canvas Sleep):** Clears the canvas or renders solid black frames. Keeps matrix clocking active for instant wake-up.
2. **Hardware Sleep / Power Gating:** Disables the display output (e.g. driving HUB75 Output Enable high) or gates external power MOSFETs to eliminate power draw.
3. **Adaptive Brightness & Dimming:** Automatically dims the display (e.g. to 10–20% brightness) after an idle period before completely sleeping, or adjusts brightness dynamically using an ambient light sensor (I2C lux meter).

### Scheduler CPU & Render Throttling

When the display enters a sleep state:
- The core scheduler pauses frame tick timers and animation loops, reducing Raspberry Pi CPU utilization and thermal output.
- Datasources can pause polling or throttle their background refresh frequency until the display wakes.

### Display Power Interface

```go
type PowerManager interface {
    SetPowerState(state PowerState) error // PowerOn, PowerDim, PowerOff
    SetBrightness(brightness int) error
}
```

### Declarative Power Management Configuration

```json
{
  "power_management": {
    "mode": "blank",
    "idle_timeout": "5m",
    "dim_timeout": "2m",
    "dim_brightness": 20,
    "rules": [
      {
        "type": "schedule",
        "off_hours": "23:00-07:00"
      },
      {
        "type": "presence",
        "datasource_id": "ha-presence",
        "active_states": ["home", "present"],
        "inactive_action": "display_off"
      },
      {
        "type": "motion",
        "datasource_id": "gpio-pir",
        "trigger_state": "motion_detected",
        "idle_timeout": "3m",
        "inactive_action": "display_off"
      }
    ]
  }
}
```

---

## Unified Event Bus (Alerts, Automations & Input Control)

Rather than introducing separate plugin classes for hardware sensors or input controllers, UDB reuses the **Datasource** concept for both network feeds (Home Assistant, MQTT) and physical hardware peripherals (GPIO PIR sensors, physical push buttons, rotary encoders, I2C light sensors).

Datasources emit structured events over an event channel, and UDB Core routes those events across subsystems:

```go
type Event struct {
    SourceID  string          // e.g. "pir-motion", "nhl-live", "rotary-dial"
    Type      string          // "motion_detected", "button_press", "alert"
    Timestamp time.Time
    Payload   json.RawMessage // Optional structured data (e.g. lux reading, alert details)
}
```

### Core Event Routing

- **Alert Engine:** Listens for `alert` events to preempt rotation with high-priority boards (e.g. goal celebration, doorbell notification, severe weather warning). Concurrent alerts are queued, and stale alerts past an expiry threshold are discarded.
- **Power Management:** Listens for activity events (`motion_detected`, `button_press`, `presence_active`) to wake the display, reset idle countdown timers, or update target brightness.
- **Navigation & System Control:** Listens for input events (`button_press`, `rotary_turn`) to manually cycle boards or switch rotation groups.

---

## Hardware Resource Arbitration & Collision Detection

On single-board computers (like the Raspberry Pi), hardware pin conflicts can cause display corruption or physical damage. For example, the HUB75 LED matrix driver reserves 12–16 GPIO pins (including hardware PWM on GPIO 18).

To prevent conflicts, UDB Core acts as a centralized **Hardware Resource Broker**:

### 1. Declarative Hardware Pin Mapping in `config.json`

Plugins declare abstract logical requirements (e.g. `"motion_input"`), while physical pins and I2C buses are configured by the user in `config.json`:

```json
{
  "datasources": [
    {
      "id": "pir-sensor",
      "plugin_id": "gpio-sensors",
      "hardware": {
        "motion_input": { "type": "gpio", "pin": 23, "pull": "down", "debounce_ms": 200 }
      }
    },
    {
      "id": "ambient-light",
      "plugin_id": "i2c-sensors",
      "hardware": {
        "lux_sensor": { "type": "i2c", "bus": 1, "address": "0x39" }
      }
    }
  ]
}
```

### 2. Startup Topology & Collision Validation

Before initializing plugins or starting displays, Core builds and validates a hardware allocation graph:
- **Display Preemption:** The display driver claims its matrix pins first (e.g. HUB75 claims GPIO 4, 5, 12, 13, 18, etc.). Any plugin attempting to use a display pin aborts boot immediately with an actionable error.
- **Physical Pin Bounds:** Core rejects non-GPIO pins (5V, 3.3V, GND) and dedicated system lines (ID_EEPROM GPIO 0/1).
- **Shared Bus Arbitration:** Multiple I2C sensors can share `/dev/i2c-1` safely as long as their slave addresses do not collide.

---

## Hardware Safety & Enforcement Model

To ensure plugin authors cannot bypass hardware claims or cause instability in compiled-in Go binaries, UDB implements a **4-layer enforcement architecture**:

```
┌────────────────────────────────────────────────────────┐
│ 1. API Level: Capability-Based Dependency Injection    │ (Plugins get managed handles)
├────────────────────────────────────────────────────────┤
│ 2. Config & Topology Level: Startup Graph Arbitration  │ (Core validates pinouts/buses)
├────────────────────────────────────────────────────────┤
│ 3. Kernel Level: Linux Character Device Locking        │ (OS rejects raw bypasses)
├────────────────────────────────────────────────────────┤
│ 4. Tooling Level: Linters & Desktop Hardware Mocks     │ (CI testing on macOS/Win)
└────────────────────────────────────────────────────────┘
```

### 1. Capability-Based Inversion of Control
Plugins never receive raw pin numbers or open `/dev/gpiomem` directly. Instead, plugins implement `HardwareConsumer` and receive managed handles:

```go
type HardwareRequirement struct {
    Name        string
    Type        ResourceType // ResourceGPIO, ResourceI2C, ResourceSPI
    Direction   PinDirection // DirectionInput, DirectionOutput
    DefaultPull PullMode     // PullDown, PullUp, PullNone
}

type HardwareConsumer interface {
    GetHardwareRequirements() []HardwareRequirement
    BindHardware(ctx HardwareContext) error
}

type HardwareContext interface {
    GetGPIO(logicalName string) (GPIOPin, error)
    GetI2CDevice(logicalName string) (I2CDevice, error)
}
```

This guarantees that plugins compile and run portably across platforms without low-level architecture-specific dependencies.

### 2. Linux Kernel Character Device Locking
Core claims pins using modern Linux GPIO character devices (`/dev/gpiochip*` via `libgpiod`) with `GPIO_V2_LINE_FLAG_USED`. Once Core holds line file descriptors, the Linux kernel refuses all subsequent access attempts from elsewhere in the process (returning `EBUSY` / `EPERM`).

### 3. Ecosystem Tooling & Mocks
- **Desktop Mocks (`udb-plugin-library/testing`):** Provides simulated GPIO and I2C contexts so plugin authors can unit test hardware logic in CI on macOS/Windows without physical Raspberry Pi hardware.
- **Linter (`udb-lint`):** Flags forbidden direct hardware package imports (e.g. `go-rpio`, `periph.io`, raw `syscall`) and verifies `HardwareConsumer` usage.

---

## Alert Boards

Alert boards are not part of any rotation. They are triggered by an event from a datasource and displayed immediately, interrupting whatever is currently showing. After the alert duration, normal rotation resumes.

**Use cases:**
- NHL goal scored → red light celebration board
- Severe weather warning → urgent alert
- A flight of interest lands → pop-up notification

**Design:**
- Datasources signal alert events via a channel registered during `Start()`
- The core scheduler listens on an alert channel; when an event arrives, it preempts the current board
- Multiple simultaneous alerts are queued, not dropped
- Alerts have an optional **expiry**: if the alert timestamp is older than a threshold (e.g. 30 seconds), the core discards it — prevents stale alerts replaying after a reconnect

```json
{
  "alert_boards": [
    {
      "plugin_id": "nhl-plugin",
      "board_id": "goal-light",
      "duration": "8s",
      "datasource_id": "nhl-live"
    }
  ]
}
```

---

## Plugin-Defined Rotations ("Playlists")

Plugins can ship pre-built rotation suggestions — opinionated, curated orderings of their own boards for common use cases.

A plugin optionally implements `GetRotations()` returning named `PluginRotation` definitions:

```go
type PluginRotation struct {
    ID          string
    Name        string
    Description string
    Boards      []PluginRotationBoard
}

type PluginRotationBoard struct {
    BoardID   string
    Duration  time.Duration
    Condition string // only include if datasource state matches
}
```

Users reference a plugin rotation in config:
```json
{
  "rotations": [
    {
      "id": "nhl-gameday",
      "plugin_rotation": { "plugin_id": "nhl-plugin", "rotation_id": "nhl-gameday" },
      "condition": { "datasource_id": "nhl-live", "state": "game_day" },
      "priority": 10
    }
  ]
}
```

**Constraints:**
- Plugin rotations can only reference boards and datasources from their own plugin
- The user's config always has final say
- Missing boards/datasources in a rotation trigger a warning and are skipped gracefully

---

## Other Enhancements

| Feature | Description |
|---------|-------------|
| Hot-reload config | Watch `config.json` for changes and reload without restart |
| Multiple displays | Drive more than one LED panel simultaneously |
| Startup splash | Show a boot animation while datasources initialize |
| Animation caching | Cache pre-rendered `AnimatedBoard` frames in RAM |
| Multi-zone display | Split a large panel into regions, each showing a different board |
| gRPC/HTTP datasources | Built-in adapter so datasources can run on a separate machine |
| Additional hardware | Support e-ink, OLED, etc. via the `Display` interface |
| Animation streaming | `AnimatedBoard.Render()` returns frames one at a time rather than the full slice, capping peak memory for long animations |
| Canvas pooling | Reuse canvas allocations across frames rather than allocating per-render |
