<script lang="ts">
  // What an import did not take over, by setting. Open from the start: an
  // import that looks complete and is not costs more than a longer page.
  import type { NotCarried } from "./api";

  let { items, note }: { items: NotCarried[] | null | undefined; note: string } = $props();
  const SHOWN = 6;
  const main = $derived((items ?? []).filter((i) => !i.minor));
  const minor = $derived((items ?? []).filter((i) => i.minor));
  let open = $state<Record<string, boolean>>({});
</script>

{#if main.length}
  <div class="left">
    <strong>Not taken over</strong>
    <p>{note}</p>
    <ul>
      {#each main as i (i.what)}
        <li>
          <code>{i.what}</code>
          {#if i.hosts?.length}
            - {(open[i.what] ? i.hosts : i.hosts.slice(0, SHOWN)).join(", ")}
            {#if i.hosts.length > SHOWN && !open[i.what]}
              <button type="button" onclick={() => (open[i.what] = true)}>and {i.hosts.length - SHOWN} more</button>
            {/if}
          {/if}
        </li>
      {/each}
    </ul>
  </div>
{/if}
{#if minor.length}
  <p class="minor">Also left out, but you need not do anything: ssh-tool works without {minor.length === 1 ? "it" : "them"}: {minor.map((i) => i.what).join(", ")}.</p>
{/if}

<style>
  .left { margin-top: 0.6rem; padding: 0.5rem 0.7rem; border-left: 3px solid var(--yellow); background: var(--bg-panel); border-radius: var(--r-sm); }
  strong { color: var(--yellow-text); }
  p { margin: 0.2rem 0 0.35rem; font-size: var(--fs-sm); color: var(--subtext0); }
  p.minor { margin: 0.5rem 0 0; }
  ul { margin: 0; padding-left: 1.1rem; font-size: var(--fs-sm); color: var(--text); }
  li { overflow-wrap: anywhere; }
  button { background: none; border: none; padding: 0; font: inherit; color: var(--blue-text); cursor: pointer; text-decoration: underline; }
</style>
