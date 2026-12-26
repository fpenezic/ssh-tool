<script lang="ts">
  // The editor of a session row under a connection: what the tree shows on
  // the right when the row is selected, like any other row. Its settings
  // are the row's own; blank fields use the connection's.
  import { untrack } from "svelte";
  import { treeSessions, selectOwner, ownerName, dynOwner } from "./treeSessions.svelte";
  import { tree } from "./stores.svelte";
  import { registerUnsaved } from "./unsaved.svelte.ts";
  import { contextMenu } from "./contextMenu.svelte.ts";
  import { becomeInheritedFrom, encodeBecomeAuth, encodeBecomeMethod, saveBecome, type BecomeInherited } from "./becomeForm";
  import { errMsg } from "./connectErrors";
  import type { TerminalSession, TerminalSessionInput } from "./api";
  import BecomeFields from "./BecomeFields.svelte";
  import Icon from "./Icon.svelte";
  import IconPicker from "./IconPicker.svelte";
  import { IconTerminal, IconPlay, IconStop, IconX } from "./iconMap";

  let { row }: { row: TerminalSession } = $props();

  interface Form {
    name: string;
    persistent: boolean;
    becomeUser: string;
    becomeMethod: string;
    becomeAuthRef: string;
    startDir: string;
    command: string;
    iconName: string;
    iconColor: string;
    iconImageId: string;
  }
  const formOf = (r: TerminalSession): Form => ({
    name: r.name,
    persistent: r.persistent,
    becomeUser: r.become_user ?? "",
    becomeMethod: encodeBecomeMethod(r),
    becomeAuthRef: encodeBecomeAuth(r),
    startDir: r.start_dir,
    command: r.command,
    iconName: r.icon_name ?? "",
    iconColor: r.icon_color ?? "",
    iconImageId: r.icon_image_id ?? "",
  });

  let form = $state<Form>(untrack(() => formOf(row)));
  let base = $state(untrack(() => JSON.stringify(formOf(row))));
  let error = $state("");
  let saving = $state(false);
  let nameEl = $state<HTMLInputElement | null>(null);
  const dirty = $derived(JSON.stringify(form) !== base);

  // Another row, or this one stored anew (a save, a sync): take it over.
  // With edits in progress, only the fields left untouched follow the
  // stored values, so a save does not write back what a sync replaced.
  const iconKeys: (keyof Form)[] = ["iconName", "iconColor", "iconImageId"];
  let shownId = untrack(() => row.id);
  $effect(() => {
    const r = row;
    untrack(() => {
      const next = formOf(r);
      if (r.id !== shownId || !dirty) {
        form = next;
        error = "";
      } else {
        const was = JSON.parse(base) as Form;
        const merged = { ...form } as Record<keyof Form, unknown>;
        for (const k of Object.keys(next) as (keyof Form)[]) {
          if (iconKeys.includes(k)) continue;
          if (form[k] === was[k]) merged[k] = next[k];
        }
        // The icon is one choice (an image or a built-in icon and its
        // colour): a local change to any part keeps all three, else all
        // three come from the update.
        if (iconKeys.every((k) => form[k] === was[k])) {
          for (const k of iconKeys) merged[k] = next[k];
        }
        form = merged as unknown as Form;
      }
      base = JSON.stringify(next);
      shownId = r.id;
    });
  });

  // A row just added: its name is the first thing to set.
  $effect(() => {
    if (treeSessions.focusName === row.id) {
      untrack(() => { treeSessions.focusName = null; });
      setTimeout(() => { nameEl?.focus(); nameEl?.select(); }, 0);
    }
  });

  const conn = $derived(tree.connectionById(row.connection_id));
  // The owner's name: the connection's, or the inventory host's.
  const owner = $derived(ownerName(row.connection_id));
  const dyn = $derived(dynOwner(row.connection_id));
  // The connection's own value first, then its folders. An inventory host
  // has no settings of its own here: its folder chain.
  const inh = $derived.by((): BecomeInherited => {
    if (!conn && !dyn) return {};
    const layers: { name: string; settings: any }[] = conn ? [{ name: conn.name, settings: conn.overrides }] : [];
    let cur = tree.folderById(conn ? (conn.folder_id ?? null) : dyn!.folderId);
    let guard = 0;
    while (cur && guard++ < 10000) {
      layers.push({ name: cur.name, settings: cur.settings });
      cur = tree.folderById(cur.parent_id ?? null);
    }
    return becomeInheritedFrom(layers);
  });
  const inhCommand = $derived(conn?.overrides?.initial_command ?? "");

  async function save(): Promise<boolean> {
    if (saving || !form.name.trim()) return false;
    const input: TerminalSessionInput = {
      name: form.name.trim(),
      persistent: form.persistent,
      start_dir: form.startDir.trim(),
      command: form.command.trim(),
      icon_name: form.iconName,
      icon_color: form.iconName ? form.iconColor : "",
      icon_image_id: form.iconImageId,
    };
    saveBecome(input, form);
    const sent = { name: form.name, startDir: form.startDir, command: form.command };
    saving = true;
    error = "";
    try {
      await treeSessions.save(row, input);
      // What was stored is trimmed: the form follows (a field typed into
      // while the save ran keeps the new text), or it stays dirty.
      form = {
        ...form,
        name: form.name === sent.name ? input.name : form.name,
        startDir: form.startDir === sent.startDir ? input.start_dir : form.startDir,
        command: form.command === sent.command ? input.command : form.command,
      };
      saving = false;
      // Typed into while saving: still unsaved, so a leave prompt stays.
      return !dirty;
    } catch (e) {
      error = errMsg(e);
      saving = false;
      return false;
    }
  }
  function discard() {
    form = JSON.parse(base);
    error = "";
  }

  $effect(() => registerUnsaved({
    label: () => `session "${row.name}"`,
    dirty: () => dirty,
    save,
    discard,
    busy: () => saving,
  }));

  async function toConnection() {
    if (!(await treeSessions.release())) return;
    treeSessions.selected = null;
    await selectOwner(row.connection_id);
  }

  function more(e: MouseEvent) {
    contextMenu.show(e, [
      ...(row.persistent ? [{ label: "End session…", iconComponent: IconStop, onSelect: () => void treeSessions.end(row.connection_id, row.name, row.id) }] : []),
      { label: "Remove from tree…", iconComponent: IconX, danger: true, onSelect: () => void treeSessions.remove(row) },
    ]);
  }

  function onKey(e: KeyboardEvent) {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s") {
      // Not on to the pane's handler, which would save the hidden
      // connection editor's draft.
      e.preventDefault();
      e.stopPropagation();
      void save();
    }
  }
