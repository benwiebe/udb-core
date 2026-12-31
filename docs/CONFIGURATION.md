# Configuration Reference

UDB reads `config.json` from the working directory.

## Top-Level Structure

```json
{
  "display":     { ... },
  "plugins":     [ ... ],
  "datasources": [ ... ],
  "boards":      [ ... ],
  "alert_boards": [ ... ],
  "scheduling":  { ... },
  "power_management": { ... },
  "management": { ... }
}
```

## Editing while UDB runs

Core validates changes to `boards`, `alert_boards`, `scheduling`, and `power_management` together when you save `config.json`. Use one file edit to update boards and their playlist or override references together. A timezone change updates playlist, off-hours, and brightness timing in the same transaction. Live board edits use plugins that configured successfully at startup and datasources that started successfully.

A rotation edit waits for the current render to return and any active alert to finish. The scheduler then starts at the first eligible board in the selected rotation. Queued alerts retain their order for unchanged alert bindings. Removed or changed alert bindings drop their previously queued deliveries. With no eligible regular board, UDB displays black while it waits for an alert or a new rotation. A power-only edit preserves the current visit while the display stays awake. Changes apply during off-hours without waking the panel unless the power schedule now calls for it.

Check the UDB log for `config reload applied`. `config reload queued` means the scheduler is waiting to take the change. If the file is incomplete, missing, or invalid, UDB keeps the running configuration and tries again on the next save. Duplicate JSON keys are rejected, including inside plugin settings. Unknown Core fields are ignored with path-specific warnings in logs and the editor; plugin settings are opaque to Core. Editors preserve unknown fields attached to their original objects when reordering. An ambiguous nested condition edit is rejected rather than discarding unknown settings. Changes to `display`, `plugins`, `datasources`, `startup`, `rendering`, or `management` require a restart. The `config reload requires restart` log names the affected sections. If one save includes both live changes and restart-required changes, the whole save waits for restart.

## `management`

UDB enables management by default and listens on all network interfaces on port `8081`. Open `http://<pi-ip>:8081` on your phone. UDB accepts requests addressed to the IP the connection reached, so a change to the Pi’s IP does not require a config edit. Use this listener on a trusted home network. Anyone who can connect can operate the display.

Set `management.listen` to change the port (`":8090"`) or bind to one IP. The following example makes management available only on the device itself.

```json
"management": {
  "listen": "127.0.0.1:8081"
}
```

To disable management entirely, set `"management": { "enabled": false }`. Restart UDB after changing either setting.

Add `allowedOrigins` to permit browser-facing DNS names or HTTPS proxy origins:
`"allowedOrigins": ["http://scoreboard.home.arpa:8081"]`. The request Host must
match the configured origin; write requests must also carry that origin. A proxy
must preserve the browser-facing Host. If it handles authentication, bind Core
to loopback and protect both the UI and API at the proxy.

Optional `"basicAuth": {"username": "operator", "password": "replace-me"}`
requires the browser prompt for the entire UI and API. Store the real credential
only in your private config file, with restrictive permissions. Basic Auth over
plain HTTP exposes credentials and traffic to observers; use HTTPS or an encrypted
tunnel on less trusted networks. These settings require a restart.

**Wake now** and **Off now** temporarily override the panel’s power. The override ends at the next scheduled sleep or wake, or after one hour when the schedule has no transition. **Resume schedule** clears it immediately. Overrides are held in memory.

The **Playback** section on **Now** shows the active playlist and playback mode.

- **Play playlist** selects a playlist for the chosen duration. It can play outside its weekly windows and still uses the playlist and visit conditions. Automatic selection runs while the chosen playlist has no eligible visits.
- **Pin board** holds a regular board for the chosen duration or until you select **Resume automatic playback**.
- **Jump to board** starts the selected visit in the active playlist or fallback rotation. The following eligible visit comes next. Each occurrence of a repeated board has its own position in the picker.

