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

  <p>
    Failure Detector watches your printers' cameras while they print. An AI model running on this server scores
    each picture for failed prints ("spaghetti"). When a print looks like it is failing, the extension raises an
    alert and, if you allow it, pauses the print. Everything is shown on the <strong>Spaghetti</strong> tab of each
    printer's page.
  </p>

  <h2>Set it up</h2>

  <h3>1. Give each printer a camera</h3>
  <p>Open the printer's page. Which case fits your camera?</p>
  <ul>
    <li>
      <strong>Connect already takes pictures of it</strong> (it shows pictures in Connect, for example a camera with
      a snapshot address): nothing to do. Leave the picture source on the Spaghetti tab at
      <strong>Connect's pictures of the camera</strong>.
    </li>
    <li>
      <strong>It only streams video (RTSP)</strong>, like the Buddy3D camera: follow step 2.
    </li>
  </ul>

  <h3>2. RTSP cameras only: assign the stream, then turn it on</h3>
  <ol>
    <li>
      Install <strong>ffmpeg</strong> on the Connect server, for example <code>sudo apt install ffmpeg</code>. For a
      Buddy3D camera, also switch its local stream on in the Prusa app.
    </li>
    <li>
      <strong>An administrator</strong> opens <strong>Settings → Extensions → Failure Detector</strong> and fills
      in two settings (the suggested lines below can be copied as they are):
      <ul>
        <li><code>camera_hosts</code>: the camera's address, for example <code>192.168.1.100</code></li>
        <li>
          <code>camera_streams</code>: which stream belongs to which printer, for example
          <code>&lt;printer-id&gt;=192.168.1.100/live</code>
        </li>
      </ul>
      Several entries are separated by commas. No password goes here.
    </li>
    <li>
      On the printer's <strong>Spaghetti</strong> tab, choose <strong>RTSP stream</strong>, type the camera's user
      name and password (leave both empty for the Buddy3D camera) and click
      <strong>Save picture source</strong>.
    </li>
  </ol>
  <div class="hints">
    <strong>Suggested settings</strong>
    <StreamHints />
  </div>

  <h3>3. Optional: let it pause prints</h3>
  <p>
    Detection and alerts work without any extra permission. To have a failing print paused, tick
    <strong>Pause print on failure</strong> on the printer's Spaghetti tab and give the extension permission to
    operate that printer, as the <strong>Operator permission</strong> page explains.
  </p>

  <h3>4. Print</h3>
  <p>
    While the printer prints, the Spaghetti tab shows the latest pictures with their scores, and when the last
    picture arrived or why none did. On the same tab you can switch detection off for that printer, change how
    often it is checked, and set the alert and pause levels. These settings apply to that printer only.
  </p>

  <h2>Good to know</h2>
  <ul>
    <li>
      Two AI models are available, chosen on the extension's settings page for all printers:
      <strong>obico</strong> (default, about 200 MB) and <strong>printguard</strong> (about 5 MB, faster). The model
      is downloaded once and checked before use.
    </li>
    <li>
      The extension only connects to the stream an administrator assigned, on port 554. If the camera refuses the
      user name or password, it is not asked again until you save new ones, so the camera does not lock you out.
    </li>
  </ul>

  <h2>Credits</h2>
  <ul>
    <li>Detection model “obico”: <a href="https://github.com/TheSpaghettiDetective/TheSpaghettiDetective">TheSpaghettiDetective / Obico</a> (AGPL-3.0)</li>
    <li>Detection model “printguard”: <a href="https://github.com/oliverbravery/PrintGuard">oliverbravery/PrintGuard</a> (GPL-2.0)</li>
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
  h3 {
    font-size: 0.9rem;
    margin: 0.9rem 0 0.3rem;
  }
  .hints {
    border: 1px solid rgb(128 128 128 / 0.35);
    border-radius: 4px;
    padding: 0.5rem 0.75rem;
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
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
