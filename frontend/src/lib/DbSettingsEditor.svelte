<script lang="ts">
  // The Database section of the connection and folder editors. Edits a
  // DbDraft in place; the parent saves it with applyDbDraft. Same look as
  // the Kafka section (a switch heading a collapsible block).

  import { credentials } from "./stores.svelte";
  import { dbTimeoutError, DB_NONE, newTargetId, type DbDraft, type ListedTarget } from "./dbDraft";
  import { createLoginCredential } from "./loginModal.svelte.ts";
  import { IconPlus, IconTrash, IconChevronRight } from "./iconMap";
  import { serviceCards, toggleCard } from "./serviceCards.svelte.ts";
  import { flipTri } from "./triSwitch";
  import { DB_ENGINES, dbEngineInfo, type DbTarget } from "./api";

  interface Props {
    draft: DbDraft;
    // "(inherit from folder)" on a connection, "(inherit from parent)" on a
    // folder.
    inheritLabel: string;
    // Whether the database is on once inheritance is applied.
    effectiveOn: boolean;
    // What a folder above gives when this one inherits, and the stored
    // value: the switch lands back on inherit instead of a copy of it.
    inheritedOn: boolean;
    savedEnabled: string;
    // The engine once inheritance is applied, for the port hint.
    effectiveEngine: string;
    onOpen?: () => void;
    // The list of databases (prod, stage, another login): a connection's
    // show under it, a folder's under every connection in it. connName
    // names new logins.
    showTargets?: boolean;
    // The folder editor: no own-database name, tree row or default.
    isFolder?: boolean;
    // The databases the folders above list, merged (read-only here; a
    // connection can hide one, give it another login or make it default).
    inheritedTargets?: ListedTarget[];
    connName?: string;
    onOpenTarget?: (id: string) => void;
    // Whether a folder above makes it read-only (nothing set = writes
    // allowed), so "inherit" can say what it gives.
    inheritedReadOnly?: boolean;
    // The query timeout a folder above sets (seconds; undefined = none).
    inheritedTimeout?: number;
  }
  let { draft = $bindable(), inheritLabel, effectiveOn, inheritedOn, savedEnabled, effectiveEngine, onOpen, showTargets = false, isFolder = false, inheritedTargets = [], connName = "", onOpenTarget, inheritedReadOnly = false, inheritedTimeout }: Props = $props();
  // Read-only once this level's own choice is applied: what a listed
  // database left on "(as above)" gets.
  const ownReadOnly = $derived(draft.readOnly === "on" || (draft.readOnly === "" && inheritedReadOnly));

  const NEW_LOGIN = "__new_login__";
  // "+ New login..." in a login select: ask, save as a credential, pick it.
  // Anything else is the value as picked.
  async function pickLogin(sel: HTMLSelectElement, current: string, set: (v: string) => void, label: string, forEngine?: string) {
    const value = sel.value;
    if (value !== NEW_LOGIN) {
      set(value);
      return;
    }
    // Back to the current pick while the dialog is up (and on cancel).
    sel.value = current;
    const id = await createLoginCredential(`${label} database`, forEngine === "redis");
    if (id) set(id);
  }

  function addTarget() {
    draft = { ...draft, targets: [...draft.targets, { id: newTargetId(), name: "" }] };
  }
  function updateTarget(i: number, patch: Partial<DbTarget>) {
    const targets = draft.targets.map((t, j) => (j === i ? { ...t, ...patch } : t));
    draft = { ...draft, targets };
  }
  function removeTarget(i: number) {
    draft = { ...draft, targets: draft.targets.filter((_, j) => j !== i) };
  }
  // A target's tri-state login select: "" inherit, NONE, an id.
  function targetCred(t: DbTarget): string {
    return t.credential_ref === undefined ? "" : t.credential_ref === "" ? DB_NONE : t.credential_ref;
  }
  function setTargetCred(i: number, v: string) {
    updateTarget(i, { credential_ref: v === "" ? undefined : v === DB_NONE ? "" : v });
  }
  // An inherited database as this connection changes it.
  function ovr(id: string): DbTarget | undefined {
    return draft.overrides.find((o) => o.id === id);
  }
  function setOvr(id: string, patch: Partial<DbTarget>) {
    const has = draft.overrides.some((o) => o.id === id);
    const overrides = has
      ? draft.overrides.map((o) => (o.id === id ? { ...o, ...patch } : o))
      : [...draft.overrides, { id, name: "", override: true, ...patch }];
    draft = { ...draft, overrides };
  }
  // The login select of an inherited row: "" = as the folder lists it.
  function inhCred(t: ListedTarget): string {
    const v = ovr(t.id)?.credential_ref;
    return v === undefined ? "" : v === "" ? DB_NONE : v;
  }
  function inhShown(t: ListedTarget): boolean {
    const o = ovr(t.id);
    return o?.in_tree !== undefined ? o.in_tree !== false : t.in_tree !== false;
  }
  function targetRO(t: DbTarget): string {
    return t.read_only === undefined ? "" : t.read_only ? "on" : "off";
  }

  // A login is a username + password: password / vault credentials, and
  // ones backed by KeePass / Bitwarden / Infisical (also kind password).
  const credOptions = $derived(
    credentials
      .flatGrouped()
      .filter((g) => g.cred.kind === "password" || g.cred.kind === "vault" || g.cred.id === draft.cred)
      .map((g) => ({ value: g.cred.id, label: g.label })),
  );
  const engine = $derived(draft.engine || effectiveEngine || "postgres");
  const port = $derived(dbEngineInfo(engine).port);

  function cycle() {
    draft = { ...draft, enabled: flipTri(draft.enabled, savedEnabled, inheritedOn) };
  }

  const folded = $derived(serviceCards.folded.includes("db"));
  // What a folded card says: the engine and how many databases.
  const summary = $derived.by(() => {
    const n = (isFolder ? 0 : 1) + (showTargets ? draft.targets.length + inheritedTargets.length : 0);
    return `${dbEngineInfo(engine).short} · ${n} database${n === 1 ? "" : "s"}`;
  });
