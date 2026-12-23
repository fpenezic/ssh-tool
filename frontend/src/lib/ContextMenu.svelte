<script lang="ts">
  // Singleton popover menu rendered by App.svelte. Reads from
  // contextMenu store; click outside / Esc closes.

  import { contextMenu } from "./contextMenu.svelte.ts";

  let menuEl: HTMLDivElement | undefined = $state();
  // Adjusted offsets after we measure the menu vs viewport. Falls
  // back to the raw click coordinates while the menu is mounting.
  let posX = $state(0);
  let posY = $state(0);

  // Reposition the menu whenever it (re)opens or its anchor moves.
  // The store sets x/y to clientX/clientY, which can be past the
  // window's right/bottom edge for a click near the corner. Flip
  // around the anchor in those cases so the entire menu stays
  // visible without scrollbars.
  // The menu takes focus while open, so Esc (handled on the menu) works
  // whatever opened it; focus goes back to where it was (a terminal, an
  // editor) when it closes.
  let returnFocus: HTMLElement | null = null;
  $effect(() => {
    if (!contextMenu.open) return;
    posX = contextMenu.x;
    posY = contextMenu.y;
    returnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    queueMicrotask(() => {
      if (!menuEl) return;
      menuEl.focus({ preventScroll: true });
      const rect = menuEl.getBoundingClientRect();
      const margin = 4;
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      if (rect.right > vw - margin) {
        posX = Math.max(margin, contextMenu.x - rect.width);
      }
      if (rect.bottom > vh - margin) {
        posY = Math.max(margin, contextMenu.y - rect.height);
      }
    });
    return () => {
      // A pick that moved focus on purpose (a dialog, a new tab) keeps it.
      if (returnFocus?.isConnected && (!document.activeElement || document.activeElement === document.body || menuEl?.contains(document.activeElement))) {
        returnFocus.focus({ preventScroll: true });
      }
      returnFocus = null;
    };
  });
  // Close on a press anywhere outside the menu, and let that press do
  // what it does: a full-window backdrop used to swallow it, so the first
  // click on a tab or a toolbar only closed the menu (and on the window's
  // drag region, the title bar tabs, it did not even get that).
  $effect(() => {
    if (!contextMenu.open) return;
    const outside = (e: Event) => {
      if (menuEl && e.target instanceof Node && menuEl.contains(e.target)) return;
      contextMenu.close();
    };
    // Registered after the press that opened the menu (the menu opens on
    // contextmenu or click, both after their pointerdown).
    const onDown = (e: PointerEvent) => outside(e);
    const onBlur = () => contextMenu.close();
    window.addEventListener("pointerdown", onDown, true);
    window.addEventListener("blur", onBlur);
    window.addEventListener("resize", onBlur);
    return () => {
      window.removeEventListener("pointerdown", onDown, true);
      window.removeEventListener("blur", onBlur);
      window.removeEventListener("resize", onBlur);
    };
  });
</script>

{#if contextMenu.open}
  <div
    class="menu"
    bind:this={menuEl}
    style="left: {posX}px; top: {posY}px"
    role="menu"
    tabindex="-1"
    onkeydown={(e) => { if (e.key === "Escape") contextMenu.close(); }}
  >
    {#each contextMenu.items as item, i}
      {#if item.sep && i > 0}<div class="sep" role="separator"></div>{/if}
      <button
        type="button"
        class="item"
        class:danger={item.danger}
        disabled={item.disabled}
        onclick={() => contextMenu.pick(item)}
      >
        {#if item.iconComponent}
          {@const Ico = item.iconComponent}
          <span class="ico"><Ico size={14} /></span>
        {:else if item.icon}
          <span class="ico">{item.icon}</span>
        {/if}
        <span class="lbl">{item.label}</span>
      </button>
    {/each}
  </div>
{/if}

<style>
  .menu {
    position: fixed;
    background: var(--crust);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.25rem;
    min-width: 200px;
    z-index: 71;
    box-shadow: 0 4px 12px rgba(0,0,0,0.5);
  }
  .item {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    width: 100%;
    padding: 0.35rem 0.6rem;
    background: transparent;
    color: var(--text);
    border: 0;
    cursor: pointer;
    font: inherit;
    /* Menu items are main text: the UI font size setting promises it. */
    font-size: var(--fs-md);
    border-radius: var(--r-sm);
    text-align: left;
  }
  .item:hover:not(:disabled) { background: var(--surface0); }
  .item:disabled { color: var(--overlay0); cursor: not-allowed; }
  .item.danger { color: var(--red-text); }
  .item.danger:hover { background: var(--red); color: var(--on-accent); }
  .sep { height: 1px; margin: 0.25rem 0.3rem; background: var(--surface0); }
  .ico { width: 1.2rem; display: inline-flex; align-items: center; justify-content: center; }
  .lbl { flex: 1; }
</style>
