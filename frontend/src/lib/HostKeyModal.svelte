<script lang="ts">
  import { IconInfo, IconKeyRound } from "./iconMap";

  interface Props {
    challengeId: string;
    hostname: string;
    port: number;
    keyType: string;
    fingerprint: string;
    status: "unknown" | "changed";
    oldFingerprint?: string;
    keyB64: string;
    onRespond: (accept: boolean, remember: boolean) => void;
    // Trust & remember this one AND every other queued UNKNOWN host in one
    // click. Only offered for unknown keys with a queue behind them (a bulk
    // Connect-all); "changed" keys are never bulk-accepted - each is a
    // possible MITM the user must eyeball individually.
    onAcceptAll?: () => void;
    // How many more challenges are queued behind this one. 0 means this
    // is the last; >0 surfaces a "(N more queued)" hint so the user
    // knows what's coming after they respond.
    queueLength?: number;
    // How many of the queued challenges (including this head) are "unknown"
    // - the count the Accept-all button would act on.
    unknownCount?: number;
    // Those, this one included: what the button is about.
    unknowns?: { hostname: string; port: number; fingerprint: string }[];
  }
  let { challengeId, hostname, port, keyType, fingerprint, status, oldFingerprint, keyB64, onRespond, onAcceptAll, queueLength = 0, unknownCount = 0, unknowns = [] }: Props = $props();
  // A VPN gateway certificate (OpenConnect profile) rides the same dialog.
  // One question can take the place of another at any moment: a click meant for
  // the one before does not answer it.
  let since = 0, shown = "";
  // The queue grows under an open question: only another id starts anew.
  $effect.pre(() => { if (challengeId !== shown) { shown = challengeId; since = Date.now(); } });
  const meant = () => Date.now() - since > 600;
  const respond = (accept: boolean, remember: boolean) => { if (meant()) onRespond(accept, remember); };
  const isCert = $derived(keyType.startsWith("TLS certificate"));
</script>

<div class="overlay" role="dialog" aria-modal="true">
  <div class="modal">
    {#if status === "changed"}
      <header class="warn">
        <h1>{isCert ? "VPN gateway certificate changed" : "Host key changed"} - possible attack!</h1>
      </header>
      <p class="warn-text">
        The {isCert ? "certificate of the VPN gateway" : "SSH host key for"} <strong>{hostname}:{port}</strong> has changed since your last connection.
        This could indicate a man-in-the-middle attack. Verify with the server administrator before accepting.
      </p>
      <dl>
        <dt>Old fingerprint</dt><dd class="fp old">{oldFingerprint}</dd>
        <dt>New fingerprint</dt><dd class="fp new">{fingerprint}</dd>
        <dt>Key type</dt><dd>{keyType}</dd>
      </dl>
    {:else}
      <header>
        <span class="icon"><IconKeyRound size={18} /></span>
        <h1>{isCert ? "Untrusted VPN gateway certificate" : "Unknown host key"}</h1>
      </header>
      <p>
        The authenticity of <strong>{hostname}:{port}</strong> cannot be established.
      </p>
      <dl>
        <dt>{isCert ? "Certificate" : "Key type"}</dt><dd>{keyType}</dd>
        <dt>Fingerprint</dt><dd class="fp">{fingerprint}</dd>
      </dl>
      <p class="hint">Verify this fingerprint with the server administrator before accepting.</p>
    {/if}

    {#if queueLength > 0}
      <p class="queue-hint">
        <IconInfo size={13} /> <strong>{queueLength}</strong> more host{queueLength === 1 ? "" : "s"} waiting after this one.
      </p>
    {/if}

    <div class="row">
      <button onclick={() => respond(false, false)}>Cancel</button>
      <button onclick={() => respond(true, false)}>
        {status === "changed" ? "Accept once (risky)" : "Trust once"}
      </button>
      <button class="primary" onclick={() => respond(true, true)}>
        {status === "changed" ? "Update & trust" : "Trust & remember"}
      </button>
    </div>

    {#if status === "unknown" && onAcceptAll && unknownCount > 1}
      <table class="all">
        <tbody>
          {#each unknowns as u}<tr><td>{u.hostname}:{u.port}</td><td class="fp">{u.fingerprint}</td></tr>{/each}
        </tbody>
      </table>
      <div class="row accept-all-row">
        <button class="accept-all" onclick={() => { if (meant()) onAcceptAll?.(); }}>
          Trust &amp; remember all {unknownCount} unknown hosts
        </button>
      </div>
    {/if}
  </div>
</div>

<style>
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0,0,0,0.6);
    display: flex; align-items: center; justify-content: center;
    /* Raised mid-connection, often from a fleet run or a tool modal
       (9000-9001); it must sit above them or the run just stalls. */
    z-index: 9550;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(520px, 92vw); padding: 1.25rem;
    box-shadow: 0 10px 40px rgba(0,0,0,0.6);
  }
  header {
    display: flex; align-items: center; gap: 0.5rem;
    margin-bottom: 0.75rem;
  }
  header.warn { color: var(--red-text); }
  .icon { font-size: var(--fs-xl); }
  h1 { margin: 0; font-size: var(--fs-md); font-weight: 600; }
  p { margin: 0.5rem 0; font-size: var(--fs-sm); line-height: 1.5; }
  .warn-text { color: var(--red-text); font-size: var(--fs-sm); }
  .hint { color: var(--overlay0); font-size: var(--fs-sm); }
  .queue-hint :global(svg) {
    vertical-align: -2px;
  }
  .queue-hint {
    background: var(--crust);
    border-left: 3px solid var(--blue);
    color: var(--blue-text);
    font-size: var(--fs-sm);
    padding: 0.4rem 0.6rem;
    margin-top: 0.8rem;
    border-radius: var(--r-sm);
  }
  dl { display: grid; grid-template-columns: max-content 1fr; gap: 0.3rem 1rem; margin: 0.75rem 0; font-size: var(--fs-sm); }
  dt { color: var(--overlay0); }
  dd { margin: 0; }
  .fp { font-family: monospace; font-size: var(--fs-sm); word-break: break-all; }
  .fp.old { color: var(--red-text); }
  .fp.new { color: var(--green-text); }
  .row { display: flex; justify-content: flex-end; gap: 0.5rem; margin-top: 1rem; }
  .all { display: block; max-height: 12rem; overflow: auto; margin-top: 0.8rem; border-collapse: collapse; border-top: 1px solid var(--surface0); padding-top: 0.5rem; }
  .all td { padding: 0.1rem 0.8rem 0.1rem 0; font-size: var(--fs-sm); vertical-align: top; }
  .accept-all-row { margin-top: 0.5rem; }
  button.accept-all {
    background: transparent; color: var(--subtext0);
    border: 1px solid var(--surface1); font-size: var(--fs-sm);
  }
  button.accept-all:hover { background: var(--surface0); color: var(--text); }
  button {
    background: var(--surface0); color: var(--text); border: 0;
    padding: 0.4rem 0.85rem; border-radius: var(--r-sm);
    cursor: pointer; font: inherit;
  }
  button:hover { background: var(--surface1); }
  button.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  button.primary:hover { background: var(--primary-hover); }
</style>
