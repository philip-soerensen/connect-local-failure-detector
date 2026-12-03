# Changelog

## 0.4.2

Frames come from Connect's snapshots or, for a camera that only streams RTSP,
from the extension itself; taking them needs no permission. Answers the notes
of the 0.3.26 review. (0.4.0 and 0.4.1 were local test builds and were never
released.)

- **RTSP picture source.** Connect makes no pictures out of an RTSP stream (a
  camera's `stream_url` only feeds the live view), so a printer whose camera
  only streams RTSP, such as the Buddy3D camera, had nothing to score. On the
  Spaghetti tab a printer's **Picture source** is now either Connect's pictures
  of its camera or an **RTSP address**: the extension takes one frame per check
  interval with the server's ffmpeg, only while the printer prints (always with
  `detect_only_printing` off), and scores it. The frames stay in the
  extension, so taking them needs no permission on the printer; `operate` is
  used for pausing only. Routes `GET /rtsp-sources`,
  `GET/POST/DELETE /rtsp-sources/{printer}` (observe/operate of the caller on
  the printer); addresses in `rtsp-sources.json` in the data directory.
- The address is typed on the tab and kept by the extension, never read back
  from the server's masked camera settings; a password sent back as `xxxxx`
  keeps the stored one, and the mask is refused as a password (review note 1).
- A camera that refuses the login is not asked again until new credentials are
  saved; other failures back off up to 5 minutes. Passwords are masked in every
  answer and log line, ffmpeg's messages included.
- The picture source panel shows the source in use at all times and says
  "Not saved yet" while a choice on it is not saved.
- **Every read route checks its caller** (review note 2): `GET /status`,
  `/history`, `/frames/{name}`, `/printer-settings` and `/rtsp-sources` answer
  only about printers the caller may observe; listings leave the rest out, a
  frame of another printer answers 404.
- **Model hosts in the manifest** (review note 3): `model_url` defaults to the
  Obico model on www.obico.io, `prototypes_url` to the PrintGuard prototypes on
  raw.githubusercontent.com, and the PrintGuard encoder has an `egress` entry
  for raw.githubusercontent.com. A test fails the build if a built-in model URL
  is missing from `module.yaml`.
- **Retired** (review note 3): the HTTP-snapshot client (so no redirects to
  refuse) with its `camera_snapshot_hosts` option, and the 0.3.x built-in
  feeder (`/feeders`), which pushed frames into a Connect camera and needed an
  `operate` grant on it. A printer it fed shows a notice on the Spaghetti tab.
  `camera-pusher.sh` drops the `~/.bashrc` token fallback and is marked legacy.
- New option `camera_hosts`: an optional allowlist of RTSP camera hosts, named
  by the RTSP `egress` entry (ports 554 and 322, from the process).
- Frame images are always answered in full, so the server no longer logs
  "response status code does not allow body" for the browser's cache checks.

## 0.3.26
- Version bump for the 0.3.25 feature set (sidebar pages, tab cleanups, stats reset,
  doc + dark-theme fixes). No code changes beyond the version.

## 0.3.25
- Two sidebar pages under the extension's menu: **Guide** (how it works, AI-written
  warning, model credits, ffmpeg note) and **Operator permission** (why the operate
  grant is needed, and a ready-to-copy curl per printer built from the server origin
  and printer ids; the API token stays a placeholder because it is shown only once).
- Spaghetti tab: the permission banner now shows the full curl command for this
  server and printer; history frames are marked FAIL iff their smoothed score reaches
  the currently chosen warn threshold; the free-text RTSP URL field is gone — the
  camera's own registered stream URL is used; camera section simplified.
- Scoring statistics (frames, detections, max confidence, smoothed) reset when a
  print job settles, so one print's numbers do not carry into the next.
- Frame JPEGs are deleted when they fall out of the 10-frame history window
  (locked in with a unit test).

## 0.3.24
- Every scored frame logs `frame scored` with the model's inference time
  (`took`), failures log it too; throttled frames log at debug.

