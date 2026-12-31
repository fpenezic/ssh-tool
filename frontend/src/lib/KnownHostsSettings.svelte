<script lang="ts">
  // Settings > Known hosts: the host keys accepted with "Trust & remember",
  // what uses each, and a way to forget one.
  import { onMount, untrack } from "svelte";
  import { api, type KnownHost } from "./api";
  import { tree, view } from "./stores.svelte";
  import { folderOf } from "./askOpen";
  import { EventsOn } from "./wailsRuntime";
  import { errMsg } from "./connectErrors";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { toast } from "./toast.svelte";
  import { addressOf, filterHosts, usersByHost, usersOf } from "./knownHosts";

  let hosts = $state<KnownHost[] | null>(null);
  let filter = $state("");
  let busy = $state(false);
  let error = $state("");

  // The hosts of a deleted inventory stay in dynamicEntries until a reload.
  const present = $derived(Object.fromEntries(Object.entries(tree.dynamicEntries).filter(([id]) => id in tree.dynamicFolders)));
  const users = $derived(usersByHost(tree.everyConnection(), present, tree.everyFolder()));
  const shown = $derived(filterHosts(hosts ?? [], users, filter));

  const placed = (u: { id: string; name: string }) => {
    const folder = folderOf(u.id);
    return folder ? `${folder} / ${u.name}` : u.name;
  };

  let gen = 0; // the newest read is the one shown
  async function load() {
    const mine = ++gen;
    try {
      const list = await api.knownHostsList();
      if (mine !== gen) return;
      hosts = list;
      error = "";
    } catch (e) {
      if (mine === gen) error = errMsg(e);
    }
  }
  // Settings stays mounted behind the other tabs: read again on the way back.
  $effect(() => { if (view.tab === "settings") untrack(() => void load()); });
  // The tree can be read later than this page, and a sync can bring a folder.
  const inventories = $derived(Object.keys(tree.dynamicFolders).sort().join());
  $effect(() => { if (inventories && view.tab === "settings") untrack(() => void tree.loadInventories()); });
  onMount(() => EventsOn("profile_reloaded", () => void load()));

  async function forget(list: KnownHost[]) {
    if (busy || !list.length) return;
    busy = true;
    try {
      const one = list.length === 1;
      const ok = await showConfirm({
        title: one ? `Forget the host key of ${addressOf(list[0])}?` : `Forget ${list.length} host keys?`,
        message: `${one ? "" : `${list.slice(0, 12).map(addressOf).join("\n")}${list.length > 12 ? `\nand ${list.length - 12} more` : ""}\n\n`}The next connect asks you to accept the key again. Sessions that are open stay open.`,
        okLabel: one ? "Forget" : `Forget ${list.length}`,
        danger: true,
        focusCancel: true,
      });
      if (!ok) return;
      const gone = await api.knownHostsForget(list);
      if (gone < list.length) toast.err(`${list.length - gone} not forgotten: the key was changed or removed meanwhile.`);
    } catch (e) {
      toast.err(errMsg(e));
    } finally {
      await load();
      busy = false;
    }
  }
</script>

<div class="group group-wide">
  <h2>Known hosts</h2>
  <p class="hint">
    The host keys you accepted with <strong>Trust &amp; remember</strong>. A server that answers with another key is
    not connected to without a warning. Forget a key after a server was reinstalled, or when you accepted it by mistake.
    With sync on, the list travels with the profile: forget the key on one machine and push, or a later pull can bring it back.
  </p>
  <div class="bar">
    <input type="text" placeholder="Address, connection or fingerprint" aria-label="Filter known hosts" bind:value={filter} spellcheck="false" autocomplete="off" />
    <span class="hint count">{shown.length === (hosts?.length ?? 0) ? `${shown.length} keys` : `${shown.length} of ${hosts?.length} keys`}</span>
    {#if filter.trim() && shown.length > 1}
      <button class="danger" onclick={() => forget(shown)} disabled={busy}>Forget these {shown.length}…</button>
    {/if}
  </div>
  {#if error}<div class="err" role="alert">{error} <button onclick={load}>Try again</button></div>{/if}
  {#if hosts === null}
    {#if !error}<p class="hint">Loading…</p>{/if}
  {:else if hosts.length === 0}
    <p class="hint">No keys yet. The first connect to a server asks about its key.</p>
  {:else if shown.length === 0}
    <p class="hint">Nothing matches the filter.</p>
  {:else}
    <div class="wrap selectable">
      <table>
        <thead><tr><th>Address</th><th>Used by</th><th>Key</th><th>Accepted</th><th></th></tr></thead>
        <tbody>
          {#each shown as h (addressOf(h))}
            {@const by = usersOf(users, h)}
            <tr>
              <td class="mono">{addressOf(h)}</td>
              <td title={by.map(placed).join("\n")}>
                {#if by.length}{by.slice(0, 2).map((u) => u.name).join(", ")}{by.length > 2 ? ` +${by.length - 2}` : ""}{:else}<span class="dim" title="No connection or inventory host is listed with this address. An inventory host behind a bastion can still use it.">none found</span>{/if}
              </td>
              <td class="mono"><span class="dim">{h.key_type}</span><br />{h.fingerprint}</td>
              <td class="when">{new Date(h.added_at * 1000).toLocaleDateString()}</td>
              <td class="act"><button onclick={() => forget([h])} disabled={busy} aria-label={`Forget the host key of ${addressOf(h)}`}>Forget</button></td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</div>

<style>
  .group { max-width: 1200px; width: 100%; }
  h2 { margin: 0 0 0.4rem; }
  .hint { color: var(--text-muted); font-size: var(--fs-sm); line-height: 1.5; margin: 0 0 0.6rem; }
  .bar { display: flex; align-items: center; gap: 0.6rem; margin-bottom: 0.6rem; flex-wrap: wrap; }
  .bar input {
    flex: 1; min-width: 14rem; padding: 0.35rem 0.5rem; font: inherit; font-size: var(--fs-sm);
    background: var(--mantle); color: var(--text); border: 1px solid var(--surface1); border-radius: var(--r-sm);
  }
  button {
    background: var(--surface0); color: var(--text); border: 0; border-radius: var(--r-sm);
    padding: 0.25rem 0.6rem; font: inherit; font-size: var(--fs-sm); cursor: pointer;
  }
  button:hover:not(:disabled) { background: var(--surface1); }
  button:disabled { opacity: 0.5; cursor: default; }
  .bar .count { margin: 0; white-space: nowrap; }
  button.danger { color: var(--red-text); }
  .err { color: var(--red-text); font-size: var(--fs-sm); margin-bottom: 0.6rem; }
  .wrap { border: 1px solid var(--border); border-radius: var(--r-sm); background: var(--bg-panel); overflow-x: auto; }
  table { width: 100%; border-collapse: collapse; font-size: var(--fs-sm); }
  th, td { padding: 0.4rem 0.55rem; text-align: left; vertical-align: top; border-bottom: 1px solid var(--border); overflow-wrap: anywhere; }
  tbody tr:last-child td { border-bottom: 0; }
  tbody tr:hover { background: color-mix(in oklab, var(--accent) 5%, var(--bg-panel)); }
  th { color: var(--text-muted); font-weight: 600; }
  .mono { font-family: ui-monospace, monospace; }
  .dim { color: var(--text-muted); }
  .when { white-space: nowrap; }
  .act { text-align: right; }
</style>
