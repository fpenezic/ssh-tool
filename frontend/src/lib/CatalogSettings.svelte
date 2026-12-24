<script lang="ts">
  import { bitwardenPrefill } from "./vaultHints.svelte";
  import CatalogAccessHelp from "./CatalogAccessHelp.svelte";
  // Settings - Connections - Catalogs: attach a shared connection catalog,
  // sign in, sync, and bind its slots to your own credentials, network
  // profiles and bastions.
  import { onMount } from "svelte";
  import { vaultState } from "./vaultState.svelte";
  import SearchableSelect from "./SearchableSelect.svelte";
  import CredentialCreate from "./CredentialCreate.svelte";
  import NetworkProfileQuickCreate from "./NetworkProfileQuickCreate.svelte";
  import JumpHostQuickCreate from "./JumpHostQuickCreate.svelte";
  import { expandedConnections } from "./treeState.svelte";
  import CatalogFolderVisibility from "./CatalogFolderVisibility.svelte";
  import CatalogMatchModal from "./CatalogMatchModal.svelte";
  import Icon from "./Icon.svelte";
  import { showConfirm, showConfirmWithCheckbox } from "./confirmModal.svelte.ts";
  import { catalogLocal } from "./catalogLocal.svelte";
  import { toast } from "./toast.svelte.ts";
  import { errMsg } from "./connectErrors";
  import { syncCatalogWithTakeover } from "./connectionActions.svelte";
  import { api, type CatalogInfo, type CatalogSlotInfo } from "./api";
  import { catalogs, catalogStateLabel } from "./catalog.svelte";
  import { credentials, tree, view, selection } from "./stores.svelte";
  import { networkProfiles } from "./networkProfiles.svelte";
  import { renderMarkdown } from "./markdown";
  import { isMobile } from "./platform";
  import { IconKey, IconVpn, IconBastion, IconRefresh, IconTrash, IconAlertTriangle, IconExternalLink } from "./iconMap";
  import { externalBackendLabel } from "./catalogMarks";

  let addURL = $state("");
  let adding = $state(false);
  let busy = $state<Record<string, boolean>>({});
  let open = $state<string | null>(null); // catalog whose slots are shown
  let edit = $state<{ id: string; name: string; interval: number; network: string; networkWas: string } | null>(null);
  // This device's name at the catalog (revision 31), read when Edit opens.
  let device = $state<{ id: string; name: string; was: string; busy: boolean; err: string } | null>(null);
  async function openDevice(c: CatalogInfo) {
    device = null;
    if (!c.device_rename || c.state === "no_login" || c.state === "signed_out") return;
    const d = { id: c.id, name: "", was: "", busy: true, err: "" };
    device = d;
    try {
      const n = await api.catalogDeviceName(c.id);
      if (device?.id === c.id) device = { ...d, name: n, was: n, busy: false };
    } catch (e) {
      if (device?.id === c.id) device = { ...d, busy: false, err: errMsg(e) };
    }
  }
  async function renameDevice() {
    if (!device || !device.name.trim()) return;
    const d = device;
    device = { ...d, busy: true, err: "" };
    try {
      await api.catalogRenameDevice(d.id, d.name.trim());
      device = { ...d, was: d.name.trim(), name: d.name.trim(), busy: false };
      toast.ok("Device renamed");
    } catch (e) {
      device = { ...d, busy: false, err: errMsg(e) };
    }
  }
  // The network a new catalog is reached through ("" = direct).
  let addNet = $state("");
  // Writers: a slot being edited, and the add-slot form.
  let slotEdit = $state<{ uuid: string; name: string; doc: string } | null>(null);
  let slotAdd = $state<{ catalog: string; folder: string; type: "cred" | "net" | "jump"; name: string; doc: string } | null>(null);
  const writableFolders = (catalogId: string) => tree.folders.filter((f) => f.catalog_id === catalogId && f.remote_uuid && f.catalog_writable && f.catalog_state !== "removed");
  async function saveSlotEdit(c: CatalogInfo, s: CatalogSlotInfo) {
    if (!slotEdit) return;
    const e = slotEdit;
    await run(c.id, "Save placeholder", async () => {
      await api.catalogSlotUpdate({ catalog_id: c.id, uuid: s.uuid, type: s.type, name: e.name, kind: s.kind, backend: s.backend,
        external_ref: s.external_ref_json ? JSON.parse(s.external_ref_json) : null, doc_md: e.doc });
      slotEdit = null;
      await catalogs.loadSlots(c.id);
    });
  }
  async function deleteSlot(c: CatalogInfo, s: CatalogSlotInfo) {
    const ok = await showConfirm({ title: "Delete placeholder", message: `Delete the placeholder "${s.name}" from the catalog? Everyone's binding of it goes with it.`, okLabel: "Delete", danger: true });
    if (!ok) return;
    await run(c.id, "Delete placeholder", async () => {
      await api.catalogSlotDelete(c.id, s.uuid);
      await catalogs.loadSlots(c.id);
    });
  }
  async function addSlot(c: CatalogInfo) {
    if (!slotAdd || !slotAdd.name.trim() || !slotAdd.folder) return;
    const a = slotAdd;
    await run(c.id, "New placeholder", async () => {
      await api.catalogSlotCreate({ catalog_id: c.id, folder_id: a.folder, type: a.type, name: a.name.trim(), doc_md: a.doc });
      slotAdd = null;
      await catalogs.loadSlots(c.id);
    });
  }

  // The slots panel: unbound slots first (grouped by the folder they are
  // defined on); bound ones behind "Show bound", with a filter. A catalog
  // can have hundreds of bound slots, which buried the few still to bind.
  let showBound = $state<Record<string, boolean>>({});
  let boundFilter = $state<Record<string, string>>({});
  let flash = $state("");
  let matching = $state<{ id: string; name: string } | null>(null);
  const needsBinding = (s: CatalogSlotInfo) => s.state === "unbound" && !s.covered && (!s.skipped || !!s.target_gone);
  function groupByFolder(list: CatalogSlotInfo[]): { folder: string; slots: CatalogSlotInfo[] }[] {
    const m = new Map<string, CatalogSlotInfo[]>();
    for (const s of list) {
      const k = s.folder_name || "";
      m.set(k, [...(m.get(k) ?? []), s]);
    }
    // Catalog-level slots (no folder) first: every space uses them.
    const level = (slots: CatalogSlotInfo[]) => slots.some((x) => !x.folder_uuid && !!x.folder_name);
    return [...m.entries()]
      .sort(([a, sa], [b, sb]) => (level(sa) ? -1 : level(sb) ? 1 : a === "" ? 1 : b === "" ? -1 : a.localeCompare(b)))
      .map(([folder, slots]) => ({ folder, slots }));
  }
  // Bound by the user while the catalog now names a shared item for it:
  // listed in the open, not behind "Show bound", so the choice is seen.
  function overridesShared(s: CatalogSlotInfo): boolean {
    return s.state === "bound" && !!s.overrides_external;
  }
  function boundShown(c: CatalogInfo): CatalogSlotInfo[] {
    const q = (boundFilter[c.id] ?? "").trim().toLowerCase();
    return (catalogs.slots[c.id] ?? []).filter((s) => !needsBinding(s) && !overridesShared(s) &&
      (!q || s.name.toLowerCase().includes(q) || (s.target_name ?? "").toLowerCase().includes(q) || (s.folder_name ?? "").toLowerCase().includes(q)));
  }
  // Open on one slot: the bound list is shown filtered to it when it is
  // bound, and the row is scrolled to and flashed.
  async function focusSlot(catalogId: string, uuid: string) {
    const list = await catalogs.loadSlots(catalogId);
    const s = list.find((x) => x.uuid === uuid);
    if (!s) return;
    if (!needsBinding(s)) {
      showBound = { ...showBound, [catalogId]: true };
      boundFilter = { ...boundFilter, [catalogId]: s.name };
    }
    flash = uuid;
    requestAnimationFrame(() => document.getElementById("slot-" + uuid)?.scrollIntoView({ block: "center" }));
    setTimeout(() => { if (flash === uuid) flash = ""; }, 2500);
  }

  // A request to show one catalog (catalogs.open), also while this page is
  // already on screen: a code sign-in finishes in a dialog above it.
  let mounted = $state(false);
  $effect(() => {
    const f = catalogs.focus;
    if (!mounted || !f) return;
    open = f.id;
    if (f.slot) void focusSlot(f.id, f.slot);
    catalogs.focus = null;
    catalogs.loadSlots(f.id);
  });

  onMount(async () => {
    await catalogs.load();
    if (!catalogs.focus && catalogs.list.length === 1) {
      open = catalogs.list[0].id;
      catalogs.loadSlots(open);
    }
    mounted = true;
    credentials.load();
    networkProfiles.load();
  });

  async function run(id: string, what: string, fn: () => Promise<unknown>) {
    busy = { ...busy, [id]: true };
    try {
      await fn();
    } catch (e) {
      toast.err(`${what}: ${errMsg(e)}`, 8000);
    } finally {
      busy = { ...busy, [id]: false };
      await catalogs.load();
    }
  }

  function openVault() {
    window.dispatchEvent(new CustomEvent("vault-unlock-now"));
  }

  async function add() {
    const u = addURL.trim();
    if (!u || adding) return;
    adding = true;
    // The sign-in is kept in the vault: open the gate (it creates a vault
    // too) instead of failing. The address stays typed.
    await vaultState.refresh();
    if (vaultState.status !== "unlocked") {
      adding = false;
      openVault();
      return;
    }
    try {
      const c = await api.catalogAdd(u, addNet);
      addURL = "";
      open = c.id;
      toast.ok(`${c.name} attached`);
    } catch (e) {
      toast.err("Add catalog: " + errMsg(e), 8000);
    } finally {
      adding = false;
      await catalogs.load();
      if (open) catalogs.loadSlots(open);
    }
  }

  async function remove(c: CatalogInfo) {
    const r = await showConfirmWithCheckbox({
      title: "Remove catalog",
      message: `Remove "${c.name}" from this app? Its connections, your bindings and your local settings on them go. Nothing on the server changes.`,
      checkedMessage: `Remove "${c.name}" from this app and keep its connections as your own local folder, working as they do now? Placeholders you have not bound become empty fields, noted on each connection. Nothing on the server changes.`,
      checkboxLabel: "Keep its connections as a local folder",
      okLabel: "Remove",
      danger: true,
    });
    if (!r.ok) return;
    if (r.checked) {
      await run(c.id, "Remove", async () => {
        const res = await api.catalogRemoveKeepLocal(c.id);
        await tree.load();
        catalogLocal.announce(`${c.name} kept as a local folder`, res);
      });
      return;
    }
    await run(c.id, "Remove", () => api.catalogRemove(c.id));
    tree.load();
  }

  function syncedLabel(c: CatalogInfo): string {
    if (!c.last_sync_at) return "never synced";
    return "synced " + new Date(c.last_sync_at * 1000).toLocaleString();
  }

  function toggle(id: string) {
    open = open === id ? null : id;
    if (open) catalogs.loadSlots(open);
  }

  // Bind targets per slot type.
  const credOptions = $derived(
    credentials.list
      .filter((c) => !c.id.startsWith("catcred-") && c.kind !== "api_token" && c.kind !== "certificate")
      .map((c) => ({ value: c.id, label: c.name })),
  );
  const netOptions = $derived(networkProfiles.list.map((p) => ({ value: p.id, label: p.name })));
  const jumpOptions = $derived(
    tree.connections
      .filter((c) => c.protocol !== "local" && c.protocol !== "web" && c.catalog_state !== "removed")
      .map((c) => ({ value: c.id, label: c.name + (c.hostname ? ` (${c.hostname})` : "") })),
  );
  function optionsFor(s: CatalogSlotInfo) {
    return s.type === "cred" ? credOptions : s.type === "net" ? netOptions : jumpOptions;
  }
  const typeLabel = { cred: "Credential", net: "Network profile", jump: "Jump host" } as const;

  // Where the catalog server is published (packages, binaries); the source
  // is not public.
  const CATALOG_RELEASES = "https://github.com/fpenezic/ssh-tool-catalog-releases/releases";

  // A credential made here for one placeholder, then bound to it.
  let createFor = $state<{ c: CatalogInfo; s: CatalogSlotInfo } | null>(null);

  // What a first look at a catalog needs: how much it brought, and what is
  // left to bind, by kind.
  function catalogCounts(c: CatalogInfo) {
    const folders = tree.folders.filter((f) => f.catalog_id === c.id && f.catalog_state !== "removed");
    const ids = new Set(folders.map((f) => f.id));
    const conns = tree.connections.filter((x) => x.folder_id && ids.has(x.folder_id) && x.catalog_state !== "removed").length;
    return { folders: Math.max(0, folders.length - 1), conns };
  }
  function todoSummary(todo: CatalogSlotInfo[]): string {
    const n = (t: CatalogSlotInfo["type"]) => todo.filter((s) => s.type === t).length;
    const part = (k: number, one: string, many: string) => (k === 0 ? "" : `${k} ${k === 1 ? one : many}`);
    return [part(n("cred"), "credential", "credentials"), part(n("net"), "network profile", "network profiles"), part(n("jump"), "jump host", "jump hosts")]
      .filter(Boolean).join(", ");
  }
  // Own connections outside any catalog: "Match my connections" has
  // something to work with only then.
  const ownConnections = $derived(tree.connections.some((x) => {
    const f = x.folder_id ? tree.folders.find((y) => y.id === x.folder_id) : null;
    return !f?.catalog_id && !f?.remote_uuid && x.protocol !== "local";
  }));
  // The catalog's root and its spaces open, the root selected.
  async function showInTree(c: CatalogInfo) {
    view.setTab("connections");
    if (!c.root_folder_id) return;
    const spaces = tree.folders.filter((f) => f.parent_id === c.root_folder_id).map((f) => f.id);
    for (const id of [c.root_folder_id, ...spaces]) expandedConnections.set(id, true);
    await selection.selectFolderById(c.root_folder_id);
  }

  async function bind(c: CatalogInfo, s: CatalogSlotInfo, target: string) {
    // Not while another change of this catalog runs (a switch to the
    // catalog's item would drop the binding made meanwhile).
    if (!target || target === s.target_id) return;
    if (busy[c.id]) {
      toast.info(`${s.name}: another change of this catalog is still running; bind it again when it is done`, 6000);
      return;
    }
    await run(c.id, "Bind", () => api.catalogBind(c.id, s.uuid, target));
    await catalogs.loadSlots(c.id);
  }
  async function unbind(c: CatalogInfo, s: CatalogSlotInfo) {
    await run(c.id, "Unbind", () => api.catalogUnbind(c.id, s.uuid));
    await catalogs.loadSlots(c.id);
  }
  // Drop the own binding and follow the catalog's Bitwarden / Vaultwarden
  // item; the backend keeps the binding when the item cannot be read.
  async function useExternal(c: CatalogInfo, s: CatalogSlotInfo) {
    await run(c.id, "Use the catalog's item", () => api.catalogUseExternal(c.id, s.uuid));
    await Promise.all([catalogs.loadSlots(c.id), tree.load(), credentials.load()]);
  }

  function netName(id: string): string {
    return networkProfiles.list.find((p) => p.id === id)?.name ?? "a VPN profile";
  }

  // One save at a time: a second one while the first still reloads would
  // compare against the network the form was opened with.
  let savingConfig = $state(false);
  async function saveConfig() {
    if (!edit || savingConfig) return;
    savingConfig = true;
    const e = edit;
    try {
      await run(e.id, "Save", async () => {
        await api.catalogSetConfig(e.id, e.name, e.interval * 60);
        if (e.network !== e.networkWas) await api.catalogSetNetwork(e.id, e.network);
      });
      edit = null;
    } finally {
      savingConfig = false;
    }
  }

  async function openExternal(url: string) {
    try {
      await api.openURL(url);
    } catch (e) {
      toast.err(errMsg(e));
    }
  }

  function onDocClick(e: MouseEvent) {
    const a = (e.target as HTMLElement | null)?.closest("a[data-md-link]") as HTMLAnchorElement | null;
    if (!a) return;
    e.preventDefault();
    const href = a.getAttribute("href");
    if (href) api.openURL(href);
  }
