# UDB v1.0.0 release notes — draft

This is a release-candidate draft, not an announcement of a published release.
Versions, artifacts, verification results, and links must be finalized before
publication. The coordinated library and default-plugin versions are not yet
pinned to published v1-compatible releases in Core.

UDB v1 brings a plugin-based display runtime, management UI, and matched display
worker bundle to Raspberry Pi deployments. The default build contains Samples
and Temporal; users can build in additional plugins.

## Highlights

- Display boards through playlists, fact-based overrides, alerts, manual
  playback controls, weekly display off-hours, and brightness schedules.
- Manage boards, alert bindings, playlists, and playback from a browser. Core
  reports startup and board availability; selected configuration changes apply
  while it runs. Datasource, plugin, display, and management changes need a
  restart.
- Use HUB75 hardware or a software HTTP preview. Core and the display worker
  are separate matched executables; the Linux launcher supports privileged
  hardware setup while Core runs under a non-root account.
- Board and datasource contracts support cancellable startup and rendering,
  readiness, cleanup, dynamic frames, typed alerts, and opt-in scheduling facts.
  Core validates frames and scales compatible native sizes using nearest-neighbor
  without stretching or cropping.

## Before upgrading

Review the [configuration reference](CONFIGURATION.md), the
[plugin authoring guide](PLUGIN_AUTHORING.md), and the
[matched-bundle upgrade and rollback procedure](SETUP.md#install-upgrade-and-roll-back-a-matched-bundle).
Plugin authors must build against the released v1 plugin-library contract when
it is available; older plugins can require changes. An omitted board duration
uses the documented default, while an explicit `0` holds the board indefinitely.

The management UI is enabled on all interfaces by default. Anyone who can
reach it can operate UDB unless access is restricted. The setup guide covers
binding, disabling, optional Basic Auth, and the need for encrypted transport on
untrusted networks.

Management returns HTTP 421 for hostnames such as `localhost` or
`raspberrypi.local` unless their browser origins are in `allowedOrigins`.
The HTTP preview listens on `127.0.0.1:8080` by default. To enable remote
viewing, set `display.listen` explicitly. The preview has no authentication.

Building Core requires Go 1.27.5 or later. The release bundle includes
third-party notices, with a separate archive for the matching source inputs.

## Known limitations

A hanging plugin call can stall board rotation, delay manual sleep and
scheduled off-hours, and prevent a clean shutdown. A plugin panic can exit
Core. Management Basic Auth credentials are readable on the network over
plain HTTP.

## Release verification still required

- Publish the compatible library and default-plugin versions, pin them in Core,
  and pass standalone `GOWORK=off make test` and plugin checks.
- Complete the Pi Zero 2 W HUB75 default-plugin checks, representative
  hockey/flights benchmark, and GIF stress measurements.
- Review notices, inspect matching binary and corresponding-source archives,
  rebuild from the release source inputs on a clean machine, and check the
  packaged UI and rollback.
- Add final version-specific download links, checksums, known limitations, and
  verification results after the release inputs are fixed.