## 0.3.23
- The global settings page no longer shows a free-text `model` field: the
  model is picked with the `use_printguard` switch. The struct field stays so
  config blocks written by older releases (with a `model:` key) still decode
  (ReadSettings refuses unknown keys); a leftover key applies while the
  switch is off.

## 0.3.22
- Switching the model from the Spaghetti tab now also switches model_url/sha
  (effective() re-resolves), so the sha self-heal drops stale cached weights
  of the previously selected model and re-downloads the right file.

## 0.3.21
- Global model picker is a bool switch (`use_printguard`); manifest option
  types have no enum, so a dropdown is not possible on the host-rendered page.

## 0.3.20
- Fix execConv panic on model switch: run() rejects input tensors whose size
  does not match the model's declared input shape (unit-tested), and
  onSnapshot recovers from panics so one bad frame cannot crash the module.

## 0.3.19
- POST /settings from the Spaghetti tab now names the printer, and the module
  checks the caller may operate THAT printer (operate_resource on the module
  kind is only required for direct API calls without a printer). Fixes the
  model dropdown resetting: users with operate on the printer can switch.


## 0.3.18
- Check interval is now two-level: global min_interval_seconds is explicitly the
  DEFAULT (labelled as such); each printer's Spaghetti tab sets its own
  interval via the new /printer-settings route, which supersedes the default.


## 0.3.17
- Fix the settings-write permission check: `operate` is device-only in the
  host authz vocabulary; the module resource now checks `operate_resource` on
  resource_kind (was 403 for everyone, so the tab dropdown reset).


## 0.3.16
- ffmpeg requirement now also in the camera egress `why`, so it appears in the
  install/update dialog's "reaches outside" section, not just the listing.


## 0.3.15
- Review fixes: POST /settings and POST /feeders now require the caller to
  operate the module / the printer (accessapi + routesapi.PrincipalOf).
  GET /feeders never returns the camera token, only token_set.
  ffmpeg RTSP grabs accept only rtsp(s):// and run with -protocol_whitelist.
  HTTP snapshot fetches are limited to hosts declared in the new
  camera_snapshot_hosts option (also an egress entry), body-capped and timed
  out. Model downloads have a 5-minute timeout. UI camera list goes through
  host.client. ffmpeg requirement noted in the listing summary.


## 0.3.14
- Docs and UI placeholders no longer mention any specific port/address (web UI
  documented as :8080, camera as rtsp://<camera-ip>/live).


## 0.3.13
- Spaghetti tab: camera picker is a dropdown of the cameras registered on the
  instance for the printer (fetched from the host API; the module wire cannot
  list cameras by design). RTSP URL remains as an optional override.
- Model dropdown label "Model (global)".

## 0.3.12
- Model is one global option: the Spaghetti-tab choice now persists and
  overwrites the global config; changing it on the extension settings page
  clears the tab override (last writer wins, survives restarts).

## 0.3.11
- Fixed dropdown snap-back: run-time overrides (model etc.) are now persisted
  by setPatch with validation.

## 0.3.10
- Fixed history images 404ing: frame pruning sorted by the wrong field after a
  seq reset and deleted the newest frames; seq is now recovered on load,
  pruning sorts by embedded timestamp, and dead entries are dropped.

## 0.3.9
- Model dropdown (obico default) via bind:value; defaults obico / 30 s /
  alert 0.2 / pause 0.4; history and frames capped at the last 10 entries.

## 0.3.6
- PrintGuard preprocessing now matches upstream exactly: sliding short-side
  squares (max score), Pillow-style triangle downscale, luminance, ImageNet
  norm. Validated against onnxruntime reference on a live spaghetti frame
  (0.449 vs 0.457).

## 0.3.5
- Fixed feeder-start race (store created after watch started); model preloaded
  at startup; failed downloads retried instead of sticky.

## 0.3.4
- Cached model with wrong sha256 is re-downloaded (model switch self-heal);
  byte-identical duplicate frames skipped.

## 0.3.3
- Fixed sync.Mutex self-deadlock in printingNow; model cache on its own mutex.

## 0.3.0
- Dual models: printguard + obico; pure-Go ONNX engine; per-printer camera
  feeder; Spaghetti device tab.
