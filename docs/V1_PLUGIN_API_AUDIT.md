# V1 plugin-library API audit

This records the audit of the coordinated development library at local commit
`370dca0`, together with the comment corrections made during this review. It is
not evidence of a published library release. Core's `go.mod` still pins library
`v0.15.0`, which does not contain the coordinated v1 contract. Freeze and
publish the reviewed library and compatible default plugins before updating
Core's pins and completing standalone release verification.

## Surface reviewed

| Surface | Review outcome |
| --- | --- |
| Root registry and plugin interfaces | Keep `Register`, `Registered`, `UdbPlugin`, the regular-board, alert-board and datasource capabilities, and `UdbCombinedPlugin`. `UdbCombinedPlugin` combines regular boards and datasources; alert-board support remains a separate capability. Registration is intended for package initialization. Factory maps create independent instances; Core owns selection and configuration. Clarified comments that board and datasource capabilities do not exclude each other. |
| Board, sizing and rendering types | Keep `Board`, `BoardSizer`, `StaticBoard`, `DynamicBoard`, `BoardCloser`, factory aliases, dimensions, sizing and scaling policies, `RenderContext`, `Animation` and `AnimationFrame`. Regular and alert boards use the selected initialization dimensions, which can differ from the physical display. Initialization can occur during a live edit. Frames remain board-owned, calls on one instance are serialized, and cancellation is cooperative. Corrected comments that implied initialization occurred only at startup or always used display dimensions. |
| Datasources and scheduling | Keep `Datasource`, `DatasourceFactory`, optional `SleepAwareDatasource`, `SchedulingDatasource`, `SchedulingField` and `SchedulingFact`. Readiness and lifecycle are explicit; cached facts are snapshots with exclusive expiry. Optional capabilities remain independent interfaces rather than new requirements on existing plugin implementations. |
| Alerts | Keep `AlertDatasource`, `AlertPublisher`, `AlertEvent`, `AlertBoard`, its factory and renderer. Event identifiers and JSON payloads are plugin contracts; Core routes them by datasource and type. A true publish result means queued, not displayed. Clarified event validation, concurrency, dimensions, cancellation and frame ownership in public comments. |
| Rendering helpers | Keep `LineOrigin`, alignment types, `HorizontalScroll`, `DrawRow`, `StillAlert`, `IntroThenDetails`, and the GIF options, limits, decoder and animation frame API. Alert helpers are for finite visits. GIF limits validate the encoded input, frame dimensions and count, and the composited cache budget before decompression. Decoding and composition still use temporary memory. Pi GIF stress and final limit review remain release gates. |
| Font helpers | Keep bitmap styles, options, constructors and fitting/selection functions; the existing `UdbFonts` methods; and the public `vt323`, `montserrat`, `silkscreen`, `pixelifysans`, `notoemoji`, `notosanssymbols` and `notosanssymbols2` font packages. Internal font implementation packages are not public API. The README describes glyph fallback, scale fitting and font selection. Review bundled font licenses and notices with the release artifacts. |

Keep the existing freetype-backed font signatures through v1. Keep display
names out of the required `AlertBoard` interface. If Core later needs an alert
board's display name, it can use an optional library capability. Add
`GIFLimits.MaxEncodedBytes` before tagging v1.

No exported symbol or signature was removed during this review. Public structs
are source compatibility commitments: downstream code may use unkeyed literals,
so adding even an optional-looking field can break compilation. The misleading
`RenderContext` comment promising new fields was removed; keyed literals are
recommended but are not a license to break existing unkeyed uses. Future
capabilities should use separate interfaces and documented fallback behavior.

Development verification: the complete library test suite and Core scheduler
tests passed with the race detector in the coordinated workspace. A temporary
standalone plugin module built and tested with `GOWORK=off` and a local replace
for this library; its module graph and package dependencies did not include
Core. This verifies the development contract only, not a published release.

## Render-timeout decision

Do not add a configurable per-render timeout for v1. Core cancels a visit
context at its deadline or interruption and discards frames returned afterward.
It does not call a board again or close it while its current method is running.
A separate timeout can ask a cooperative method to return sooner, but cannot
force an in-process method to stop; continuing with that instance or closing it
concurrently would violate the ownership contract. It therefore cannot promise
that rotation, alerts or shutdown recover from a hung plugin. Isolating such a
plugin would require a separate design.

For renders that do return, Core logs after three consecutive dynamic-frame
overruns and applies a 10 ms delay on an overrun, capped by the visit deadline
and interruption; datasource wakeups do not bypass it. This prevents a tight
render loop, not a blocked call.
Plugin authors must avoid unbounded render-path I/O and honor cancellation. The
Pi benchmark should assess reproducible overruns and whether additional
cooperative limits are warranted later; no hard real-time or recovery guarantee
is implied by this decision.

## Remaining release checks

- Run the Pi Zero 2 W workload, cancellation and GIF stress scenarios. Review
  the helper's provisional limits and investigate reproducible regressions.
- Verify library tests and a standalone plugin using the **published** library,
  then pin the released library and default-plugin versions in Core and pass
  `GOWORK=off make test`. A local `go.work` or a local replace is development
  evidence only.
- Review the exact release revisions, package notices, minimum Go versions and
  plugin compatibility documentation. Confirm no unintended API or generated
  files enter the release. Publication remains a separate release action.
