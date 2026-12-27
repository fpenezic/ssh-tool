<script lang="ts">
  // The catalog banner at the top of a catalog folder's or connection's
  // editor: where it comes from, what stays the catalog's, the catalog's
  // documentation for it, the user's local changes with "reset to
  // catalog", and, for a record that left its catalog, keep / delete.
  import { api, type CatalogRecordInfo } from "./api";
  import { catalogs } from "./catalog.svelte";
  import { renderMarkdown } from "./markdown";
  import { toast } from "./toast.svelte.ts";
  import { errMsg } from "./connectErrors";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { tree } from "./stores.svelte";
  import { IconUsers, IconAlertTriangle, IconLock } from "./iconMap";

  interface Props {
    kind: "folders" | "connections";
    id: string;
    name: string;
    rec: CatalogRecordInfo;
    recordMode?: boolean;
    // false: the editor shows the documentation itself, full width.
    showDoc?: boolean;
    onChanged: () => void;
  }
  let { kind, id, name, rec, recordMode = false, showDoc = true, onChanged }: Props = $props();

  // Human names for the layer's keys (the rest show their key).
  const fieldNames: Record<string, string> = {
    username: "Username", port: "Port", auth_ref: "Credential", otp_ref: "One-time code",
    jump_host: "Jump host", network_profile_id: "Network", initial_command: "Initial command",
    tunnel_only: "Tunnel only", tunnel_autostart: "Start the tunnel with the app", sensitive: "Sensitive",
    kafka_read_only: "Kafka read-only", db_read_only: "Database read-only", db_targets: "Databases",
    db_addr: "Database address", db_name: "Database name", kafka_bootstrap: "Kafka bootstrap",
    color_tag: "Color tag", keepalive_interval: "Keepalive", terminal_type: "Terminal type",
    auto_reconnect: "Auto reconnect", verbose: "Verbose", vnc_port: "VNC port",
    vnc_enabled: "VNC", vnc_use_tunnel: "VNC through SSH", vnc_default: "VNC by default",
    db_enabled: "Database", db_engine: "Database engine", db_credential_ref: "Database login", db_tls: "Database TLS",
    become_user: "Become user", become_method: "Become method", become_auth_ref: "Become password",
    kafka_enabled: "Kafka", kafka_credential_ref: "Kafka login", kafka_sasl: "Kafka login method",
    env_vars: "Environment variables", initial_command_line_delay_ms: "Initial command delay", probe_liveness: "Liveness probe",
    "rec:notes": "Notes", "rec:tags": "Tags", "rec:icon": "Icon",
  };
  // The layer's record part ("_record": notes, tags, icon kept over the
  // catalog's) shows as rec:<field> chips next to the settings keys.
  const local = $derived.by(() => {
    const layer = (rec.layer ?? {}) as Record<string, unknown>;
    const keys = Object.keys(layer).filter((k) => k !== "_record");
    const r = (layer._record ?? {}) as Record<string, unknown>;
    if ("notes" in r) keys.push("rec:notes");
    if ("tags" in r) keys.push("rec:tags");
    if ("icon_name" in r || "icon_image_id" in r || "icon_color" in r) keys.push("rec:icon");
    return keys;
  });

  // What the lock line claims for the catalog: not the notes or tags this
  // user keeps as their own (the layer's record part).
  const ownedLine = $derived.by(() => {
    if (kind !== "connections") return "The name is";
    const owned = ["Name", "address"];
    if (!local.includes("rec:tags")) owned.push("tags");
    if (!local.includes("rec:notes")) owned.push("notes");
    return owned.slice(0, -1).join(", ") + " and " + owned[owned.length - 1] + " are";
  });

  async function reset(keys: string[]) {
    const next = { ...(rec.layer ?? {}) } as Record<string, unknown>;
    const recFields = keys.filter((k) => k.startsWith("rec:")).map((k) => k.slice(4));
    const settingKeys = keys.filter((k) => !k.startsWith("rec:"));
    for (const k of settingKeys) delete next[k];
    delete next._record;
    try {
      if (settingKeys.length > 0) await api.catalogSetLayer(kind, id, JSON.stringify(next));
      for (const f of recFields) await api.catalogResetRecordField(kind, id, f);
      toast.ok(keys.length === 1 ? `${fieldNames[keys[0]] ?? keys[0]} reset to the catalog's` : "Reset to the catalog's settings");
      onChanged();
    } catch (e) {
      toast.err("Reset: " + errMsg(e), 8000);
    }
  }

  async function keepLocal() {
    try {
      await api.catalogKeepLocal(kind, id);
      toast.ok(`${name} is yours now`);
      await tree.load();
      onChanged();
    } catch (e) {
      toast.err("Keep as local: " + errMsg(e), 8000);
    }
  }
  async function del() {
    const ok = await showConfirm({ title: "Delete", message: `Delete "${name}"${kind === "folders" ? " and everything in it" : ""}? It left its catalog; your local settings on it go too.`, okLabel: "Delete", danger: true });
    if (!ok) return;
    try {
      await api.catalogDeleteRemoved(kind, id);
      await tree.load();
    } catch (e) {
      toast.err("Delete: " + errMsg(e), 8000);
    }
  }

  // The record's own page, which has its Access section.
  function accessURL(): string {
    const base = catalogs.byId(rec.catalog_id)!.base_url.replace(/\/+$/, "");
    const uuid = (kind === "folders" ? tree.folderById(id) : tree.connectionById(id))?.remote_uuid;
    return uuid ? `${base}/${kind === "folders" ? "f" : "c"}/${uuid}` : base;
  }

  function onDocClick(e: MouseEvent) {
    const a = (e.target as HTMLElement | null)?.closest("a[data-md-link]") as HTMLAnchorElement | null;
    if (!a) return;
    e.preventDefault();
    const href = a.getAttribute("href");
    if (href) api.openURL(href);
  }
