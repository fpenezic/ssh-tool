<script lang="ts">
  import { vaultHints, bitwardenPrefill } from "./vaultHints.svelte";
  import { onMount } from "svelte";
  import { credentials } from "./stores.svelte";
  import PasswordInput from "./PasswordInput.svelte";
  import SearchableSelect from "./SearchableSelect.svelte";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import { toast } from "./toast.svelte.ts";
  import { errMsg } from "./connectErrors";
  import { api, type BitwardenServerInfo, type CredentialRef, type NetworkProfileInfo } from "./api";

  let servers = $state<BitwardenServerInfo[]>([]);
  let creds = $state<CredentialRef[]>([]);
  // Only WireGuard profiles expose an in-process dialer for this HTTP path;
  // Netbird / Tailscale are sidecar-SOCKS only and not offered here.
  let wgProfiles = $state<NetworkProfileInfo[]>([]);
  let loading = $state(true);
  let syncing = $state<Record<string, boolean>>({});

  // editing === null means the form is closed; "" means a new server.
  let editing = $state<string | null>(null);
  let form = $state({
    name: "",
    serverURL: "",
    apiKeyCredID: "",
    networkProfileID: "",
    master: "",
  });
  let saving = $state(false);

  // Inline "create API key" mini-form state.
  let showApiForm = $state(false);
  let apiForm = $state({ name: "", clientID: "", clientSecret: "" });
  let creatingApi = $state(false);

  // API-key options: api_token credentials (Bitwarden client_id/secret is stored
  // as an api_token - token_id = client_id, vault secret = client_secret).
  let apiKeyOptions = $derived(
    creds
      .filter((c) => c.kind === "api_token")
      .map((c) => ({ value: c.id, label: c.name })),
  );

  async function load() {
    loading = true;
    // A registration added or removed changes which credentials can be
    // read here (list badge, issues panel).
    void credentials.refreshStoreIssues();
    try {
      const [srvs, cs, profs] = await Promise.all([
        api.bitwardenList(),
        api.credentialsList(),
        api.networkProfilesList().catch(() => [] as NetworkProfileInfo[]),
      ]);
      servers = srvs;
      creds = cs;
      wgProfiles = (profs ?? []).filter((p) => p.kind === "wireguard");
    } catch (e) {
      toast.err("Load Bitwarden servers: " + errMsg(e));
    } finally {
      loading = false;
    }
  }
  onMount(async () => {
    await load();
    // Opened from a catalog's "Add this server": the add form, filled in.
    if (bitwardenPrefill.url) {
      openNew();
      form.serverURL = bitwardenPrefill.url;
      form.name = bitwardenPrefill.name;
      bitwardenPrefill.url = "";
      bitwardenPrefill.name = "";
    }
  });
  const hints = $derived(vaultHints("bitwarden", servers.map((s) => s.server_url)));
  function addHint(h: { url: string; catalog: string }) {
    openNew();
    form.serverURL = h.url;
    form.name = h.catalog + " vault";
  }

  function openNew() {
    editing = "";
    form = { name: "", serverURL: "", apiKeyCredID: "", networkProfileID: "", master: "" };
    showApiForm = false;
  }

  function openEdit(s: BitwardenServerInfo) {
    editing = s.id;
    form = {
      name: s.name,
      serverURL: s.server_url,
      apiKeyCredID: s.api_key_ref,
      networkProfileID: s.network_profile_id,
      master: "",
    };
    showApiForm = false;
  }

  function cancel() {
    editing = null;
  }

  async function createApiKey() {
    if (!apiForm.name.trim() || !apiForm.clientID.trim() || !apiForm.clientSecret.trim()) {
      toast.err("Name, client id and client secret are all required");
      return;
    }
    creatingApi = true;
    try {
      const res = await api.credentialsCreate({
        kind: "api_token",
        name: apiForm.name.trim(),
        api_token_id: apiForm.clientID.trim(),
        api_token_secret: apiForm.clientSecret,
      });
      creds = await api.credentialsList();
      if (res.credential) form.apiKeyCredID = res.credential.id;
      showApiForm = false;
      apiForm = { name: "", clientID: "", clientSecret: "" };
      toast.ok("API key credential created");
    } catch (e) {
      toast.err("Create API key: " + errMsg(e));
    } finally {
      creatingApi = false;
    }
  }

  async function save() {
    if (!form.name.trim()) {
      toast.err("Name is required");
      return;
    }
    if (!form.serverURL.trim()) {
      toast.err("Server URL is required");
      return;
    }
    if (!form.apiKeyCredID) {
      toast.err("Pick or create an API key credential");
      return;
    }
    saving = true;
    try {
      await api.bitwardenSave({
        id: editing || undefined,
        name: form.name.trim(),
        server_url: form.serverURL.trim(),
        api_key_cred_id: form.apiKeyCredID,
        network_profile_id: form.networkProfileID,
        master: form.master,
        // On create, seal the master only if one was typed. On edit, a
        // non-empty field means "replace it"; blank means "keep the current".
        set_master: form.master !== "",
      });
      toast.ok(editing ? "Bitwarden server updated" : "Bitwarden server added");
      editing = null;
      await load();
    } catch (e) {
      toast.err("Save: " + errMsg(e));
    } finally {
      saving = false;
    }
  }

  async function del(s: BitwardenServerInfo) {
    const ok = await showConfirm({
      title: "Remove Bitwarden server",
      message: `Remove "${s.name}"? Credentials referencing it will stop resolving. Nothing on the server is touched.`,
      okLabel: "Remove",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.bitwardenDelete(s.id);
      toast.ok("Removed");
      await load();
    } catch (e) {
      toast.err("Remove: " + errMsg(e));
    }
  }

  async function sync(s: BitwardenServerInfo) {
    syncing = { ...syncing, [s.id]: true };
    try {
      const fresh = await api.bitwardenSync(s.id);
      toast.ok(fresh === "stale"
        ? "Server unreachable - using the cached copy"
        : fresh === "unsaved"
          ? "Synced, but the offline copy could not be saved on this machine"
          : "Synced from the server");
      await load();
    } catch (e) {
      toast.err("Sync: " + errMsg(e));
    } finally {
      syncing = { ...syncing, [s.id]: false };
    }
  }

  function syncedLabel(s: BitwardenServerInfo): string {
    if (!s.last_synced_at) return "never synced";
    const d = new Date(s.last_synced_at * 1000);
    return "synced " + d.toLocaleString();
  }
</script>

<h2>Bitwarden / Vaultwarden servers</h2>
<p class="hint">
  Read secrets straight out of a Vaultwarden or Bitwarden server at connect
  time, organizations and collections included. The server stays the source of
  truth - ssh-tool never writes to it. Sign-in uses an API key
  (Settings - Security - Keys on the server); the master password is sealed in
  this app's vault and used only to decrypt the fetched vault. Items are fetched
  fresh on unlock and when a cached copy is older than a few minutes; use Sync to
  force a pull.
</p>

{#if loading}
  <p class="hint">Loading…</p>
{:else}
  {#if servers.length === 0}
    <p class="hint">No Bitwarden servers registered yet.</p>
  {:else}
    <div class="bw-list">
      {#each servers as s (s.id)}
        <div class="bw-row">
          <div class="bw-meta">
            <span class="bw-name">{s.name}</span>
            <span class="bw-url">{s.server_url}</span>
            <span class="bw-synced">{syncedLabel(s)}</span>
          </div>
          <div class="bw-actions">
            <button onclick={() => sync(s)} disabled={syncing[s.id]}>
              {syncing[s.id] ? "Syncing…" : "Sync"}
            </button>
            <button onclick={() => openEdit(s)}>Edit</button>
            <button class="danger" onclick={() => del(s)}>Remove</button>
          </div>
        </div>
      {/each}
    </div>
  {/if}

  {#if editing === null}
    {#each hints as h (h.url)}
      <p class="hint bw-hint">
        {h.catalog} names your team's server <code>{h.url}</code>.
        <button class="linklike" onclick={() => addHint(h)}>Add this server</button>
        (you sign in with your own account).
      </p>
    {/each}
    <button class="primary" onclick={openNew}>Add server</button>
  {/if}
{/if}

{#if editing !== null}
  <div class="bw-form">
    <h3>{editing === "" ? "Add Bitwarden server" : "Edit Bitwarden server"}</h3>

    <label>Name
      <input bind:value={form.name} placeholder="e.g. Company Vaultwarden" />
    </label>

    <label>Server URL
      <input bind:value={form.serverURL} placeholder="https://vault.example.com" />
    </label>

    <label>API key
      <div class="api-picker">
        <SearchableSelect
          bind:value={form.apiKeyCredID}
          options={apiKeyOptions}
          placeholder="Pick an API key credential…"
        />
        <button type="button" onclick={() => (showApiForm = !showApiForm)}>
          {showApiForm ? "Cancel" : "Create"}
        </button>
      </div>
    </label>

    {#if showApiForm}
      <div class="api-form">
        <label>Credential name
          <input bind:value={apiForm.name} placeholder="e.g. VW API key" />
        </label>
        <label>Client ID
          <input bind:value={apiForm.clientID} autocomplete="off"
            placeholder="user.xxxxxxxx-xxxx-..." />
        </label>
        <label>Client secret
          <PasswordInput bind:value={apiForm.clientSecret} placeholder="" />
        </label>
        <button class="primary" onclick={createApiKey} disabled={creatingApi}>
          {creatingApi ? "Creating…" : "Create API key"}
        </button>
      </div>
    {/if}

    {#if wgProfiles.length > 0}
      <label>Network profile <span class="hint-inline">(optional)</span>
        <select bind:value={form.networkProfileID}>
          <option value="">Direct - no tunnel</option>
          {#each wgProfiles as p (p.id)}
            <option value={p.id}>{p.name}</option>
          {/each}
        </select>
      </label>
      <p class="hint sub">
        Route sync traffic through a WireGuard profile when the server is only
        reachable over the tunnel. Netbird / Tailscale are not offered here.
      </p>
    {/if}

    <label>Master password {#if editing}<span class="hint-inline">(leave blank to keep)</span>{/if}
      <PasswordInput bind:value={form.master} placeholder="Bitwarden master password" />
    </label>
    <p class="hint sub">
      The master password is write-only: it is sealed in the vault and never
      shown again. It never leaves this machine.
    </p>

    <div class="bw-form-actions">
      <button class="primary" onclick={save} disabled={saving}>
        {saving ? "Saving…" : "Save"}
      </button>
      <button onclick={cancel} disabled={saving}>Cancel</button>
    </div>
  </div>
{/if}

<style>
  .bw-list { display: flex; flex-direction: column; gap: 6px; margin: 8px 0; }
  .bw-row {
    display: flex; align-items: center; justify-content: space-between;
    padding: 8px 10px; border: 1px solid var(--border, #333);
    border-radius: var(--r-md); gap: 12px;
  }
  .bw-meta { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
  .bw-name { font-weight: 600; }
  .bw-url { font-size: var(--fs-sm); opacity: 0.7; overflow: hidden; text-overflow: ellipsis; }
  .bw-synced { font-size: var(--fs-sm); opacity: 0.7; }
  .bw-actions { display: flex; gap: 6px; flex-shrink: 0; }
  .bw-form {
    margin-top: 12px; padding: 12px; border: 1px solid var(--border, #333);
    border-radius: var(--r-md); display: flex; flex-direction: column; gap: 10px;
    max-width: 520px;
  }
  .bw-form label { display: flex; flex-direction: column; gap: 4px; font-size: var(--fs-sm); }
  .bw-form input, .bw-form :global(select) { width: 100%; box-sizing: border-box; }
  .api-picker { display: flex; gap: 6px; align-items: stretch; }
  .api-picker :global(.search-select) { flex: 1; min-width: 0; }
  .api-picker button { flex-shrink: 0; white-space: nowrap; }
  .api-form {
    padding: 10px; border: 1px dashed var(--border, #444); border-radius: var(--r-md);
    display: flex; flex-direction: column; gap: 8px;
  }
  .bw-form-actions { display: flex; gap: 8px; margin-top: 4px; }
  .hint-inline { font-weight: 400; opacity: 0.6; font-size: var(--fs-sm); }
  .hint.sub { margin: 0; font-size: var(--fs-sm); }
  .danger { color: var(--danger, #e66); }
  .bw-hint code { font-size: var(--fs-sm); }
  .linklike { background: none; border: none; padding: 0; color: var(--sapphire-text); cursor: pointer; font-size: inherit; text-decoration: underline; }
</style>