Display power takes precedence over playback. Alerts can interrupt a pin, and a pin takes precedence over saved board overrides. Saved overrides still take precedence over playlists. A new pin or playlist selection replaces the previous temporary mode. Start a playlist, pin, or jump while the display is awake. A timed selection can expire during an alert or display sleep. Playback changes clear on restart and leave `config.json` unchanged.

Open **Playlists** to create or rename playlists, add and reorder initialized boards, set visit lengths and weekly windows, and choose the default playlist. An empty duration uses the board’s configured duration. A duration of `0` holds the board indefinitely. Board instances need IDs in the top-level `boards` section before they can appear in the editor.

Open **Boards** to add, edit, remove, or reorder regular boards and alert boards. Regular board order sets the fallback rotation. Choose from the board types provided by plugins configured at startup and compatible running datasources. Set an ID to make a regular board available to playlists and overrides. Use **Advanced configuration** to edit the board-specific settings as a raw JSON object.

The overview shows datasource startup readiness, timeouts and recovery, plus
unavailable or disabled board instances. Datasource readiness refers to the
initial snapshot and is not a continuous connection-health indicator. A board
that fails three consecutive visits is disabled until reinitialized or restarted.
When Core immediately selects the same failed regular board again, it pauses
briefly before retrying.

Use **Saved override rules** under **Boards** to select a target, set priority and visit length, and build conditions from fields exposed by running datasources. Before deleting a regular board, follow the **Playlists** link to remove its visits, then retarget or delete any override rules that use it. An intentionally empty regular rotation is allowed once its references are resolved.

