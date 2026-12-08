<script lang="ts">
  // User, method and password of "Switch user". Renders three fields into
  // the parent's grid, so it carries the form field styling itself.
  import { BECOME_OWN, type BecomeForm, type BecomeInherited } from "./becomeForm";
  import { credentials } from "./stores.svelte";

  let { f = $bindable(), inh, note }: { f: BecomeForm; inh: BecomeInherited; note: string } = $props();

  const off = $derived(f.becomeMethod === "off" || (!f.becomeUser && f.becomeMethod === "" && inh.user === ""));
  const method = $derived(f.becomeMethod && f.becomeMethod !== "off" ? f.becomeMethod : (inh.method || "sudo"));
  const passwords = $derived(credentials.list.filter((c) => c.kind === "password"));
  const ownLabel = $derived(method === "su" ? "Ask me (su needs the target user's password)" : "The connection's password");
  const inhAuth = $derived(
    inh.auth === undefined ? null : inh.auth === "" ? ownLabel : (credentials.byId(inh.auth)?.name ?? "a credential"),
  );
</script>

<label>Become user
  <input type="text" bind:value={f.becomeUser} disabled={f.becomeMethod === "off"} placeholder={inh.user ? `(inherit: ${inh.user})` : "(none) e.g. app"} autocapitalize="off" spellcheck="false" />
  {#if inh.from !== undefined && !f.becomeUser && f.becomeMethod !== "off"}
    <span class="inh">inherited from <strong>{inh.from}</strong>: {inh.user === "" ? "Off" : inh.user}</span>
  {:else}
    <span class="note">{note}</span>
  {/if}
</label>
<label>Method
  <select bind:value={f.becomeMethod}>
    <option value="">(inherit, {inh.method || "sudo"})</option>
    <option value="sudo">sudo -iu</option>
    <option value="su">su -</option>
    <option value="off">Off - do not switch</option>
  </select>
</label>
<label class="span-2">Become password
  <select bind:value={f.becomeAuthRef} disabled={off}>
    <option value="">(inherit{inhAuth ? `: ${inhAuth}` : `, ${ownLabel.toLowerCase()}`})</option>
    <option value={BECOME_OWN}>{ownLabel}</option>
    {#each passwords as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
    {#if f.becomeAuthRef && f.becomeAuthRef !== BECOME_OWN && !passwords.some((c) => c.id === f.becomeAuthRef)}
      <option value={f.becomeAuthRef}>(not available on this machine)</option>
    {/if}
  </select>
  <span class="note">Typed from the vault when sudo / su asks. A saved password that is refused is not retried.</span>
</label>

<style>
  label {
    display: flex; flex-direction: column; gap: 0.25rem; min-width: 0;
    font-size: var(--fs-sm); color: var(--subtext0);
  }
  .span-2 { grid-column: 1 / -1; }
  input, select {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.35rem 0.5rem; font: inherit;
  }
  input:focus, select:focus { outline: 1px solid var(--blue); border-color: var(--blue); }
  .note, .inh { display: block; font-size: var(--fs-xs); line-height: 1.3; color: var(--overlay1, var(--subtext0)); }
</style>
