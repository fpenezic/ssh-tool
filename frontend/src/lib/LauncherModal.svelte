<script lang="ts">
  // New / edit a session row under a connection: a tmux session, or a plain
  // shell with its own user, directory and command.
  import { untrack } from "svelte";
  import { launcherModal } from "./launcherModal.svelte.ts";
  import { treeSessions } from "./treeSessions.svelte";
  import { becomeInheritedFrom, encodeBecomeAuth, encodeBecomeMethod, saveBecome, type BecomeInherited } from "./becomeForm";
  import { tree } from "./stores.svelte";
  import { errMsg } from "./connectErrors";
  import type { TerminalSessionInput } from "./api";
  import BecomeFields from "./BecomeFields.svelte";

  interface Form {
    name: string;
    persistent: boolean;
    becomeUser: string;
    becomeMethod: string;
    becomeAuthRef: string;
    startDir: string;
    command: string;
  }
  let form = $state<Form | null>(null);
  let error = $state("");
  let saving = $state(false);
  let nameEl = $state<HTMLInputElement | null>(null);

  $effect(() => {
    const p = launcherModal.pending;
    untrack(() => {
      error = "";
      saving = false;
      const r = p?.row;
      form = p ? {
        name: r?.name ?? "",
        persistent: r?.persistent ?? false,
        becomeUser: r?.become_user ?? "",
        becomeMethod: encodeBecomeMethod(r),
        becomeAuthRef: encodeBecomeAuth(r),
        startDir: r?.start_dir ?? "",
        command: r?.command ?? "",
      } : null;
      if (p) setTimeout(() => nameEl?.focus(), 0);
    });
  });

  const conn = $derived(launcherModal.pending ? tree.connectionById(launcherModal.pending.connId) : null);
  // The connection's own value first, then its folders.
  const inh = $derived.by((): BecomeInherited => {
    if (!conn) return {};
    const layers = [{ name: conn.name, settings: conn.overrides }];
    let cur = tree.folderById(conn.folder_id ?? null);
    let guard = 0;
    while (cur && guard++ < 10000) {
      layers.push({ name: cur.name, settings: cur.settings });
      cur = tree.folderById(cur.parent_id ?? null);
    }
    return becomeInheritedFrom(layers);
  });

  async function save() {
    const p = launcherModal.pending;
    if (!p || !form || saving || !form.name.trim()) return;
    const input: TerminalSessionInput = {
      name: form.name.trim(),
      persistent: form.persistent,
      start_dir: form.startDir.trim(),
      command: form.command.trim(),
    };
    saveBecome(input, form);
    saving = true;
    error = "";
    // The dialog may have been closed or opened for another row meanwhile:
    // the answer belongs to this request only.
    try {
      await treeSessions.save(p.connId, p.row, input);
      if (launcherModal.pending === p) launcherModal.close();
    } catch (e) {
      if (launcherModal.pending === p) error = errMsg(e);
    }
    if (launcherModal.pending === p) saving = false;
  }

  function onKey(e: KeyboardEvent) {
    e.stopPropagation();
    if (e.key === "Escape") {
      e.preventDefault();
      launcherModal.close();
    } else if (e.key === "Enter" && (e.target as HTMLElement).tagName === "INPUT") {
      e.preventDefault();
      void save();
    }
  }
</script>

{#if form && launcherModal.pending}
<div class="overlay" role="dialog" aria-modal="true" aria-label="Session" tabindex="-1" onkeydown={onKey}>
  <div class="modal">
    <h3>{launcherModal.pending.row ? "Edit session" : "New session"}{conn ? ` - ${conn.name}` : ""}</h3>
    <div class="fields">
      <label class="span-2">Name
        <input bind:this={nameEl} bind:value={form.name} maxlength={form.persistent ? 40 : 60} placeholder={form.persistent ? "build" : "nginx logs"} spellcheck="false" />
        <span class="note">{form.persistent ? "Letters, digits, - and _, up to 40." : "Any label, up to 60 characters."}</span>
      </label>
      <label class="span-2 check">
        <input type="checkbox" bind:checked={form.persistent} />
        <span>Keep running on the server (tmux)
          <span class="note">Survives disconnects and opening it again attaches to it. The start directory and command apply only when it starts.</span>
        </span>
      </label>
      <p class="section span-2">Switch user</p>
      <BecomeFields bind:f={form} {inh} note="Blank = the connection's setting." />
      <p class="section span-2">Startup</p>
      <label class="span-2">Start directory
        <input bind:value={form.startDir} placeholder="home" autocapitalize="off" spellcheck="false" />
        <span class="note"><code>~</code> is the home of the user the session runs as.</span>
      </label>
      <label class="span-2">Command
        <textarea rows="3" bind:value={form.command} placeholder="(the connection's initial command)" autocapitalize="off" spellcheck="false"></textarea>
        <span class="note">One command per line.</span>
      </label>
    </div>
    {#if error}<div class="err">{error}</div>{/if}
    <div class="actions">
      <button onclick={() => launcherModal.close()}>Cancel</button>
      <button class="primary" disabled={saving || !form.name.trim()} onclick={() => void save()}>
        {launcherModal.pending.row ? "Save" : "Create and open"}
      </button>
    </div>
  </div>
</div>
{/if}

<style>
  .overlay {
    position: fixed; inset: 0; background: rgba(0,0,0,0.6);
    display: flex; align-items: center; justify-content: center;
    z-index: 9000;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(520px, 94vw); max-height: 90vh; overflow: auto;
    padding: 1.1rem 1.3rem; box-shadow: 0 10px 40px rgba(0,0,0,0.5);
  }
  h3 { margin: 0 0 0.8rem; font-size: var(--fs-md); }
  .fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 0.6rem 1rem; }
  .span-2 { grid-column: 1 / -1; }
  label { display: flex; flex-direction: column; gap: 0.25rem; min-width: 0; font-size: var(--fs-sm); color: var(--subtext0); }
  label.check { flex-direction: row; align-items: flex-start; gap: 0.5rem; }
  .section { margin: 0.4rem 0 0; font-size: var(--fs-sm); font-weight: 600; color: var(--subtext1); border-bottom: 1px solid var(--surface0); padding-bottom: 0.2rem; }
  input:not([type="checkbox"]), textarea {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.35rem 0.5rem; font: inherit;
  }
  textarea { font-family: var(--font-mono, monospace); resize: vertical; }
  input:focus, textarea:focus { outline: 1px solid var(--blue); border-color: var(--blue); }
  .note { display: block; font-size: var(--fs-xs); color: var(--overlay1, var(--subtext0)); line-height: 1.3; }
  .err { margin-top: 0.6rem; color: var(--red); font-size: var(--fs-sm); }
  .actions { display: flex; justify-content: flex-end; gap: 0.5rem; margin-top: 0.9rem; }
  button { background: var(--surface0); color: var(--text); border: 0; padding: 0.35rem 0.8rem; border-radius: var(--r-sm); cursor: pointer; font: inherit; }
  button:hover:not(:disabled) { background: var(--surface1); }
  button:disabled { opacity: 0.5; cursor: not-allowed; }
  button.primary { background: var(--blue); color: var(--on-accent); font-weight: 600; }
  button.primary:hover:not(:disabled) { background: var(--sapphire); }
</style>
