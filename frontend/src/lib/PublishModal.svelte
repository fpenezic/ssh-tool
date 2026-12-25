<script lang="ts">
  // Publish a local folder to a catalog. Opened only from the folder's
  // context menu; nothing is sent until the user clicks Publish. The
  // preview is built by the backend (CatalogPublishPreview) from the
  // choices here and rebuilt whenever one changes: target, a bastion's
  // include / slot choice, a new slot's name.
  import { api, type CatalogPublishInput, type CatalogPublishTargets, type PublishPlan, type CatalogPublishResult, type SeenApp, type CatalogPublishProblem } from "./api";
  import { catalogs } from "./catalog.svelte";
  import { tree } from "./stores.svelte";
  import { toast } from "./toast.svelte.ts";
  import { errMsg } from "./connectErrors";
  import { clickOutside } from "./clickOutside";
  import { EventsOn } from "./wailsRuntime";
  import CatalogAccessHelp from "./CatalogAccessHelp.svelte";
  import { isOnTop } from "./onTop";
  import FolderTreePicker from "./FolderTreePicker.svelte";
  import { onDestroy } from "svelte";
  import Icon from "./Icon.svelte";
  import { IconX, IconFolder, IconHost, IconTunnel, IconKey, IconVpn, IconBastion, IconAlertTriangle, IconLock, IconUsers } from "./iconMap";

  // connId: publish one connection (straight into the target folder)
  // instead of the folder folderId.
  interface Props { folderId: string; folderName: string; connId?: string; onClose: () => void; presetTarget?: string; presetCatalog?: string }
  let { folderId, folderName, connId = "", onClose, presetTarget = "", presetCatalog = "" }: Props = $props();

  // Catalogs this machine can publish to: signed in, vault open.
  const usable = $derived(catalogs.list.filter((c) => !["no_login", "signed_out", "locked", "signing_in"].includes(c.state)));
  let catalogId = $state("");
  let targets = $state<CatalogPublishTargets | null>(null);
  let targetUUID = $state<string | null>(null);
  // The last target per catalog, on this machine (a convenience only).
  const targetKey = () => "publish_target_" + catalogId;
  // null: nothing remembered; "" is the top level (a new space).
  function lastTarget(): string | null {
    try { return localStorage.getItem(targetKey()); } catch { return null; }
  }
  function rememberTarget(v: string) {
    try { localStorage.setItem(targetKey(), v); } catch { /* storage off */ }
  }
  // Outside bastions not to send (each is sent as a bastion record in
  // the folder by default).
  let jumpSkip = $state<Record<string, boolean>>({});
  let slotNames = $state<Record<string, string>>({});
  // "What to send": ticked means sent. What is not sent stays in your own
  // local layer, so your tree looks the same after publishing.
  const sendCategories: { id: string; label: string; hint?: string }[] = [
    { id: "username", label: "User names", hint: "the login set on folders and connections; untick and colleagues log in as themselves (their own under My settings, or asked at connect). A bastion's user in a jump chain still goes" },
    { id: "notes", label: "Notes" },
    { id: "tags", label: "Tags" },
    { id: "icons", label: "Icons", hint: "built-in icons and uploaded images (PNG, JPEG, WebP)" },
    { id: "forwards", label: "Port forwards" },
    { id: "bookmarks", label: "Forward bookmarks", hint: "the browser bookmarks on your forwards, shared with everyone (catalog servers from protocol revision 6). Off by default: a URL can carry something private; they are listed for review below" },
    { id: "database", label: "Database settings", hint: "listed databases and their logins" },
    { id: "kafka", label: "Kafka settings", hint: "including the Kafka login" },
    { id: "vnc", label: "VNC settings" },
    { id: "startup", label: "Initial command and environment variables", hint: "connections that rely on it may not work for others" },
    { id: "become", label: "Become user", hint: "the user sudo / su switches to after login; the password it needs goes as a placeholder each colleague fills" },
    { id: "terminal", label: "Terminal and behaviour", hint: "colour tag, terminal type, keepalive, auto-reconnect, verbose, liveness probe" },
    { id: "shared_creds", label: "Vaultwarden / Bitwarden items and opkssh, as placeholders", hint: "each colleague with access to the same item uses it; untick for private items (or untick one credential under Placeholders). Credentials from your own vault and network (VPN) profiles are never sent: colleagues set their own under My settings" },
  ];
  // Not a settings category: the credential choice handled on its own.
  const credChoice = new Set(["shared_creds"]);
  // Everything starts ticked except forward bookmarks: those go only when
  // the user chooses to share them.
  let send = $state<Record<string, boolean>>(Object.fromEntries(sendCategories.map((c) => [c.id, c.id !== "bookmarks"])));
  const unsent = $derived(sendCategories.filter((c) => !credChoice.has(c.id) && !send[c.id]).map((c) => c.id));
  // Credentials (local ids) the user chose not to send.
  let skipCreds = $state<Record<string, boolean>>({});
  // Usernames: true stays here, false goes, no entry = not decided yet. The
  // preview decides for one that looks like the publisher's own (left out),
  // the checkbox for the rest.
  let skipUsers = $state<Record<string, boolean>>({});
  let plan = $state<PublishPlan | null>(null);
  let planErr = $state("");
  let oldApps = $state<SeenApp[]>([]);
  let reviewed = $state(false);
  let busy = $state(false);
  let result = $state<CatalogPublishResult | null>(null);

  $effect(() => {
    if (!catalogId && usable.length > 0) catalogId = usable.some((c) => c.id === presetCatalog) ? presetCatalog : usable[0].id;
  });
  api.catalogPublishOldApps().then((l) => (oldApps = l ?? [])).catch(() => {});

  // Targets per catalog.
  $effect(() => {
    const id = catalogId;
    if (!id) return;
    targets = null;
    targetUUID = null;
    api.catalogPublishTargets(id).then((t) => {
      if (id !== catalogId) return;
      targets = t;
      // Preset (a drop) first, then the last one used here, then the top
      // level where allowed. Never just the first folder by name: that is
      // some customer's folder, easy to publish into by mistake. A single
      // connection cannot be a space of its own.
      const last = lastTarget();
      const top = t.can_create_space && !connId;
      targetUUID = presetTarget && t.targets.some((x) => x.uuid === presetTarget) ? presetTarget
        : last !== null && (last === "" ? top : t.targets.some((x) => x.uuid === last)) ? last
        : top ? ""
        : t.targets.length === 1 ? t.targets[0].uuid : null;
    }).catch((e) => (planErr = errMsg(e)));
  });

  // Catalog-level slots: new slots go to the whole catalog by default when
  // publishing a new space (every space can then use them); a slot of
  // another space bound to the same thing is moved there unless unticked.
  let slotsAtCatalogPick = $state<boolean | null>(null);
  const slotsAtCatalog = $derived(slotsAtCatalogPick ?? targetUUID === "");
  let noSlotMove = $state<Record<string, boolean>>({});

  const input = $derived<CatalogPublishInput>({
    catalog_id: catalogId,
    folder_id: folderId,
    conn_id: connId || undefined,
    target_uuid: targetUUID ?? "",
    slot_names: { ...slotNames },
    unsent,
    skip_users: Object.keys(skipUsers).filter((k) => skipUsers[k]),
    no_shared_creds: !send.shared_creds,
    skip_creds: Object.keys(skipCreds).filter((k) => skipCreds[k]),
    jump_skip: Object.keys(jumpSkip).filter((k) => jumpSkip[k]),
    slots_at_catalog: slotsAtCatalog,
    no_slot_move: Object.keys(noSlotMove).filter((k) => noSlotMove[k]),
  });

  // Preview, rebuilt on every change (debounced: slot names are typed).
  let seq = 0;
  // Bumped to rebuild the preview after the folder changed under it.
  let previewNonce = $state(0);
  $effect(() => {
    const inp = input;
    void previewNonce;
    if (!inp.catalog_id || targetUUID === null) return;
    const mine = ++seq;
    const t = setTimeout(() => {
      api.catalogPublishPreview(inp).then((p) => {
        if (mine !== seq) return;
        // Your own login is left out unless you tick it. The changed choice
        // asks for a new preview; this one, which would send it, is dropped.
        const own = (p.users ?? []).filter((u) => u.own && !Object.hasOwn(skipUsers, u.name));
        if (own.length > 0) {
          skipUsers = { ...skipUsers, ...Object.fromEntries(own.map((u) => [u.name, true])) };
          return;
        }
        // New text to review: a review of the old plan does not cover it.
        if (plan && p.review_hash !== plan.review_hash) reviewed = false;
        plan = p;
        planErr = "";
      }).catch((e) => {
        if (mine === seq) planErr = errMsg(e);
      });
    }, 250);
    return () => clearTimeout(t);
  });

  const targetPath = $derived(targetUUID === "" ? "a new space" : (targets?.targets.find((t) => t.uuid === targetUUID)?.path ?? ""));
  const catName = $derived(catalogs.byId(catalogId)?.name ?? "the catalog");
  const freeByRecord = $derived.by(() => {
    const groups = new Map<string, { name: string; kind: string; items: PublishPlan["free_text"] }>();
    for (const f of plan?.free_text ?? []) {
      const k = f.kind + "/" + f.uuid;
      if (!groups.has(k)) groups.set(k, { name: f.name, kind: f.kind, items: [] });
      groups.get(k)!.items.push(f);
    }
    return [...groups.values()];
  });
  const counts = $derived.by(() => {
    const c = { folders: 0, connections: 0, forwards: 0 };
    for (const r of plan?.records ?? []) c[r.kind]++;
    return c;
  });
  const problemsByLocal = $derived.by(() => {
    const m = new Map<string, CatalogPublishProblem[]>();
    for (const p of result?.problems ?? []) {
      const k = p.local_id || p.name;
      m.set(k, [...(m.get(k) ?? []), p]);
    }
    return m;
  });
  const refusals = $derived(result?.refusals?.length ? result.refusals : (plan?.refusals ?? []));
  const needsReview = $derived((plan?.free_text.length ?? 0) > 0 && !reviewed);
  const canPublish = $derived(!!plan && !busy && refusals.length === 0 && !needsReview && targetUUID !== null && !result?.unknown);

  // The plan lists folders first, then connections; shown indented, a
  // connection would sit under whichever folder was listed last. Ordered
  // by path, each row follows its parent.
  function treeOrder<T extends { path: string }>(rs: T[]): T[] {
    const cmp = (a: string, b: string) => {
      const x = a.split("/"), y = b.split("/");
      for (let i = 0; i < Math.min(x.length, y.length); i++) {
        const c = x[i].localeCompare(y[i]);
        if (c !== 0) return c;
      }
      return x.length - y.length;
    };
    return [...rs].sort((a, b) => cmp(a.path, b.path));
  }
  function depth(path: string) {
    return Math.max(0, path.split("/").length - 1);
  }
  function daysAgo(ts: number) {
    const d = Math.floor((Date.now() / 1000 - ts) / 86400);
    return d <= 0 ? "today" : d === 1 ? "1 day ago" : `${d} days ago`;
  }
  const fieldNames: Record<string, string> = {
    notes: "Notes", tags: "Tags", initial_command: "Initial command", env_vars: "Environment variables",
    ssh_options: "SSH options", kafka_bootstrap: "Kafka bootstrap", db_addr: "Database address", db_name: "Database name",
    db_label: "Database label", description: "Description", remote_host: "Remote host", "jump_host.hostname": "Jump host",
    name: "Placeholder name", username: "Username", auth_ref: "Credential", jump_host: "Jump host", network_profile_id: "Network",
  };
  const fieldName = (f: string) => fieldNames[f] ?? (f.startsWith("db_targets.") ? "Database target" : f);

  // Icon upload progress while Publish runs (catalog_publish_progress).
  let imgProgress = $state<{ done: number; total: number } | null>(null);
  const offProgress = EventsOn("catalog_publish_progress", (e: any) => {
    if (busy && String(e?.catalog_id ?? "") === catalogId) imgProgress = { done: Number(e?.images_done ?? 0), total: Number(e?.images_total ?? 0) };
  });
  onDestroy(() => { if (typeof offProgress === "function") offProgress(); });
  const imagesSent = $derived((plan?.images ?? []).filter((i) => !i.kept));
  const imagesKept = $derived((plan?.images ?? []).filter((i) => i.kept));

  async function publish() {
    if (!canPublish) return;
    busy = true;
    result = null;
    imgProgress = null;
    try {
      const r = await api.catalogPublish({ ...input, review_hash: plan?.review_hash ?? "" });
      if (r.stale) {
        // Changed since the review: show the new plan and ask again.
        reviewed = false;
        previewNonce++;
      }
      result = r;
      if (r.published) {
        toast.ok(`${folderName} published to ${catName}${r.message && r.message !== "published" ? " - " + r.message : ""}`, 8000);
        const later = (r.images ?? []).filter((i) => i.later).length;
        const refused = (r.images ?? []).filter((i) => i.kept && !i.later && !(plan?.images ?? []).some((p) => p.sha256 === i.sha256 && p.kept));
        if (later > 0) toast.info(`${later} icon image${later === 1 ? "" : "s"} wait for the catalog's upload limit and follow in the background (status bar)`, 10000);
        for (const i of refused) toast.info(`Icon of ${i.records.join(", ")} stays yours only: ${i.reason}`, 10000);
        await tree.load();
        onClose();
      }
    } catch (e) {
      result = { published: false, unknown: false, message: errMsg(e) };
    } finally {
      busy = false;
    }
  }
  let modalEl = $state<HTMLElement>();
