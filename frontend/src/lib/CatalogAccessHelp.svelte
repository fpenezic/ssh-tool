<script lang="ts">
  // A catalog's "who to ask for access" line (access_help, revision 27):
  // plain text an admin wrote, with its https URLs as links that open in
  // the system browser. Nothing else in it is markup.
  import { api } from "./api";

  let { text, lead = "To get access:" }: { text: string; lead?: string } = $props();

  type Part = { text: string; url?: string };
  const parts = $derived.by(() => {
    const out: Part[] = [];
    const re = /https:\/\/[^\s<>"']+/g;
    let last = 0;
    for (const m of text.matchAll(re)) {
      // A trailing full stop or comma belongs to the sentence.
      let url = m[0];
      const trail = url.match(/[.,;:!?)]+$/);
      if (trail) url = url.slice(0, -trail[0].length);
      if (m.index! > last) out.push({ text: text.slice(last, m.index) });
      out.push({ text: url, url });
      last = m.index! + url.length;
    }
    if (last < text.length) out.push({ text: text.slice(last) });
    return out;
  });
</script>

{#if text}
  <p class="access-help">
    <strong>{lead}</strong>
    {#each parts as p, i (i)}{#if p.url}<button class="linklike" onclick={() => api.openURL(p.url!)}>{p.text}</button>{:else}{p.text}{/if}{/each}
  </p>
{/if}

<style>
  .access-help {
    margin: 0.5rem 0; padding: 0.5rem 0.7rem; border-radius: var(--r-sm);
    border: 1px solid color-mix(in srgb, var(--blue) 35%, transparent);
    background: color-mix(in srgb, var(--blue) 8%, transparent);
    font-size: var(--fs-sm); color: var(--text); overflow-wrap: anywhere;
  }
  .linklike {
    background: none; border: none; padding: 0; color: var(--sapphire-text);
    font: inherit; cursor: pointer; text-decoration: underline;
  }
</style>
