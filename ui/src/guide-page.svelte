<script lang="ts">
  // The Guide page: a compact how-it-works for a new user, in the extension's
  // own sidebar entry. No props: the route is the whole context.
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
  <p>
    The extension scores the pictures Connect records of a printer's cameras. Add the camera on the printer's
    <strong>Cameras</strong> tab, and make sure Connect records its pictures: the camera's settings must carry a
    <em>snapshot every</em> cadence (the Timelapse extension's tab sets it, for example 30 s).
  </p>
  <ul>
    <li>
      A <strong>Buddy3D camera</strong> is added as the type <em>Buddy3D camera</em> and paired through Prusa's
      <strong>Buddy3D camera</strong> extension (Settings, Extensions). Once it is connected, it sends its pictures
      to Connect itself, every 30 seconds unless you change it.
    </li>
    <li>
      A camera with a snapshot address, or one that pushes its pictures, works the same way.
    </li>
  </ul>
  <p class="muted">Nothing else needs installing on the server: the extension runs no other program.</p>

  <h3>2. Optional: let it pause prints</h3>
  <p>
    Detection and alerts work without any extra permission. To have a failing print paused, tick
    <strong>Pause print on failure</strong> on the printer's Spaghetti tab and give the extension permission to
    operate that printer, as the <strong>Operator permission</strong> page explains.
  </p>

  <h3>3. Print</h3>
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
      The extension connects to nothing but the model download, and runs no other program: the pictures come from
      Connect.
    </li>
  </ul>

  <h2>Credits</h2>
  <ul>
    <li>Detection model “obico”: TheSpaghettiDetective / Obico, by TheSpaghettiDetective (AGPL-3.0)</li>
    <li>Detection model “printguard”: PrintGuard, by oliverbravery (GPL-2.0)</li>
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
  .warn {
    border-left: 3px solid #c90;
    /* translucent amber reads on both light and dark themes */
    background: rgb(255 170 0 / 0.14);
    color: inherit;
    padding: 0.5rem 0.75rem;
  }
</style>