</script>

{#snippet slotRow(c: CatalogInfo, s: CatalogSlotInfo)}
  <div class="slot" id={"slot-" + s.uuid} class:unbound={needsBinding(s)} class:flash={flash === s.uuid}>
    <div class="slot-head">
      <span class="slot-icon" title={typeLabel[s.type]}>
        {#if s.type === "cred"}<IconKey size={14} />{:else if s.type === "net"}<IconVpn size={14} />{:else}<IconBastion size={14} />{/if}
      </span>
      <span class="slot-name">{s.name}</span>
      <span class="slot-type">{typeLabel[s.type]}</span>
      {#if s.state === "unbound"}
        {#if s.covered}
          <span class="chip tone-ok" title="Every connection that uses it has your own value (My settings); binding it would still serve records added later">covered by My settings</span>
        {:else if s.skipped && !s.target_gone}
          <span class="chip" title="Skipped in the connect dialog on this machine; bind it here to use a stored code">skipped - you type the code</span>
        {:else}
          <span class="chip tone-warn">{s.target_gone ? "bound item deleted" : "not bound"}</span>
        {/if}
      {:else if s.state === "external"}
        <span class="chip tone-ok" title="Found in your Bitwarden / Vaultwarden">from {s.target_name}</span>
      {:else if s.overrides_external}
        <span class="chip tone-warn" title="The catalog names a shared Bitwarden / Vaultwarden item for this placeholder; your own credential is used instead until you switch">your own, catalog has a {externalBackendLabel(s.backend)} item</span>
      {/if}
      <span class="slot-used">{s.used_by} {s.used_by === 1 ? "record" : "records"}{#if s.folder_name}{" - on " + s.folder_name}{/if}</span>
      {#if s.open_url}
        <button class="slot-act" onclick={() => openExternal(s.open_url!)} title={"Open this item in " + externalBackendLabel(s.backend) + " with your own account, for example to ask for access"}><IconExternalLink size={12} /> Open in {externalBackendLabel(s.backend)}</button>
      {/if}
      {#if s.can_write && !isMobile}
        <button class="slot-act" onclick={() => (slotEdit = { uuid: s.uuid, name: s.name, doc: s.doc_md })} title="Rename or document this placeholder for everyone">Edit</button>
        <button class="slot-act danger" onclick={() => deleteSlot(c, s)} title="Delete this placeholder from the catalog"><IconTrash size={12} /></button>
      {/if}
    </div>
    {#if slotEdit && slotEdit.uuid === s.uuid}
      <div class="cat-form">
        <label>Name <input bind:value={slotEdit.name} /></label>
        <label>How to get access <span class="hint-inline">(markdown, shown to everyone; never put secrets here)</span><textarea rows="3" bind:value={slotEdit.doc}></textarea></label>
        <div class="cat-form-actions">
          <button onclick={() => (slotEdit = null)}>Cancel</button>
          <button class="primary" disabled={busy[c.id] || !slotEdit.name.trim()} onclick={() => saveSlotEdit(c, s)}>Save for everyone</button>
        </div>
      </div>
    {/if}
    {#if s.doc_md}
      <!-- eslint-disable-next-line svelte/no-at-html-tags -->
      <div class="slot-doc md" role="presentation" onclick={onDocClick}>{@html renderMarkdown(s.doc_md)}</div>
    {/if}
    {#if s.kind === "external" && s.state === "unbound"}
      {@const hint = c.vault_servers?.[(s.backend || "bitwarden").toLowerCase()]}
      {#if hint}
        <p class="hint sub">Names an item in Bitwarden / Vaultwarden. {c.name} names your team's server <code>{hint}</code>: <button class="linklike" onclick={() => { bitwardenPrefill.url = hint; bitwardenPrefill.name = c.name + " vault"; view.setTabSettingsSection("external"); }}>Add this server</button> (you sign in with your own account) and it is found there, or bind the placeholder by hand.</p>
      {:else}
        <p class="hint sub">Names an item in Bitwarden / Vaultwarden: add your team's server under <button class="linklike" onclick={() => view.setTabSettingsSection("external")}>External secrets</button> and it is found there, or bind the placeholder by hand.</p>
      {/if}
    {/if}
    <div class="slot-bind">
      {#if optionsFor(s).length === 0}
        <p class="hint sub none-yet">{s.type === "net" ? "You have no network profiles yet." : s.type === "jump" ? "You have no connections to use as a bastion yet." : "You have no credentials yet."}</p>
      {:else}
        <SearchableSelect
          value={s.state === "bound" ? (s.target_id ?? "") : ""}
          options={optionsFor(s)}
          placeholder={`Pick a ${typeLabel[s.type].toLowerCase()}...`}
          emptyLabel={s.state === "external" ? "(from Bitwarden)" : "(not bound)"}
          onChange={(v: string) => bind(c, s, v)}
        />
      {/if}
      {#if s.type === "cred" && !isMobile}
        <button onclick={() => (createFor = { c, s })} title="Make a credential of your own for this placeholder and bind it">New credential...</button>
      {:else if s.type === "net"}
        <button onclick={() => (createFor = { c, s })} title="Add a network profile of your own for this placeholder and bind it">New network profile...</button>
      {:else if s.type === "jump" && !isMobile}
        <button onclick={() => (createFor = { c, s })} title="Add a bastion of your own (a connection in your tree) for this placeholder and bind it">New jump host...</button>
      {/if}
      {#if s.state === "bound" && s.overrides_external && s.vault_servers}
        <button onclick={() => useExternal(c, s)} disabled={busy[c.id]} title="Drop your own credential here and use the catalog's item through your Bitwarden / Vaultwarden. If none of your servers can read the item, your credential stays.">Use the catalog's item</button>
      {:else if s.state === "bound"}
        <button onclick={() => unbind(c, s)}>Unbind</button>
      {/if}
    </div>
    {#if s.state === "bound" && s.overrides_external && !s.vault_servers}
      <p class="hint sub">The catalog now names a shared {externalBackendLabel(s.backend)} item for this placeholder; you use your own credential. To switch to the shared item, add your team's server under <button class="linklike" onclick={() => view.setTabSettingsSection("external")}>External secrets</button>.</p>
    {/if}
  </div>
{/snippet}

<h2>Catalogs</h2>
<p class="hint">
  A catalog is a connection tree your team shares from a catalog server. Its
  connections show up in your tree and stay in step with it. Secrets are never
  shared: where one is needed, the catalog has a placeholder. Bind it to a
  login of your own, or let Connect ask.
</p>

{#if catalogs.list.length === 0}
  <p class="hint">No catalog attached. Your team runs the catalog server itself (self-hosted, not open source); ask whoever runs it for its address or a code from its web page. To run one: <button class="linklike" onclick={() => api.openURL(CATALOG_RELEASES)}>catalog server releases</button> (packages, binaries and checksums).</p>
{/if}

{#if !vaultState.loading && vaultState.status !== "unlocked"}
  <p class="hint warn-note">{vaultState.status === "not_initialized"
    ? "A catalog's sign-in is kept in the vault, and there is no vault yet."
    : "A catalog's sign-in is kept in the vault, which is locked."}
    <button class="linklike" onclick={openVault}>{vaultState.status === "not_initialized" ? "Create the vault" : "Unlock"}</button></p>
{/if}

<div class="cat-list">
  {#each catalogs.list as c (c.id)}
    {@const st = catalogStateLabel(c)}
    <div class="cat-row">
      <div class="cat-head">
        <button class="cat-toggle" onclick={() => toggle(c.id)} aria-expanded={open === c.id}>
          <span class="cat-name">{#if c.icon_image_id}<span class="cat-icon"><Icon imageId={c.icon_image_id} iconName={null} iconColor={null} size={16} /></span>{/if}{c.name}</span>
          <span class="cat-url">{c.base_url}</span>
        </button>
        {#if st.text}<span class="chip tone-{st.tone}">{st.text}</span>{/if}
        <div class="cat-actions">
          {#if c.state === "signing_in"}
            <button onclick={() => run(c.id, "Cancel", () => api.catalogCancelSignIn(c.id))}>Cancel sign-in</button>
          {:else if !isMobile && (c.state === "no_login" || c.state === "signed_out")}
            <button class="primary" disabled={busy[c.id]} onclick={() => run(c.id, "Sign in", () => api.catalogSignIn(c.id))}>Sign in</button>
            <button title="Sign in with a code from the catalog's web page" onclick={() => catalogs.startEnroll(c.base_url, "")}>Code</button>
          {:else if c.state !== "locked" && c.state !== "no_login" && c.state !== "signed_out"}
            <button title="Sync now" disabled={busy[c.id] || c.state === "syncing"} onclick={() => run(c.id, "Sync", () => syncCatalogWithTakeover(c.id))}>
              <IconRefresh size={14} /> Sync
            </button>
          {/if}
          <button onclick={() => { edit = { id: c.id, name: c.name, interval: Math.round(c.sync_interval_sec / 60), network: c.network_profile_id ?? "", networkWas: c.network_profile_id ?? "" }; void openDevice(c); }}>Edit</button>
          <button class="danger" title="Remove catalog" onclick={() => remove(c)}><IconTrash size={14} /></button>
        </div>
      </div>
      <div class="cat-meta">
        {#if c.account_name}signed in as {c.account_name}{" - "}{/if}{syncedLabel(c)}
        {#if c.network_profile_id}{" - "}via {netName(c.network_profile_id)}{/if}
        {#if c.removed > 0}{" - "}<span class="warn-text"><IconAlertTriangle size={12} /> {c.removed} removed from the catalog</span>{/if}
      </div>
      {#if c.state === "waiting_vpn" && c.error}
        <p class="hint">{c.error}</p>
      {/if}
      {#if (c.state === "error" || c.state === "signed_out") && (c.error || c.last_error)}
        <p class="hint warn-note">{c.error || c.last_error}</p>
      {/if}
      {#if isMobile && (c.state === "no_login" || c.state === "signed_out")}
        <p class="hint">Without a sign-in this device gets the catalog's connections through profile sync. <button class="linklike" onclick={() => catalogs.startEnroll(c.base_url, "")}>Sign in with a code</button></p>
      {/if}

      {#if edit && edit.id === c.id}
        <div class="cat-form">
          <label>Name <input bind:value={edit.name} /></label>
          <label>Sync every (minutes) <input type="number" min="1" bind:value={edit.interval} /></label>
          <label>Network
            <select bind:value={edit.network} disabled={savingConfig}>
              <option value="">Direct</option>
              {#each networkProfiles.list as np (np.id)}<option value={np.id}>via {np.name}</option>{/each}
            </select>
            <span class="hint sub">For a catalog server behind a VPN. Sync now, sign-in and your edits may bring the VPN up; the background sync only uses it when it is already up (or reaches the server directly in the profile's auto mode), otherwise it waits.</span>
          </label>
          {#if device && device.id === c.id}
            <label>This device at the catalog
              <span class="device-row">
                <input bind:value={device.name} maxlength="100" disabled={device.busy} placeholder={device.busy ? "Loading..." : ""} />
                <button onclick={renameDevice} disabled={device.busy || !device.name.trim() || device.name.trim() === device.was}>Rename</button>
              </span>
              <span class="hint sub">How the catalog's web pages list this machine among your devices (Sessions). Saved on the server at once, separately from Save below.</span>
              {#if device.err}<span class="hint warn-note">{device.err}</span>{/if}
            </label>
          {/if}
          <div class="cat-form-actions">
            <button class="primary" onclick={saveConfig} disabled={savingConfig}>{savingConfig ? "Saving..." : "Save"}</button>
            <button onclick={() => (edit = null)}>Cancel</button>
            {#if c.state !== "no_login" && c.state !== "signed_out"}
              <button onclick={() => run(c.id, "Sign out", () => api.catalogSignOut(c.id))}>Sign out</button>
            {/if}
          </div>
        </div>
      {/if}

      {#if open === c.id}
        {@const all = catalogs.slots[c.id] ?? []}
        {@const todo = all.filter(needsBinding)}
        {@const overriding = all.filter(overridesShared)}
        {@const bound = all.length - todo.length - overriding.length}
        {@const shared = catalogCounts(c)}
        {#if c.state === "ok" && shared.conns === 0 && shared.folders === 0}
          <div class="start">
            <h3>Nothing shared with you yet</h3>
            <p class="hint sub">You are signed in, but no space of {c.name} is shared with you so far. It appears here and in the tree with the next sync after someone gives you access.</p>
            <CatalogAccessHelp text={c.access_help ?? ""} />
          </div>
        {:else if todo.length > 0}
          {@const n = catalogCounts(c)}
          <div class="start">
            <h3>Getting started</h3>
            <ol>
              <li>{c.name} shares {n.conns} {n.conns === 1 ? "connection" : "connections"}{n.folders > 0 ? ` in ${n.folders} ${n.folders === 1 ? "folder" : "folders"}` : ""} with you. Untick below what you do not work with.</li>
              <li>Bind {todoSummary(todo)} under Placeholders: each once, to something of your own. Secrets never come from the catalog. You can also skip this: Connect asks for what a connection needs.</li>
              <li><button class="linklike" onclick={() => showInTree(c)}>Open its connections</button> and connect.</li>
            </ol>
          </div>
        {/if}
        <CatalogFolderVisibility catalogId={c.id} rootFolderId={c.root_folder_id} />
        {#if ownConnections}
        <div class="match">
          <h3>Your own copies</h3>
          <p class="hint sub">Already had these hosts before the catalog? Match pairs your connections with the catalog's by host and port, and moves your credentials, logins, forwards and workspaces onto them.</p>
          <button onclick={() => (matching = { id: c.id, name: c.name })}>Match my connections...</button>
        </div>
        {/if}
        <div class="slots">
          <h3>Placeholders <span class="hint-inline">{all.length === 0 ? "" : `${all.length} - ${todo.length === 0 ? "all bound" : `${todo.length} to bind`}${overriding.length ? `, ${overriding.length} with a shared item you do not use` : ""}`}</span></h3>
          {#if all.length === 0}
            <p class="hint">No placeholders to fill. Where a connection has no login for you, Connect asks for one (jump hosts too) and can keep it; or set yours once on a catalog folder, under My settings.</p>
          {:else if todo.length > 0}
            <p class="hint sub">A placeholder is a spot the catalog leaves open for something of yours: a login, a VPN or a jump host. Pick yours once ("bind" it); every connection that uses it works then. A connection's editor binds its own placeholders too.</p>
          {/if}
          {#each groupByFolder(todo) as g (g.folder)}
            {#if g.folder}<div class="slot-group">{g.folder}</div>{/if}
            {#each g.slots as s (s.uuid)}{@render slotRow(c, s)}{/each}
          {/each}
          {#if overriding.length > 0}
            <p class="hint sub">The catalog names a shared Bitwarden / Vaultwarden item for {overriding.length === 1 ? "this placeholder" : "these placeholders"}; you still use your own credential. Switch when you like.</p>
            {#each overriding as s (s.uuid)}{@render slotRow(c, s)}{/each}
          {/if}
          {#if bound > 0}
            <button class="slot-toggle" onclick={() => (showBound = { ...showBound, [c.id]: !showBound[c.id] })} aria-expanded={!!showBound[c.id]}>
              {showBound[c.id] ? "Hide" : "Show"} {bound} bound {bound === 1 ? "placeholder" : "placeholders"}
            </button>
            {#if showBound[c.id]}
              <input class="slot-filter" placeholder="Filter by placeholder, what it is bound to or folder..." value={boundFilter[c.id] ?? ""}
                oninput={(e) => (boundFilter = { ...boundFilter, [c.id]: (e.currentTarget as HTMLInputElement).value })} />
              {@const shown = boundShown(c)}
              {#each shown.slice(0, 200) as s (s.uuid)}{@render slotRow(c, s)}{/each}
              {#if shown.length > 200}<p class="hint sub">{shown.length - 200} more; narrow the filter.</p>{/if}
              {#if shown.length === 0}<p class="hint sub">No bound placeholder matches.</p>{/if}
            {/if}
          {/if}
          {#if !isMobile && writableFolders(c.id).length > 0}
            {#if slotAdd && slotAdd.catalog === c.id}
              <div class="cat-form">
                <label>On folder
                  <select bind:value={slotAdd.folder}>
                    {#each writableFolders(c.id) as f (f.id)}<option value={f.id}>{f.name}</option>{/each}
                  </select>
                </label>
                <label>Type
                  <select bind:value={slotAdd.type}>
                    <option value="cred">Credential</option>
                    <option value="net">Network</option>
                    <option value="jump">Jump host</option>
                  </select>
                </label>
                <label>Name <input bind:value={slotAdd.name} placeholder="what colleagues bind, e.g. customer-admin" /></label>
                <label>How to get access <span class="hint-inline">(markdown, shown to everyone; never put secrets here)</span><textarea rows="2" bind:value={slotAdd.doc}></textarea></label>
                <div class="cat-form-actions">
                  <button onclick={() => (slotAdd = null)}>Cancel</button>
                  <button class="primary" disabled={busy[c.id] || !slotAdd.name.trim() || !slotAdd.folder} onclick={() => addSlot(c)}>Create for everyone</button>
                </div>
              </div>
            {:else}
              <button class="slot-add" onclick={() => (slotAdd = { catalog: c.id, folder: writableFolders(c.id)[0].id, type: "cred", name: "", doc: "" })}>+ New placeholder</button>
            {/if}
          {/if}
        </div>
      {/if}
    </div>
  {/each}
</div>

{#if !isMobile}
  <div class="cat-add">
    <input bind:value={addURL} placeholder="https://catalog.example.com" onkeydown={(e) => e.key === "Enter" && add()} />
    {#if networkProfiles.list.length > 0}
      <select class="cat-net" bind:value={addNet} title="How the catalog server is reached">
        <option value="">Direct</option>
        {#each networkProfiles.list as np (np.id)}<option value={np.id}>via {np.name}</option>{/each}
      </select>
    {/if}
    <button class="primary" disabled={adding || !addURL.trim()} onclick={add}>{adding ? "Waiting for sign-in..." : "Add catalog"}</button>
    <button onclick={() => catalogs.startEnroll(addURL.trim(), "", addNet)}>Add with a code</button>
  </div>
  <p class="hint sub">Adding opens the catalog's sign-in page in your browser. With a code from the catalog's web page ("Connect ssh-tool"), no browser sign-in is needed.</p>
{:else}
  <div class="cat-add">
    <button class="primary" onclick={() => catalogs.startEnroll("", "")}>Add with a code</button>
  </div>
  <p class="hint sub">In the catalog's web page, "Connect ssh-tool" opens this app with a code, or shows one to type here.</p>
{/if}

{#if matching}
  <CatalogMatchModal catalogId={matching.id} catalogName={matching.name} onclose={() => (matching = null)} />
{/if}

{#if createFor}
  {@const t = createFor}
  {#if t.s.type === "net"}
    <NetworkProfileQuickCreate defaultName={t.s.name}
      onCreated={(id) => void bind(t.c, t.s, id)}
      onClose={() => (createFor = null)} />
  {:else if t.s.type === "jump"}
    <JumpHostQuickCreate defaultName={t.s.name}
      onCreated={(id) => void bind(t.c, t.s, id)}
      onClose={() => (createFor = null)} />
  {:else}
    <CredentialCreate stacked loginOnly defaultName={t.s.name}
      onCreated={(id) => void bind(t.c, t.s, id)}
      onClose={() => (createFor = null)} />
  {/if}
{/if}

<style>
  .start { border: 1px solid var(--surface1); border-left: 3px solid var(--blue); border-radius: var(--r-md); padding: 6px 10px; margin: 6px 0 10px; }
  .start h3 { margin: 0 0 4px; }
  .none-yet { flex: 1; margin: 0; }
  .start ol { margin: 0; padding-left: 1.2rem; font-size: var(--fs-sm); line-height: 1.5; }
  .cat-list { display: flex; flex-direction: column; gap: 8px; margin: 8px 0; }
  .cat-row { padding: 8px 10px; border: 1px solid var(--border, #333); border-radius: var(--r-md); }
  .cat-head { display: flex; align-items: center; gap: 8px; }
  .cat-toggle { display: flex; flex-direction: column; align-items: flex-start; gap: 2px; background: none; border: none; padding: 0; min-width: 0; flex: 1; text-align: left; cursor: pointer; }
  .cat-name { font-weight: 600; display: inline-flex; align-items: center; gap: 6px; }
  .cat-icon { display: inline-flex; }
  .cat-url { font-size: var(--fs-sm); opacity: 0.7; overflow: hidden; text-overflow: ellipsis; }
  .cat-actions { display: flex; gap: 6px; flex-shrink: 0; }
  .cat-actions button { display: inline-flex; align-items: center; gap: 4px; }
  .cat-meta { font-size: var(--fs-sm); opacity: 0.75; margin-top: 4px; }
  .warn-text { color: var(--yellow-text); display: inline-flex; align-items: center; gap: 3px; }
  .chip { font-size: var(--fs-sm); padding: 1px 8px; border-radius: 999px; white-space: nowrap; }
  .tone-ok { color: var(--green-text); border: 1px solid color-mix(in srgb, var(--green) 40%, transparent); }
  .tone-warn { color: var(--yellow-text); border: 1px solid color-mix(in srgb, var(--yellow) 40%, transparent); }
  .tone-err { color: var(--red-text); border: 1px solid color-mix(in srgb, var(--red) 40%, transparent); }
  .tone-busy { color: var(--sapphire-text); border: 1px solid color-mix(in srgb, var(--sapphire) 40%, transparent); }
  .cat-form { margin-top: 8px; display: flex; flex-direction: column; gap: 8px; max-width: 420px; }
  .cat-form label { display: flex; flex-direction: column; gap: 4px; font-size: var(--fs-sm); }
  .cat-form-actions { display: flex; gap: 8px; }
  .slots { margin-top: 10px; display: flex; flex-direction: column; gap: 8px; }
  .slots h3 { margin: 0; }
  .slot { padding: 8px; border: 1px solid var(--border, #333); border-radius: var(--r-md); display: flex; flex-direction: column; gap: 6px; }
  .slot.unbound { border-color: color-mix(in srgb, var(--yellow) 45%, var(--border, #333)); }
  .slot.flash { border-color: var(--sapphire); box-shadow: 0 0 0 1px var(--sapphire); }
  .slot-group { font-size: var(--fs-sm); font-weight: 600; opacity: 0.8; margin-top: 4px; }
  .slot-toggle { align-self: flex-start; }
  .slot-filter { max-width: 420px; }
  .slot-head { display: flex; align-items: center; gap: 8px; }
  .slot-icon { display: inline-flex; opacity: 0.8; }
  .slot-name { font-weight: 600; }
  .slot-type, .slot-used { font-size: var(--fs-sm); opacity: 0.65; }
  .slot-used { margin-left: auto; }
  .slot-doc { font-size: var(--fs-sm); padding: 4px 8px; border-left: 2px solid var(--sapphire); opacity: 0.9; }
  .slot-bind { display: flex; gap: 6px; align-items: stretch; max-width: 520px; }
  .slot-bind :global(.search-select) { flex: 1; min-width: 0; }
  .cat-add { display: flex; gap: 6px; max-width: 520px; margin-top: 8px; }
  .cat-add input { flex: 1; }
  .cat-add .cat-net { max-width: 14rem; }
  .hint-inline { font-weight: 400; opacity: 0.6; font-size: var(--fs-sm); }
  .hint.sub { margin: 0; font-size: var(--fs-sm); }
  .danger { color: var(--danger, #e66); }
  .linklike { background: none; border: none; padding: 0; color: var(--sapphire-text); cursor: pointer; font-size: inherit; text-decoration: underline; }
  .match { margin-top: 10px; display: flex; flex-direction: column; gap: 6px; align-items: flex-start; }
  .match h3 { margin: 0; }
  .slot-act, .slot-toggle, .slot-add {
    background: var(--surface0); color: var(--text); border: 0; border-radius: var(--r-sm);
    height: var(--ctl-h-sm); padding: 0 0.6rem; font: inherit; font-size: var(--fs-sm); cursor: pointer;
    display: inline-flex; align-items: center; gap: 4px;
  }
  .slot-act:hover, .slot-toggle:hover, .slot-add:hover { background: var(--surface1); }
  .slot-act { padding: 0 6px; }
  .slot-act.danger { color: var(--red-text); }
  .slot-add { align-self: flex-start; margin-top: 4px; }
  .device-row { display: flex; gap: 0.4rem; align-items: center; }
  .device-row input { flex: 1; }
</style>
