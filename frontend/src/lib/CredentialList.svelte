<script lang="ts">
  import { credentials, selection, drag } from "./stores.svelte";
  import { expandedCredentials } from "./treeState.svelte";
  import { api, type CredentialRef } from "./api";
  import { credRowDragOver, credRowDrop, credAreaDragOver, credAreaDragLeave, credAreaDrop } from "./credentialDnd";
  import { setMultiDragImage } from "./dragImage";
  import CredFolderNode from "./CredFolderNode.svelte";
  import { expiryInfo } from "./credExpiry";
  import { credKindLabel } from "./credFilter";
  import Icon from "./Icon.svelte";
  import { showPrompt } from "./promptModal.svelte.ts";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { toast } from "./toast.svelte.ts";
  import { credentialIconFor, IconFolderPlus, IconPlus, IconRotateCw, IconKey, IconExpandAll, IconCollapseAll, IconSearch, IconX } from "./iconMap";
  import { connectionActions } from "./connectionActions.svelte";
  import { IconLock } from "./iconMap";
  import { vaultState } from "./vaultState.svelte";

  // Re-show VaultGate, which owns the whole unlock flow. Same event the
  // status-bar pill fires.
  function unlockVault() {
    window.dispatchEvent(new CustomEvent("vault-unlock-now"));
  }

  interface Props {
    onCreate: () => void;
  }
  let { onCreate }: Props = $props();

  // Delete key on the credentials tree stages the same DeleteConfirm
  // modal the connections tree uses - victims listed, folders cascade
  // (backend deletes contained credentials through the vault-cleanup
  // path), multi-selection deletes everything selected.
 // Same as the connection tree: a click on empty space below the rows, or
  // Esc, clears the selection and shows the start text again.
  function onCredEmptyClick(e: MouseEvent) {
    if ((e.target as HTMLElement | null)?.closest('[role="treeitem"]')) return;
    if (selection.current.kind !== "none") selection.select({ kind: "none" });
  }

  function onCredTreeKey(e: KeyboardEvent) {
    if (e.key === "Escape" && selection.current.kind !== "none") {
      e.preventDefault();
      selection.select({ kind: "none" });
      return;
    }
    if (e.key !== "Delete" && !(e.key === "Backspace" && e.metaKey)) return;
    const folderIds = selection.selectedCredentialFolderIds();
    if (folderIds.length > 0) {
      e.preventDefault();
      connectionActions.openDeleteCredFolders(folderIds);
      return;
    }
    const ids = selection.selectedCredentialIds();
    if (ids.length === 0) return;
    e.preventDefault();
    connectionActions.openDeleteCredentials(ids);
  }

  // Modifier-capture fallback for the WebView2 / WebKitGTK quirk
  // where draggable rows lose modifier flags on `click`.
  let lastMouseMods = { ctrl: false, meta: false, shift: false };
  function recordMods(e: MouseEvent) {
    lastMouseMods = { ctrl: e.ctrlKey, meta: e.metaKey, shift: e.shiftKey };
  }

  function selectCred(c: CredentialRef, e?: MouseEvent) {
    const ctrl  = (e?.ctrlKey  ?? false) || lastMouseMods.ctrl;
    const meta  = (e?.metaKey  ?? false) || lastMouseMods.meta;
    const shift = (e?.shiftKey ?? false) || lastMouseMods.shift;
    lastMouseMods = { ctrl: false, meta: false, shift: false };
    if (shift) {
      selection.rangeCredential(c.id, credentials.flatVisibleCredentialIds());
      return;
    }
    if (ctrl || meta) {
      selection.toggleCredential(c.id);
      return;
    }
    selection.selectCredentialById(c.id);
  }

  async function addFolder() {
    const name = await showPrompt("Folder name?");
    if (!name) return;
    await api.credentialFoldersCreate(name);
    await credentials.load();
  }

  const rootFolders = $derived(credentials.visibleFoldersIn(null));
  const rootCreds = $derived(credentials.visibleCredsIn(null));

  function onSearchKey(e: KeyboardEvent) {
    if (e.key === "Escape") {
      e.preventDefault();
      credentials.query = "";
      (e.currentTarget as HTMLInputElement).blur();
    } else if (e.key === "Enter") {
      // Enter opens the first hit, so "type a name, Enter" lands on it.
      const first = credentials.flatVisibleCredentialIds()[0];
      if (first) {
        e.preventDefault();
        selection.selectCredentialById(first);
      }
    }
  }

</script>