</script>

<div class="cat-banner span-2" class:removed={rec.removed}>
  <div class="cb-head">
    <IconUsers size={14} />
    <span>From the catalog <button class="linklike" onclick={() => catalogs.open(rec.catalog_id)}>{rec.catalog_name}</button></span>
    {#if rec.updated_by}<span class="cb-meta">last changed by {rec.updated_by}</span>{/if}
  </div>
  {#if !rec.removed}
    <p class="cb-role">{rec.can_write ? "You can edit this record for everyone." : rec.can_suggest ? "Read only for you: Suggest a change sends one to its writers." : "Read only for you."}
      {#if catalogs.byId(rec.catalog_id)?.base_url}<button class="linklike" title="Access is managed in the catalog's web page" onclick={() => api.openURL(accessURL())}>Manage access</button>{/if}</p>
  {/if}
  {#if rec.removed}
    <div class="cb-removed">
      <IconAlertTriangle size={13} />
      <span>Removed from the catalog. You had local settings here, so it was kept. Keep it as your own, or delete it.</span>
      <button class="plain" onclick={keepLocal}>Keep as local</button>
      <button class="danger" onclick={del}>Delete</button>
    </div>
  {:else}
    {#if !recordMode}<p class="cb-note"><IconLock size={11} /> {ownedLine} the catalog's. Settings you change here stay on this machine.</p>{/if}
  {/if}
  {#if rec.doc_md && showDoc}
    <!-- eslint-disable-next-line svelte/no-at-html-tags -->
    <div class="cb-doc md" role="presentation" onclick={onDocClick}>{@html renderMarkdown(rec.doc_md)}</div>
  {/if}
  {#if rec.suggested_tunnel_autostart}
    <p class="cb-note">The catalog suggests starting this tunnel with the app. It is up to you: Tunnel tab, "Start with the app".</p>
  {/if}
  {#if local.length > 0}
    <div class="cb-local">
      <span>Your changes:</span>
      {#each local as k (k)}
        <span class="cb-chip">{fieldNames[k] ?? k}<button title="Reset to the catalog's value" onclick={() => reset([k])}>reset</button></span>
      {/each}
      {#if local.length > 1}<button class="linklike" onclick={() => reset(local)}>reset all to catalog</button>{/if}
    </div>
  {/if}
</div>

<style>
  .cat-banner { border: 1px solid color-mix(in srgb, var(--sapphire) 35%, var(--border, #333)); border-radius: var(--r-md); padding: 8px 10px; display: flex; flex-direction: column; gap: 6px; margin-bottom: 8px; }
  .cat-banner.removed { border-color: color-mix(in srgb, var(--yellow) 55%, var(--border, #333)); }
  .cb-head { display: flex; align-items: center; gap: 6px; font-weight: 600; }
  .cb-meta { margin-left: auto; font-weight: 400; font-size: var(--fs-sm); opacity: 0.65; }
  .cb-role { margin: 0; font-size: var(--fs-sm); opacity: 0.75; display: flex; gap: 6px; align-items: center; }
  .cb-note { margin: 0; font-size: var(--fs-sm); opacity: 0.8; display: flex; align-items: center; gap: 4px; }
  .cb-removed { display: flex; align-items: center; gap: 8px; color: var(--yellow-text); font-size: var(--fs-sm); }
  .cb-removed span { flex: 1; }
  .cb-doc { font-size: var(--fs-sm); padding: 4px 8px; border-left: 2px solid var(--sapphire); }
  .cb-local { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; font-size: var(--fs-sm); }
  .cb-chip { display: inline-flex; align-items: center; gap: 4px; padding: 1px 4px 1px 8px; border-radius: 999px; border: 1px solid color-mix(in srgb, var(--teal) 50%, transparent); color: var(--teal-text); }
  .cb-chip button, .linklike { background: none; border: none; padding: 0 2px; color: var(--sapphire-text); cursor: pointer; font-size: var(--fs-sm); }
  .danger { color: var(--danger, #e66); }
</style>