**Save boards** and **Save playlists** write to the existing `config.json`. Core’s runtime account needs write access to its parent directory. **Saved · waiting for scheduler** means the edit is on disk and awaiting scheduler acknowledgment. If another tab or file editor saves first, **Reload** loads the newer revision. Edits requiring a restart pause browser saves until you restart or revert them.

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
| `listen` | string | No | `127.0.0.1:8080` | HTTP preview listener. Set it to an address and port to share the preview. Anyone who can reach it can view the frames. |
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
  "scale": 8,
  "listen": "127.0.0.1:8080"
}
```

---

## Weekly display off-hours

Add `power_management.off_hours` to put the display to sleep on a weekly schedule. UDB reevaluates the schedule on save. An empty `off_hours` list or an omitted section leaves the display on around the clock.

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

During off-hours, UDB pauses board rendering. Sleep-aware datasources reduce background polling and return to normal activity five minutes before a scheduled wake, or immediately when the panel wakes early. Short off-hours ending within five minutes leave datasource polling at its normal rate. HUB75 closes the matrix and stops its native refresh thread. The worker prepares its real-time priority limit on every startup so it can start a new refresh thread on wake. The HTTP preview shows a black frame during sleep. On wake, the rotation starts again at the first board.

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

## Time-based playlists

Use `scheduling.playlists` to choose which boards run at different times. A playlist lists board instances by their top-level `id`, in display order. The following example uses the `clock` and `rainbow` IDs in [config.json.example](../config.json.example).

```json
{
  "scheduling": {
    "timezone": "America/Toronto",
    "playlists": [
      {
        "id": "morning",
        "windows": [{ "start": "07:00", "end": "11:00" }],
        "boards": [{ "board": "clock", "durationSeconds": 20 }, { "board": "rainbow" }]
      },
      {
        "id": "weekend",
        "priority": 10,
        "windows": [{ "days": ["sat", "sun"], "start": "09:00", "end": "10:30" }],
        "boards": [{ "board": "rainbow" }, { "board": "clock" }]
      }
    ]
  }
}
```

- Windows use the same [timezone, days, and overnight rules](#weekly-display-off-hours) as off-hours. A playlist matches when any of its windows matches.
- The matching playlist with the highest `priority` wins. Priority defaults to `0`. Equal-priority playlists activated by weekly windows alone must have disjoint windows. In the example, the weekend playlist takes over at 09:00 on Saturday and Sunday, and the morning playlist returns at 10:30.
- When no eligible playlist matches, UDB uses the top-level `boards` in their configured order. Set `scheduling.default_playlist` to a playlist ID to choose an explicit fallback. A playlist without activation criteria can serve as that fallback.
- An entry can override `durationSeconds` for that visit. Omit the field to inherit the board's duration. Explicit `0` holds the board indefinitely. You can reference the same board more than once in a playlist.
- Playlist IDs must be unique and each playlist needs at least one board. Board references must resolve to initialized boards with unique top-level IDs.

When the active playlist changes, UDB ends the current visit after any in-flight render returns and starts the new playlist at its first entry. The current visit continues while the same playlist wins. Off-hours take precedence, and on wake UDB starts the playlist that applies at that time.



### Playlist and board conditions

Add `when` to a playlist to activate it based on a datasource fact. A playlist
with both `windows` and `when` needs a matching window and condition. A playlist
with only `when` can match at any time. When matching playlists share a priority
and at least one has a `when` condition, the first eligible playlist in config
order wins.

Add `when` to a board entry to show it only while that condition matches. An
ineligible entry is skipped, and a playlist with no eligible entries yields to
the next matching playlist. Both forms use the same
[condition syntax](#combine-conditions) as board overrides, including `all`,
`any`, `equals`, `lte`, and `gte`.

This example assumes a readsb datasource named `local-aircraft` and configured
boards named `flight-details`, `close-flight`, and `clock`. The aircraft
playlist runs during the day when a fresh track is within 20 km. Inside that
playlist, the close-flight board joins the rotation within 5 km.

```json
{
  "scheduling": {
    "timezone": "America/Toronto",
    "default_playlist": "normal",
    "playlists": [
      {
        "id": "aircraft",
        "priority": 10,
        "windows": [{ "start": "07:00", "end": "22:00" }],
        "when": { "datasource": "local-aircraft", "field": "nearest_distance_km", "lte": 20 },
        "boards": [
          { "board": "flight-details", "durationSeconds": 10 },
          {
            "board": "close-flight",
            "durationSeconds": 10,
            "when": { "datasource": "local-aircraft", "field": "nearest_distance_km", "lte": 5 }
          }
        ]
      },
      { "id": "normal", "boards": [{ "board": "clock" }] }
    ]
  }
}
```

When the current board's entry becomes ineligible, its visit ends after the
current render returns. Changes to other entries leave the current visit and
its duration in place. Give regularly rotating entries a positive duration
so newly eligible entries get a turn.

An explicit `default_playlist` honors its `when` and entry conditions when used
as the fallback, regardless of its weekly windows. If that leaves the display
with no eligible boards, it shows black and checks again on the next scheduling
evaluation. The implicit fallback still includes all initialized boards, so use
an explicit default playlist when a board should appear only under a condition.
Board overrides take precedence over playlist selection. Off-hours take
precedence over both.

## Data-driven board overrides

Use `scheduling.board_overrides` to give specific boards precedence while a
datasource fact is true. A rule names a board's configured `id`, a datasource's
configured `id`, and a field exposed by that datasource. The datasource can
also be the board's regular data source. See the plugin's documentation for
supported fields and values.

This scheduling section assumes `clock`, `sens-scoreboard`, and
`charge-scoreboard` are configured boards. Wire the two scoreboards to
`sens-game` (NHL) and `charge-game` (PWHL), respectively.

```json
{
  "scheduling": {
    "default_playlist": "normal",
    "playlists": [
      { "id": "normal", "boards": [{ "board": "clock" }] }
    ],
    "board_overrides": [
      {
        "board": "sens-scoreboard",
        "priority": 10,
        "durationSeconds": 12,
        "when": { "datasource": "sens-game", "field": "phase", "equals": "live" }
      },
      {
        "board": "charge-scoreboard",
        "priority": 10,
        "durationSeconds": 12,
        "when": { "datasource": "charge-game", "field": "phase", "equals": "live" }
      }
    ]
  }
}
```

When both games are live, the scoreboards alternate and skip the normal
playlist. If one enters intermission, the other can stay on. The clock returns
when neither rule matches. To show the scoreboards only during live play, omit
them from every normal playlist and set an explicit `default_playlist`. The
implicit fallback includes all initialized boards.

The highest matching priority wins and the default priority is `0`. Tied
boards alternate in config order. A board with several matching rules appears
once at its highest priority. Its rules at the same priority must agree on
duration. Omit `durationSeconds` to inherit the board's default. An override
always needs a positive duration.

A new tied board joins after the current visit. A higher-priority board or loss
of eligibility can end the visit as soon as the current render returns. When no
rule matches, UDB returns to the next entry of the interrupted playlist if it
still applies. A different active playlist starts at its first entry.
Off-hours take precedence, and UDB checks current facts again on wake.

### Combine conditions

A comparison uses `datasource`, `field`, and one operator.

- `equals` compares a JSON boolean or a string from the field's enum.
- `lte` matches a numeric fact at or below the threshold. `gte` matches
  at or above it. Use a finite JSON number in the field's documented unit.
  For example, `{"datasource":"local-aircraft","field":"nearest_distance_km","lte":5}`
  matches a fresh aircraft position within 5 km of the datasource's reference location.

An `all` group requires every child to match. An `any` group requires at least
one. Groups must be nonempty and may contain other groups or comparisons from
different feeds. Use an `all` group with separate `gte` and `lte` comparisons
to set both ends of a numeric range. Missing or expired facts fail their
comparisons, including equality to `false`.

Add this third rule to give the Senators scoreboard priority during live
overtime or a home power play:

```json
{
  "board": "sens-scoreboard",
  "priority": 20,
  "durationSeconds": 12,
  "when": {
    "all": [
      { "datasource": "sens-game", "field": "phase", "equals": "live" },
      {
        "any": [
          { "datasource": "sens-game", "field": "period_type", "equals": "overtime" },
          { "datasource": "sens-game", "field": "power_play", "equals": "home" }
        ]
      }
    ]
  }
}
```

---

## `plugins`

Optional settings for plugins compiled into UDB. Use the `plugin` field in `datasources`, `boards`, or `alert_boards` to reference a plugin by ID. UDB calls `Configure()` only for plugins referenced by those entries. An entry in `plugins` supplies settings when the plugin is referenced. The default build includes Samples and Temporal, which can both omit their `plugins` settings entries.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | Yes | Unique plugin identifier used by datasources, boards, and alert boards. Must match `GetId()` in the plugin. |
| `config` | object | No | Plugin-specific settings passed to `Configure()` at startup. |

---

## `rendering`

`scaling` restricts board scaling to `none`, `up`, `down`, or `both` (the
default). A board's own policy can restrict this further. Core preserves the
aspect ratio, uses whole-number upscale or reciprocal whole-number downscale,
and centers the result with black padding. Downscaling can lose text detail.

There is no per-render timeout setting. Core cancels a render when its visit
ends or is interrupted, but a plugin must respond to cancellation. A render
that does not return can delay rotation, alerts, edits, and shutdown. Check the
log and restart with the affected plugin fixed or omitted if this happens.
Repeated dynamic-frame overruns produce a warning and a short backoff; that
backoff does not interrupt a render that is still running.

## `startup`

Both values are optional positive integers in seconds. `timeoutSeconds` defaults
to 30 and caps the datasource startup wait. `datasourceTimeoutSeconds` defaults to 10 and
sets the per-datasource deadline, which includes initialization, start, and
initial readiness. A datasource can override its deadline with
`startupTimeoutSeconds`; the global deadline still takes precedence. A source
that starts but becomes ready after its deadline continues refreshing and can
recover without a restart.

## `datasources`

Named datasource instances. Boards reference these by the `id` you give them here.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | Yes | Your name for this datasource instance. Referenced by boards via the `datasource` field. |
| `plugin` | string | Yes | The `id` of the plugin that provides this datasource. |
| `datasourceId` | string | Yes | The datasource identifier within the plugin (from `GetDatasourceMap()`). |
| `startupTimeoutSeconds` | integer | No | Positive per-instance startup deadline in seconds. Defaults to `startup.datasourceTimeoutSeconds`. |
| `config` | object | No | Arbitrary JSON passed to the datasource during `Init(ctx, config)`. |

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

The configured board instances, in fallback rotation order.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `id` | string | For playlist references | The user-defined identifier for this board instance. |
| `plugin` | string | Yes | The `id` of the plugin that provides this board. |
| `boardId` | string | Yes | The board identifier within the plugin (from `GetBoardMap()`). |
| `durationSeconds` | int | No | How long to show this board before advancing to the next. Omitted defaults to 10 seconds; explicit `0` holds the board indefinitely. |
| `config` | object | No | Arbitrary JSON passed to the board during `Init()`. |
| `datasource` | string | No | The `id` of the datasource to wire to this board. If omitted, exactly one configured datasource must match the required type; unknown configured datasource types prevent automatic selection. |

An indefinite static visit holds its image; an indefinite dynamic visit continues
rendering frames. Either can be interrupted by a schedule change, off-hours,
or shutdown.

If a board repeatedly returns invalid frames or rendering errors, Core retries on
its next visit and disables that instance after three consecutive failed visits.
Correct its settings and reinitialize it, or restart Core, to retry.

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

## `alert_boards`

Alert boards are optional and appear only when their datasource emits the event
type declared by the board plugin. Each entry names the plugin's alert board
factory and the configured datasource instance. An incompatible datasource
produces a startup configuration error. Alert boards use their own factory
list and never enter a playlist, the fallback rotation, or board overrides.

Example for a plugin that provides a flyover alert:

```json
{
  "datasources": [
    {
      "id": "local-aircraft",
      "plugin": "flight-plugin",
      "datasourceId": "aircraft",
      "config": { "flyoverAlerts": { "radiusKm": 3 } }
    }
  ],
  "alert_boards": [
    {
      "plugin": "flight-plugin",
      "boardId": "flyover",
      "datasource": "local-aircraft",
      "minDurationSeconds": 10,
      "config": { "showAltitude": true }
    }
  ]
}
```

The datasource's plugin-specific `config` controls event detection. The alert
board's `config` controls presentation. The event supplies its requested
duration and expiry. Optional `minDurationSeconds` and `maxDurationSeconds`
clamp the requested display time. Use positive whole seconds and keep the
minimum at or below the maximum. For example, a five-second alert with a
ten-second minimum is shown for ten seconds.

Alerts interrupt the current visit and run in arrival order. The queue holds
up to 32 pending events, removing expired entries before accepting a new one.
When the queue fills with fresh events, new arrivals are rejected and logged.
An event that matches multiple boards visits them in config order, subject to
expiry before each visit. Once a visit begins, it uses its full effective
duration unless off-hours or shutdown intervene.

When the queue drains, UDB picks the currently applicable playlist or override
again. If the rotation still applies, it continues at the next eligible
entry. A different playlist starts at its first eligible entry. UDB discards
alerts during scheduled off-hours and startup. A setup with only alert boards
holds a blank frame between visits.

## Datasource Auto-Matching

If a board's `datasource` field is omitted, UDB compares the board's required datasource type against all configured datasource instances. Automatic binding requires exactly one compatible instance, even if another compatible instance is unavailable. If a datasource failed initialization and its type is unknown, automatic binding is unsafe and requires an explicit `datasource` field. An explicit binding must exist and have the required type. Boards whose required datasource is unavailable are omitted until they can be prepared.

---

## Complete Example

Copy [config.json.example](../config.json.example) to `config.json` for a rotation using both default plugins. From 07:00 to 09:00 local time it shows the clock for twenty seconds, then the rainbow for five seconds. The rest of the day it shows the rainbow for five seconds, then the clock for ten seconds. The example is set up for a 64×32 HUB75 panel with a stock Adafruit Bonnet or HAT. Set `display.type` to `http` to preview the same rotation in a browser.
