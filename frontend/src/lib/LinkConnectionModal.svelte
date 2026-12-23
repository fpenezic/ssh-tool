<script lang="ts">
  // Picks the connection an inventory host stands for (linkModal).
  import { linkModal } from "./linkModal.svelte.ts";
  import { tree } from "./stores.svelte";
  import { clickOutside } from "./clickOutside";
  import SearchableSelect from "./SearchableSelect.svelte";
  import { modalKeys } from "./modalKeys";

  let value = $state("");

  // Saved connections (not local shells), the same address first.
  const options = $derived.by(() => {
    const p = linkModal.pending;
    if (!p) return [];
    const host = p.hostname.trim().toLowerCase();
    const out: { value: string; label: string; group?: string }[] = [];
    const rest: typeof out = [];
    for (const c of tree.connections) {
      if ((c.protocol ?? "").toLowerCase() === "local") continue;
      const o = { value: c.id, label: `${c.name}  ${c.hostname}` };
      if (host && c.hostname.trim().toLowerCase() === host) out.push({ ...o, group: "Same address" });
      else rest.push({ ...o, group: "Other connections" });
    }
    return [...out, ...rest];
  });

  // Chosen for the user only when one connection has the address (several:
  // two services on one host, the user's call), and only when a host
  // opens the dialog: a reload of the tree (a catalog sync) keeps what the
  // user picked.
  let openedFor: object | null = null;
  $effect(() => {
    const p = linkModal.pending;
    if (!p) { openedFor = null; return; }
    if (openedFor === p) return;
    openedFor = p;
    const same = options.filter((o) => o.group === "Same address");
    value = same.length === 1 ? same[0].value : "";
  });
</script>

{#if linkModal.pending}
<div class="overlay" role="dialog" aria-modal="true" aria-labelledby="link-conn-title" tabindex="-1">
  <div class="modal" use:clickOutside={{ onOutside: () => linkModal.cancel() }} use:modalKeys={{ onEscape: () => linkModal.cancel() }}>
    <h3 id="link-conn-title">Link {linkModal.pending.name} to a connection</h3>
    <p class="msg">
      Pick the connection that is this host (a catalog copy of it, say). The host is then no longer listed in its
      inventory folder, and jump chains through it use the connection. Unlink on the connection brings it back.
    </p>
    <SearchableSelect bind:value {options} placeholder="Search connections…" emptyLabel="(choose a connection)" />
    <div class="row">
      <button onclick={() => linkModal.cancel()}>Cancel</button>
      <button class="primary" disabled={!value} onclick={() => linkModal.link(value)}>Link</button>
    </div>
  </div>
</div>
{/if}

<style>
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0,0,0,0.6);
    display: flex; align-items: center; justify-content: center;
    z-index: 9500;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(480px, 92vw);
    padding: 1.1rem 1.3rem;
    box-shadow: 0 10px 40px rgba(0,0,0,0.5);
    display: flex; flex-direction: column; gap: 0.7rem;
  }
  h3 { margin: 0; font-size: var(--fs-md); }
  .msg { margin: 0; font-size: var(--fs-sm); color: var(--subtext0); }
  .row { display: flex; justify-content: flex-end; gap: 0.5rem; }
  button {
    background: var(--surface0); color: var(--text); border: 0;
    padding: 0.35rem 0.8rem; border-radius: var(--r-sm);
    cursor: pointer; font: inherit;
  }
  button:hover { background: var(--surface1); }
  button.primary { background: var(--primary); color: var(--base); }
  button:disabled { opacity: 0.5; cursor: default; }
</style>