</script>

<!-- On the window: a click on the dialog's text leaves the focus outside it,
     where its own key handler hears nothing. An open folder picker keeps its
     Escape to itself, and so does a dialog above this one. -->
<svelte:window onkeydowncapture={(e) => { if (e.key === "Escape" && !e.defaultPrevented && !busy && isOnTop(modalEl) && !modalEl?.querySelector("[data-owns-escape]")) { e.preventDefault(); e.stopPropagation(); onClose(); } }} />

<div class="overlay" role="presentation">
  <div class="modal" role="dialog" aria-modal="true" tabindex="-1" bind:this={modalEl}
    use:clickOutside={{ onOutside: () => { if (!busy) onClose(); } }}>
    <header>
      <h2><IconUsers size={15} /> Publish "{folderName}" to a catalog</h2>
      <button class="close" onclick={onClose} title="Close (Esc)" disabled={busy}><IconX size={14} /></button>
    </header>

    {#if usable.length === 0}
      <p class="hint">{catalogs.list.length === 0
        ? "Publishing puts this folder into a catalog: a connection tree your team shares, without anyone's passwords. This app is not connected to one yet."
        : "Sign in to a catalog first."}</p>
      <div class="row"><button class="primary" onclick={() => { onClose(); catalogs.open(); }}>{catalogs.list.length === 0 ? "Add a catalog..." : "Open Settings - Catalogs"}</button></div>
    {:else}
      <div class="row">
        {#if usable.length > 1}
          <label>Catalog
            <select bind:value={catalogId}>
              {#each usable as c (c.id)}<option value={c.id}>{c.name}</option>{/each}
            </select>
          </label>
        {/if}
        <label>Into
          {#if targets && (targets.targets.length > 0 || targets.can_create_space)}
            <FolderTreePicker items={targets.targets.map((t) => ({ value: t.uuid, path: t.path }))} value={targetUUID}
              extra={targets.can_create_space && !connId ? { value: "", path: "New space (top level)" } : null}
              onChange={(v) => { targetUUID = v; rememberTarget(v); }} disabled={busy} />
          {:else if targets}
            <span class="warn-text">You cannot add to any folder of {catName}. Ask {catalogs.byId(catalogId)?.access_help ? "for Write access to one" : "its administrator for Write access to one"}.</span>
            <CatalogAccessHelp text={catalogs.byId(catalogId)?.access_help ?? ""} />
          {:else}
            <span class="dim">loading...</span>
          {/if}
        </label>
      </div>

      <div class="notes">
        {#if connId}
          <p><IconFolder size={12} /> "{folderName}" moves into {targetPath || "the catalog"} in your tree, with its port forwards. What it takes from its folders now (user, port, jump host, ...) goes onto it, so it connects the same way; it becomes a catalog record that everyone with access to that folder sees.</p>
        {:else}
          <p><IconFolder size={12} /> "{folderName}" moves into {targetPath || "the catalog"} in your tree. Same connections and settings, same behaviour; they become catalog records that everyone with access to that folder sees.</p>
        {/if}
        <p><IconLock size={12} /> Stored passwords, keys and tokens are never sent. Colleagues use their own: Connect asks each of them, and a placeholder below is where they pick theirs.</p>
        {#if oldApps.length > 0}
          {#each oldApps as o (o.device)}
            <p class="warn-text"><IconAlertTriangle size={12} /> {o.device} ran ssh-tool {o.version}, last seen {daysAgo(o.last_seen)} - it will stop showing this folder until it is updated.</p>
          {/each}
        {:else}
          <p class="dim">Machines on your sync profile that still run ssh-tool 1.2 or older stop showing this folder until they are updated.</p>
        {/if}
      </div>

      {#if planErr}<div class="err">{planErr}</div>{/if}

      {#if refusals.length > 0}
        <section class="box refuse">
          <h3><IconAlertTriangle size={13} /> Cannot publish yet</h3>
          <p class="dim">Move these out of the folder, or fix them, then try again.</p>
          <ul>{#each refusals as r, ri (ri)}<li><strong>{r.name}</strong>: {r.reason}</li>{/each}</ul>
        </section>
      {/if}

      {#if result && !result.published}
        <section class="box" class:refuse={!result.unknown} class:unknown={result.unknown}>
          <h3><IconAlertTriangle size={13} /> {result.unknown ? "Outcome unknown" : "Not published"}</h3>
          <p>{result.message}</p>
          {#if result.unknown}<p class="dim">Your folder stays as it is. The next sync shows whether the publish arrived and finishes it, or that it did not.</p>{/if}
        </section>
      {/if}

      {#if plan}
        <div class="scroll">
          <section>
            <h3>What goes <span class="dim">{counts.folders} folder{counts.folders === 1 ? "" : "s"}, {counts.connections} connection{counts.connections === 1 ? "" : "s"}, {counts.forwards} forward{counts.forwards === 1 ? "" : "s"}</span></h3>
            <ul class="tree">
              {#each treeOrder(plan.records) as r (r.uuid)}
                {@const probs = problemsByLocal.get(r.local_id || r.name) ?? []}
                <li style="padding-left: {depth(r.path) * 14}px" class:bad={probs.length > 0}>
                  {#if r.kind === "folders"}<IconFolder size={12} />{:else if r.kind === "connections"}<IconHost size={12} />{:else}<IconTunnel size={12} />{/if}
                  {r.name}
                  {#if r.copy_of}<span class="tag">copy of your bastion</span>{/if}
                  {#each probs as p, pi (pi)}<span class="prob">{p.field ? fieldName(p.field) + ": " : ""}{p.message}</span>{/each}
                </li>
              {/each}
            </ul>
            {#each (result?.problems ?? []).filter((p) => !p.local_id && !plan?.records.some((r) => r.name === p.name)) as p, pi (pi)}
              <p class="prob">{p.name}: {p.field ? fieldName(p.field) + " - " : ""}{p.message}</p>
            {/each}
          </section>

          <section>
            <h3>What to send <span class="dim">ticked goes to the catalog; the rest stays yours only, your tree does not change</span></h3>
            <p class="dim always">Always sent: names, addresses, protocol, port, SSH options, tunnel settings, "sensitive" and fixed jump hosts (as placeholders or a copy, below).</p>
            <div class="send">
              {#each sendCategories as c (c.id)}
                <label class="send-item">
                  <input type="checkbox" checked={send[c.id]} disabled={busy}
                    onchange={(e) => { send = { ...send, [c.id]: (e.currentTarget as HTMLInputElement).checked }; reviewed = false; }} />
                  <span>{c.label}{#if c.hint}<span class="dim send-hint">{c.hint}</span>{/if}</span>
                </label>
                {#if c.id === "username" && send.username && (plan.users ?? []).length > 0}
                  <div class="users">
                    <p class="users-sum">{plan.users!.some((u) => skipUsers[u.name] !== true) ? `Colleagues see and sign in as: ${plan.users!.filter((u) => skipUsers[u.name] !== true).map((u) => u.name).join(", ")}.` : "No user name is sent from here: colleagues use the one of the catalog folder, or their own."}{plan.users!.some((u) => skipUsers[u.name] === true) ? ` Not sent: ${plan.users!.filter((u) => skipUsers[u.name] === true).map((u) => u.name).join(", ")}.` : ""}</p>
                    {#each plan.users ?? [] as u (u.name)}
                      <label class="send-item">
                        <input type="checkbox" checked={skipUsers[u.name] !== true} disabled={busy}
                          onchange={(e) => { skipUsers = { ...skipUsers, [u.name]: !(e.currentTarget as HTMLInputElement).checked }; reviewed = false; }} />
                        <span><code>{u.name}</code> <span class="dim">on {u.records} {u.records === 1 ? "record" : "records"}</span>
                          {#if u.own && skipUsers[u.name] !== true}<span class="warn-text own-user"><IconAlertTriangle size={12} /> Looks like your own login: colleagues would be asked for the password of {u.name}. Untick it and they sign in as themselves (or as the user of a folder above, if one is sent).</span>
                          {:else if u.own}<span class="dim own-user">Looks like your own login, so it is not sent: colleagues sign in as themselves (or as the user of a folder above, if one is sent). Tick it to send it.</span>{/if}</span>
                      </label>
                    {/each}
                  </div>
                {/if}
              {/each}
            </div>
          </section>

          {#if plan.slots.length > 0}
            <section>
              <h3>Placeholders <span class="dim">spots each colleague fills with something of their own, once (a login, a bastion); yours are filled with what you use today</span></h3>
              {#if plan.catalog_slots && (plan.slots.some((x) => x.new) || slotsAtCatalogPick !== null)}
                <label class="dim slot-opt" title="A placeholder for all spaces can be used by every space; colleagues bind it once. Only admins can make or change one.">
                  <input type="checkbox" checked={slotsAtCatalog} disabled={busy} onchange={(e) => (slotsAtCatalogPick = (e.currentTarget as HTMLInputElement).checked)} /> New placeholders for all spaces, not only this space
                </label>
              {/if}
              {#each plan.slots as s (s.key)}
                <div class="slot" class:reused={!s.new}>
                  {#if s.type === "cred"}<IconKey size={13} />{:else if s.type === "net"}<IconVpn size={13} />{:else}<IconBastion size={13} />{/if}
                  {#if s.new}
                    <input class="slot-name" value={slotNames[s.key] ?? s.name} oninput={(e) => (slotNames = { ...slotNames, [s.key]: (e.currentTarget as HTMLInputElement).value })} title="The name colleagues see. Do not put customer details or secrets here." />
                    <span class="tag">new{s.catalog_level ? ", all spaces" : ""}</span>
                  {:else}
                    <strong>{s.name}</strong>
                    <span class="tag reused-tag">{s.move_to_catalog ? `moves from ${s.reused_from} to all spaces` : `reused from ${s.reused_from || "the catalog"}`}</span>
                  {/if}
                  {#if s.move_to_catalog || noSlotMove[s.key]}
                    <label class="dim" title="The placeholder already exists in another space and is bound to the same thing here. Moving it to all spaces lets this space use it too; everyone who bound it keeps their binding.">
                      <input type="checkbox" checked={!noSlotMove[s.key]} disabled={busy} onchange={(e) => (noSlotMove = { ...noSlotMove, [s.key]: !(e.currentTarget as HTMLInputElement).checked })} /> reuse
                    </label>
                  {/if}
                  {#if s.kind === "external"}<span class="tag">{s.backend} item</span>{/if}
                  {#if s.type === "cred"}
                    <label class="dim" title="Untick to keep this credential yours only: colleagues get these connections without it">
                      <input type="checkbox" checked disabled={busy} onchange={() => (skipCreds = { ...skipCreds, [s.bind_target]: true })} /> send
                    </label>
                  {/if}
                  <span class="dim">yours: {s.bind_name} - used by {s.used_by}</span>
                  {#if !s.new}<p class="reused-note">Already in the catalog: whoever has bound it there reaches these connections with it too.</p>{/if}
                </div>
              {/each}
            </section>
          {/if}

          {#if (plan.target_inherits ?? []).length > 0}
            <section>
              <h3><IconAlertTriangle size={13} /> Inherited from {targetPath}</h3>
              <p class="dim">Your folder does not set these, the target does: after publishing, your connections use them too. Set them on your folder first to keep your own.</p>
              {#each plan.target_inherits as t, i (i)}<div class="ft-item"><span>{t}</span></div>{/each}
            </section>
          {/if}

          {#if (plan.kept_local ?? []).length > 0}
            <section>
              <details>
                <summary><strong>Stays yours only</strong> <span class="dim">{plan.kept_local.length} reference{plan.kept_local.length === 1 ? "" : "s"} not sent: colleagues get these records without them</span></summary>
                {#each plan.kept_local as k, i (i)}
                  <div class="ft-item"><span class="ft-field">{k.name}</span> <span>{k.field}</span> <span class="dim">{k.reason}</span>
                    {#if k.cred}<button class="linklike" disabled={busy} onclick={() => (skipCreds = { ...skipCreds, [k.cred!]: false })}>send it</button>{/if}</div>
                {/each}
              </details>
            </section>
          {/if}

          {#if (plan.images ?? []).length > 0}
            <section>
              <h3>Icon images <span class="dim">{imagesSent.length} sent{imagesKept.length ? `, ${imagesKept.length} stay${imagesKept.length === 1 ? "s" : ""} yours only` : ""}</span></h3>
              {#each plan.images as im (im.sha256)}
                <div class="slot" class:reused={im.kept}>
                  <Icon imageId={im.image_id} size={16}><IconFolder size={13} /></Icon>
                  <span>{im.records.slice(0, 3).join(", ")}{im.records.length > 3 ? ` +${im.records.length - 3}` : ""}</span>
                  {#if im.kept}<span class="tag reused-tag">stays local</span> <span class="dim">{im.reason}</span>{:else}<span class="tag">sent</span>{/if}
                </div>
              {/each}
              {#if busy && imgProgress && imgProgress.total > 0 && imgProgress.done < imgProgress.total}
                <p class="dim">Uploading icon images: {imgProgress.done} of {imgProgress.total}. Waits at most a minute for the catalog's upload limit; the rest follows in the background.</p>
              {/if}
            </section>
          {/if}

          {#if plan.outside_jumps.length > 0}
            <section>
              <h3>Jump hosts outside the folder</h3>
              {#each plan.outside_jumps as j (j.connection_id)}
                {#if j.dynamic}
                <div class="jump">
                  <div><IconBastion size={13} /> <strong>{j.name}</strong> <span class="tag">inventory host</span> <span class="dim">used by {j.used_by.join(", ")}</span></div>
                  <label><input type="radio" name={"j-" + j.connection_id} checked={!jumpSkip[j.connection_id]} onchange={() => (jumpSkip = { ...jumpSkip, [j.connection_id]: false })} /> Send it as a bastion in the folder, made from its address, port and user now; you keep jumping through your inventory host</label>
                  <label><input type="radio" name={"j-" + j.connection_id} checked={!!jumpSkip[j.connection_id]} onchange={() => (jumpSkip = { ...jumpSkip, [j.connection_id]: true })} /> Do not send it: colleagues set their own jump host</label>
                </div>
                {:else}
                <div class="jump">
                  <div><IconBastion size={13} /> <strong>{j.name}</strong> <span class="dim">used by {j.used_by.join(", ")}</span></div>
                  <label><input type="radio" name={"j-" + j.connection_id} checked={!jumpSkip[j.connection_id]} onchange={() => (jumpSkip = { ...jumpSkip, [j.connection_id]: false })} /> Send a copy of {j.name} as a bastion in the folder: independent from now on; you keep jumping through your own {j.name}</label>
                  <label><input type="radio" name={"j-" + j.connection_id} checked={!!jumpSkip[j.connection_id]} onchange={() => (jumpSkip = { ...jumpSkip, [j.connection_id]: true })} /> Do not send it: colleagues set their own jump host</label>
                </div>
                {/if}
              {/each}
            </section>
          {/if}

          {#if plan.free_text.length > 0}
            <section>
              <details ontoggle={(e) => { if ((e.currentTarget as HTMLDetailsElement).open) reviewed = true; }}>
                <summary><strong>Review free text before sending</strong> <span class="dim">{plan.free_text.length} value{plan.free_text.length === 1 ? "" : "s"}: a secret typed into one of these would reach the catalog</span></summary>
                {#each freeByRecord as g, gi (gi)}
                  <div class="ft-rec">
                    <div class="ft-head">{#if g.kind === "folders"}<IconFolder size={12} />{:else if g.kind === "connections"}<IconHost size={12} />{:else if g.kind === "slots"}<IconKey size={12} />{:else}<IconTunnel size={12} />{/if} {g.name}</div>
                    {#each g.items as f, fi (fi)}
                      <div class="ft-item">
                        <span class="ft-field">{fieldName(f.field)}</span>
                        {#if f.inherited_from}<span class="tag">inherited from {f.inherited_from}</span>{/if}
                        {#if f.folder_level}<span class="tag warn-tag" title="Set on a folder, it reaches everyone who can read any folder below it, also through the folder outline">folder level</span>{/if}
                        <pre>{f.value}</pre>
                      </div>
                    {/each}
                  </div>
                {/each}
              </details>
            </section>
          {/if}
        </div>
      {/if}

      <footer>
        {#if needsReview}<span class="dim">Open the free-text review first.</span>{/if}
        <button onclick={onClose} disabled={busy}>{result?.unknown ? "Close" : "Cancel"}</button>
        <button class="primary" onclick={publish} disabled={!canPublish}>{busy ? "Publishing..." : "Publish"}</button>
      </footer>
    {/if}
  </div>
</div>

<style>
  .users { margin: 0 0 0.3rem 1.6rem; display: flex; flex-direction: column; gap: 0.2rem; }
  .own-user { display: block; }
  .overlay { position: fixed; inset: 0; background: rgba(17, 17, 27, 0.6); z-index: 1000; display: flex; align-items: center; justify-content: center; }
  .modal { background: var(--base); color: var(--text); border: 1px solid var(--surface0); border-radius: var(--r-md); width: min(820px, 94vw); max-height: 90vh; display: flex; flex-direction: column; gap: 0.5rem; padding: 1rem 1.2rem; box-shadow: 0 8px 30px rgba(0,0,0,0.5); }
  header { display: flex; align-items: center; justify-content: space-between; }
  header h2 { margin: 0; font-size: var(--fs-md); display: flex; align-items: center; gap: 6px; }
  .close { background: transparent; border: 0; color: var(--subtext0); cursor: pointer; padding: 0.15rem 0.35rem; border-radius: var(--r-sm); }
  .close:hover { background: var(--surface0); color: var(--text); }
  .row { display: flex; gap: 1rem; flex-wrap: wrap; }
  .row label { display: flex; align-items: center; gap: 0.4rem; font-size: var(--fs-sm); }
  .notes p { margin: 0.15rem 0; font-size: var(--fs-sm); display: flex; align-items: flex-start; gap: 5px; line-height: 1.45; }
  .hint, .dim { color: var(--subtext0); font-size: var(--fs-sm); }
  .warn-text { color: var(--yellow-text); }
  .err { color: var(--red-text); font-size: var(--fs-sm); }
  .scroll { overflow: auto; display: flex; flex-direction: column; gap: 0.6rem; border-top: 1px solid var(--surface0); padding-top: 0.5rem; }
  h3 { margin: 0 0 0.3rem; font-size: var(--fs-sm); display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
  h3 .dim { font-weight: 400; }
  .always { margin: 0 0 0.3rem; }
  .send { display: grid; grid-template-columns: 1fr 1fr; gap: 3px 12px; }
  .send-item { display: flex; gap: 6px; align-items: flex-start; font-size: var(--fs-sm); }
  .send-item input { margin-top: 2px; }
  .send-hint { display: block; }
  .box { border: 1px solid var(--surface0); border-radius: var(--r-md); padding: 0.4rem 0.6rem; font-size: var(--fs-sm); }
  .box p { margin: 0.2rem 0; }
  .box ul { margin: 0.2rem 0 0; padding-left: 1.1rem; }
  .box.refuse { border-color: color-mix(in srgb, var(--red) 50%, var(--surface0)); }
  .box.refuse h3 { color: var(--red-text); }
  .box.unknown { border-color: color-mix(in srgb, var(--yellow) 55%, var(--surface0)); }
  .box.unknown h3 { color: var(--yellow-text); }
  .tree { list-style: none; margin: 0; padding: 0; font-size: var(--fs-sm); }
  .tree li { display: flex; align-items: center; gap: 5px; padding: 1px 0; flex-wrap: wrap; }
  .tree li.bad { color: var(--red-text); }
  .prob { color: var(--red-text); font-size: var(--fs-sm); margin-left: 6px; }
  .tag { font-size: 0.72rem; padding: 0 6px; border-radius: 999px; border: 1px solid var(--surface1); color: var(--subtext0); }
  .warn-tag { color: var(--yellow-text); border-color: color-mix(in srgb, var(--yellow) 45%, transparent); }
  .reused-tag { color: var(--peach-text); border-color: color-mix(in srgb, var(--peach) 55%, transparent); font-weight: 600; }
  .slot { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; padding: 3px 6px; border-radius: var(--r-sm); font-size: var(--fs-sm); }
  .slot.reused { border: 1px solid color-mix(in srgb, var(--peach) 45%, transparent); }
  .slot-name { width: 14rem; }
  .slot-opt { display: flex; align-items: center; gap: 6px; margin: 0 0 6px; }
  .reused-note { flex-basis: 100%; margin: 0 0 0 20px; color: var(--peach-text); font-size: var(--fs-sm); }
  .jump { display: flex; flex-direction: column; gap: 2px; font-size: var(--fs-sm); padding: 2px 0 6px; }
  .jump label { display: flex; align-items: flex-start; gap: 5px; margin-left: 18px; }
  details summary { cursor: pointer; font-size: var(--fs-sm); }
  .ft-rec { margin: 0.4rem 0 0 0.4rem; }
  .ft-head { display: flex; align-items: center; gap: 5px; font-weight: 600; font-size: var(--fs-sm); }
  .ft-item { margin-left: 18px; display: flex; flex-wrap: wrap; align-items: center; gap: 5px; font-size: var(--fs-sm); }
  .ft-field { color: var(--subtext1); }
  .ft-item pre { flex-basis: 100%; margin: 1px 0 4px; padding: 3px 6px; background: var(--mantle); border-radius: var(--r-sm); white-space: pre-wrap; word-break: break-all; font-size: var(--fs-sm); }
  footer { display: flex; justify-content: flex-end; align-items: center; gap: 0.5rem; border-top: 1px solid var(--surface0); padding-top: 0.5rem; }
  footer .dim { margin-right: auto; }
  button.primary { background: var(--primary); color: var(--base); border: 0; }
  button.primary:disabled { opacity: 0.5; }
  .linklike { background: none; border: 0; padding: 0; margin-left: 6px; color: var(--blue-text); cursor: pointer; text-decoration: underline; font-size: inherit; }
  .users-sum { margin: 0.1rem 0 0.3rem; }
</style>
