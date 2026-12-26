<script lang="ts">
  // The databases under a connection in the tree (dbTreeRows): its own
  // database and the listed ones, each unless "Show in tree" is off. A row
  // opens its Database tab on double-click or Enter, next to whatever the
  // connection itself opens (a terminal, usually). Kafka, one per connection,
  // is the last of them. Folded away with the
  // badge on the connection row (TreeDbToggle).
  import { onMount } from "svelte";
  import { connectionActions } from "./connectionActions.svelte";
  import { dbTabs, dbTreeRows, dbTreeSelectedUnder, KAFKA_ROW, kafkaTreeRow, type DbTreeRow } from "./dbState.svelte";
  import { paneTabs, selection, sessions, tree, view } from "./stores.svelte";
  import { api, type DbHandleInfo } from "./api";
  import { toast } from "./toast.svelte.ts";
  import { IconStar } from "./iconMap";
  import { treeBookmarks } from "./treeBookmarks.svelte";
  import { treeSessions } from "./treeSessions.svelte";
  import { collapsedDbs } from "./treeState.svelte";
  import { contextMenu } from "./contextMenu.svelte.ts";
  import { IconDb, IconKafka, IconTrash } from "./iconMap";
  import { kafkaTabs } from "./kafkaState.svelte";

  let { connId, depth }: { connId: string; depth: number } = $props();
  onMount(() => {
    void collapsedDbs.load();
    dbTabs.watchAlive();
    kafkaTabs.watchAlive();
  });
  const rows = $derived(collapsedDbs.isExpanded(connId) ? [] : dbTreeRows(tree.connectionById(connId)));
  const kafka = $derived(collapsedDbs.isExpanded(connId) ? null : kafkaTreeRow(tree.connectionById(connId)));
  // The status of a tab in this window. One that went to another window leaves
  // its session entry here, which nobody keeps current.
  const statusHere = (id: string) => (paneTabs.findTabForSession(id) ? sessions.tabs.find((t) => t.sessionId === id)?.status : undefined);
  // The Kafka tab's state, as for the databases below.
  const kafkaStatus = $derived.by(() => {
    const all = Object.values(kafkaTabs.infos).filter((i) => i.connection_id === connId)
      .map((i) => statusHere(i.id) ?? (i.down ? "error" : "connected"));
    return all.includes("connected") ? "live" : all.some((s) => s === "error" || s === "disconnected") ? "down" : "";
  });
  // Under a disabled connection the rows look disabled too; opening one
  // is refused like the connection itself, so the tooltip says why.
  const offHint = $derived(tree.sessionDisabledHint(connId, tree.connectionById(connId)?.name ?? ""));
  // Databases with a tab open: green only while connected (the server
  // answers; DbPane sets the tab's status from the backend's checks), red
  // once it does not, plain while connecting. A tab in another window has
  // no status here: its handle's last check decides.
  const tabStatus = (i: DbHandleInfo) => statusHere(i.id) ?? (i.down ? "error" : "connected");
  const mine = $derived(Object.values(dbTabs.infos).filter((i) => i.connection_id === connId));
  const openIds = $derived(new Set(mine.filter((i) => tabStatus(i) === "connected").map((i) => i.target_id ?? "")));
  // Why a row is red: the server check failed (a handle's down), or only
  // the tab's own error (its tree failed to load) - said differently.
  const downWhy = $derived(new Map(mine.map((i) => [i.target_id ?? "", !!i.down])));
  const downIds = $derived(new Set(mine.filter((i) => ["error", "disconnected"].includes(tabStatus(i))).map((i) => i.target_id ?? "")));

  // Double-click by timing, like connection rows: native dblclick does not
  // fire reliably on touch WebViews.
  let lastId: string | null = null;
  let lastAt = 0;
  // A click selects the row and shows the connection's Database settings.
  // False on Stay in the unsaved prompt: then nothing else happens either.
  async function select(r: { id: string }): Promise<boolean> {
    // The selection first (it asks about every draft of another
    // connection), then the tab: on the same connection Services replaces
    // Forwards, and a half-edited forward asks there.
    if (!(await selection.selectConnection(connId))) return false;
    if (!(await treeSessions.release())) return false;
    if (!(await view.forceEditorTab("db"))) return false;
    treeBookmarks.selected = null;
    treeSessions.selected = null;
    dbTabs.treeSelected = { connId, id: r.id };
    return true;
  }
  function isSelected(r: { id: string }): boolean {
    return dbTreeSelectedUnder(connId) && dbTabs.treeSelected?.id === r.id;
  }
  async function onClick(r: { id: string }) {
    const now = Date.now();
    if (!(await select(r))) {
      lastId = null;
      return;
    }
    if (r.id === lastId && now - lastAt < 400) {
      lastId = null;
      open(r);
    } else {
      lastId = r.id;
      lastAt = now;
    }
  }
  function open(r: { id: string }) {
    void (r.id === KAFKA_ROW ? connectionActions.openKafka(connId) : connectionActions.openDb(connId, r.id));
  }
  async function openKafkaMenu(e: MouseEvent) {
    e.preventDefault(); // before the await, as below
    if (!(await select({ id: KAFKA_ROW }))) return;
    contextMenu.show(e, [{ label: "Open", iconComponent: IconKafka, onSelect: () => open({ id: KAFKA_ROW }) }]);
  }
  async function openMenu(e: MouseEvent, r: DbTreeRow) {
    // Before the await: on Stay the app's menu is not shown, and the
    // browser's own must not come up in its place.
    e.preventDefault();
    if (!(await select(r))) return;
    contextMenu.show(e, [
      { label: "Open", iconComponent: IconDb, onSelect: () => void connectionActions.openDb(connId, r.id) },
      ...(r.isDefault || rows.length < 2 ? [] : [{ label: "Set as default", iconComponent: IconStar, onSelect: () => void setDefault(r) }]),
      { label: "Remove...", iconComponent: IconTrash, onSelect: () => void connectionActions.removeDbRow(connId, r.id) },
    ]);
  }
  // The default opens on "Double-click opens: Database" and lists first.
  async function setDefault(r: DbTreeRow) {
    try {
      await api.dbSetDefault(connId, r.id);
      await tree.load();
    } catch (e) {
      toast.err(`Set as default: ${String((e as any)?.message ?? e)}`);
    }
  }