</script>

<div class="db-section" class:on={effectiveOn}>
  <div class="vnc-head">
    <button type="button" class="card-fold" class:open={!folded} aria-expanded={!folded} title={folded ? "Show the database settings" : "Fold the database settings"} onclick={() => toggleCard("db")}>
      <IconChevronRight size={13} />
    </button>
    <button type="button" class="vnc-switch" role="switch" aria-label="Enable the database" aria-checked={draft.enabled === "on" || (draft.enabled === "" && effectiveOn)} onclick={cycle}>
      <span class="vnc-knob"></span>
    </button>
    <button type="button" class="card-fold vnc-title" onclick={() => toggleCard("db")}>Database</button>
    {#if draft.enabled === ""}<span class="inh">{effectiveOn ? "on, inherited" : "inherited"}</span>{/if}
    {#if folded && effectiveOn}<span class="card-sum">{summary}</span>{/if}
    <span class="vnc-spacer"></span>
    {#if draft.enabled !== ""}
      <button type="button" class="link" title="Inherit the database on/off again" onclick={() => (draft = { ...draft, enabled: "" })}>inherit</button>
    {/if}
    {#if effectiveOn && onOpen}
      <button type="button" class="vnc-open" onclick={onOpen}>Open database</button>
    {/if}
  </div>
  {#if effectiveOn && !folded}
    <div class="vnc-grid">
      {#if showTargets && !isFolder}
        <label title="How this database shows under the connection in the tree and on its tab. Empty: its database name.">Name
          <input bind:value={draft.label} placeholder={draft.name || "database"} spellcheck="false" />
        </label>
        <div class="checks">
          <label class="check" title="A row under the connection in the tree that opens this database, next to the connection's terminal.">
            <input type="checkbox" checked={draft.inTree !== "off"} onchange={(e) => (draft = { ...draft, inTree: (e.currentTarget as HTMLInputElement).checked ? "" : "off" })} />
            Show in tree
          </label>
          {#if draft.targets.length + inheritedTargets.length > 0}
            <label class="check" title="The default opens on Double-click opens -> Database and is listed first in the tree.">
              <input type="radio" name="db-default" checked={draft.defaultTarget === ""} onchange={() => (draft = { ...draft, defaultTarget: "" })} />
              Default
            </label>
          {/if}
        </div>
      {/if}
      <label>Engine
        <select bind:value={draft.engine}>
          <option value="">{inheritLabel} · {dbEngineInfo(effectiveEngine).label}</option>
          {#each DB_ENGINES as e (e.value)}<option value={e.value}>{e.label}</option>{/each}
        </select>
      </label>
      <label title="Host and port as seen from where the database is dialed: the SSH host when reached through SSH (usually 127.0.0.1 on the database host itself). Empty: 127.0.0.1 and the engine's port.">Address
        <input bind:value={draft.addr} placeholder={engine === "clickhouse" ? "127.0.0.1:8123 (8443 with TLS)" : `127.0.0.1:${port}`} spellcheck="false" />
      </label>
      <label title={engine === "oracle"
        ? "The service name to log in to (FREEPDB1, ORCLPDB1, ...), or sid:NAME for a SID. The tab lists the schemas in it and starts on the login's own."
        : engine === "db2"
        ? "The database to connect to (SAMPLE, ...): Db2 needs one. The tab lists the schemas in it and starts on the login's own."
        : "The database the tab opens first. Empty: the server's default for the login."}>{engine === "oracle" ? "Service" : "Database"}
        <input bind:value={draft.name} placeholder={engine === "opensearch" ? "(not used - the cluster)" : engine === "redis" ? "0 (the database number)" : engine === "oracle" ? "e.g. ORCLPDB1 or sid:ORCL" : engine === "db2" ? "e.g. SAMPLE (required)" : inheritLabel === "(inherit from folder)" ? "(inherit) e.g. app" : "e.g. app"} spellcheck="false" />
      </label>
      <label title="Its default username and its password are the database login. A credential without a password works for trust authentication. OpenSearch / Elasticsearch: a password with no username is sent as an API key. Redis: a password with no username is the requirepass password. None: you are asked when the tab opens.">Login
        <select value={draft.cred} onchange={(e) => pickLogin(e.currentTarget as HTMLSelectElement, draft.cred, (v) => (draft = { ...draft, cred: v }), connName || "New", engine)}>
          <option value="">{inheritLabel}</option>
          <option value={DB_NONE}>None (ask)</option>
          {#each credOptions as o (o.value)}<option value={o.value}>{o.label}</option>{/each}
          <option value={NEW_LOGIN}>+ New login...</option>
        </select>
      </label>
      <label title="Through SSH: one SSH session to this host carries every database connection, and the address resolves there. Direct: dialed from the last jump host, or from here over the network profile.">Reach the database
        <select bind:value={draft.tunnel}>
          <option value="">{inheritLabel} · through SSH</option>
          <option value="on">Through SSH (from this host)</option>
          <option value="off">Direct / from the jump host</option>
        </select>
      </label>
      <label title={engine === "clickhouse"
        ? "Read-only: only SELECT / WITH / SHOW / EXPLAIN / DESCRIBE / EXISTS are sent, each with the server's readonly setting (ClickHouse has no transactions). A login with read-only grants is the real guarantee."
        : engine === "redis"
        ? "Read-only: only read commands (GET, HGETALL, SCAN, INFO, CONFIG GET, ...) are sent. Redis has no read-only session: an ACL user limited to reads is the real guarantee."
        : engine === "opensearch"
        ? "Read-only: only GET and HEAD requests, POST to search endpoints (_search, _count, _msearch, ...) and SQL SELECT / SHOW / DESCRIBE are sent. The cluster has no read-only session: a login with a read-only role is the real guarantee."
        : engine === "oracle"
        ? "Read-only: only SELECT / WITH are sent, each in a READ ONLY transaction that is rolled back; PL/SQL blocks and WITH FUNCTION are refused. A login with read-only grants is the real guarantee."
        : engine === "db2"
        ? "Read-only: only SELECT / WITH / VALUES are sent - no CALL, SQL PL block, query over INSERT / UPDATE / DELETE (FINAL TABLE) or NEXT VALUE - with autocommit off and rolled back. Db2 has no read-only transaction here: a login with read-only grants is the real guarantee."
        : engine === "mssql"
        ? "Read-only: only a plain SELECT / WITH is sent - no EXEC, INTO, OPENQUERY / OPENROWSET or second statement - inside a transaction that is rolled back. SQL Server has no read-only transaction: a login with read-only grants (db_datareader) is the real guarantee."
        : "Read-only: every statement runs in a READ ONLY transaction that is rolled back, and only SELECT / WITH / SHOW / EXPLAIN / VALUES / TABLE / DESCRIBE are sent. A login with read-only grants is the real guarantee."}>Writes
        <select bind:value={draft.readOnly}>
          <option value="">{inheritLabel} · {inheritedReadOnly ? "read-only" : "allowed"}</option>
          <option value="off">Allowed</option>
          <option value="on">Read-only</option>
        </select>
      </label>
      <label title="A query tab's statement that runs longer is stopped on the server, as Stop does. Empty inherits; 0 means no limit.">Query timeout (s)
        <!-- Not whole seconds: marked, and the save refuses it (dbDraftError). -->
        <input
          inputmode="numeric"
          class:bad={!!dbTimeoutError(draft)}
          title={dbTimeoutError(draft) || undefined}
          bind:value={draft.timeout}
          placeholder={`${inheritLabel} · ${inheritedTimeout ? inheritedTimeout + " s" : "no limit"}`}
        />
      </label>
      <label title="TLS runs end to end, inside the tunnel. Require: encrypted, certificate not checked. Verify: the certificate must match the address's host name.">TLS
        <select bind:value={draft.tls}>
          <option value="">{inheritLabel}</option>
          <option value="disable">Off</option>
          <option value="require">Require (no certificate check)</option>
          <option value="verify-full">Verify certificate</option>
        </select>
      </label>
    </div>
  {/if}
  <!-- A folder's list shows with its Database off too: the folder can list
       prod / stage for the connections under it that turn it on, without
       turning it on for all of them. -->
  {#if showTargets && !folded && (effectiveOn || isFolder)}
      <div class="targets" class:alone={!effectiveOn}>
        <div class="t-head">
          <span class="t-title">{isFolder ? "Databases on every host in this folder" : "Databases on this host"}</span>
          <span class="t-hint">{isFolder
            ? effectiveOn
              ? "Every connection under this folder lists these, each opening its own tab. Empty fields take that connection's values."
              : "The connections under this folder that turn the Database on list these, each opening its own tab. Empty fields take that connection's values."
            : "Each opens its own tab and shows under the connection in the tree. Empty fields take the values above."}</span>
          <button type="button" class="vnc-open" onclick={addTarget}><IconPlus size={12} /> Add</button>
        </div>
        {#each inheritedTargets as t (t.id)}
          <div class="target inherited">
            <div class="inh-name">
              <span class="t-name">{t.name || t.database || "database"}</span>
              <span class="t-meta">{[t.name && t.database ? t.database : "", t.engine ? dbEngineInfo(t.engine).short : "", t.read_only ? "read-only" : ""].filter(Boolean).join(" · ")}</span>
              <span class="inh">from {t.from}</span>
            </div>
            {#if !isFolder}
              <label>Login
                <select value={inhCred(t)} onchange={(e) => pickLogin(e.currentTarget as HTMLSelectElement, inhCred(t), (v) => setOvr(t.id, { credential_ref: v === "" ? undefined : v === DB_NONE ? "" : v }), `${connName || "New"} / ${t.name || t.database || "db"}`, ovr(t.id)?.engine || t.engine || engine)}>
                  <option value="">(as the folder lists it)</option>
                  <option value={DB_NONE}>None (ask)</option>
                  {#each credOptions as o (o.value)}<option value={o.value}>{o.label}</option>{/each}
                  <option value={NEW_LOGIN}>+ New login...</option>
                </select>
              </label>
              <div class="t-actions">
                <label class="check" title="A row under the connection in the tree that opens this database. Off hides it on this connection only.">
                  <input type="checkbox" checked={inhShown(t)} onchange={(e) => { const on = (e.currentTarget as HTMLInputElement).checked; setOvr(t.id, { in_tree: on === (t.in_tree !== false) ? undefined : on }); }} />
                  Show in tree
                </label>
                <label class="check" title="The default opens on Double-click opens -> Database and is listed first in the tree.">
                  <input type="radio" name="db-default" checked={draft.defaultTarget === t.id} onchange={() => (draft = { ...draft, defaultTarget: t.id })} />
                  Default
                </label>
                <span class="t-spacer"></span>
                {#if onOpenTarget}<button type="button" class="vnc-open" title="Open this database (saved settings)" onclick={() => onOpenTarget(t.id)}>Open</button>{/if}
              </div>
            {/if}
          </div>
        {/each}
        {#each draft.targets as t, i (t.id)}
          <div class="target">
            <label>Name
              <input value={t.name} placeholder="e.g. prod" spellcheck="false" oninput={(e) => updateTarget(i, { name: (e.currentTarget as HTMLInputElement).value })} />
            </label>
            <label>Database
              <input value={t.database ?? ""} placeholder={draft.name || "(as above)"} spellcheck="false" oninput={(e) => updateTarget(i, { database: (e.currentTarget as HTMLInputElement).value })} />
            </label>
            <label>Login
              <select value={targetCred(t)} onchange={(e) => pickLogin(e.currentTarget as HTMLSelectElement, targetCred(t), (v) => setTargetCred(i, v), `${connName || "New"} / ${t.name || t.database || "db"}`, t.engine || engine)}>
                <option value="">(as above)</option>
                <option value={DB_NONE}>None (ask)</option>
                {#each credOptions as o (o.value)}<option value={o.value}>{o.label}</option>{/each}
                <option value={NEW_LOGIN}>+ New login...</option>
              </select>
            </label>
            <label>Writes
              <select value={targetRO(t)} onchange={(e) => { const v = (e.currentTarget as HTMLSelectElement).value; updateTarget(i, { read_only: v === "" ? undefined : v === "on" }); }}>
                <option value="">(as above) · {ownReadOnly ? "read-only" : "allowed"}</option>
                <option value="off">Allowed</option>
                <option value="on">Read-only</option>
              </select>
            </label>
            <label>Engine
              <select value={t.engine ?? ""} onchange={(e) => updateTarget(i, { engine: (e.currentTarget as HTMLSelectElement).value || undefined })}>
                <option value="">(as above)</option>
                {#each DB_ENGINES as e (e.value)}<option value={e.value}>{e.label}</option>{/each}
              </select>
            </label>
            <label>Address
              <input value={t.addr ?? ""} placeholder={draft.addr || "(as above)"} spellcheck="false" oninput={(e) => updateTarget(i, { addr: (e.currentTarget as HTMLInputElement).value })} />
            </label>
            <label title="TLS runs end to end, inside the tunnel. Require: encrypted, certificate not checked. Verify: the certificate must match the address's host name.">TLS
              <select value={t.tls ?? ""} onchange={(e) => updateTarget(i, { tls: (e.currentTarget as HTMLSelectElement).value || undefined })}>
                <option value="">(as above)</option>
                <option value="disable">Off</option>
                <option value="require">Require (no certificate check)</option>
                <option value="verify-full">Verify certificate</option>
              </select>
            </label>
            <div class="t-actions">
              <label class="check" title="A row under the connection in the tree that opens this database.">
                <input type="checkbox" checked={t.in_tree !== false} onchange={(e) => updateTarget(i, { in_tree: (e.currentTarget as HTMLInputElement).checked ? undefined : false })} />
                Show in tree
              </label>
              {#if !isFolder}
                <label class="check" title="The default opens on Double-click opens -> Database and is listed first in the tree.">
                  <input type="radio" name="db-default" checked={draft.defaultTarget === t.id} onchange={() => (draft = { ...draft, defaultTarget: t.id })} />
                  Default
                </label>
              {/if}
              <span class="t-spacer"></span>
              {#if onOpenTarget}<button type="button" class="vnc-open" title="Open this database (saved settings)" onclick={() => onOpenTarget(t.id)}>Open</button>{/if}
              <button type="button" class="t-del" title="Remove from the list" onclick={() => removeTarget(i)}><IconTrash size={13} /></button>
            </div>
          </div>
        {/each}
      </div>
  {/if}
</div>

<style>
  input.bad { border-color: var(--red) !important; }
  .card-fold { display: inline-flex; align-items: center; gap: 0.3rem; background: none; border: none; padding: 0; color: inherit; font: inherit; cursor: pointer; }
  .card-fold :global(svg) { color: var(--overlay1); transition: transform 0.12s; }
  .card-fold.open :global(svg) { transform: rotate(90deg); }
  .card-sum { font-size: var(--fs-xs); color: var(--overlay1); }
  /* Same look as the Kafka section; repeated because those rules are
     scoped to KafkaSettingsEditor. */
  .db-section {
    grid-column: 1 / -1;
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    padding: 0.6rem 0.75rem;
    background: var(--bg-card);
  }
  .vnc-head { display: flex; align-items: center; gap: 0.55rem; font-size: var(--fs-sm); color: var(--text); }
  .vnc-spacer { flex: 1 1 auto; }
  .vnc-title { font-weight: 600; }
  .vnc-switch {
    position: relative; width: 34px; height: 18px; border-radius: var(--r-pill);
    border: 1px solid var(--surface2); background: var(--surface2); padding: 0;
    cursor: pointer; flex: 0 0 auto; transition: background 0.15s ease, border-color 0.15s ease;
  }
  .db-section.on .vnc-switch { background: var(--accent, #4a8); border-color: var(--accent, #4a8); }
  .vnc-knob {
    position: absolute; top: 1px; left: 1px; width: 14px; height: 14px;
    border-radius: 50%; background: #fff; box-shadow: 0 1px 2px rgba(0, 0, 0, 0.25); transition: transform 0.15s ease;
  }
  .db-section.on .vnc-knob { transform: translateX(16px); background: #fff; }
  .vnc-open {
    font-size: var(--fs-sm); padding: 0.2rem 0.6rem; background: var(--bg-card-button); color: var(--text);
    border: 1px solid var(--border); border-radius: var(--r-sm); cursor: pointer;
  }
  .vnc-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 0.6rem; margin-top: 0.6rem; }
  .vnc-grid label { display: flex; flex-direction: column; gap: 0.25rem; font-size: var(--fs-sm); color: var(--subtext0); }
  .vnc-grid input, .vnc-grid select {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.35rem 0.5rem; font: inherit;
  }
  .vnc-grid input:focus, .vnc-grid select:focus { outline: 1px solid var(--blue); border-color: var(--blue); }
  .inh { font-size: var(--fs-xs); color: var(--overlay1); }
  .target.inherited .inh-name { grid-column: 1 / -1; display: flex; align-items: baseline; gap: 0.5rem; }
  .target.inherited .t-name { font-weight: 600; color: var(--text); }
  .target.inherited .t-meta { font-size: var(--fs-sm); color: var(--subtext0); }
  .targets.alone { margin-top: 0.5rem; border-top: none; padding-top: 0; }
  .targets { margin-top: 0.8rem; border-top: 1px solid var(--border); padding-top: 0.6rem; display: flex; flex-direction: column; gap: 0.5rem; }
  .vnc-grid label.check { padding-bottom: 0.35rem; }
  .checks { display: flex; align-items: end; gap: 1rem; }
  .t-head { display: flex; align-items: baseline; gap: 0.6rem; flex-wrap: wrap; }
  .t-title { font-weight: 600; font-size: var(--fs-sm); color: var(--text); }
  .t-hint { flex: 1 1 12rem; font-size: var(--fs-xs); color: var(--overlay1); }
  .t-head .vnc-open { display: inline-flex; align-items: center; gap: 0.25rem; }
  .target {
    display: grid; grid-template-columns: repeat(3, 1fr); gap: 0.45rem 0.6rem; align-items: end;
    padding: 0.5rem; border: 1px solid var(--surface0); border-radius: var(--r-md); background: var(--mantle);
  }
  .target label { display: flex; flex-direction: column; gap: 0.2rem; font-size: var(--fs-sm); color: var(--subtext0); }
  .target input, .target select {
    background: var(--base); color: var(--text); border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.3rem 0.45rem; font: inherit; font-size: var(--fs-sm); min-width: 0;
  }
  .t-actions { grid-column: 2 / -1; display: flex; align-items: center; gap: 0.4rem; }
  .t-spacer { flex: 1 1 auto; }
  label.check { flex-direction: row !important; align-items: center; gap: 0.35rem !important; color: var(--text); align-self: end; }
  .t-del { background: none; border: none; color: var(--overlay1); cursor: pointer; padding: 0.2rem; display: inline-flex; }
  .t-del:hover { color: var(--red-text); }
  .link { background: none; border: none; color: var(--overlay1); font-size: var(--fs-xs); cursor: pointer; text-decoration: underline; }
  @media (max-width: 640px) {
    .vnc-grid { grid-template-columns: 1fr; }
    .target { grid-template-columns: 1fr 1fr; }
  }
</style>
