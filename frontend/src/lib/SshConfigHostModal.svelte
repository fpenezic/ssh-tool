<script lang="ts">
  // Adds a host to the user's ssh config, or changes one the app added
  // (sshHostModal).
  import { sshHostModal } from "./sshHostModal.svelte.ts";
  import { api, type SshConfigHost } from "./api";
  import { tree, view } from "./stores.svelte";
  import { clickOutside } from "./clickOutside";
  import { modalKeys } from "./modalKeys";
  import { errMsg } from "./connectErrors";
  import { toast } from "./toast.svelte";

  const { folderId, name: editing } = sshHostModal.pending!;

  let name = $state(editing);
  let address = $state("");
  let user = $state("");
  let port = $state("");
  let jump = $state("");
  // Key files the other hosts here use. When it is the same one everywhere, a
  // new host starts with it: without it ssh in a terminal could not sign in.
  // A path made from the host's own values (IdentityFile ~/.ssh/%r) is not one.
  function keyOf(e: { raw?: unknown }): string {
    const h = (e.raw as any)?.ssh_config;
    return (!h?.key_from_host && h?.identity_files?.[0]) || "";
  }
  const keys = [...new Set((tree.dynamicEntries[folderId] ?? []).map(keyOf).filter((k) => !!k))];
  const users = [...new Set((tree.dynamicEntries[folderId] ?? []).map((e) => (e.raw as any)?.ssh_config?.user as string | undefined).filter((u) => !!u))] as string[];
  const all = tree.dynamicEntries[folderId] ?? [];
  let key = $state(!editing && keys.length === 1 && all.every((e) => keyOf(e) === keys[0]) && !(all.length === 1 && ofHost(keys[0], all[0])) ? keys[0] : "");
  // A path named after the host itself (IdentityFile ~/.ssh/web).
  function ofHost(path: string, e: { name: string; hostname: string }) { return path.includes(e.name) || path.includes(e.hostname); }
  let err = $state<string | null>(null);
  let busy = $state(false);
  let was: SshConfigHost | null = null; // as the form was opened
  let loaded = $state(!editing);
  // Set once the backend says that the config has to change for this host.
  let ask = $state<{ include: string; config: string; new_config: boolean } | null>(null);

  const others = $derived((tree.dynamicEntries[folderId] ?? []).map((e) => e.name).filter((n) => n !== name.trim()));

  if (editing) {
    api.sshConfigHostGet(folderId, editing).then((h) => {
      was = h;
      address = h.address;
      user = h.user;
      port = h.port ? String(h.port) : "";
      jump = h.jump;
      key = h.key;
      loaded = true;
    }).catch((e) => { err = errMsg(e); });
  }

  function close() { if (!busy) sshHostModal.close(); }

  async function save(includeIn: string) {
    if (busy || !loaded) return;
    err = null;
    const p = port.trim();
    if (p && !(/^\d+$/.test(p) && +p >= 1 && +p <= 65535)) { err = "The port is a number from 1 to 65535"; return; }
    busy = true;
    try {
      const r = await api.sshConfigHostSave(folderId, { name, address, user, port: p ? +p : 0, jump, key }, was, includeIn);
      if (r.needs_include) { ask = r; return; }
      const shown = name.trim();
      if (r.entry_id) {
        // The save reloads the folder by events too, and a load that a later
        // one overtakes leaves the old list in place.
        for (let i = 0; i < 10; i++) {
          await tree.loadDynamicEntries(folderId);
          if (tree.dynamicEntries[folderId]?.some((e) => e.id === r.entry_id)) break;
          await new Promise((f) => setTimeout(f, 100));
        }
        if (!editing) void view.revealDynamic(r.entry_id);
        toast.ok(editing ? `${shown} saved` : `${shown} added to the ssh config`);
      } else {
        toast.info(`${shown} is in the ssh config, but this folder does not list it${r.hidden ? ": its Hosts pattern leaves it out" : ""}`, 10000);
      }
      if (r.backup) toast.info(`Copy of the old config: ${r.backup}`, 10000);
      sshHostModal.close();
    } catch (e) {
      ask = null;
      err = errMsg(e);
    } finally {
      busy = false;
    }
  }
</script>

