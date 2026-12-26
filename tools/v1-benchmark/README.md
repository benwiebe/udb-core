# Manual v1 representative benchmark

This is a synthetic, repeatable workload for the Pi Zero 2 W and a 64×32
HUB75 panel. It uses 11 regular boards, five alert boards and eight datasource
instances: two clocks, two offline hockey snapshots, a synthetic readsb feed,
a scripted hockey alert source, and two sample interval-alert sources. The
shared deployment described in the v1 handoff has seven sources; this workload
has eight to exercise two independent default-plugin alert routes. It is an
approximation, not a playback of the original deployment or its network load.
No captured flight data, local addresses or credentials are included.

The hockey event source injects synthetic goal and penalty payloads into the
**real hockey alert boards**. It does not exercise NHL/PWHL feed parsing,
alert reconciliation, corrections, or the hockey demo as an alert publisher.
The aircraft feed exercises the flights readsb polling and flyover detector.
The event source and its HTTP server are for this benchmark only. Neither is a
default plugin. A process restart establishes a fresh event baseline and does
not replay previous hockey events.

## Build and prepare

Use the coordinated development `go.work` with sibling library, samples,
Temporal, hockey and flights checkouts at the intended revisions. On the Pi,
run `make build` to build the matching Linux launcher and display worker. Then
create a separate run directory accessible to Core's non-root account, copy the
built `udb` and `udb-display` there, and run from the repository root:

```sh
sh tools/v1-benchmark/build-core.sh /absolute/path/to/run/udb-core
cp tools/v1-benchmark/config.json /absolute/path/to/run/config.json
```

The script builds and embeds the management UI using Node.js 22.12 or newer
and npm. It uses a temporary Go build overlay to link the synthetic source,
samples, Temporal, hockey and flights; it does not edit plugin imports or Go
module files. Build the three executables from the same Core revision. Adjust
only the copied config for the panel's GPIO mapping and brightness. The example
binds management to loopback, and its synthetic feed to 127.0.0.1:18080.
Start `python3 tools/v1-benchmark/readsb_fixture.py` as the normal user on the
Pi. In the run directory, use the [documented HUB75 startup](../../docs/SETUP.md#running-udb),
usually `sudo ./udb`; Core runs unprivileged. For a software-only smoke check,
change the copied config's display type to `stub` and run `./udb-core` directly.

Record the exact Core and sibling revisions, dependency and native matrix
versions, build inputs, Pi model, OS, panel, mapping and power supply, and note
any config changes. Save run output outside the repository. The fixture and
management ports must be free. A fresh fixture starts with the aircraft outside
the radius and no hockey events.

## Measurement

`measure.py` runs on Linux, reading `/proc` for the explicitly supplied Core and
display worker PIDs; it does not discover or restart processes. It records
VmRSS and VmHWM in KiB, process start ticks to detect PID reuse, wall clock and
monotonic timestamps, and unavailable samples. Start it after the processes
exist and leave it running through shutdown:

```sh
python3 tools/v1-benchmark/measure.py mark --output /path/to/run.jsonl startup-request
# Start UDB; find the actual udb-core and udb-display PIDs, including an elevated worker.
python3 tools/v1-benchmark/measure.py collect --core CORE_PID --display DISPLAY_PID --output /path/to/run.jsonl
# In a second terminal, mark the first usable rotation frame, not the splash:
python3 tools/v1-benchmark/measure.py mark --output /path/to/run.jsonl first-frame
```

Substitute numeric PIDs and real output paths. Record the first-frame marker as
soon as the panel displays a usable regular board. If it appears before the
collector starts, mark it first and start collection afterward. Mark
`goal-trigger` immediately before sending `/goal`, then `goal-visible` when the
goal first appears. Repeat with `penalty-trigger` and `penalty-visible`. Mark
`shutdown-request` immediately before stopping UDB and `shutdown-complete` only
after Core and its display worker exit. Operator reaction time, fixture polling
(up to one second under normal conditions), and marker timing are included in
these manual measurements; use video and a shared clock if finer precision is
needed. A command response or queued event is not proof of a visible alert.

Stop the collector with Ctrl+C after shutdown and run:

```sh
python3 tools/v1-benchmark/report.py /path/to/run.jsonl
```

The report pairs markers by order and reports peak observed VmHWM and the last
RSS sample for each PID. Identify a steady interval in the raw JSONL and record
its RSS separately; the final sample is not automatically a settled value.
Sampling can miss a process that exits before the first sample. Investigate
unavailable samples or changed process start ticks, and repeat if they affect a
result. Do not combine records from different boots: monotonic timestamps are
comparable only within one boot. Keep a separate file per run.

## Scenarios

1. Start the fixture and UDB. Check management `GET /api/status` and logs for
   eight ready sources and 11 regular plus five alert boards. Observe a full
   playlist rotation. A ready status does not prove an alert was shown.
2. After readiness, post `curl -X POST http://127.0.0.1:18080/goal`; record
   the trigger and visible markers. Wait for the visit to finish, then repeat
   for `/penalty`. Repeat both after recovery. Keep events separated so they do
   not expire behind other alerts. Sample interval alerts also occur after 10
   and 11 minutes and then repeat; record them if they occur during the run.
3. Allow at least one successful aircraft poll outside the 5 km radius, then
   post `/inside` and observe a flyover alert and the nearby-aircraft override.
   Post `/outside` and wait for another successful poll before repeating. Check
   the regular rotation resumes. Feed timestamps are generated on each request.
4. Post `/outage` for an aircraft HTTP 503 outage. Verify the failure is
   visible, unrelated boards continue, and no crash or hang occurs. Post
   `/outside` to recover and allow for polling backoff. Repeat outage/recovery
   and confirm the aircraft board recovers. `GET /state` exposes fixture state;
   it does not confirm a poll was received. Hockey events remain available
   during a readsb outage.
5. Use the management UI to sleep and wake the display repeatedly; check the
   panel, rotation, alert behavior and recovery. Exercise weekly off-hours in a
   separate copied config with a window near the test time. Restore the original
   copied config for comparisons. Exercise a browser save, service stop and
   restart, and matched-bundle rollback as required by the release gates.
6. Record startup-to-first-usable-frame, goal and penalty latencies, shutdown
   time, peak and settled Core and worker RSS, scenario outcomes and failures.
   Compare with a pre-change baseline only when hardware and workload are
   comparable. Run GIF stress separately. No hardware results are included here.

The fixture's `GET /events` returns recent scripted hockey events and
`GET /state` returns the aircraft state. POST `/goal` and `/penalty` assign
increasing IDs; the benchmark source polls once per second and skips events
already present at startup. Commands are local only. For unsuccessful runs,
record missing or late alerts explicitly rather than treating absence of a
marker as a passing result. The Core log records each event ID and whether Core
accepted it for queuing; queuing still does not prove it was displayed. The
fixture retains the latest 100 events. If the fixture is restarted, restart Core
too, because event IDs reset when the fixture exits.
