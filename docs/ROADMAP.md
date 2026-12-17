# Roadmap

This document tracks proposed enhancements, not a commitment to implement every design as written. Current features include scheduled playlists and overrides, alert boards, startup progress, weekly display sleep and brightness schedules, and an HTTP display preview. See [Configuration](CONFIGURATION.md) and [Plugin Authoring](PLUGIN_AUTHORING.md) for supported behavior.

Proposed plugin-facing interfaces and types belong in `udb-plugin-library`. Core owns runtime policy, configuration, and wiring through those contracts.

---

## udb-builder (separate repo)

A CLI tool that lets users build a custom UDB package with their chosen plugins without installing Go or Zig.

**How it works:**

1. User picks plugins (by Go module path), target hardware (Pi Zero, Pi 4, Pi 5, etc.), and output location
2. udb-builder downloads and caches the Go toolchain (like rustup) and Zig (for CGO cross-compilation of the LED matrix library)
3. It generates `cmd/udb-core/plugin_imports.go` with the appropriate blank imports and builds a matched bundle for the target. The existing [package targets](SETUP.md#transfer-a-build) provide the archive format.
4. The Pi never compiles anything

**On-device updates:** A future workflow can accept a matching executable bundle and replace the installed version while keeping `config.json`. Design installation permissions and rollback for the whole bundle before adding web uploads.

Changing which plugins are compiled in requires a new Core executable. Planned support for live config edits is described in [Configuration Hot Reload](#configuration-hot-reload).

---

## On-Device Web Management UI

An embedded LAN-only web server for managing UDB without SSH.

### Core Features
- **Live Config Editing** will save changes to `config.json` and report whether UDB applied them, rejected them, or needs a restart. See [Configuration Hot Reload](#configuration-hot-reload).
- **Package Upload:** Web-based upload for plugin updates, with installation and restart handled outside the unprivileged Core process.
- **Live Display Preview:** Integrate the existing HTTP display's live PNG stream into the management UI, including when using a hardware display.
- **System Status & Operations Dashboard:** Real-time view of active rotation, current showing board, display power state (Active / Dimmed / Sleep), CPU load, memory, and board temperature.
- **Hardware Registry View:** Visual mapping of all assigned GPIO pins and I2C addresses, showing active claims and verifying no conflicts.

### Ephemeral Runtime Controls vs. Persistent Config

Certain user adjustments — such as applying a +15 second sync delay on a live sports board to match a TV broadcast feed, temporarily holding/freezing a rotation, or toggling a team filter — are ephemeral. Writing these frequent tweaks to `config.json` would cause unnecessary SD card / flash wear and clunky configuration management.

The web management UI architecture supports two tiers of state:
1. **Ephemeral Runtime State (In-Memory):** Adjustments applied directly to running plugins and the core scheduler at runtime without touching the filesystem.
2. **"Save as Default" Option:** When a user wants a runtime tweak to persist across reboots, the UI provides a one-click action to snapshot current runtime settings into `config.json`.

```
┌────────────────────────────────────────────────────────────────────────┐
│                          Web Management UI                             │
│       (Embedded lightweight HTTP / WebSocket / REST Server)            │
└───────────────────┬────────────────────────────────┬───────────────────┘
                    │                                │
                    ▼                                ▼
       [ Ephemeral Runtime State ]         [ Persistent Configuration ]
       - Sports feed delay (+12s)          - Board order & timings
       - Manual sleep / wake toggle        - Datasource credentials & URLs
       - Freeze / skip rotation            - Hardware pinout assignments
       - "Save current as default" ────────► Writes to config.json
```

### Plugin Runtime Control API (`Controllable`)

To allow plugins (like a live sports datasource or game board) to expose custom controls to the web UI without Core needing plugin-specific frontend code, plugins can implement a declarative `Controllable` interface:

```go
type ControlType string

const (
    ControlNumber ControlType = "number" // e.g. delay slider / stepper (-60s to +60s)
    ControlToggle ControlType = "toggle" // e.g. spoiler-free mode on/off
    ControlButton ControlType = "button" // e.g. "Force Refresh", "Test Celebration"
    ControlSelect ControlType = "select" // e.g. select active team
)

type ControlDefinition struct {
    Key     string      `json:"key"`
    Label   string      `json:"label"`
    Type    ControlType `json:"type"`
    Default any         `json:"default"`
    Current any         `json:"current"`
    Min     *float64    `json:"min,omitempty"`
    Max     *float64    `json:"max,omitempty"`
    Step    *float64    `json:"step,omitempty"`
    Options []string    `json:"options,omitempty"`
}

type Controllable interface {
    GetControls() []ControlDefinition
    SetControl(key string, value any) error
}
```

**How it works in practice:**
- A sports plugin exports a control definition: `{ Key: "stream_delay_seconds", Label: "TV Sync Delay (s)", Type: "number", Min: -60, Max: 60, Step: 1 }`.
- The Web UI queries `GET /api/plugins/controls` and dynamically renders a slider/stepper widget.
- When adjusted by the user, the UI sends `POST /api/plugins/nhl-live/controls {"stream_delay_seconds": 15}`.
- The plugin adjusts its internal event buffer or poll offset on the fly.

---

## Configuration Hot Reload

### File change detection

Watch the parent directory of `config.json` and reopen the file by name. Editors often save by renaming a temporary file over the original, which can invalidate a watch on the replaced file. Debounce bursts of events and skip identical contents. Native notifications are read-only and cheap for a small local directory. They use inotify on Linux and Raspberry Pi, kqueue on macOS, and `ReadDirectoryChangesW` on Windows. Consider a one- or two-second polling fallback for network mounts where remote edits may produce no local notification. [fsnotify platform support and FAQ](https://github.com/fsnotify/fsnotify)

### First release

- Reload playlist windows, priorities, the scheduling timezone, the default playlist, and rotation order and durations using existing board instances.
- Parse and validate a candidate config and resolve playlist references before applying it. Keep the last good config active through incomplete writes, a temporarily missing file, and validation failures. If a save includes fields that require a restart, report those fields and leave the entire edit pending.
- Let the scheduler apply the new schedule in one update. Cancel the current rotation, wait for any active render call to return, and start at the first board in the playlist selected for the current time or in the fallback rotation. This also interrupts a dynamic board with an unlimited slot. Preserving the current visit and elapsed time is a separate scheduling decision.
- Verify repeated saves by atomic replacement, recovery after invalid or missing files, and schedule changes during a long render or an unlimited slot.

### Follow-up work

- **Brightness.** Apply brightness changes by redrawing the current frame and preserving the current slot. Restore `display.brightness` when the last brightness window is removed.
- **Off-hours.** Re-evaluate sleep and wake immediately when the config changes, including when removing the last off-hours window while the display is asleep. The HUB75 worker prepares its real-time priority limit before dropping privileges when off-hours are configured at startup. Resolve that prerequisite before allowing a live edit to enable off-hours for the first time, and verify sleep and wake on a Raspberry Pi.
- **Board instances.** Initialize and wire changed or added boards before switching the rotation. Define cleanup for replaced or removed boards given the current `Init`-only lifecycle. Reject a failed replacement and keep the old rotation. Startup currently logs and skips some board failures.
- **Datasources and plugin settings.** Give replacement datasources their own cancellable lifetimes and account for shutdown, startup failures, and rewiring. Define how to validate and apply plugin settings safely because `Configure` operates on registered plugin instances.
- **Display settings.** Handle backend replacement and recovery after a failed reopen. The HTTP worker releases its listener on close. Changing panel dimensions requires reinitializing boards with the new dimensions.

---

## Multi-Size Display Support & Auto-Scaling

Displays come in many sizes (32×64, 64×64, 64×128, chained panels, etc.). The planned strategy:

- **Plugin-handled**: if the active display matches one of the board's `GetSupportedDimensions()` entries, call `Render()` and use the result directly — the board drew at native resolution.
- **Core auto-scaling fallback**: if the display size is not in the board's supported list, UDB core renders at the nearest supported size and scales the output image to fit. Default: nearest-neighbor (correct for pixel-art LED panels). Bilinear available as an opt-in.
- Boards authored for a "canonical" size (e.g. 64×32) get reasonable auto-scale on other panels for free.

**Config addition needed:** `display.scaling_mode` — `"nearest"` | `"bilinear"` | `"none"` (default `"nearest"`).

---

## Display Performance Follow-up

On a Pi Zero 2 W with a 64×32 HUB75 panel, a `top -H` sample showed one real-time UDB thread using about 64% of one core. This is consistent with the native matrix refresh thread; verify with on-device measurements before attributing the full cost to it.

- Check for visible tearing on hardware. The HUB75 worker now uses the back buffer returned by the native swap operation for the next frame.
- Profile board rendering and datasource work; consider avoiding unchanged clock and events redraws and repeated aircraft snapshot copies where measurements justify it.
- Lower priority: evaluate exposing a native refresh-rate limit and sleep-while-limiting, potentially alongside adjustable PWM bit depth. Measure CPU, color quality, brightness, and flicker on actual hardware; retain stable display behavior as the priority.

---

## Power Management & Display Sleep

Weekly off-hours are available in [configuration](CONFIGURATION.md#weekly-display-off-hours). HUB75 stops native refresh during these windows, and UDB pauses board rendering. Future power management can extend this with dimming, inactivity rules, and sensor inputs such as PIR motion or Home Assistant presence.

### Display Sleep Levels

1. **Software Blanking (Canvas Sleep):** Clears the canvas or renders solid black frames. Keeps matrix clocking active for instant wake-up.
2. **Hardware Sleep / Power Gating:** Disables the display output (e.g. driving HUB75 Output Enable high) or gates external power MOSFETs to eliminate power draw.
3. **Adaptive Brightness & Dimming:** Automatically dims the display (e.g. to 10–20% brightness) after an idle period before completely sleeping, or adjusts brightness dynamically using an ambient light sensor (I2C lux meter).

### Scheduler CPU & Render Throttling

Scheduled off-hours already pause board rendering, and sleep-aware datasources can reduce their activity. Extend these behaviors to any future inactivity or sensor-driven sleep states.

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

Core already routes datasource alert events to alert boards. A broader event bus could route additional structured events across subsystems; its contract and delivery semantics remain to be designed:

```go
type Event struct {
    SourceID  string          // e.g. "pir-motion", "nhl-live", "rotary-dial"
    Type      string          // "motion_detected", "button_press", "alert"
    Timestamp time.Time
    Payload   json.RawMessage // Optional structured data (e.g. lux reading, alert details)
}
```

### Core Event Routing

- **Alert Engine:** Consider integrating the existing queued alert mechanism with broader event routing.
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

Consider a layered approach to hardware coordination. Compiled-in plugins run in the same process, so managed handles and linting alone cannot prevent intentional bypasses. Kernel protections depend on the device and driver and need validation alongside HUB75's direct hardware access.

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

Managed handles and desktop mocks could help plugin authors keep hardware logic portable.

### 2. Linux Kernel Character Device Locking
Investigate claiming GPIO lines through Linux character devices (`/dev/gpiochip*` via `libgpiod`), including whether this coordinates with the HUB75 driver and other ways of accessing GPIO.

### 3. Ecosystem Tooling & Mocks
- **Desktop Mocks (`udb-plugin-library/testing`):** Provides simulated GPIO and I2C contexts so plugin authors can unit test hardware logic in CI on macOS/Windows without physical Raspberry Pi hardware.
- **Linter (`udb-lint`):** Flags forbidden direct hardware package imports (e.g. `go-rpio`, `periph.io`, raw `syscall`) and verifies `HardwareConsumer` usage.

---

## Sound Output & Auxiliary Actuators (Audio & GPIO Outputs)

UDB could trigger sound playback and physical actuators (e.g. goal horns, alert buzzers, strobe lights, relays) in response to datasource events.

### Sound Output & Display Driver Constraints

On single-board computers (like the Raspberry Pi), driving HUB75 LED matrices requires high-precision hardware timers (PWM / PCM) and direct memory access (DMA) to refresh the display without visual flicker. This imposes specific hardware constraints on audio:

1. **Onboard 3.5mm Analog Audio (Incompatible):**
   - The Raspberry Pi's onboard headphone jack relies on the same hardware PWM clock peripheral used by HUB75 drivers (`rpi-rgb-led-matrix`).
   - Running HUB75 requires disabling the onboard analog audio driver (`dtparam=audio=off` / blacklisting `snd_bcm2835`). Attempting to use analog audio causes severe display corruption and flickering.
2. **I2S DACs (GPIO Conflict):**
   - Digital I2S sound cards (e.g. MAX98357A amplifiers) require GPIO 18 (PCM CLK), GPIO 19 (PCM FS), and GPIO 21 (PCM DIN).
   - Standard HUB75 HATs/Bonnets already claim GPIO 18 for hardware PWM clocking/brightness control, causing a physical pin conflict.

### Supported Audio Solutions

- **USB Audio (candidate):** USB audio adapters and speakers avoid the direct GPIO conflicts described above. An ALSA playback implementation could provide goal sirens, alert chimes, or alarm tones.
- **Bluetooth Audio:** Streaming audio over Bluetooth to external soundbars or smart speakers.

### Auxiliary Outputs via GPIO (Buzzers, LEDs, Relays, Strobes)

Auxiliary physical actuators could be managed through the proposed hardware resource arbitration:

- **Active Piezo Buzzers:** Require a single digital output pin (`HIGH`/`LOW`) to sound beeps, goal horns, or alert chirps.
- **Notification Strobes & Relays:** Drive status LEDs, goal-light strobes, or relays triggering external 12V lighting.

#### Declaring Auxiliary Outputs

Plugins declare output requirements via `HardwareRequirement` with `DirectionOutput`:

```go
type HardwareRequirement struct {
    Name      string          // e.g. "goal_buzzer"
    Type      ResourceType    // ResourceGPIO
    Direction PinDirection   // DirectionOutput
}
```

Users map logical outputs to physical pins in `config.json`:

```json
{
  "hardware_outputs": {
    "goal_buzzer": { "type": "gpio", "pin": 24 },
    "alert_strobe": { "type": "gpio", "pin": 25 }
  }
}
```

Core could validate configured pins against HUB75 display lines and inject a managed `GPIOPin` handle supporting `.Write(bool)` operations.

### Multi-Actuator Event Fan-Out

Sound and auxiliary outputs hook directly into the **Unified Event Bus**, allowing a single event to fan out across multiple sensory outputs:

```
[ NHL Datasource ] ──► (Event: "goal_scored") ──► [ Unified Event Bus ]
                                                           │
                      ┌────────────────────────────────────┼────────────────────────────────────┐
                      ▼                                    ▼                                    ▼
             [ Alert Engine ]                     [ Audio Actuator ]                   [ GPIO Actuator ]
     (Switches display to Goal Board)        (Plays siren.wav on USB Audio)       (Pulses GPIO 24 Buzzer for 3s)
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
| Multiple displays | Drive more than one LED panel simultaneously |
| Animation caching | Cache pre-rendered `AnimatedBoard` frames in RAM |
| Multi-zone display | Split a large panel into regions, each showing a different board |
| gRPC/HTTP datasources | Built-in adapter so datasources can run on a separate machine |
| Additional hardware | Support e-ink, OLED, etc. via the `Display` interface |
| Animation streaming | `AnimatedBoard.Render()` returns frames one at a time rather than the full slice, capping peak memory for long animations |
| Canvas pooling | Reuse canvas allocations across frames rather than allocating per-render |