<div class="overlay" role="dialog" aria-modal="true" aria-labelledby="ssh-host-title" tabindex="-1">
  <div class="modal" use:clickOutside={{ onOutside: close }} use:modalKeys={{ onEscape: close }}>
    {#if ask}
      <h3 id="ssh-host-title">{ask.new_config ? "Create your ssh config?" : "Add one line to your ssh config?"}</h3>
      <p class="msg">
        Hosts added here are kept in a file of their own. For ssh to read it,
        {#if ask.new_config}<code>{ask.config}</code> is created with this line:{:else}this line goes to the top of <code>{ask.config}</code>:{/if}
      </p>
      <pre>{ask.include}</pre>
      {#if !ask.new_config}<p class="msg">Nothing else in the file changes, and a copy of it is saved next to it first. This is asked only once.</p>{/if}
      <div class="row">
        <button type="button" onclick={() => (ask = null)} disabled={busy}>Back</button>
        <button type="button" class="primary" onclick={() => save(ask!.config)} disabled={busy}>
          {ask.new_config ? "Create and save" : "Add the line and save"}
        </button>
      </div>
    {:else}
      <h3 id="ssh-host-title">{editing ? `Edit ${editing}` : "Add host to the ssh config"}</h3>
      <form onsubmit={(e) => { e.preventDefault(); void save(""); }}>
        {#if !editing}
          <label>
            <span class="lbl">Name</span>
            <!-- svelte-ignore a11y_autofocus -->
            <input bind:value={name} placeholder="web1" autocomplete="off" spellcheck="false" data-autofocus autofocus disabled={busy} />
            <span class="hint">What you type after <code>ssh</code>. It cannot be changed later.</span>
          </label>
        {/if}
        <div class="pair">
          <label class="grow">
            <span class="lbl">Address</span>
            <input bind:value={address} placeholder={name.trim() || "web1.example.com"} autocomplete="off" spellcheck="false" disabled={!loaded || busy} />
          </label>
          <label class="port">
            <span class="lbl">Port</span>
            <input bind:value={port} placeholder="22" inputmode="numeric" autocomplete="off" disabled={!loaded || busy} />
          </label>
        </div>
        <label>
          <span class="lbl">User</span>
          <input bind:value={user} list="ssh-host-users" autocomplete="off" spellcheck="false" disabled={!loaded || busy} />
        </label>
        <label>
          <span class="lbl">Jump host</span>
          <input bind:value={jump} list="ssh-host-jumps" placeholder="another host's name, or user@host:port" autocomplete="off" spellcheck="false" disabled={!loaded || busy} />
          <datalist id="ssh-host-jumps">{#each others as o (o)}<option value={o}></option>{/each}</datalist>
          <span class="hint">Several with commas, the first one is dialled first. <code>none</code> = always direct.</span>
        </label>
        <datalist id="ssh-host-users">{#each users as u (u)}<option value={u}></option>{/each}</datalist>
        <label>
          <span class="lbl">Key file</span>
          <input bind:value={key} list="ssh-host-keys" placeholder="~/.ssh/id_ed25519" autocomplete="off" spellcheck="false" disabled={!loaded || busy} />
          <datalist id="ssh-host-keys">{#each keys as k (k)}<option value={k}></option>{/each}</datalist>
          <span class="hint">For <code>ssh</code> in a terminal. This app does not read it: here the login is set on the folder or on the host.</span>
        </label>
        <span class="hint">An empty field takes what your config says for all hosts.</span>
        {#if err}<div class="err" role="alert">{err}</div>{/if}
        <div class="row">
          <button type="button" onclick={close} disabled={busy}>Cancel</button>
          <button type="submit" class="primary" disabled={busy || !loaded || !name.trim()}>{editing ? "Save" : "Add host"}</button>
        </div>
      </form>
    {/if}
  </div>
</div>

<style>
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0,0,0,0.6);
    display: flex; align-items: center; justify-content: center;
    z-index: 1000;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(480px, 92vw); max-height: 90vh; overflow-y: auto;
    padding: 1.1rem 1.3rem;
    box-shadow: 0 10px 40px rgba(0,0,0,0.5);
    display: flex; flex-direction: column; gap: 0.7rem;
  }
  form { display: flex; flex-direction: column; gap: 0.7rem; }
  h3 { margin: 0; font-size: var(--fs-md); }
  .msg { margin: 0; font-size: var(--fs-sm); color: var(--subtext0); overflow-wrap: anywhere; }
  pre {
    margin: 0; padding: 0.5rem 0.6rem; font-size: var(--fs-sm);
    background: var(--mantle); border: 1px solid var(--surface0); border-radius: var(--r-sm);
    white-space: pre-wrap; overflow-wrap: anywhere; user-select: text;
  }
  label { display: flex; flex-direction: column; gap: 0.25rem; }
  .lbl { color: var(--subtext0); font-size: var(--fs-xs); text-transform: uppercase; letter-spacing: 0.04em; }
  .hint { color: var(--overlay0); font-size: var(--fs-xs); line-height: 1.4; }
  .pair { display: flex; gap: 0.6rem; }
  .pair .grow { flex: 1; min-width: 0; }
  .pair .port { width: 6rem; }
  input {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.35rem 0.5rem; font: inherit; font-size: var(--fs-sm);
    width: 100%; box-sizing: border-box;
  }
  .err {
    background: color-mix(in oklab, var(--red) 12%, var(--bg-panel));
    border-left: 3px solid var(--red);
    color: var(--tint-text, var(--red-text));
    padding: 0.5rem 0.7rem; border-radius: 0 3px 3px 0;
    font-size: var(--fs-sm); overflow-wrap: anywhere; user-select: text;
  }
  .row { display: flex; justify-content: flex-end; gap: 0.5rem; }
  button {
    background: var(--surface0); color: var(--text); border: 0;
    padding: 0.35rem 0.8rem; border-radius: var(--r-sm);
    cursor: pointer; font: inherit; font-size: var(--fs-sm);
  }
  button:hover { background: var(--surface1); }
  button.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  button.primary:hover { background: var(--primary-hover); }
  button:disabled { opacity: 0.5; cursor: default; }
</style>