</script>

{#each rows as r (r.id)}
  <div
    class="row"
    class:selected={isSelected(r)}
    class:live={openIds.has(r.id)}
    class:down={!openIds.has(r.id) && downIds.has(r.id)}
    class:disabled={!!offHint}
    style="--depth: {depth};"
    role="treeitem"
    tabindex="0"
    aria-selected={isSelected(r)}
    data-kind="database"
    title={`${r.label}${r.detail ? ` (${r.detail})` : ""}${openIds.has(r.id) ? " - open" : downIds.has(r.id) ? (downWhy.get(r.id) ? " - open, the server does not answer" : " - open, with an error (see its tab)") : ""}${offHint ? `\n${offHint}` : "\nDouble-click to open the database"}`}
    onclick={() => onClick(r)}
    oncontextmenu={(e) => openMenu(e, r)}
    onkeydown={(e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        void connectionActions.openDb(connId, r.id);
      }
    }}
  >
    <span class="chev"></span>
    <span class="icon"><IconDb size={12} /></span>
    <span class="name">{r.label}</span>
    {#if r.isDefault && rows.length > 1}<span class="def" title="The default: Double-click opens -> Database opens it">default</span>{/if}
    <span class="host">{r.detail}</span>
  </div>
{/each}
{#if kafka}
  {@const row = { id: KAFKA_ROW }}
  <div
    class="row"
    class:selected={isSelected(row)}
    class:live={kafkaStatus === "live"}
    class:down={kafkaStatus === "down"}
    class:disabled={!!offHint}
    style="--depth: {depth};"
    role="treeitem"
    tabindex="0"
    aria-selected={isSelected(row)}
    data-kind="kafka"
    title={`Kafka${kafka.detail ? ` (${kafka.detail})` : ""}${kafkaStatus === "live" ? " - open" : kafkaStatus === "down" ? " - open, with an error (see its tab)" : ""}\n${offHint || "Double-click to open Kafka"}`}
    onclick={() => onClick(row)}
    oncontextmenu={openKafkaMenu}
    onkeydown={(e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        open(row);
      }
    }}
  >
    <span class="chev"></span>
    <span class="icon"><IconKafka size={12} /></span>
    <span class="name">Kafka</span>
    <span class="host">{kafka.detail}</span>
  </div>
{/if}

<style>
  .row {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    width: 100%;
    padding: var(--row-pad-y) 0.4rem var(--row-pad-y) calc(0.4rem + var(--depth, 0) * 1rem);
    cursor: pointer;
    border-radius: var(--r-sm);
  }
  .row:hover { background: var(--surface0); }
  .row.selected { background: var(--surface1); }
  .row.live .name { font-weight: 600; color: var(--green-text); }
  .row.live .icon { color: var(--green); }
  .row.down .name { font-weight: 600; color: var(--red-text); }
  .row.down .icon { color: var(--red); }
  .row:focus-visible { outline: 1px solid var(--blue); outline-offset: -1px; }
  /* Same look as a disabled connection row (TreeNode). */
  .row.disabled { opacity: 0.45; }
  .row.disabled .name { font-style: italic; }
  .chev { width: 1rem; flex-shrink: 0; }
  .icon { width: 1.2rem; display: inline-flex; justify-content: center; flex-shrink: 0; color: var(--teal); }
  .name {
    flex: 1; min-width: 3rem; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
    color: var(--subtext1); font-size: 0.92em;
  }
  @media (pointer: coarse) {
    .row { padding-top: 0.5rem; padding-bottom: 0.5rem; }
    .chev { width: 1.8rem; }
  }
  .def { flex-shrink: 0; font-size: var(--fs-xs); color: var(--teal-text); border: 1px solid color-mix(in srgb, var(--teal) 45%, transparent); border-radius: var(--r-md); padding: 0 0.3rem; }
  .host {
    color: var(--overlay1); font-size: var(--fs-xs); margin-left: 0.4rem;
    overflow: hidden; text-overflow: ellipsis; white-space: nowrap; max-width: 45%;
  }
</style>
