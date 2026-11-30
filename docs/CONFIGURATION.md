# Configuration Reference

UDB reads `config.json` from the working directory.

## Top-Level Structure

```json
{
  "display":     { ... },
  "plugins":     [ ... ],
  "datasources": [ ... ],
  "boards":      [ ... ],
  "scheduling":  { ... },
  "power_management": { ... }
}
```

---

## `display`

Controls the physical (or virtual) display.

| Field | Type | Required | Default | Description |
|-------|------|----------|---------|-------------|
| `type` | string | No | `hub75` on Linux, `stub` elsewhere | Display backend to use. See [Display Types](#display-types). |
| `width` | int | Yes | — | Panel width in pixels |
| `height` | int | Yes | — | Panel height in pixels |
| `brightness` | int | No | `100` | Brightness from 1 to 100. Hardware display only. |
| `gpio_mapping` | string | No | `"regular"` | GPIO wiring layout. See [GPIO Mappings](#gpio-mappings). |
| `scale` | int | No | `1` | Pixel scale multiplier for the `http` display. A value of `4` makes each LED pixel 4×4 in the browser preview. |
| `disable_hardware_pulsing` | bool | No | `false` | Disable hardware-generated pulses for the `hub75` display. |

### Display Types

| Value | Platform | Description |
|-------|----------|-------------|
| `hub75` | Linux only | Real Hub75 LED matrix hardware |
| `http` | Any | Browser preview at `http://localhost:8080` that streams PNG frames. |
| `stub` | Any | No-op display for testing without hardware. |

### GPIO Mappings

These correspond directly to the `HardwareMapping` values in [hzeller/rpi-rgb-led-matrix](https://github.com/hzeller/rpi-rgb-led-matrix):

| Value | Description |
|-------|-------------|
| `regular` | Direct GPIO wiring (default) |
| `adafruit-hat` | Stock Adafruit RGB Matrix Bonnet or HAT |
| `adafruit-hat-pwm` | Adafruit Bonnet or HAT with the anti-flicker hardware modification |
| `regular-pi1` | Original Pi 1 pin layout |
| `classic` | Older wiring variant |
| `classic-pi1` | Older wiring, Pi 1 |

### Example

```json
"display": {
  "type": "hub75",
  "width": 64,
  "height": 32,
  "brightness": 80,
  "gpio_mapping": "adafruit-hat"
}
```

Development example with pixel scale:

```json
"display": {
  "type": "http",
  "width": 64,
  "height": 32,
  "scale": 8
}
```

---

## Weekly display off-hours

Add `power_management.off_hours` to put the display to sleep on a weekly schedule. UDB reads this schedule at startup. An empty `off_hours` list or an omitted section leaves the display on around the clock.

```json
{
  "scheduling": {
    "timezone": "America/Toronto"
  },
  "power_management": {
    "off_hours": [
      { "days": ["sun", "mon", "tue", "wed", "thu"], "start": "23:00", "end": "07:00" },
      { "days": ["fri", "sat"], "start": "23:30", "end": "09:00" }
    ]
  }
}
```

- `scheduling.timezone` is an optional IANA timezone. By default UDB uses the device's local timezone.
- Each window starts at `start` and finishes just before `end`. Use 24-hour `HH:MM` times with distinct start and end values.
- `days` names the days the window starts, using `sun`, `mon`, `tue`, `wed`, `thu`, `fri`, and `sat`. Omit `days` for a daily window. An `end` earlier than `start` falls on the next day.
- The display sleeps whenever any window matches. Rules follow the local clock through daylight saving transitions, matching both occurrences of a repeated minute and skipping nonexistent minutes.

During off-hours, UDB pauses board rendering while datasources stay active. HUB75 closes the matrix and stops its native refresh thread. UDB raises the real-time priority limit before the driver drops privileges so a new refresh thread can start on wake. The HTTP preview shows a black frame during sleep. On wake, the rotation starts again at the first board.

## Weekly brightness schedule

Use `power_management.brightness_schedule` to set HUB75 brightness while the display is awake. Put it in the same `power_management` section as any `off_hours` windows.

```json
{
  "power_management": {
    "brightness_schedule": [
      { "start": "19:00", "end": "23:00", "brightness": 15 }
    ]
  }
}
```

Brightness windows use the same `days`, `start`, `end`, and `scheduling.timezone` rules as off-hours. Set `brightness` to an integer from 1 to 100. The lowest matching scheduled value applies when windows overlap. Outside those windows, UDB uses `display.brightness`, which defaults to 100.

When the level changes, UDB redraws the current frame and keeps its place in the rotation. Off-hours take precedence. The first frame after wake uses the brightness scheduled at that time. Brightness changes apply to HUB75, and the HTTP preview shows the original board colors. HUB75 continues scanning while dimmed.

---

## `plugins`

Optional settings for plugins compiled into UDB. The default build includes Samples and Temporal. Both can omit their top-level `plugins` entries. Refer to compiled plugins by ID in `boards` and `datasources`.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | Yes | Unique identifier for this plugin. Used to reference the plugin from boards and datasources. Must match `GetId()` in the plugin. |
| `config` | object | No | Plugin-specific settings passed to `Configure()` at startup. |

---

## `datasources`

Named datasource instances. Boards reference these by the `id` you give them here.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | Yes | Your name for this datasource instance. Referenced by boards via the `datasource` field. |
| `plugin` | string | Yes | The `id` of the plugin that provides this datasource. |
| `datasourceId` | string | Yes | The datasource identifier within the plugin (from `GetDatasourceMap()`). |
| `config` | object | No | Arbitrary JSON passed to the datasource during `Init(config)`. |

### Example

```json
"datasources": [
  {
    "id": "local-time",
    "plugin": "udb-plugin-temporal",
    "datasourceId": "current-time"
  }
]
```

---

## `boards`

The ordered list of boards to display. UDB cycles through them in sequence.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `plugin` | string | Yes | The `id` of the plugin that provides this board. |
| `boardId` | string | Yes | The board identifier within the plugin (from `GetBoardMap()`). |
| `durationSeconds` | int | No | How long to show this board before advancing to the next. `0` or omitted behaves differently per board type — see below. |
| `config` | object | No | Arbitrary JSON passed to the board during `Init()`. |
| `datasource` | string | No | The `id` of the datasource to wire to this board. If omitted, the core will attempt to auto-match by type. |

### durationSeconds = 0 behavior by board type

| Board type | Behavior when `durationSeconds` is 0 or omitted |
|------------|--------------------------------------------------|
| `static` | Renders once then immediately advances to the next board. The image is shown for only one display cycle before the loop moves on. |
| `animated` | Plays through all frames exactly once, then advances to the next board. |
| `dynamic` | Renders frames indefinitely until the process stops. Set a positive duration to advance to another board. |

For `static` and `animated` boards, set `durationSeconds` to control how long they hold before advancing.

### Example

```json
"boards": [
  {
    "plugin": "udb-plugin-samples",
    "boardId": "rainbow",
    "durationSeconds": 5
  },
  {
    "plugin": "udb-plugin-temporal",
    "boardId": "clock-date",
    "durationSeconds": 10,
    "datasource": "local-time"
  }
]
```

---

## Datasource Auto-Matching

If a board's `datasource` field is omitted, UDB compares the board's required datasource type (from `board.GetDatasourceType()`) against all loaded datasources' types (from `datasource.GetType()`). If exactly one match is found, it is used automatically. If zero or multiple matches are found, a warning is logged — provide an explicit `datasource` field to resolve ambiguity.

---

## Complete Example

Copy [config.json.example](../config.json.example) to `config.json` for a rotation using both default plugins. It displays a rainbow for five seconds, then the Pi's local time and date for ten seconds. The example is set up for a 64×32 HUB75 panel with a stock Adafruit Bonnet or HAT. Set `display.type` to `http` to preview the same rotation in a browser.
