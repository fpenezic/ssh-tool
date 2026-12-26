<script lang="ts">
  // Which values an import left to the target folder, and which it wrote on
  // the connections: those win over the folder's from then on.
  import type { NotCarried } from "./api";

  let { from, own }: { from: NotCarried[] | null | undefined; own: NotCarried[] | null | undefined } = $props();
  // One of its own on a single connection is what one expects.
  const shared = $derived((own ?? []).filter((i) => (i.hosts?.length ?? 0) > 1));
  const list = (items: NotCarried[]) => items.map((i) => `${i.what} (${i.hosts?.length ?? 0})`).join(", ");
</script>

{#if from?.length}
  <li>Left to the folder, which already gives them: {list(from)}</li>
{/if}
{#if shared.length}
  <li>Written on each connection, so a later change on the folder does not reach them: {list(shared)}</li>
{/if}
