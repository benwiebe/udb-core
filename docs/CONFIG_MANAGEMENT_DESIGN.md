# Live configuration and web management proposal

Core reloads local scheduling and power edits from `config.json`. The proposed browser editor will use the same schedule validation and handoff. See the [configuration reference](CONFIGURATION.md#editing-while-udb-runs) for the live fields and reload messages.

## Configuration storage

Keep one `config.json` for local and browser edits. Users can continue to inspect, back up, or restore their full setup as one document. The first browser editor updates only the `scheduling` section of the saved document and preserves the other fields, including plugin JSON. The browser receives the editable projection and status. Credentials and other startup settings stay out of browser responses.

Revisit SQLite when users need durable revision history, named profiles, or transactions spanning several objects. A future design with a static base and managed data needs to cover how users find settings, understand precedence and references, and back up and restore the effective config. SQLite can commit a document and its history together, while UDB still needs its own scheduler handoff. [SQLite application file format](https://www.sqlite.org/appfileformat.html)

## Pi runtime identity

Core uses the same non-root account and the same config access across display backends. It opens display sessions through `udb-display`. On Linux, `sudo ./udb` and a root-started systemd service use the same bootstrap. It launches Core as the invoking user or the account selected by `--run-as`, and can authorize a display worker's initial hardware setup. See the [display driver privilege plan](DISPLAY_DRIVER_PRIVILEGE_PLAN.md).

File reload needs Core to be able to read `config.json` after each save. Browser saves will also need to create and rename files in its parent directory. Check these permissions under the confirmed runtime identity and report failures at save time, since permissions can change after startup. For a service, keep the executables outside the writable config directory and use that directory as the working directory. [Linux rename permissions](https://man7.org/linux/man-pages/man2/rename.2.html#ERRORS)

## Validation and application

Reuse schedule construction at startup and on reload. Compile each candidate against the already initialized boards and datasource field catalogs. The result is one immutable plan for playlists and fact-based overrides. No plugin API changes are needed. Retain the configured board catalog alongside initialized instances so errors can distinguish an unknown board ID from a board that failed to initialize.

- **Live fields.** `scheduling` and `power_management` reload together. The timezone applies to playlists, off-hours, brightness windows, and datasource wake timing. Changes to the top-level board list, plugin settings, datasources, alert boards, and display settings need a restart.
- **Local edits.** Core watches the parent directory and rereads by filename after a short debounce. It falls back to polling if the watch fails. It tracks observed file revisions separately from the scheduler's acknowledgment so duplicate events cause no extra applies. A mixed edit stays pending as a whole. The future browser editor should show pending changes and pause saves while a restart-required edit is pending, so it validates against the board catalog that will be used. [fsnotify file-watching guidance](https://github.com/fsnotify/fsnotify#faq)
- **Browser edits.** Validate the proposed schedule before writing. Serialize saves and require the revision the form was opened with, using `ETag` and `If-Match`. Reread `config.json` before committing and return a conflict if it changed. Use a private temporary file in the same directory, sync the file, rename it over the previous version, and sync the directory. Submit the prepared plan directly after the write and deduplicate its watcher event. Prefer one editor at a time, since independent filesystem writers can still race the final rename. [HTTP conditional requests](https://www.rfc-editor.org/rfc/rfc9110.html#section-13.1.1) · [Linux file and directory sync](https://man7.org/linux/man-pages/man2/fsync.2.html)
- **Scheduler handoff.** The scheduler accepts plans serially. A rotation edit takes effect after the current render returns and any active alert finishes. Pending alerts retain their place while the display stays awake. A power-only edit can change brightness and redraw the current frame without restarting the visit, or change whether the display should be awake at all. A slow render can leave a save pending. A process restart loads the persisted schedule.

## Temporary display power controls

The scheduler supports temporary awake and asleep overrides and a return to the schedule. A browser control can request a wake during off-hours and show when the override ends. The override expires at the next scheduled sleep or wake boundary or an earlier requested deadline. An installation with no future boundary requires a duration. Scheduled brightness still applies while the panel is awake, and sleep-aware datasources follow the effective state. A change to off-hours clears the override so the newly saved schedule applies immediately. The override lives in memory and clears on restart.

## First browser screen and delivery

Build a single Rotation screen with the current playlist and board, display sleep state, and the result of the last configuration change. Let users add and reorder initialized boards with configured IDs within playlists, set visit lengths and weekly windows, and choose the default playlist. Preserve any existing conditions and overrides when the form saves, including conditions attached to an entry when it moves. Return field-level validation errors and show whether a save is waiting for the scheduler or has applied. Report restart-required external edits with the relevant field names.

Serve the screen and its API together on an opt-in management listener. Keep that listener separate from the existing HTTP display preview and give it an explicit shutdown lifecycle. Bind to loopback by default, and use an authenticated HTTPS reverse proxy for browser access from another device. Check the allowed Host and Origin for writes and expose only scheduling fields and status. Live panel mirroring can follow once the editor is useful on hardware.

1. Ship the shared validation and scheduler handoff with file reload. Exercise invalid and replaced files, an unlimited visit, a blocked render, active and queued alerts, and saves during off-hours.
2. Ship the Rotation screen and single-file saves. Verify stale browser edits, failed writes, persistence after restart, and post-startup identity and write permissions on a Pi. The first end-to-end check is to reorder a playlist in the browser, see it take effect on the panel, and confirm the order survives a restart.

Brightness and off-hours windows can be added to the browser editor after the rotation controls. For board and datasource management, first define how Core validates a replacement against plugin contracts and rolls back a failed change. Keep hardware startup settings and credentials editable by the operator until there is a concrete browser workflow for them.
