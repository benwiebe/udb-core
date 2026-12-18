# Live configuration and web management

Core reloads local board, alert board, scheduling, and power edits from `config.json`. The browser Boards and Playlists editors share that validation and scheduler handoff. See the [configuration reference](CONFIGURATION.md#editing-while-udb-runs) for the live fields and reload messages.

## Configuration storage

Keep one `config.json` for local and browser edits. Users can continue to inspect, back up, or restore their full setup as one document. The Playlists editor updates playlist settings. The Boards editor updates regular boards, alert boards, and standalone overrides. Both preserve fields outside their editing scope. The browser receives the editable projection and status. Credentials and other startup settings stay out of browser responses.

Revisit SQLite when users need durable revision history, named profiles, or transactions spanning several objects. A future design with a static base and managed data needs to cover how users find settings, understand precedence and references, and back up and restore the effective config. SQLite can commit a document and its history together, while UDB still needs its own scheduler handoff. [SQLite application file format](https://www.sqlite.org/appfileformat.html)

## Pi runtime identity

Core uses the same non-root account and the same config access across display backends. It opens display sessions through `udb-display`. On Linux, `sudo ./udb` and a root-started systemd service use the same bootstrap. It launches Core as the invoking user or the account selected by `--run-as`, and can authorize a display worker's initial hardware setup. See the [display driver privilege plan](DISPLAY_DRIVER_PRIVILEGE_PLAN.md).

File reload needs Core to be able to read `config.json` after each save. Browser saves also need to create and rename files in its parent directory. Check these permissions under the confirmed runtime identity and report failures at save time, since permissions can change after startup. For a service, keep the executables outside the writable config directory and use that directory as the working directory. [Linux rename permissions](https://man7.org/linux/man-pages/man2/rename.2.html#ERRORS)

## Validation and application

Core reuses schedule construction at startup and on reload. Candidate preparation resolves board instances, compiles playlists and fact-based overrides, and validates power settings. Core retains configured board rows alongside initialized instances so errors can distinguish an unknown board ID from a board that failed to initialize.

- **Live fields.** `boards`, `alert_boards`, `scheduling`, and `power_management` reload in one transaction. The timezone applies to playlists, off-hours, brightness windows, and datasource wake timing. Changes to plugin settings, datasources, display settings, and management settings need a restart.
- **Local edits.** Core watches the parent directory and rereads by filename after a short debounce. It falls back to polling if the watch fails. It tracks observed file revisions separately from the scheduler's acknowledgment so duplicate events cause no extra applies. A mixed edit stays pending as a whole. The browser pauses saves while a restart-required edit is pending so the editor's board catalog matches the running instance. [fsnotify file-watching guidance](https://github.com/fsnotify/fsnotify#faq)
- **Browser edits.** Core validates the candidate before writing. Serialize saves and require the revision the form was opened with, using `ETag` and `If-Match`. Reread `config.json` before committing and return a conflict if it changed. Use a private temporary file in the same directory, sync the file, rename it over the previous version, and sync the directory. Submit the prepared plan directly after the write and deduplicate its watcher event. Prefer one editor at a time, since independent filesystem writers can still race the final rename. [HTTP conditional requests](https://www.rfc-editor.org/rfc/rfc9110.html#section-13.1.1) · [Linux file and directory sync](https://man7.org/linux/man-pages/man2/fsync.2.html)
- **Scheduler handoff.** The scheduler accepts plans serially. A rotation edit takes effect after the current render returns and any active alert finishes. Pending deliveries for unchanged alert bindings retain their order. Removed or changed bindings lose their pending deliveries. A power-only edit can change brightness and redraw the current frame without restarting the visit, or change whether the display should be awake at all. A slow render can leave a save pending. A process restart loads the persisted schedule.

## Temporary display power controls

The Now screen supports **Wake now**, **Off now**, and **Resume schedule**. It shows the worker’s last reported power state, the next scheduled transition, and any pending or failed power change. An override expires at the next scheduled sleep or wake boundary. The browser uses a one-hour duration when there is no future boundary. Scheduled brightness still applies while the panel is awake, and sleep-aware datasources follow the effective state. A change to off-hours clears the override so the newly saved schedule applies immediately. The override lives in memory and clears on restart.

## Browser management

The Playlists screen can create and remove playlists, set their name and priority, choose the default, arrange visits to initialized boards, and edit weekly windows. Conditions stay attached to their original playlists or visits when they move. Existing board overrides stay in the config. The editor reports validation errors, scheduler acknowledgment, and restart-required changes.

Core serves the packaged React app and API on port 8081 by default. Operators can disable management or change its listen address. The server checks `Host` against the local IP and port used by the connection and requires a matching `Origin` on writes. Vite serves the app during development and proxies the API to a local Core. The HTTP display preview has its own listener. Live panel mirroring can follow once the editor is useful on hardware.

1. File reload uses shared validation and scheduler handoff. The Now screen adds temporary power controls on the home network.
2. The Playlists editor writes a single config file and reports conflicts on stale edits. On a Pi, reorder a playlist, check the new rotation on the panel, and confirm it survives a restart under the runtime account.

## Live board instance editing

The Boards screen manages regular boards, alert boards, and fact-based override rules. Its catalog uses factories from plugins that configured successfully at startup and datasources that started successfully. Regular board compatibility uses `GetDatasourceType()` and `Datasource.GetType()`. Alert compatibility uses the event types declared by the alert board and datasource. The advanced editor accepts a raw JSON object for board-specific settings. [Board and datasource factories](PLUGIN_AUTHORING.md#plugin-entry-point)

### Prepare, save, and apply

1. Core reuses unchanged instances, including when only a compatible board ID or visit duration changes. Changes to a board's factory, plugin JSON, or datasource binding create a fresh instance with the current display dimensions. Configured rows that could not initialize at startup can remain in the file for later repair or removal. [Board candidate preparation](../internal/plugins/boardruntime.go)
2. Core checks changed rows, datasource compatibility, and affected playlist and override references. The editor links to Playlists when a board still has playlist visits and identifies override rules that must be retargeted or removed. A failed browser edit leaves the file and running configuration intact. A failed local file reload leaves the running configuration intact and reports the error. [Board saves](../internal/config/board_edits.go)
3. Browser saves check the file revision and persist the candidate before submission. The scheduler accepts the latest validated plan after the current render and active alert finish. It swaps the fallback roster, playlists, overrides, alert bindings, and power settings as a unit. An intentionally empty roster displays black between alerts. A plan can apply during off-hours while the panel stays asleep. [Scheduler handoff](../internal/scheduler/reload.go)

### Plugin contract

Core uses the existing regular and alert board factories and `Init` methods. It initializes a fresh instance for a changed candidate and can release the old instance after its final use. The bundled boards need no explicit teardown. A third-party board that owns a goroutine, subscription, or other persistent resource may need a cleanup capability in `udb-plugin-library` once a concrete lifecycle requirement is identified.

Browser editing for brightness and off-hours windows can follow. Keep hardware startup settings and credentials editable by the operator until there is a concrete browser workflow for them.
