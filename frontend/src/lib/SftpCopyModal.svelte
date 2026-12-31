<script lang="ts">
  import { onMount } from "svelte";
  // "Copy to server...": the open session and the directory there that the
  // files selected in an SFTP browser go to.
  import { api, type SftpEntry } from "./api";
  import { errMsg } from "./connectErrors";
  import { folderOf, openTarget } from "./askOpen";
  import { tree } from "./stores.svelte";
  import { itemsLabel, startCopy } from "./sftpCopy";
  import { IconFolder } from "./iconMap";
  import FleetShell from "./FleetShell.svelte";

  interface Props {
    sessionId: string;
    items: SftpEntry[];
    onStarted: (transferId: string, label: string) => void;
    onClose: () => void;
  }
  let { sessionId, items, onStarted, onClose }: Props = $props();

  type Target = { session_id: string; connection_id: string; name: string; hostname: string };
  let targets = $state<Target[] | null>(null);
  let sourceName = $state("");
  let target = $state("");
  let dir = $state("");
  let draft = $state("");
  let folders = $state<SftpEntry[]>([]);
  let loading = $state(false);
  let busy = $state(false);
  let error = $state("");

  const label = (t: Target) => {
    const name = t.hostname && t.hostname !== t.name ? `${t.name} (${t.hostname})` : t.name || t.hostname;
    const folder = folderOf(t.connection_id);
    return folder ? `${name} - ${folder}` : name;
  };

  onMount(async () => {
    try {
      const all = (await api.sshActiveSessions()) ?? [];
      const me = all.find((s) => s.session_id === sessionId);
      sourceName = me?.name ?? "";
      const seen = new Set<string>();
      targets = all.filter((s) => {
        // Two tabs to one server are one target, and this one is not "another".
        const key = s.connection_id || s.session_id;
        if (s.session_id === sessionId || (me?.connection_id && s.connection_id === me.connection_id) || seen.has(key)) return false;
        seen.add(key);
        return true;
      });
      // A detached window has not read the inventories, which say the folder.
      if (targets.some((t) => t.connection_id.startsWith("dyn:") && !openTarget(t.connection_id))) {
        for (const id of Object.keys(tree.dynamicFolders)) if (!tree.dynamicEntries[id]) void tree.loadDynamicEntries(id);
      }
      // Never preselected, not even when only one is open: the wrong server
      // is one click away then.
    } catch (e: any) {
      targets ??= [];
      error = errMsg(e);
    }
  });

  let gen = 0;
  async function list(path: string) {
    if (!target) return;
    const mine = ++gen;
    loading = true;
    error = "";
    try {
      const r = await api.sftpList(target, path);
      if (mine !== gen) return;
      dir = draft = r.path;
      folders = (r.entries ?? []).filter((e) => e.is_dir).sort((a, b) => a.name.localeCompare(b.name));
    } catch (e: any) {
      if (mine === gen) error = errMsg(e);
    } finally {
      if (mine === gen) loading = false;
    }
  }

  function pick() {
    dir = draft = "";
    folders = [];
    void list("");
  }

  const parent = (p: string) => p.slice(0, p.lastIndexOf("/")) || "/";

  async function go() {
    const t = targets?.find((x) => x.session_id === target);
    if (!t || busy) return;
    busy = true; // first: the server must not change under the check of the path
    error = "";
    try {
      // A typed path that was not opened yet counts: it is what the user sees.
      if (draft !== dir) {
        await list(draft.trim());
        if (error) return;
      }
      const id = await startCopy(sessionId, items, target, dir, t.name, folderOf(t.connection_id));
      if (id) {
        onStarted(id, `${itemsLabel(items)} → ${t.name}:${dir}`);
        onClose();
      }
    } catch (e: any) {
      error = errMsg(e);
    } finally {
      busy = false;
    }
  }
</script>

<FleetShell
  title="Copy to server"
  sub={`${itemsLabel(items)}${sourceName ? ` from ${sourceName}` : ""} · goes through this computer, the servers need no connection to each other`}
  onClose={() => { if (!busy) onClose(); }}
>
  {#if targets === null}
    <p class="fdim">Loading…</p>
  {:else if targets.length === 0}
    <p>No other server is open. Open a terminal to the one you want to copy to, then try again.</p>
  {:else}
    <div class="col">
      <label for="sc-target" class="fdim">Server</label>
      <select id="sc-target" class="fselect" bind:value={target} onchange={pick} disabled={busy}>
        <option value="" disabled>Choose a server</option>
        {#each targets as t (t.session_id)}<option value={t.session_id}>{label(t)}</option>{/each}
      </select>
      <span class="fdim">Only servers you have open are listed. For another one, open a terminal to it first.</span>
    </div>
    {#if target}
      <div class="col">
        <label for="sc-dir" class="fdim">Folder there</label>
        <input
          id="sc-dir" class="finput fmono" bind:value={draft} spellcheck="false" autocomplete="off" disabled={busy}
          onkeydown={(e) => { if (e.key === "Enter") { e.preventDefault(); void list(draft.trim()); } }}
        />
      </div>
      <div class="folders" aria-busy={loading}>
        {#if dir && dir !== "/"}
          <button onclick={() => list(parent(dir))} disabled={busy}><IconFolder size={13} /> ..</button>
        {/if}
        {#each folders as f (f.path)}
          <button onclick={() => list(f.path)} disabled={busy}><IconFolder size={13} /> {f.name}</button>
        {/each}
        {#if !loading && dir && folders.length === 0}<span class="fdim none">No folders in here.</span>{/if}
      </div>
    {/if}
  {/if}
  {#if error}<p class="ferr" role="alert">{error}</p>{/if}

  {#snippet footer()}
    <button class="fbtn" onclick={onClose} disabled={busy}>Cancel</button>
    <button class="fbtn primary" onclick={go} disabled={busy || loading || !target || !draft.trim()}>Copy here</button>
  {/snippet}
</FleetShell>

<style>
  .col { display: flex; flex-direction: column; gap: 0.3rem; margin-bottom: 0.7rem; }
  .folders {
    height: 16rem; overflow-y: auto; padding: 0.25rem;
    border: 1px solid var(--surface1); border-radius: var(--r-sm); background: var(--mantle);
  }
  .folders button {
    display: flex; align-items: center; gap: 0.4rem; width: 100%;
    background: none; border: 0; color: var(--text); font: inherit; text-align: left;
    padding: 0.2rem 0.4rem; border-radius: var(--r-sm); cursor: pointer;
  }
  .folders button:hover:not(:disabled) { background: var(--surface0); }
  .none { padding: 0.2rem 0.4rem; display: block; }
</style>