<aside class="sidebar">
  <header>
    <h2>Credentials</h2>
    <div class="actions">
      <button onclick={addFolder} title="New folder" class="iconbtn">
        <IconFolderPlus size={14} />
      </button>
      <button onclick={onCreate} title="New credential" class="iconbtn">
        <IconPlus size={14} /><IconKey size={14} />
      </button>
      {#if credentials.folders.length > 0}
        {#if expandedCredentials.ids.size > 0}
          <button onclick={() => expandedCredentials.setAll([], false)} title="Collapse all folders" class="iconbtn">
            <IconCollapseAll size={14} />
          </button>
        {:else}
          <button onclick={() => expandedCredentials.setAll(credentials.folders.map((f) => f.id), true)} title="Expand all folders" class="iconbtn">
            <IconExpandAll size={14} />
          </button>
        {/if}
      {/if}
      <button onclick={() => credentials.load()} title="Reload" class="iconbtn">
        <IconRotateCw size={14} />
      </button>
    </div>
  </header>

  <!-- The credential list renders fine with the vault locked: names, kinds
       and folders are plain store rows. Only the SECRETS are unreadable, and
       nothing said so until a reveal or a connect failed. This is the one
       screen where that gap is most confusing, so it gets a banner rather
       than relying on the status-bar pill alone. -->
  {#if vaultState.locked}
    <button class="vault-banner" onclick={unlockVault}>
      <IconLock size={13} />
      <span class="vb-text">
        <strong>Vault locked</strong>
        Passwords, keys and tokens can't be read. Click to unlock.
      </span>
    </button>
  {/if}

  {#if credentials.loading}
    <div class="skeleton">
      {#each Array(6) as _, i (i)}
        <div class="sk-row" style="--w: {55 + (i * 11) % 35}%"></div>
      {/each}
    </div>
  {:else if credentials.error}
    <div class="err">{credentials.error}</div>
  {:else if credentials.folders.length === 0 && credentials.list.length === 0}
    <div class="empty">
      <div class="ico"><IconKey size={36} /></div>
      <p>No credentials yet.</p>
      <p class="muted">Add one above to connect with key or password auth.</p>
    </div>
  {:else}
    <div class="search-row">
      <IconSearch size={12} />
      <input
        type="text"
        class="search-input"
        placeholder="Search by name, user, tag or folder…"
        bind:value={credentials.query}
        onkeydown={onSearchKey}
      />
      {#if credentials.searching()}
        <button class="search-clear" onclick={() => (credentials.query = "")} title="Clear search">
          <IconX size={12} />
        </button>
      {/if}
    </div>
    <div
      class="tree"
      class:drop-root={drag.overCredFolderId === "ROOT"}
      role="tree"
      tabindex="-1"
      onkeydown={onCredTreeKey}
      onclick={onCredEmptyClick}
      ondragover={credAreaDragOver}
      ondragleave={credAreaDragLeave}
      ondrop={credAreaDrop}
    >
      {#each rootFolders as f (f.id)}
        <CredFolderNode folder={f} depth={0} />
      {/each}

      {#each rootCreds as c (c.id)}
        {@const sel = selection.isCredentialSelected(c.id)}
        {@const KindIcon = credentialIconFor(c)}
        {@const ex = expiryInfo(c.expires_at)}
        <div class="row cred-row"
          class:selected={sel}
          style="--depth: 0"
          title={c.hint ? `${c.name} - ${c.hint}` : undefined}
          role="treeitem"
          tabindex="0"
          aria-selected={sel}
          draggable="true"
          onmousedown={recordMods}
          onclick={(e) => selectCred(c, e)}
          onkeydown={(e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); selectCred(c); } }}
          ondragstart={(e) => {
            const inMulti = selection.isCredentialSelected(c.id) && selection.credentialMultiCount() > 1;
            const ids = inMulti ? selection.selectedCredentialIds() : [];
            drag.startCredential(c.id, ids);
            setMultiDragImage(e.dataTransfer, ids.length, "credentials");
            e.dataTransfer!.effectAllowed = "move";
            e.stopPropagation();
          }}
          ondragend={() => drag.end()}
          ondragover={(e) => credRowDragOver(e, { kind: "credential", id: c.id })}
          ondrop={(e) => credRowDrop(e, { kind: "credential", id: c.id })}
        >
          <span class="chev"> </span>
          <span class="icon"><Icon imageId={c.icon_image_id} iconName={c.icon_name} iconColor={c.icon_color} size={14}>
            <KindIcon size={14} />
          </Icon></span>
          <span class="name">
            {c.name}
            {#if ex.level === "soon" || ex.level === "expired"}
              <span class="cred-expiry {ex.level}" title={ex.label}>{ex.level === "expired" ? "expired" : ex.label}</span>
            {/if}
            {#if credentials.storeIssues.get(c.id)}
              <span class="cred-unavail" title={credentials.storeIssues.get(c.id)?.reason}>unavailable here</span>
            {/if}
          </span>
          <span class="kind-label">{credKindLabel(c)}</span>
        </div>
      {/each}

      {#if rootFolders.length === 0 && rootCreds.length === 0}
        <div class="hint">{credentials.searching() ? "Nothing matches the search." : "No credentials yet. Use the new-credential button above."}</div>
      {/if}
    </div>
  {/if}
</aside>

<style>
  .empty {
    padding: 2rem 1rem;
    text-align: center;
    color: var(--subtext0);
  }
  .empty .ico { font-size: 2.5rem; opacity: 0.4; margin-bottom: 0.6rem; }
  .empty p { margin: 0.3rem 0; font-size: var(--fs-sm); }
  .empty p.muted { color: var(--overlay0); font-size: var(--fs-sm); }

  .skeleton { padding: 0.5rem 0.6rem; display: flex; flex-direction: column; gap: 0.4rem; }
  .sk-row {
    height: 0.7rem;
    width: var(--w, 70%);
    background: var(--surface0);
    border-radius: var(--r-sm);
    animation: pulse 1.4s ease-in-out infinite;
  }
  @keyframes pulse {
    0%, 100% { opacity: 0.35; }
    50%      { opacity: 0.6; }
  }

  .sidebar {
    background: var(--crust); color: var(--text);
    border-right: 1px solid var(--surface0);
    display: flex; flex-direction: column;
    min-width: 0; overflow: hidden;
  }
  header {
    padding: 0.6rem 0.8rem;
    border-bottom: 1px solid var(--surface0);
    display: flex; align-items: center; justify-content: space-between;
  }
  h2 {
    margin: 0; font-size: var(--fs-sm);
    text-transform: uppercase; letter-spacing: 0.05em;
    color: var(--subtext0);
  }
  .actions { display: flex; gap: 0.25rem; }

  /* Locked-vault banner. Deliberately a button, not a passive notice: the
     state it reports has exactly one fix, so the message and the action are
     the same target. --warn (not an error red) - a locked vault is working
     as designed, it just blocks what this screen is for. */
  .vault-banner {
    display: flex; align-items: flex-start; gap: 0.5rem;
    width: 100%;
    padding: 0.55rem 0.8rem;
    border: 0;
    border-bottom: 1px solid var(--surface0);
    background: color-mix(in srgb, var(--warn) 12%, transparent);
    color: var(--tint-text, var(--yellow-text));
    font: inherit;
    text-align: left;
    cursor: pointer;
  }
  .vault-banner:hover {
    background: color-mix(in srgb, var(--warn) 20%, transparent);
  }
  .vault-banner > :global(svg) { flex: none; margin-top: 0.1rem; }
  .vb-text {
    display: flex; flex-direction: column; gap: 0.1rem;
    font-size: var(--fs-xs); line-height: 1.35;
    color: var(--subtext0);
  }
  .vb-text strong { color: var(--yellow-text); font-size: var(--fs-sm); }
  .actions button {
    background: transparent; border: 0; color: var(--subtext0);
    cursor: pointer; padding: 0.15rem 0.35rem;
    border-radius: var(--r-sm);
  }
  .actions button:hover { background: var(--surface0); color: var(--text); }
  .actions .iconbtn { display: inline-flex; align-items: center; gap: 0.1rem; }
  .tree { flex: 1; overflow: auto; padding: 0.4rem 0; }
  .search-row {
    display: flex; align-items: center; gap: 0.35rem;
    padding: 0.35rem 0.6rem;
    border-bottom: 1px solid var(--surface0);
    color: var(--overlay0);
  }
  .search-input {
    flex: 1; min-width: 0;
    background: var(--crust); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    font: inherit; font-size: var(--fs-sm);
    padding: 0.25rem 0.4rem; outline: none;
  }
  .search-input:focus { border-color: var(--surface2); }
  .search-clear {
    background: transparent; border: 0; color: var(--overlay0);
    cursor: pointer; padding: 2px; display: inline-flex; align-items: center;
  }
  .search-clear:hover { color: var(--text); }
  .hint, .err { padding: 0.6rem 0.8rem; color: var(--overlay0); }
  .err { color: var(--red-text); }
  .row {
    display: flex; align-items: center; gap: 0.25rem;
    padding: var(--row-pad-y) 0.4rem var(--row-pad-y) calc(0.4rem + var(--depth, 0) * 1rem);
    cursor: pointer; border-radius: var(--r-sm);
    width: 100%;
  }
  .row:hover { background: var(--surface0); }
  .row.selected { background: var(--surface1); }
  .row:focus { outline: 1px solid var(--blue); outline-offset: -1px; }
  .chev { width: 1rem; color: var(--overlay0); font-size: var(--fs-sm); text-align: center; }
  .icon { width: 1.2rem; text-align: center; font-size: var(--fs-sm); }
  .name { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .kind-label { flex-shrink: 0; color: var(--overlay1); font-size: var(--fs-sm); margin-left: 0.4rem; }
  .cred-expiry { margin-left: 0.35rem; padding: 0 0.3rem; border-radius: 999px; font-size: var(--fs-xs); font-weight: 600; vertical-align: middle; }
  .cred-expiry.soon { background: var(--yellow); color: var(--on-yellow); }
  .cred-expiry.expired { background: var(--red); color: var(--on-accent); }
  /* External store not registered on this machine: outlined, so it does
     not read as the filled expiry badges. */
  .cred-unavail { margin-left: 0.35rem; padding: 0 0.3rem; border-radius: 999px; font-size: var(--fs-xs); font-weight: 600; vertical-align: middle; border: 1px solid var(--yellow); color: var(--yellow-text); }
  .tree.drop-root {
    background: var(--blue)11;
    box-shadow: inset 0 0 0 1px var(--blue)44;
  }
</style>
