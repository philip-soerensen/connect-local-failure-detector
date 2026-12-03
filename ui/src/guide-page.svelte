<script lang="ts">
  // The Guide page: a compact how-it-works for a new user, in the extension's
  // own sidebar entry. No props: the route is the whole context.
  import StreamHints from './stream-hints.svelte';
</script>

<div class="page">
  <h1>Failure Detector — guide</h1>

  <blockquote class="warn">
    <strong>Warning: this project was 100% vibecoded, mostly by Mistral Vibe.</strong> I have tried to
    direct it and test as best I can, but consider this potential AI slop and take your
    precautions. I did it because it was fun, but it should not be shared without this
    disclaimer. However, it works on my machine!
  </blockquote>

  <h2>How it works</h2>
  <ol>
    <li>While a printer is printing, Connect records its camera's pictures (the camera's own
      <code>snapshot_every</code> cadence) and the extension scores each one. A camera that
      only streams RTSP, such as the Buddy3D camera, has no pictures by itself: give the
      printer an <strong>RTSP picture source</strong> and the extension takes the frames itself
      with the server's <strong>ffmpeg</strong> (see “Setting up a camera” below).</li>
    <li>Each stored frame is scored by an <strong>on-device AI model</strong>, chosen on the
      extension's settings page or the Spaghetti tab:
      <ul>
        <li><strong>obico</strong> (default) — the AGPL-3.0 reference detector, ~200 MB</li>
        <li><strong>printguard</strong> — a ~5 MB ShuffleNetV2 encoder + prototype classifier,
          fast on CPU</li>
      </ul>
      The model file is downloaded once, sha256-verified, and runs in-process (pure Go, no
      external runtime).</li>
    <li>Scores are smoothed (EWMA) per printer. At or above the alert threshold (default 0.2)
      a <code>failure.alert</code> event is published; at or above the pause threshold
      (default 0.4) the print is paused — <em>only if the operator grant exists</em>
      (see the “Operator permission” page).</li>
    <li>The Spaghetti tab on each printer's page shows the last 10 scored frames with photos,
      lets you tune this printer's thresholds, check interval, detection and pausing (each
      applies to that printer only), and shows live statistics. The model applies to every
      printer, so changing it needs permission to operate the extension itself.</li>
  </ol>

  <h2>Setting up a camera</h2>
  <p>A camera Connect already records pictures of (its <code>snapshot_every</code> setting, such as
    a camera with an HTTP <code>snapshot_url</code>) needs nothing: leave the picture source on
    <strong>Connect's pictures of the camera</strong>.</p>
  <p>For a camera that only streams RTSP, such as the Buddy3D camera:</p>
  <ol>
    <li>An administrator assigns the printer its stream on the extension's settings (Settings,
      Extensions): <code>&lt;printer-id&gt;=&lt;camera host&gt;/&lt;path&gt;</code> in
      <code>camera_streams</code>, for example <code>&lt;printer-id&gt;=192.168.1.100/live</code> for a
      Buddy3D camera, and the camera host in <code>camera_hosts</code>; several entries are separated
      by commas. The Spaghetti tab shows the exact entry for its printer. The extension connects to no
      other camera, on port 554 only, and follows no redirect.</li>
    <li>On the printer's <strong>Spaghetti</strong> tab, set <strong>Picture source</strong> to
      <strong>RTSP stream</strong>, type the camera's user name and password (leave both empty for
      a Buddy3D camera, with its local stream switched on in the Prusa app) and click
      <strong>Save picture source</strong>. A saved user name or password is shown as xxxxx.</li>
    <li>While the printer prints, the extension takes one frame per check interval (it reads the
      camera's H.264 or H.265 stream itself, logs in with Digest only, and ffmpeg only decodes one
      keyframe) and scores it; the tab shows when the last frame arrived, or why it did not. A
      camera that refuses the login is not asked again until other credentials are saved, and then
      not within five minutes, which keeps a camera that locks accounts after failed logins from
      being locked.</li>
  </ol>
  <p>Taking frames needs no permission on the printer; only pausing a print needs the operator
    grant.</p>

  <h3>Suggested settings</h3>
  <StreamHints />

  <h2>Credits</h2>
  <ul>
    <li>Detection model “obico”: <a href="https://github.com/TheSpaghettiDetective/TheSpaghettiDetective">TheSpaghettiDetective / Obico</a> (AGPL-3.0)</li>
    <li>Detection model “printguard”: <a href="https://github.com/oliverbravery/PrintGuard">oliverbravery/PrintGuard</a> (GPL-2.0)</li>
  </ul>

  <h2>Requirements</h2>
  <ul>
    <li>Cameras already registered on this Connect Local instance need nothing extra.</li>
    <li>RTSP-only cameras are pulled with <strong>ffmpeg installed on the server</strong>
      (e.g. <code>apt install ffmpeg</code>); only the stream <code>camera_streams</code> assigns to
      a printer is used, on port 554, on a host listed in <code>camera_hosts</code>.</li>
  </ul>
</div>

<style>
  .page {
    max-width: 46rem;
    padding: 1rem 1.5rem;
    font-size: 0.875rem;
    line-height: 1.45;
  }
  h1 {
    font-size: 1.15rem;
  }
  h2 {
    font-size: 1rem;
    margin-top: 1rem;
  }
  .warn {
    border-left: 3px solid #c90;
    /* translucent amber reads on both light and dark themes */
    background: rgb(255 170 0 / 0.14);
    color: inherit;
    padding: 0.5rem 0.75rem;
  }
  code {
    background: rgb(128 128 128 / 0.18);
    padding: 0 0.25rem;
  }
  a {
    color: inherit;
  }
</style>
