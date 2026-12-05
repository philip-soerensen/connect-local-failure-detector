# Changelog

## 0.5.0

**No ffmpeg, no RTSP.** (0.4.4 and 0.4.5 were never published; their
changes are part of this release.)

- **The RTSP picture source is gone, and with it ffmpeg.** A Buddy3D camera
  now sends its pictures to Connect itself through Prusa's **Buddy3D camera**
  extension, and they reach this extension like any other camera's. The
  module connects to no camera and runs no other program. The
  `camera_hosts` and `camera_streams` settings, the RTSP section of the
  Spaghetti tab and the RTSP egress are removed; an update drops the two
  settings. The camera logins the RTSP source kept (`rtsp-sources.json`, and
  a `.tmp` copy if one was left) are deleted from the data folder. The guide page and the tab say how to give a
  printer a camera whose pictures Connect records.
- **A camera named `rtsp` is a camera like any other.** A history frame is
  shown only to a caller who may observe its printer and its camera, whatever
  the camera is called; frames the RTSP source of 0.4.x took stay hidden
  until they leave the history.
- **A printer's scores are shown only to who may see its cameras.**
  `GET /status` shows a print's frame statistics only to a caller who may
  observe every camera they were made from, and the camera a retired 0.3.x
  feeder used only to a caller who may observe it.
- **Pausing is reported as it happened.** "Paused by module" shows only when
  the printer took the pause, and one pause is sent per print: a refused
  pause is not sent again. When a person resumes a print the module paused
  (the printer read paused and then printing again, or printing two minutes
  after the pause), detection starts afresh and can pause it again if the
  failure persists, also when detection runs outside prints.
- A snapshot of a camera bound to no printer is ignored; it was taken for a
  printer named like the camera.
- `model_sha256` and `prototypes_sha256` are read in any case and with or
  without a `sha256:` prefix. A digest that is not 64 hexadecimal digits is
  shown as the model's error and nothing is downloaded, instead of the whole
  model again at every retry.
- A frame's photo is kept only up to 1000 KiB, which one module answer can
  carry; a larger frame is still scored.
- The README's settings table, the routes and the OpenAPI document (with the
  private 403 and 404 answers) match the code.

## 0.4.5

0.4.4 was not published; 0.4.5 is 0.4.4 with these changes:

- The guide page names the authors of the two detection models without
  linking to their repositories: the extension's pages link to nothing
  outside Prusa Connect.
- The RTSP connection check no longer lists two cloud providers' metadata
  addresses by number. It still refuses loopback, link-local (where cloud
  metadata services usually are), NAT64, 6to4 and Teredo addresses, and the
  extension only ever connects to a host an administrator listed in
  `camera_hosts`.
- One internal error message of the model runtime is worded differently.

## 0.4.4

(0.4.3 was a local test build and was never released.)

- **Detection and pausing are set per printer.** `enabled`, `pause_on_failure`,
  `alert_threshold` and `pause_threshold` set on a printer's Spaghetti tab are
  that printer's own and change no other printer; a request must name the
  printer and needs operate on it. No run-time request changes what every
  printer gets: the server-wide values (including the model, the default
  check interval and tiling) are the extension's options, set on its settings
  page, and the server-wide `enabled` remains a master switch a printer cannot
  override. The tab shows the values that apply to its printer and the model
  read-only. Server-wide values earlier versions stored from a printer's tab
  are no longer applied. Per-printer settings and the history are written
  atomically, and the server-wide thresholds and interval are range-checked.
- **The administrator assigns each printer its RTSP stream.** The new
  `camera_streams` setting holds `<printer-id>=<host>/<path>` entries, and
  `camera_hosts` lists the hosts those streams may be on (the declared
  egress). A printer's frames come only from the stream assigned to it, read
  again before every frame; on the Spaghetti tab a person who may operate the
  printer only turns the RTSP source on and types the camera's user name and
  password. Nobody picks a host or a path on a tab, so the operator of one
  printer cannot use another printer's camera. A source saved by 0.4.2 keeps
  its user name and password; its stream is now the assigned one.
- **RTSP cameras: the extension reads the stream itself, and ffmpeg has no
  network access.** For each frame the extension opens one TCP connection,
  to the camera's host on port 554, and speaks RTSP itself, logging in with
  Digest only (Basic would send the password readable); a redirect (to this
  host or any other) or a stream description naming another host never
  leads to a second connection. It takes the first complete H.264 or H.265
  keyframe, checks the coded picture size its parameter sets declare (at
  most 4096 pixels a side and 4096 by 2160 in all, before any cropping),
  and hands only those bytes to ffmpeg on its stdin, which decodes them with
  one thread. ffmpeg may open nothing but its pipes, and no address or
  credential is on any command line. What a camera sends never reaches a log
  line, and a fault while reading it fails that frame only. Only `rtsp://`
  is accepted, on port 554 or with no port; a host ffmpeg and the check could
  read differently (such as `host:8080:554`) is refused, and so are
  loopback, link-local, NAT64, 6to4, Teredo and cloud-metadata addresses,
  also when a name resolves to one at connect time. At most two grabs run at
  once, each bounded to 20 seconds, and a printer's interval is at least 5
  seconds.
