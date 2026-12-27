<!--
  Update-available modal. Opens when the user clicks the "vX.Y.Z
  available" pill in the status bar. Shows: current vs new version,
  rendered release notes, "Download" button (opens the binary URL
  in the system browser since we don't auto-update yet), and a
  "View all releases" link as fallback.

  Notes are fetched on mount from FetchReleaseNotes(version); a
  network failure surfaces the error in-place with a fallback to
  open the browser page.
-->
<script lang="ts">
  import { onMount } from "svelte";
  import { errMsg as humanError } from "./connectErrors";
  import { api } from "./api";
  import { renderMarkdown } from "./markdown";
  import { updateCheck } from "./updateCheck.svelte";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { EventsOn } from "./wailsRuntime";
  import { isAndroid } from "./platform";

  interface Props {
    onClose: () => void;
  }
  let { onClose }: Props = $props();

  // One entry per version between the installed one and latest (newest first).
  let notes = $state<{ version: string; releasedAt: string; html: string }[]>([]);
  let loading = $state(true);
  let errMsg = $state<string>("");

  // In-app auto-update state: (1) Download streams the new binary
  // into the app's own directory while the backend verifies its
  // sha256 against the release manifest, (2) Restart and install
  // spawns the helper that swaps it in.
  let downloadBusy = $state(false);
  let downloadErr = $state<string>("");
  // True when the refusal came from a distro-package install rather than
  // a real download failure; changes the wording only.
  let pkgManaged = $state(false);
  let staged = $state<{ staged_path: string; size: number; sha256: string; verified: boolean; apply_script?: string; needs_restart: boolean } | null>(null);

  // Download progress (bytes). total <= 0 = no Content-Length from
  // the server; render an indeterminate bar instead of a percentage.
  let progRead = $state(0);
  let progTotal = $state(0);
  // Until the first progress event nothing is known: the bar stays empty.
  // Going indeterminate there flashed a moving bar that snapped back to
  // 0% when the real numbers arrived.
  let progSeen = $state(false);
  const progPct = $derived(progTotal > 0 ? Math.min(100, Math.round((progRead / progTotal) * 100)) : 0);

  function fmtMB(bytes: number): string {
    return `${Math.round((bytes / 1024 / 1024) * 10) / 10} MB`;
  }

  onMount(async () => {
    // The pill shows what the last periodic check found (up to 6 h old):
    // ask again first, so a release that came out since (rc3 -> rc4) is
    // what the modal names and offers. A failed check keeps the old answer.
    await updateCheck.run();
    try {
      // Show every version between what's installed and the latest, since the
      // download jumps straight to the newest.
      const list = await api.fetchReleaseNotesRange(updateCheck.current, updateCheck.latest);
      const good = (list ?? []).filter((r) => !r.error && (r.notes_md ?? "").trim() !== "");
      if (good.length === 0) {
        const only = (list ?? [])[0];
        errMsg = only?.error || "No release notes available.";
      } else {
        notes = good.map((r) => ({
          version: r.version,
          releasedAt: r.released_at ?? "",
          html: renderMarkdown(r.notes_md ?? ""),
        }));
      }
    } catch (e: any) {
      errMsg = humanError(e);
    } finally {
      loading = false;
    }
  });

  // True when this build came from a distro package, where the in-app
  // updater cannot (and must not) replace the binary. Queried once so
  // the modal can say it up front rather than after a failed click.
  let packaged = $state(false);
  $effect(() => {
    api
      .getInstallState()
      .then((st) => { packaged = st.kind === "package"; })
      .catch(() => { /* assume not packaged; the download path still guards */ });
  });

  // The backend refuses the first download on a development build and
  // tags the error with this prefix. It is not a failure: it is the
  // backend asking, because installing a release over a build from the
  // user's own tree destroys that build. Confirm, then re-call with the
  // flag set. Kept in sync with devReplaceErrPrefix in app.go.
  const DEV_CONFIRM_PREFIX = "dev-build-confirm: ";

  async function startDownload(allowDevReplace = false) {
    if (!updateCheck.downloadURL || downloadBusy) return;
    downloadBusy = true;
    downloadErr = "";
    pkgManaged = false;
    progRead = 0;
    progTotal = 0;
    progSeen = false;
    const unProg = EventsOn("update_download_progress", (p: { read: number; total: number }) => {
      progRead = p.read;
      progTotal = p.total;
      progSeen = true;
    });
    // Set when this call hands the work to a confirmed retry: the retry
    // owns the busy flag from then on, so our finally must not clear it
    // out from under the download that is now running.
    let handedOff = false;
    try {
      staged = await api.downloadUpdate(allowDevReplace);
    } catch (e: any) {
      const raw = String(e?.message ?? e ?? "");
      if (!allowDevReplace && raw.includes(DEV_CONFIRM_PREFIX)) {
        // Ask before replacing the user's own build. Release the
        // progress listener and the busy flag first: showConfirm awaits
        // the user, and leaving the button spinning through that read as
        // a hang.
        handedOff = true;
        unProg();
        downloadBusy = false;
        const ok = await showConfirm({
          title: "Replace this development build?",
          message: `You are running ${updateCheck.current}, a build from your own tree. Installing ${updateCheck.latest} will overwrite it, and it cannot be recovered from here - you would have to build it again. Continue?`,
          okLabel: "Install release",
        });
        if (ok) await startDownload(true);
        return;
      }
      downloadErr = humanError(e);
      // Matches ErrPackageManaged from internal/updater. Checking the
      // text is crude, but the IPC layer flattens errors to strings and
      // this only changes how the message is framed.
      pkgManaged = /installed from a system package/i.test(downloadErr);
    } finally {
      if (!handedOff) {
        unProg();
        downloadBusy = false;
      }
    }
  }

  async function applyUpdate() {
    if (!staged) return;
    const ok = await showConfirm({
      title: "Restart and install update",
      message: "The app will close and relaunch on the new version. Continue?",
      okLabel: "Restart",
    });
    if (!ok) return;
    try {
      await api.applyUpdate();
    } catch (e: any) {
      downloadErr = humanError(e);
    }
  }

  // Android cannot swap its own APK in place: the package installer does
  // that, from a file the browser downloaded. Hand the APK URL to the
  // system browser and let Android take it from there.
  let browserOpened = $state(false);
  function downloadInBrowser() {
    if (!updateCheck.downloadURL) return;
    api.openURL(updateCheck.downloadURL)
      .then(() => (browserOpened = true))
      .catch((e: any) => (downloadErr = humanError(e)));
  }

  function openReleasesPage() {
    if (updateCheck.changelogURL) {
      api.openURL(updateCheck.changelogURL).catch(console.warn);
    }
  }

  function onKey(e: KeyboardEvent) {
    if (e.key === "Escape") onClose();
  }

  function fmtDate(s: string): string {
    if (!s) return "";
    const d = new Date(s);
    if (isNaN(d.getTime())) return s;
    return d.toLocaleDateString();
  }
</script>

<svelte:window onkeydown={onKey} />

<div
  class="backdrop"
  role="button"
  tabindex="-1"
  onclick={onClose}
  onkeydown={(e) => { if (e.key === "Enter" || e.key === " ") onClose(); }}
></div>
<div class="modal" role="dialog" aria-labelledby="update-title">
  <header>
    <div class="title-row">
      <h2 id="update-title">Update available</h2>
      <button class="x" onclick={onClose} aria-label="Close">×</button>
    </div>
    <div class="version-row">
      <span class="chip current">{updateCheck.current}</span>
      <span class="arrow">→</span>
      <span class="chip new">{updateCheck.latest}</span>
      {#if notes.length > 1}
        <span class="released">{notes.length} versions</span>
      {/if}
    </div>
  </header>

  <div class="body">
    {#if packaged}
      <p class="hint" style="margin-bottom:0.6rem">
        This copy was installed by your package manager, which owns the
        binary - update it with <code>pacman -Syu</code>,
        <code>apt upgrade</code> or <code>dnf upgrade</code>. The release
        notes below are still current.
      </p>
    {/if}
    {#if loading}
      <p class="hint">Loading release notes…</p>
    {:else if errMsg}
      <p class="err">Couldn't load release notes: {errMsg}</p>
      <p class="hint">
        You can still view the full changelog on the
        <button class="linkish" onclick={openReleasesPage}>releases page</button>.
      </p>
    {:else if notes.length > 0}
      {#each notes as n (n.version)}
        <section class="version-notes">
          <div class="version-head">
            <span class="v-tag">{n.version}</span>
            {#if n.releasedAt}<span class="released">released {fmtDate(n.releasedAt)}</span>{/if}
          </div>
          <div class="notes">{@html n.html}</div>
        </section>
      {/each}
    {:else}
      <p class="hint">No release notes were posted for this version.</p>
    {/if}
  </div>

  {#if isAndroid && browserOpened}
    <div class="staged ok">
      Downloading in your browser. Open the finished APK from the browser's
      downloads to install it; the first time, Android asks you to allow
      installing apps from that browser.
    </div>
  {/if}
  {#if downloadErr}
    <!-- A package-managed install is not a failure, it is the wrong
         update route: the package manager owns the binary. Saying
         "Update failed" there sends people hunting for a bug. -->
    <div class="staged err">
      {#if pkgManaged}
        {downloadErr}
      {:else}
        Update failed: {downloadErr}
      {/if}
    </div>
  {/if}
  {#if downloadBusy}
    <div class="staged progress-row">
      <div class="bar" class:indeterminate={progSeen && progTotal <= 0}>
        <div class="fill" style={progSeen && progTotal <= 0 ? "" : `width: ${progPct}%`}></div>
      </div>
      <span class="bar-label">
        {#if !progSeen}
          Starting the download…
        {:else if progTotal > 0}
          {fmtMB(progRead)} / {fmtMB(progTotal)} ({progPct}%)
        {:else}
          {fmtMB(progRead)} downloaded…
        {/if}
      </span>
    </div>
  {/if}
  {#if staged}
    <div class="staged ok">
      Staged at <code>{staged.staged_path}</code>
      ({fmtMB(staged.size)}) ·
      sha256 <code>{staged.sha256.slice(0, 16)}…</code>
      {#if staged.verified}
        <span class="verified">checksum verified</span>
      {:else}
        <span class="unverified">checksum not verified (manifest carried no hash)</span>
      {/if}
    </div>
  {/if}

  <footer>
    <button class="secondary" onclick={openReleasesPage}>View all releases</button>
    <div class="spacer"></div>
    <button class="secondary" onclick={onClose}>Later</button>
    {#if packaged}
      <!-- A distro package is updated by the package manager. Offering
           a Download button that can only fail is worse than saying so
           before it is clicked. -->
      <button class="secondary" onclick={openReleasesPage}>Release notes</button>
    {:else if isAndroid}
      <button class="primary" onclick={downloadInBrowser} disabled={!updateCheck.downloadURL}>
        Download {updateCheck.latest}{updateCheck.downloadSize > 0 ? ` (${fmtMB(updateCheck.downloadSize)})` : ""} in browser
      </button>
    {:else if !staged}
      <button
        class="primary"
        onclick={() => startDownload()}
        disabled={!updateCheck.downloadURL || downloadBusy}
      >
        {downloadBusy
          ? "Downloading…"
          : `Download ${updateCheck.latest}${updateCheck.downloadSize > 0 ? ` (${fmtMB(updateCheck.downloadSize)})` : ""}`}
      </button>
    {:else}
      <button class="primary" onclick={applyUpdate}>
        Restart and install
      </button>
    {/if}
  </footer>
</div>

<style>
  .backdrop {
    position: fixed; inset: 0;
    background: rgba(0,0,0,0.5);
    z-index: 9000;
  }
  .modal {
    position: fixed;
    top: 50%; left: 50%;
    transform: translate(-50%, -50%);
    width: min(720px, 92vw);
    max-height: 80vh;
    display: flex; flex-direction: column;
    background: var(--base);
    border: 1px solid var(--surface0);
    border-radius: var(--r-md);
    z-index: 9001;
    overflow: hidden;
  }
  header {
    padding: 0.75rem 1rem 0.5rem;
    border-bottom: 1px solid var(--surface0);
    background: var(--mantle);
  }
  .title-row {
    display: flex; align-items: center; justify-content: space-between;
  }
  h2 { font-size: var(--fs-md); margin: 0; color: var(--text); }
  .x {
    background: transparent; border: 0; color: var(--subtext0);
    font-size: var(--fs-xl); line-height: 1; cursor: pointer;
    padding: 0 0.3rem; border-radius: var(--r-sm);
  }
  .x:hover { background: var(--surface0); color: var(--text); }
  .version-row {
    margin-top: 0.4rem;
    display: flex; align-items: center; gap: 0.5rem;
    font-size: var(--fs-sm);
    color: var(--subtext0);
  }
  .chip {
    font-family: ui-monospace, 'JetBrains Mono', Menlo, monospace;
    font-size: var(--fs-sm);
    padding: 0.1rem 0.4rem;
    border-radius: var(--r-sm);
    background: var(--surface0);
    color: var(--text);
  }
  .chip.new { background: var(--blue); color: var(--on-accent); }
  .arrow { color: var(--overlay0); }
  .released { color: var(--overlay0); margin-left: 0.4rem; }
  .version-notes { margin-bottom: 1rem; }
  .version-notes + .version-notes { border-top: 1px solid var(--surface0); padding-top: 0.75rem; }
  .version-head { display: flex; align-items: baseline; gap: 0.4rem; margin-bottom: 0.3rem; }
  .v-tag {
    font-weight: 700; color: var(--blue-text); font-family: ui-monospace, monospace;
    font-size: var(--fs-md);
  }
  .body {
    padding: 0.75rem 1rem;
    overflow-y: auto;
    flex: 1;
    min-height: 0;
    color: var(--text);
    font-size: var(--fs-sm);
    line-height: 1.55;
  }
  .body :global(h1),
  .body :global(h2),
  .body :global(h3) { color: var(--text); margin-top: 1rem; }
  .body :global(h2) { font-size: var(--fs-md); }
  .body :global(h3) { font-size: var(--fs-sm); }
  .body :global(ul) { padding-left: 1.2rem; }
  .body :global(li) { margin: 0.2rem 0; }
  .body :global(code) {
    background: var(--mantle);
    padding: 0.05rem 0.3rem;
    border-radius: var(--r-sm);
    font-size: var(--fs-sm);
  }
  .body :global(a) { color: var(--blue-text); }
  .body :global(strong) { color: var(--text); }
  .hint { color: var(--subtext0); }
  .err { color: var(--red-text); }
  .linkish {
    background: transparent; border: 0; color: var(--blue-text);
    text-decoration: underline; cursor: pointer; padding: 0; font: inherit;
  }
  footer {
    padding: 0.6rem 1rem;
    border-top: 1px solid var(--surface0);
    background: var(--mantle);
    display: flex; align-items: center; gap: 0.5rem;
  }
  .spacer { flex: 1; }
  footer button {
    font: inherit; font-size: var(--fs-sm);
    padding: 0.35rem 0.7rem;
    border-radius: var(--r-sm);
    cursor: pointer;
    border: 1px solid var(--surface0);
  }
  .secondary { background: var(--surface0); color: var(--text); }
  .secondary:hover { background: var(--surface1); }
  .primary { background: var(--primary); color: var(--on-accent); border-color: var(--blue); }
  .primary:hover { background: #74a8ee; }
  .primary:disabled { background: var(--surface1); color: var(--overlay0); border-color: var(--surface1); cursor: not-allowed; opacity: 1; }
  .staged {
    padding: 0.5rem 1rem;
    font-size: var(--fs-sm);
    border-top: 1px solid var(--surface0);
    background: var(--mantle);
    color: var(--text-muted);
  }
  .staged code {
    background: var(--base);
    padding: 0.05rem 0.3rem;
    border-radius: var(--r-sm);
    font-size: var(--fs-xs);
  }
  .staged.err { color: var(--red-text); }
  .staged.ok { color: var(--green-text); }
  .verified { color: var(--green-text); margin-left: 0.4rem; }
  .unverified { color: var(--yellow-text); margin-left: 0.4rem; }
  .progress-row {
    display: flex; align-items: center; gap: 0.6rem;
  }
  .bar {
    flex: 1;
    height: 6px;
    border-radius: var(--r-sm);
    background: var(--surface0);
    overflow: hidden;
    position: relative;
  }
  .bar .fill {
    height: 100%;
    background: var(--blue);
    border-radius: var(--r-sm);
    transition: width 0.15s linear;
  }
  .bar.indeterminate .fill {
    position: absolute;
    width: 30%;
    animation: slide 1.2s ease-in-out infinite;
  }
  @keyframes slide {
    0% { left: -30%; }
    100% { left: 100%; }
  }
  .bar-label {
    color: var(--subtext0);
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
</style>
