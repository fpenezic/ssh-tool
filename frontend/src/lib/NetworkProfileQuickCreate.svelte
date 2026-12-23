<script lang="ts">
  // A WireGuard network profile made where a catalog placeholder asks for
  // one (the connect dialog, Settings - Catalogs): the placeholder's name,
  // a wg-quick config pasted or loaded from a file, and the new profile's
  // id handed back to bind it. The other kinds (NetBird, Tailscale and the
  // plugin VPNs) have long forms of their own; "Other VPN types" opens the
  // New profile form in Settings with the name filled in.
  import { api } from "./api";
  import { networkProfiles } from "./networkProfiles.svelte";
  import { view } from "./stores.svelte";
  import { errMsg } from "./connectErrors";
  import { toast } from "./toast.svelte";
  import { IconVpn, IconX } from "./iconMap";

  interface Props {
    defaultName?: string;
    onCreated: (id: string) => void;
    onClose: () => void;
    // "Other VPN types" leaves for Settings: whatever opened this closes
    // too (the connect dialog would stay above the Settings form).
    onLeave?: () => void;
  }
  let { defaultName = "", onCreated, onClose, onLeave }: Props = $props();

  // svelte-ignore state_referenced_locally
  let name = $state(defaultName);
  let conf = $state("");
  let busy = $state(false);
  let err = $state("");
  let fileEl = $state<HTMLInputElement | null>(null);

  // Only the newest pick applies: a slower read of an earlier file must
  // not replace it.
  let pick = 0;
  async function loadFile(e: Event) {
    const f = (e.currentTarget as HTMLInputElement).files?.[0];
    if (!f) return;
    const mine = ++pick;
    // A wg-quick file is a few hundred bytes; anything big is the wrong file.
    if (f.size > 64 * 1024) {
      err = "That file is too big for a WireGuard config";
      return;
    }
    const text = await f.text();
    if (mine !== pick) return;
    conf = text;
    if (!name.trim()) name = f.name.replace(/\.conf$/i, "");
    err = "";
  }

  async function create() {
    if (!name.trim() || !conf.trim() || busy) return;
    busy = true;
    err = "";
    try {
      const np = await api.networkProfileCreate(name.trim(), conf);
      await networkProfiles.load(true);
      toast.ok(`Network profile "${np.name}" added`);
      onCreated(np.id);
      onClose();
    } catch (e) {
      err = errMsg(e);
    } finally {
      busy = false;
    }
  }

  function otherKinds() {
    const n = name.trim() || defaultName;
    onClose();
    onLeave?.();
    view.openNewNetworkProfile(n);
  }
</script>

<div class="overlay" role="dialog" aria-modal="true" tabindex="-1" onkeydown={(e) => { if (e.key === "Escape" && !busy) onClose(); }}>
  <div class="modal">
    <header>
      <h1><IconVpn size={15} /> New network profile</h1>
      <button class="close" onclick={onClose} disabled={busy} title="Close (Esc)"><IconX size={14} /></button>
    </header>
    <div class="form">
      <label>Name
        <input bind:value={name} placeholder="e.g. customer-vpn" disabled={busy} />
      </label>
      <label>WireGuard config (wg-quick)
        <textarea bind:value={conf} rows="9" spellcheck="false" disabled={busy}
          placeholder={"[Interface]\nPrivateKey = ...\nAddress = 10.0.0.2/32\n\n[Peer]\nPublicKey = ...\nEndpoint = vpn.example.com:51820\nAllowedIPs = 10.0.0.0/24"}></textarea>
      </label>
      <div class="file-row">
        <button onclick={() => fileEl?.click()} disabled={busy}>Load .conf file...</button>
        <input bind:this={fileEl} type="file" accept=".conf,text/plain" onchange={loadFile} hidden />
        <span class="hint-text">Runs inside the app: no system VPN adapter, no administrator rights.</span>
      </div>
      {#if err}<p class="err">{err}</p>{/if}
      <div class="row">
        <button class="link" onclick={otherKinds} disabled={busy} title="NetBird, Tailscale, OpenConnect, OpenVPN, Check Point: Settings - Network profiles">Other VPN types...</button>
        <span class="spacer"></span>
        <button onclick={onClose} disabled={busy}>Cancel</button>
        <button class="primary" onclick={create} disabled={busy || !name.trim() || !conf.trim()}>{busy ? "Adding..." : "Add profile"}</button>
      </div>
    </div>
  </div>
</div>

<style>
  /* Same look as the New credential dialog (CredentialCreate). Drawn above
     the connect dialog it can open from. */
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0, 0, 0, 0.5);
    display: flex; align-items: flex-start; justify-content: center; z-index: 1100;
    padding-top: 6vh;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(560px, 92vw); max-height: 88vh; overflow: auto;
    box-shadow: 0 10px 40px rgba(0, 0, 0, 0.5);
  }
  header {
    display: flex; align-items: center; justify-content: space-between;
    padding: 0.8rem 1rem;
    border-bottom: 1px solid var(--surface0);
  }
  h1 { margin: 0; font-size: var(--fs-md); font-weight: 600; display: flex; align-items: center; gap: 6px; }
  .close {
    background: transparent; border: 0; color: var(--overlay0);
    cursor: pointer; font: inherit; padding: 0.2rem 0.5rem;
  }
  .close:hover { color: var(--red-text); }
  .form { padding: 1rem; display: flex; flex-direction: column; gap: 0.6rem; }
  label { display: flex; flex-direction: column; gap: 0.25rem; font-size: var(--fs-sm); color: var(--subtext0); }
  input, textarea {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.35rem 0.5rem; font: inherit;
  }
  input:focus, textarea:focus { outline: 1px solid var(--blue); border-color: var(--blue); }
  textarea { font-family: ui-monospace, Menlo, monospace; font-size: var(--fs-sm); }
  .hint-text { color: var(--overlay0); font-size: var(--fs-sm); margin: 0; }
  .file-row { display: flex; align-items: center; gap: 0.6rem; }
  .row { display: flex; align-items: center; gap: 0.5rem; margin-top: 0.4rem; }
  .spacer { flex: 1; }
  .err {
    color: var(--red-text); background: var(--crust); margin: 0;
    padding: 0.5rem 0.75rem; border-radius: var(--r-sm);
    border-left: 3px solid var(--red); font-size: var(--fs-sm);
  }
  button {
    background: var(--surface0); color: var(--text); border: 0;
    padding: 0.4rem 0.85rem; border-radius: var(--r-sm);
    cursor: pointer; font: inherit; white-space: nowrap;
  }
  button:hover:not(:disabled) { background: var(--surface1); }
  button.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  button.primary:hover:not(:disabled) { background: var(--primary-hover); }
  button.link { background: none; padding: 0; color: var(--sapphire-text); text-decoration: underline; font-size: var(--fs-sm); }
  button.link:hover:not(:disabled) { background: none; }
  button:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