</script>

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="session-editor" onkeydown={onKey}>
  <header>
    <div class="title">
      <span class="icon"><Icon imageId={form.iconImageId || null} iconName={form.iconName} iconColor={form.iconColor} size={16}>{#if form.persistent}<IconTerminal size={16} />{:else}<IconPlay size={16} />{/if}</Icon></span>
      <div class="names">
        <h2>{row.name}</h2>
        <div class="crumb">
          <button type="button" class="linklike" onclick={() => void toConnection()} title="Open the connection's settings">{owner || "connection"}</button>
          <span>&gt; {row.persistent ? "keeps running on the server (tmux)" : "launcher, a new tab each time"}</span>
        </div>
      </div>
    </div>
    <div class="actions">
      {#if dirty}<button type="button" onclick={discard} disabled={saving}>Discard</button>{/if}
      <button type="button" class:save-dirty={dirty} disabled={!dirty || saving || !form.name.trim()} onclick={() => void save()}>{saving ? "Saving…" : dirty ? "Save *" : "Save"}</button>
      <button type="button" class="primary" onclick={() => void treeSessions.open(row)}>Open</button>
      <button type="button" class="ghost" aria-label="More actions" title="More actions" onclick={more}><svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8"></circle><circle cx="12" cy="12" r="1.8"></circle><circle cx="19" cy="12" r="1.8"></circle></svg></button>
    </div>
  </header>

  {#if error}<div class="err">{error}</div>{/if}

  <div class="form">
    <label class="span-2">Name
      <input bind:this={nameEl} bind:value={form.name} maxlength={form.persistent ? 40 : 60} spellcheck="false" />
      <span class="note">{form.persistent ? "Letters, digits, - and _, up to 40 (it is the tmux session's name)." : "Any label, up to 60 characters."}</span>
    </label>
    <label class="span-2 check">
      <input type="checkbox" bind:checked={form.persistent} />
      <span>Keep running on the server (tmux)
        <span class="note">Survives disconnects, and opening it again attaches to it. The start directory and command apply when it starts.</span>
      </span>
    </label>

    <div class="span-2"><IconPicker
      kind="session"
      targetId={row.id}
      deferred
      currentIconId={form.iconImageId || null}
      currentIconName={form.iconName || null}
      currentIconColor={form.iconColor || null}
      fallbackEmoji=""
      onChange={(id) => { form.iconImageId = id ?? ""; if (id) { form.iconName = ""; form.iconColor = ""; } }}
      onNamedChange={(name, color) => { form.iconName = name; form.iconColor = name ? color : ""; form.iconImageId = ""; }}
    /></div>

    <p class="section span-2">Switch user</p>
    <BecomeFields bind:f={form} {inh} note={`Blank = ${owner || "the connection"}'s setting.`} />

    <p class="section span-2">Startup</p>
    <label class="span-2">Start directory
      <input bind:value={form.startDir} placeholder="home" autocapitalize="off" spellcheck="false" />
      <span class="note"><code>~</code> is the home of the user the session runs as.</span>
    </label>
    <label class="span-2">Command
      <textarea rows="3" bind:value={form.command} placeholder={inhCommand ? `(inherit from ${owner}: ${inhCommand.split("\n")[0]})` : `(${owner || "the connection"}'s initial command)`} autocapitalize="off" spellcheck="false"></textarea>
      <span class="note">Runs in place of the connection's initial command. One command per line.</span>
    </label>
  </div>
</div>

<style>
  .session-editor { padding: 0 1.25rem 1rem; color: var(--text); }
  header {
    position: sticky; top: 0; z-index: 2; background: var(--base);
    display: flex; align-items: center; justify-content: space-between; gap: 1rem;
    padding: 0.9rem 0 0.7rem; border-bottom: 1px solid var(--surface0); margin-bottom: 0.8rem;
  }
  .title { display: flex; align-items: center; gap: 0.6rem; min-width: 0; }
  .icon { color: var(--blue); display: inline-flex; }
  .names { min-width: 0; }
  h2 { margin: 0; font-size: var(--fs-lg, 1.1rem); }
  .crumb { font-size: var(--fs-sm); color: var(--overlay1); display: flex; gap: 0.3rem; align-items: baseline; }
  .linklike { background: none; border: 0; padding: 0; color: var(--sapphire-text); cursor: pointer; font: inherit; }
  .linklike:hover { text-decoration: underline; }
  .actions { display: flex; gap: 0.4rem; flex-shrink: 0; }
  button {
    background: var(--surface0); color: var(--text); border: 1px solid transparent;
    padding: 0.4rem 0.85rem; border-radius: var(--r-sm); cursor: pointer; font: inherit; line-height: 1.2;
  }
  button:hover:not(:disabled) { background: var(--surface1); }
  button:disabled { opacity: 0.5; cursor: not-allowed; }
  button.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  button.primary:hover:not(:disabled) { background: var(--primary-hover); }
  button.save-dirty { background: var(--yellow); color: var(--on-yellow); font-weight: 600; }
  button.save-dirty:hover:not(:disabled) { background: var(--peach); }
  button.ghost { background: transparent; border-color: var(--surface1); padding: 0.4rem 0.5rem; display: inline-flex; align-items: center; }
  .linklike, .linklike:hover { background: none; }
  .err { color: var(--red-text); margin: 0 0 0.6rem; font-size: var(--fs-sm); }
  .form { display: grid; grid-template-columns: repeat(auto-fit, minmax(280px, 1fr)); gap: 0.6rem 1rem; max-width: 1080px; }
  .span-2 { grid-column: 1 / -1; }
  label { display: flex; flex-direction: column; gap: 0.25rem; font-size: var(--fs-sm); color: var(--subtext0); min-width: 0; }
  label.check { flex-direction: row; align-items: flex-start; gap: 0.5rem; }
  .section { margin: 0.6rem 0 0; font-size: var(--fs-sm); font-weight: 600; color: var(--subtext1); border-bottom: 1px solid var(--surface0); padding-bottom: 0.2rem; }
  input:not([type="checkbox"]), textarea {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.35rem 0.5rem; font: inherit;
  }
  textarea { font-family: var(--font-mono, monospace); resize: vertical; }
  input:focus, textarea:focus { outline: 1px solid var(--blue); border-color: var(--blue); }
  .note { display: block; font-size: var(--fs-xs); color: var(--overlay1, var(--subtext0)); line-height: 1.3; }
</style>
