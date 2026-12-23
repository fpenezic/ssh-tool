<script lang="ts">
  // A bastion of the user's own, made where a catalog jump host
  // placeholder asks for one (the connect dialog, Settings - Catalogs):
  // a plain SSH connection at the top of the user's tree (never in a
  // catalog folder: the catalog does not get it), its id handed back to
  // bind the placeholder. Name from the placeholder, the address as
  // [user@]host[:port], optionally a credential, made here too if needed.
  import { api } from "./api";
  import { credentials, tree } from "./stores.svelte";
  import { splitHostInput, hostOverrides } from "./hostInput";
  import SearchableSelect from "./SearchableSelect.svelte";
  import CredentialCreate from "./CredentialCreate.svelte";
  import { errMsg } from "./connectErrors";
  import { toast } from "./toast.svelte";
  import { IconBastion, IconX } from "./iconMap";

  interface Props {
    defaultName?: string;
    onCreated: (id: string) => void;
    onClose: () => void;
  }
  let { defaultName = "", onCreated, onClose }: Props = $props();

  // svelte-ignore state_referenced_locally
  let name = $state(defaultName);
  let address = $state("");
  let cred = $state("");
  let busy = $state(false);
  let err = $state("");
  let makingCred = $state(false);
  void credentials.load();

  const credOptions = $derived(
    credentials.list
      .filter((c) => !c.id.startsWith("catcred-") && c.kind !== "api_token" && c.kind !== "certificate")
      .map((c) => ({ value: c.id, label: c.name })),
  );
  const target = $derived(splitHostInput(address));

  async function create() {
    if (!name.trim() || !target.host || busy) return;
    busy = true;
    err = "";
    try {
      const overrides = { ...(hostOverrides(target) ?? {}), ...(cred ? { auth_ref: cred } : {}) };
      const conn = await api.connectionsCreate({ name: name.trim(), hostname: target.host, overrides });
      await tree.load();
      toast.ok(`Jump host "${conn.name}" added to your tree`);
      onCreated(conn.id);
      onClose();
    } catch (e) {
      err = errMsg(e);
    } finally {
      busy = false;
    }
  }
</script>

<div class="overlay" role="dialog" aria-modal="true" tabindex="-1" onkeydown={(e) => { if (e.key === "Escape" && !busy && !makingCred) onClose(); }}>
  <div class="modal">
    <header>
      <h1><IconBastion size={15} /> New jump host</h1>
      <button class="close" onclick={onClose} disabled={busy} title="Close (Esc)"><IconX size={14} /></button>
    </header>
    <div class="form">
      <p class="hint-text">Your own bastion, added at the top of your tree. It stays yours: the catalog does not get it.</p>
      <label>Name
        <input bind:value={name} placeholder="e.g. my-bastion" disabled={busy} />
      </label>
      <label>Address
        <input bind:value={address} placeholder="user@bastion.example.com:22" disabled={busy}
          onkeydown={(e) => e.key === "Enter" && create()} />
      </label>
      <div class="field">
        <span>Credential <span class="opt">(optional; without one the login is asked at connect)</span></span>
        <div class="pick">
          {#if credOptions.length > 0}
            <SearchableSelect value={cred} options={credOptions} placeholder="Pick a credential..." emptyLabel="(none)"
              onChange={(v: string) => (cred = v)} />
          {:else}
            <span class="hint-text grow">You have no credentials yet.</span>
          {/if}
          <button onclick={() => (makingCred = true)} disabled={busy}>New credential...</button>
        </div>
      </div>
      {#if err}<p class="err">{err}</p>{/if}
      <div class="row">
        <button onclick={onClose} disabled={busy}>Cancel</button>
        <button class="primary" onclick={create} disabled={busy || !name.trim() || !target.host}>{busy ? "Adding..." : "Add jump host"}</button>
      </div>
    </div>
  </div>
</div>
{#if makingCred}
  <CredentialCreate stacked loginOnly defaultName={name.trim() ? name.trim() + " login" : ""}
    onCreated={(id) => (cred = id)}
    onClose={() => (makingCred = false)} />
{/if}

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
  label, .field { display: flex; flex-direction: column; gap: 0.25rem; font-size: var(--fs-sm); color: var(--subtext0); }
  .opt { color: var(--overlay0); }
  input {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.35rem 0.5rem; font: inherit;
  }
  input:focus { outline: 1px solid var(--blue); border-color: var(--blue); }
  .hint-text { color: var(--overlay0); font-size: var(--fs-sm); margin: 0; }
  .pick { display: flex; gap: 6px; align-items: center; }
  .pick :global(> :first-child) { flex: 1; min-width: 0; }
  .grow { flex: 1; }
  .row { display: flex; justify-content: flex-end; gap: 0.5rem; margin-top: 0.4rem; }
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
  button:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
