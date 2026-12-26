<script lang="ts">
  // Which values an import left to the target folder, and which it wrote on
  // the connections: those win over the folder's from then on. A jump host that
  // came with the import can be put on the folder here.
  import { untrack } from "svelte";
  import { api, type FolderJumpOffer, type NotCarried } from "./api";
  import { tree } from "./stores.svelte";
  import { errMsg } from "./connectErrors";

  let { from, own, folderId = "" }: { from: NotCarried[] | null | undefined; own: NotCarried[] | null | undefined; folderId?: string } = $props();

  let offer = $state<FolderJumpOffer | null>(null);
  let done = $state("");
  let moved = $state<string[]>([]); // the connections whose jump host is the folder's now
  // By the connections: the import names a jump host as its file does.
  const left = (i: NotCarried): NotCarried => (i.what.startsWith("jump host ") ? { ...i, hosts: (i.hosts ?? []).filter((h) => !moved.includes(h)) } : i);
  let err = $state("");
  let busy = $state(false);
  // One of its own on a single connection is what one expects.
  const shared = $derived((own ?? []).map(left).filter((i) => (i.hosts?.length ?? 0) > 1));
  const list = (items: NotCarried[]) => items.map((i) => `${i.what} (${i.hosts?.length ?? 0})`).join(", ");
  $effect(() => {
    void own; // each import anew
    const id = folderId;
    untrack(() => { offer = null; done = err = ""; moved = []; });
    if (!id || !own?.some((i) => i.what.startsWith("jump host "))) return;
    let over = false;
    api.importFolderJump(id).then((o) => { if (!over) offer = o; }).catch((e) => console.warn("folder jump host:", e));
    return () => { over = true; };
  });

  async function take() {
    if (!offer || busy) return;
    const o = offer;
    busy = true;
    err = "";
    try {
      await api.importFolderJumpTake(o.folder_id, o.key);
      done = `${o.folder_name} now gives the jump host ${o.jump}, and ${o.count} connections take it from there.`;
      moved = o.hosts;
      offer = null;
      await tree.load();
    } catch (e) {
      err = errMsg(e);
    } finally {
      busy = false;
    }
  }
</script>

{#if from?.length}
  <li>Left to the folder, which already gives them: {list(from)}</li>
{/if}
{#if shared.length}
  <li>Written on each connection, so a later change on the folder does not reach them: {list(shared)}</li>
{/if}
{#if offer}
  <li>{offer.count} connections in {offer.folder_name} have the jump host {offer.jump}, each on its own.
    <button type="button" class="take" disabled={busy} onclick={take}>Put it on the folder</button>
    <span class="dim">They take it from there, so you change it in one place.{offer.keep ? ` What goes without a jump host now stays that way (${offer.keep}).` : ""}</span></li>
{/if}
{#if done}<li role="status">{done}</li>{/if}
{#if err}<li class="warn" role="alert">{err}</li>{/if}

<style>
  .take {
    background: var(--surface0); color: var(--text); border: 0; border-radius: var(--r-sm);
    padding: 0.15rem 0.6rem; margin: 0 0.3rem; font: inherit; cursor: pointer;
  }
  .take:hover:not(:disabled) { background: var(--surface1); }
  .dim { color: var(--subtext0); }
  .warn { color: var(--yellow-text); }
</style>