- **No credential is shown.** The user name and password are shown only as
  `xxxxx`, and the assigned stream with everything but its host hidden.
  Errors and log lines carry fixed sentences only, never the address or what
  a camera or ffmpeg said.
- **Logins are not retried.** A camera that refuses the user name or
  password is not asked again until other credentials are saved, and then,
  while the extension runs, not before five minutes have passed, whatever is
  saved or removed in between; saving the same credentials again changes
  nothing.
- **A camera's frames are shown only to who may see the camera.** The
  history and its frame photos need observe on the printer and on the
  Connect camera that took the frame (a camera is a device of its own); a
  frame of the printer's RTSP stream needs the printer alone. The history no
  longer shows where Connect stored a snapshot, and frame photos are served
  with `X-Content-Type-Options: nosniff`.
- **Every route but `/healthz` refuses a request that names no caller**,
  before anything is asked or read.
- **No printer can crowd out another**: each printer keeps its own last 10
  scored frames (photos up to 2 MiB, 200 entries in all), so a busy printer
  never pushes another's history out; a printer's own check interval may be
  longer than the server-wide default, never shorter; and one frame per
  printer is scored at a time. `/status` no longer waits for a model
  download.
- **Model downloads** are fetched over https:// on port 443 only, without any
  proxy from the environment, follow redirects only to the GitHub hosts the
  Obico model is served from (now declared under egress), are capped at
  1 GiB, and are never started without a pinned sha256: a third-party
  `model_url` or `prototypes_url` needs `model_sha256` or
  `prototypes_sha256`. A failed download is tried again after 10 minutes, not
  for every frame, and changing the model settings loads the new model
  without a restart. Cached files are always verified, and model files are
  kept only in the extension's own data directory.
- **Frames are bounded**: a frame declaring more than 4096 pixels a side or
  4096 by 2160 in all is not decoded, and at most two snapshots are read at
  once, after the cheap checks.
- The `failure.alert` event names no printer, camera, score or time, since
  the host delivers it to every viewer of the extension: it says that a
  printer alerts, and the Spaghetti tab says which.
- The retired 0.3.x feeder's addresses and tokens are removed from the data
  directory. The grant command shown on the tab and the Operator permission
  page names the extension's own principal and no longer turns TLS
  verification off. Frame photos load from a literal `/frames/` address.

## 0.4.2

RTSP cameras are reworked: the extension now takes their frames itself and
needs no permission for it. (0.4.0 and 0.4.1 were local test builds and were
never released.)

- **RTSP cameras, reworked.** As in 0.3.x, a printer whose camera only streams
  RTSP, such as the Buddy3D camera, gets its frames from the RTSP stream with
  the server's ffmpeg. 0.3.x pushed those frames into a Connect camera, which
  needed an `operate` grant on it and read the stream address from the camera's
  settings, where Connect masks passwords. Now the extension scores the frames
  itself: on the Spaghetti tab a printer's **Picture source** is either
  Connect's pictures of its camera or an **RTSP address**, typed there and kept
  by the extension. Frames are taken only while the printer prints (always
  with `detect_only_printing` off). Taking them needs no permission on the
  printer; `operate` is used for pausing only. Routes `GET /rtsp-sources`,
  `GET/POST/DELETE /rtsp-sources/{printer}` (observe/operate of the caller on
  the printer) replace `/feeders`; addresses live in `rtsp-sources.json` in the
  data directory.
- A password shown as `xxxxx` and sent back unchanged keeps the stored one, and
  the mask is refused as a password. A camera that refuses the login is not
  asked again until new credentials are saved; other failures back off up to 5
  minutes. Passwords are masked in every answer and log line, ffmpeg's messages
  included.
- The picture source panel shows the source in use at all times and says
  "Not saved yet" while a choice on it is not saved.
- **Every read route checks its caller**: `GET /status`, `/history`,
  `/frames/{name}`, `/printer-settings` and `/rtsp-sources` answer only about
  printers the caller may observe; listings leave the rest out, a frame of
  another printer answers 404.
- **Model hosts in the manifest**: `model_url` defaults to the Obico model on
  www.obico.io, `prototypes_url` to the PrintGuard prototypes on
  raw.githubusercontent.com, and the PrintGuard encoder has an `egress` entry
  for raw.githubusercontent.com. A test fails the build if a built-in model URL
  is missing from `module.yaml`.
- **Removed**: the HTTP-snapshot client and its `camera_snapshot_hosts` option
  (a camera with an HTTP snapshot address needs no extension: add it as a
  generic camera with `snapshot_url`). A printer the 0.3.x feeder fed shows a
  notice on the Spaghetti tab.
- New option `camera_hosts`: an optional allowlist of RTSP camera hosts, named
  by the RTSP `egress` entry (ports 554 and 322, from the process).
- The warning now reads "100% vibecoded, mostly by Mistral Vibe".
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
- Fixes: POST /settings and POST /feeders now require the caller to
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
