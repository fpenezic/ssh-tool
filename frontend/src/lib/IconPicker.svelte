<script lang="ts">
  // Inline icon control for connection / folder editors. Shows the
  // current icon (via imageCache) plus an "Upload" file picker and a
  // "Clear" button. Upload reads the file as base64 client-side
  // (PNG/SVG only - keep it simple), pushes to ImagesUpload, then
  // calls the right Set* IPC. Parent gets onChange(imageId | null) so
  // it can refresh the row.

  import { api } from "./api";
  import { errMsg } from "./connectErrors";
  import { imageCache } from "./images.svelte";
  import { clickOutside } from "./clickOutside";
  import { BUILTIN_ICONS } from "./builtinIcons";
  import { palette, resolveColorTag } from "./palette";
  import IconImage from "@lucide/svelte/icons/image";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { tree } from "./stores.svelte";

  type Props = {
    // "credentialFolder" is named-icon only (no uploaded-image column).
    // "session" (a session row) is deferred only: its editor saves it.
    kind: "folder" | "connection" | "credential" | "credentialFolder" | "session";
    targetId: string;
    // Credential folders have no uploaded image; pass null.
    currentIconId?: string | null;
    fallbackEmoji: string;
    // Currently-selected built-in icon (lucide name) + palette colour, so
    // the picker can highlight it and pre-select the swatch.
    currentIconName?: string | null;
    currentIconColor?: string | null;
    onChange?: (imageId: string | null) => void;
    // Fired when a built-in icon (or clear) is chosen. name="" means
    // cleared. The parent refreshes the row from the store.
    onNamedChange?: (name: string, color: string) => void;
    // Deferred: the picker only reports the choice (onChange /
    // onNamedChange) and sets nothing; the parent saves it (record mode
    // of a catalog row, where Save writes the record).
    deferred?: boolean;
    // false: built-in icons only (a catalog that takes no images).
    allowImages?: boolean;
  };

  async function setIcon(imageId: string) {
    if (deferred || kind === "session") return;
    if (kind === "folder") {
      await api.imagesSetFolder(targetId, imageId);
    } else if (kind === "connection") {
      await api.imagesSetConnection(targetId, imageId);
    } else if (kind === "credential") {
      await api.imagesSetCredential(targetId, imageId);
    } else {
      await api.imagesSetCredentialFolder(targetId, imageId);
    }
  }

  let {
    kind,
    targetId,
    currentIconId = null,
    fallbackEmoji,
    currentIconName = null,
    currentIconColor = null,
    onChange,
    onNamedChange,
    deferred = false,
    allowImages = true,
  }: Props = $props();

  // All four kinds support built-in icons and uploaded images (credential
  // folders since schema v27).
  const supportsNamed = true;
  const supportsUpload = $derived(allowImages);

  // Which picker tab is showing: the uploaded-image library, or the
  // built-in lucide set.
  let pickerTab = $state<"builtin" | "library">("builtin");

  // The colour swatch selected for the built-in icon. Defaults to the
  // first palette colour; if the target already has a built-in colour we
  // adopt it once the picker opens (see the effect below) so a picked
  // icon is always visibly tinted.
  let namedColor = $state<string>(palette[0].name);
  let seededColor = false;
  $effect(() => {
    if (!seededColor && currentIconColor) {
      namedColor = currentIconColor;
      seededColor = true;
    }
  });

  async function setNamed(name: string, color: string) {
    if (deferred || kind === "session") return;
    if (kind === "folder") {
      await api.iconSetFolderNamed(targetId, name, color);
    } else if (kind === "connection") {
      await api.iconSetConnectionNamed(targetId, name, color);
    } else if (kind === "credential") {
      await api.iconSetCredentialNamed(targetId, name, color);
    } else {
      await api.iconSetCredentialFolderNamed(targetId, name, color);
    }
  }

  async function pickBuiltin(name: string) {
    err = null;
    try {
      // One value for both: a reopen while the save runs resets the swatch.
      const color = namedColor;
      await setNamed(name, color);
      onNamedChange?.(name, color);
      pickerOpen = false;
    } catch (e: any) {
      err = errMsg(e);
    }
  }

  async function clearBuiltin() {
    err = null;
    try {
      await setNamed("", "");
      onNamedChange?.("", "");
    } catch (e: any) {
      err = errMsg(e);
    }
  }

  let uploading = $state(false);
  let err = $state<string | null>(null);
  let fileInput: HTMLInputElement | undefined = $state();

  // Picker popover state. Loads the image list when opened, not when the
  // editor mounts (DBs with hundreds of RDM-imported logos shouldn't pay
  // for it on every mount).
  let pickerOpen = $state(false);
  let existing = $state<Array<{ id: string; mime: string; use_count: number }>>([]);
  let pickerLoaded = $state(false);

  async function openPicker() {
    pickerOpen = true;
    // The swatch starts from the target's colour on every open: one
    // picker serves the next row of an editor, and a colour left from the
    // last one would tint the icon chosen for this one.
    namedColor = currentIconColor || palette[0].name;
    // Always open in pick mode: delete mode left on from last time made a
    // plain click ask to delete the icon you meant to choose.
    deleteMode = false;
    marked = new Set();
    // Re-read on every open: the list is ids and use counts only (no image
    // bytes), and a cached one showed an icon just put on a connection as
    // still unused. pickerLoaded only gates the first "Loading..." state.
    try {
      existing = await api.imagesList() ?? [];
    } catch (e: any) {
      err = errMsg(e);
    }
    pickerLoaded = true;
    // Preload thumbnails through the same cache the rest of the
    // tree uses, so flipping back to the connection list shows
    // them instantly.
    for (const img of existing) imageCache.ensure(img.id);
  }

  // Delete mode turns a click on a library icon into "delete it" instead of
  // "use it", so there is no small target to aim at inside each tile.
  let deleteMode = $state(false);
  const unusedCount = $derived(existing.filter((i) => i.use_count === 0).length);
  // Icons Ctrl-clicked in delete mode, deleted together with one confirm.
  let marked = $state<Set<string>>(new Set());
  // While a confirm dialog is up, a click on it lands outside the picker;
  // without this the picker closed under the dialog.
  let confirming = $state(false);

  async function confirmDelete(opts: Parameters<typeof showConfirm>[0]): Promise<boolean> {
    confirming = true;
    try {
      return await showConfirm(opts);
    } finally {
      // The click that closed the dialog is still being dispatched; let it
      // pass before outside clicks count again.
      setTimeout(() => (confirming = false), 0);
    }
  }

  function toggleMarked(id: string) {
    const next = new Set(marked);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    marked = next;
  }

  async function deleteImages(imgs: { id: string; use_count: number }[]) {
    err = null;
    if (imgs.length === 0) return;
    const users = imgs.reduce((n, i) => n + i.use_count, 0);
    const what = imgs.length === 1 ? "this icon" : `${imgs.length} icons`;
    const ok = await confirmDelete({
      title: imgs.length === 1 ? "Delete icon" : `Delete ${imgs.length} icons`,
      message: users > 0
        ? `${what[0].toUpperCase() + what.slice(1)} ${imgs.length === 1 ? "is" : "are"} used by ${users} item${users === 1 ? "" : "s"}. They go back to the default icon.`
        : `${what[0].toUpperCase() + what.slice(1)} ${imgs.length === 1 ? "is" : "are"} not used anywhere.`,
      okLabel: "Delete",
      danger: true,
    });
    if (!ok) return;
    const gone = new Set<string>();
    try {
      for (const img of imgs) {
        await api.imagesDelete(img.id);
        gone.add(img.id);
      }
    } catch (e: any) {
      err = errMsg(e);
    }
    existing = existing.filter((i) => !gone.has(i.id));
    marked = new Set([...marked].filter((id) => !gone.has(id)));
    if (currentIconId && gone.has(currentIconId)) onChange?.(null);
    // Other rows wearing them still show the old icon until the tree is
    // reloaded from the store.
    if (users > 0) void tree.load();
  }

  function onLibraryClick(e: MouseEvent, img: { id: string; use_count: number }) {
    if (!deleteMode) {
      void pickExisting(img.id);
      return;
    }
    if (e.ctrlKey || e.metaKey) {
      toggleMarked(img.id);
      return;
    }
    // A plain click deletes just this icon; marked ones go through the
    // "Delete N selected" button.
    void deleteImages([img]);
  }

  async function deleteUnused() {
    err = null;
    const ok = await confirmDelete({
      title: "Remove unused icons",
      message: `Remove ${unusedCount} uploaded icon${unusedCount === 1 ? "" : "s"} that nothing uses?`,
      okLabel: "Remove",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.imagesDeleteUnused();
      existing = existing.filter((i) => i.use_count > 0);
    } catch (e: any) {
      err = errMsg(e);
    }
  }

  async function pickExisting(imageId: string) {
    err = null;
    try {
      await setIcon(imageId);
      onChange?.(imageId);
      pickerOpen = false;
    } catch (e: any) {
      err = errMsg(e);
    }
  }

  const dataUrl = $derived(currentIconId ? imageCache.peek(currentIconId) : null);
  const currentBuiltin = $derived(
    currentIconName ? BUILTIN_ICONS.find((b) => b.name === currentIconName) : undefined,
  );
  $effect(() => {
    if (currentIconId) imageCache.ensure(currentIconId);
  });

  async function onFile(e: Event) {
    const f = (e.target as HTMLInputElement).files?.[0];
    if (!f) return;
    // 256KB hard cap - tree icons are 16px; anything bigger is the
    // user picking a screenshot by mistake.
    if (f.size > 256 * 1024) {
      err = "File too large (max 256KB)";
      return;
    }
    const okType = ["image/png", "image/svg+xml", "image/jpeg", "image/webp", "image/gif"];
    if (!okType.includes(f.type)) {
      err = "Unsupported type - PNG/SVG/JPG/WebP/GIF";
      return;
    }
    uploading = true;
    err = null;
    try {
      const b64 = await fileToBase64(f);
      const imageId = await api.imagesUpload(b64, f.type);
      await setIcon(imageId);
      // Preload the new icon so the row shows it instantly.
      imageCache.ensure(imageId);
      onChange?.(imageId);
    } catch (ex: any) {
      err = ex?.message ?? String(ex);
    } finally {
      uploading = false;
      if (fileInput) fileInput.value = "";
    }
  }

  async function clearIcon() {
    err = null;
    try {
      await setIcon("");
      onChange?.(null);
    } catch (ex: any) {
      err = ex?.message ?? String(ex);
    }
  }

  function fileToBase64(f: File): Promise<string> {
    return new Promise((resolve, reject) => {
      const r = new FileReader();
      r.onload = () => {
        // result is "data:<mime>;base64,<payload>" - strip prefix.
        const s = r.result as string;
        const idx = s.indexOf(",");
        resolve(idx >= 0 ? s.slice(idx + 1) : s);
      };
      r.onerror = () => reject(r.error);
      r.readAsDataURL(f);
    });
  }
</script>

<div class="icon-picker">
  <span class="label">Icon</span>
  <div class="row">
    <div class="preview">
      {#if dataUrl}
        <img src={dataUrl} alt="icon" />
      {:else if currentBuiltin}
        {@const BI = currentBuiltin.icon}
        <span class="builtin-preview" style={currentIconColor ? `color:${resolveColorTag(currentIconColor)}` : undefined}>
          <BI size={20} />
        </span>
      {:else if fallbackEmoji}
        <span class="emoji">{fallbackEmoji}</span>
      {:else}
        <span class="builtin-preview"><IconImage size={18} /></span>
      {/if}
    </div>
    {#if supportsUpload}
      <button type="button" disabled={uploading} onclick={() => fileInput?.click()}>
        {uploading ? "…" : "Upload"}
      </button>
    {/if}
    <button type="button" onclick={openPicker}>Choose…</button>
    {#if currentIconId}
      <button type="button" class="danger" onclick={clearIcon}>Clear</button>
    {:else if currentIconName}
      <button type="button" class="danger" onclick={clearBuiltin}>Clear</button>
    {/if}
    <input
      bind:this={fileInput}
      type="file"
      accept="image/png,image/svg+xml,image/jpeg,image/webp,image/gif"
      hidden
      onchange={onFile}
    />
  </div>
  {#if err}<div class="err">{err}</div>{/if}
</div>

{#if pickerOpen}
  <div class="picker-overlay" role="presentation">
    <div
      class="picker-modal"
      role="dialog"
      aria-modal="true"
      tabindex="-1"
      use:clickOutside={{ onOutside: () => (pickerOpen = false), enabled: !confirming }}
      onkeydown={(e) => { if (e.key === "Escape") pickerOpen = false; }}
    >
      <header>
        <strong>Choose icon</strong>
        <button type="button" class="close" aria-label="Close icon picker" title="Close" onclick={() => (pickerOpen = false)}>✕</button>
      </header>

      {#if supportsUpload}
        <div class="ptabs" role="tablist">
          <button
            role="tab"
            class="ptab"
            class:active={pickerTab === "builtin"}
            aria-selected={pickerTab === "builtin"}
            onclick={() => (pickerTab = "builtin")}
          >Built-in</button>
          <button
            role="tab"
            class="ptab"
            class:active={pickerTab === "library"}
            aria-selected={pickerTab === "library"}
            onclick={() => (pickerTab = "library")}
          >Uploaded library</button>
        </div>
      {/if}

      {#if !supportsUpload || pickerTab === "builtin"}
        <div class="swatches">
          <span class="swatch-label">Colour</span>
          {#each palette as p (p.name)}
            <button
              type="button"
              class="swatch"
              class:sel={namedColor === p.name}
              style={`background:${resolveColorTag(p.name)}`}
              title={p.name}
              aria-label={p.name}
              onclick={() => (namedColor = p.name)}
            ></button>
          {/each}
        </div>
        <div class="grid">
          {#each BUILTIN_ICONS as bi (bi.name)}
            {@const BI = bi.icon}
            <button
              type="button"
              class="cell"
              class:current={bi.name === currentIconName}
              title={bi.label}
              aria-label={bi.label}
              onclick={() => pickBuiltin(bi.name)}
            >
              <span class="bi" style={`color:${resolveColorTag(namedColor)}`}><BI size={20} /></span>
            </button>
          {/each}
        </div>
      {:else if !pickerLoaded}
        <div class="loading">Loading…</div>
      {:else if existing.length === 0}
        <div class="empty">No icons in the library yet - upload one first.</div>
      {:else}
        <div class="lib-tools">
          <button
            type="button"
            class:danger-on={deleteMode}
            onclick={() => { deleteMode = !deleteMode; marked = new Set(); }}
            title="Click an icon to delete it; Ctrl-click to pick several"
          >{deleteMode ? "Done deleting" : "Delete icons…"}</button>
          {#if deleteMode && marked.size > 0}
            <button type="button" class="danger-on" onclick={() => deleteImages(existing.filter((i) => marked.has(i.id)))}>
              Delete {marked.size} selected
            </button>
          {/if}
          <button type="button" disabled={unusedCount === 0} onclick={deleteUnused}>
            Remove unused ({unusedCount})
          </button>
        </div>
        <div class="grid" class:deleting={deleteMode}>
          {#each existing as img (img.id)}
            {@const url = imageCache.peek(img.id)}
            <button
              type="button"
              class="cell"
              class:current={img.id === currentIconId}
              class:unused={img.use_count === 0}
              class:marked={marked.has(img.id)}
              title={deleteMode
                ? `Delete (${img.use_count} use${img.use_count === 1 ? "" : "s"})`
                : `${img.use_count} use${img.use_count === 1 ? "" : "s"}`}
              aria-label={deleteMode
                ? `Delete icon (${img.use_count} use${img.use_count === 1 ? "" : "s"})`
                : `Icon (${img.use_count} use${img.use_count === 1 ? "" : "s"})`}
              onclick={(e) => onLibraryClick(e, img)}
            >
              {#if url}
                <img src={url} alt="" />
              {:else}
                <span class="ph">…</span>
              {/if}
              {#if img.use_count > 0}
                <span class="badge">{img.use_count}</span>
              {/if}
            </button>
          {/each}
        </div>
      {/if}
    </div>
  </div>
{/if}

<style>
  .icon-picker { display: flex; flex-direction: column; gap: 0.25rem; font-size: var(--fs-sm); color: var(--subtext0); }
  .row { display: flex; align-items: center; gap: 0.4rem; }
  .builtin-preview { display: inline-flex; align-items: center; justify-content: center; }

  .ptabs { display: flex; gap: 0.25rem; border-bottom: 1px solid var(--surface0); margin-bottom: 0.6rem; }
  .ptab {
    background: transparent; color: var(--subtext0);
    border: 0; border-bottom: 2px solid transparent;
    padding: 0.35rem 0.7rem; font: inherit; font-size: var(--fs-sm);
    cursor: pointer; margin-bottom: -1px; border-radius: 0;
  }
  .ptab:hover { color: var(--text); background: transparent; }
  .ptab.active { color: var(--blue-text); border-bottom-color: var(--primary); }

  .swatches { display: flex; align-items: center; gap: 0.3rem; margin-bottom: 0.6rem; flex-wrap: wrap; }
  .swatch-label { color: var(--subtext0); font-size: var(--fs-sm); margin-right: 0.2rem; }
  .swatch {
    width: 18px; height: 18px; border-radius: 50%;
    border: 2px solid transparent; padding: 0; cursor: pointer;
  }
  .swatch:hover { border-color: var(--surface2, var(--surface1)); }
  .swatch.sel { border-color: var(--text); }
  .bi { display: inline-flex; align-items: center; justify-content: center; }
  .preview {
    width: 28px; height: 28px;
    display: flex; align-items: center; justify-content: center;
    background: var(--crust); border: 1px solid var(--surface0); border-radius: var(--r-sm);
  }
  .preview img { width: 20px; height: 20px; object-fit: contain; }
  .preview .emoji { font-size: var(--fs-md); }
  button {
    background: var(--surface0); color: var(--text); border: 0;
    border-radius: var(--r-sm); padding: 0.25rem 0.6rem; cursor: pointer;
    font: inherit; font-size: var(--fs-sm);
  }
  button:hover:not(:disabled) { background: var(--surface1); }
  button:disabled { opacity: 0.5; cursor: not-allowed; }
  button.danger:hover { background: var(--red); color: var(--on-accent); }
  .err { color: var(--red-text); font-size: var(--fs-sm); }

  /* Picker modal */
  .picker-overlay {
    position: fixed; inset: 0;
    background: rgba(17, 17, 27, 0.6);
    z-index: 1000;
    display: flex; align-items: center; justify-content: center;
  }
  .picker-modal {
    background: var(--base);
    border: 1px solid var(--surface0);
    border-radius: var(--r-md);
    width: min(560px, 90vw);
    max-height: 80vh;
    display: flex; flex-direction: column;
    padding: 0.9rem 1rem;
    box-shadow: 0 8px 30px rgba(0,0,0,0.5);
  }
  .picker-modal header {
    display: flex; align-items: center; justify-content: space-between;
    margin-bottom: 0.6rem;
  }
  .picker-modal header strong {
    font-size: var(--fs-sm); color: var(--text);
    text-transform: uppercase; letter-spacing: 0.04em;
  }
  .picker-modal .close {
    background: transparent; border: 0; color: var(--subtext0);
    cursor: pointer; padding: 0.15rem 0.35rem; border-radius: var(--r-sm);
    font-size: var(--fs-md);
  }
  .picker-modal .close:hover { background: var(--surface0); color: var(--text); }
  .loading, .empty {
    padding: 1.2rem 0.5rem; color: var(--overlay1); text-align: center;
    font-style: italic;
  }
  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(48px, 1fr));
    gap: 0.4rem;
    overflow-y: auto;
    padding-right: 0.3rem;
  }
  .cell {
    position: relative;
    background: var(--crust);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    aspect-ratio: 1 / 1;
    display: flex; align-items: center; justify-content: center;
    cursor: pointer; padding: 0.3rem;
  }
  .cell:hover { background: var(--surface0); border-color: var(--surface1); }
  .cell.current {
    border-color: var(--blue);
    box-shadow: 0 0 0 1px var(--blue) inset;
  }
  .cell img { max-width: 100%; max-height: 100%; object-fit: contain; }
  .cell .ph { color: var(--overlay0); font-size: var(--fs-sm); }
  .cell.unused img { opacity: 0.55; }
  .grid.deleting .cell.marked { border-color: var(--red); background: color-mix(in srgb, var(--red) 20%, transparent); }
  .grid.deleting .cell:hover { border-color: var(--red); background: color-mix(in srgb, var(--red) 12%, transparent); }
  .lib-tools { display: flex; gap: 0.4rem; margin-bottom: 0.5rem; }
  .lib-tools button { font-size: var(--fs-sm); }
  .lib-tools button.danger-on { color: var(--red-text); border-color: var(--red); }
  .cell .badge {
    position: absolute; bottom: 2px; right: 3px;
    background: var(--surface0); color: var(--subtext0);
    font-size: var(--fs-xs); padding: 0 0.25rem;
    border-radius: var(--r-md); line-height: 1.2;
  }
</style>
