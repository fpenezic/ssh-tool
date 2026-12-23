<script lang="ts">
  // Record mode for writers of a catalog record: the switch between "My
  // settings" (this machine's local layer, the default) and "Catalog
  // record" (the record itself, for everyone with access to its folder),
  // the documentation editor, and what a save needs answered first: names
  // for new slots, or a conflict with a change someone else saved.
  // Readers get the same editor as "Suggest a change": Save sends the
  // change as a suggestion a writer decides on (suggest=true).
  import type { CatalogRecordInfo, CatalogSaveResult, CatalogFolderOffer, CatalogSuggestion } from "./api";
  import { IconUsers, IconAlertTriangle, IconLock } from "./iconMap";

  interface Props {
    rec: CatalogRecordInfo;
    kind: "folders" | "connections";
    recordMode: boolean;
    onMode: (on: boolean) => void;
    doc: string;
    pending: CatalogSaveResult | null;
    slotNames: Record<string, string>;
    resolve: Record<string, string>;
    stillLocal: string[];
    busy: boolean;
    onRetry: () => void;
    onDiscard: () => void;
    // "Set it on the folder instead", asked before a connection's save.
    offers?: CatalogFolderOffer[] | null;
    onOffer?: (onFolder: boolean) => void;
    // Set while saving on the folder: new slots are defined there.
    slotsOnFolder?: string;
    // A reader's editor: Save sends a suggestion, with this note.
    suggest?: boolean;
    note?: string;
    // The user's open suggestions for this record, and withdrawing one.
    suggestions?: CatalogSuggestion[];
    onWithdraw?: (id: string) => void;
    // The list could not be read: shown with a retry.
    suggestionsErr?: string;
    onRetrySuggestions?: () => void;
  }
  let { rec, kind, recordMode, onMode, doc = $bindable(), pending, slotNames = $bindable(), resolve = $bindable(), stillLocal, busy, onRetry, onDiscard, offers = null, onOffer, slotsOnFolder = "", suggest = false, note = $bindable(""), suggestions = [], onWithdraw, suggestionsErr = "", onRetrySuggestions }: Props = $props();
  // What a suggestion changes, from its merge patch: the field, and the
  // new value when it is short and readable ("Address: web-2.example.com").
  // References (credentials, jump hosts, networks) and long text show the
  // field only.
  const opaque = new Set(["settings.auth_ref", "settings.otp_ref", "settings.jump_host", "settings.network_profile_id", "notes", "doc_md", "settings.initial_command"]);
  function shown(f: string, v: unknown): string {
    if (v === null) return `${label(f)}: cleared`;
    if (opaque.has(f) || (typeof v === "object" && !Array.isArray(v))) return label(f);
    if (Array.isArray(v) && v.some((x) => x !== null && typeof x === "object")) return label(f);
    const t = Array.isArray(v) ? v.join(", ") : String(v);
    return `${label(f)}: ${t.length > 40 ? t.slice(0, 39) + "..." : t}`;
  }
  function patchFields(p: unknown): string[] {
    const out: string[] = [];
    if (!p || typeof p !== "object") return out;
    for (const [k, v] of Object.entries(p as Record<string, unknown>)) {
      if (k === "settings" && v && typeof v === "object") {
        for (const [sk, sv] of Object.entries(v as Record<string, unknown>)) out.push(shown("settings." + sk, sv));
      } else {
        out.push(shown(k, v));
      }
    }
    return out;
  }
  function when(iso: string): string {
    const d = new Date(iso);
    return isNaN(d.getTime()) ? "" : d.toLocaleString();
  }
  const offerFolder = $derived(offers?.[0]?.folder_name ?? "");
  const names = (l: string[]) => l.join(", ");

  const fieldNames: Record<string, string> = {
    name: "Name", hostname: "Address", protocol: "Protocol", tags: "Tags", notes: "Notes", doc_md: "Documentation",
    icon_name: "Icon", icon_color: "Icon colour", "settings.username": "Username", "settings.port": "Port",
    "settings.auth_ref": "Credential", "settings.otp_ref": "One-time code", "settings.jump_host": "Jump host",
    "settings.network_profile_id": "Network", "settings.initial_command": "Initial command", "settings.sensitive": "Sensitive",
    "settings.kafka_read_only": "Kafka read-only", "settings.db_read_only": "Database read-only",
  };
  const label = (f: string) => fieldNames[f] ?? f.replace(/^settings\./, "");
  const conflicts = $derived(pending?.plan?.conflicts ?? []);
  const needSlots = $derived(pending?.plan?.need_slots ?? []);
</script>

<div class="rm span-2" class:on={recordMode}>
  <div class="rm-switch" role="radiogroup" aria-label="What Save changes">
    <button type="button" class:active={!recordMode} onclick={() => onMode(false)} disabled={busy}>My settings <span class="dim">this machine</span></button>
    {#if suggest}
      <button type="button" class:active={recordMode} onclick={() => onMode(true)} disabled={busy}><IconUsers size={12} /> Suggest a change <span class="dim">a writer decides</span></button>
    {:else}
      <button type="button" class:active={recordMode} onclick={() => onMode(true)} disabled={busy}><IconUsers size={12} /> Catalog record <span class="dim">everyone</span></button>
    {/if}
  </div>
  {#each suggestions as sg (sg.id)}
    <p class="rm-sugg"><IconUsers size={11} /> <span>Your suggestion{sg.created_at ? ` of ${when(sg.created_at)}` : ""} is waiting for a writer of "{rec.folder_name}": {patchFields(sg.patch).join("; ") || "changes"}{sg.note ? ` - "${sg.note}"` : ""}.</span>
      {#if onWithdraw}<button type="button" class="linklike" onclick={() => onWithdraw?.(sg.id)} disabled={busy}>Withdraw</button>{/if}
    </p>
  {/each}
  {#if suggestionsErr}
    <p class="rm-sugg err"><IconAlertTriangle size={11} /> <span>Your open suggestions could not be read: {suggestionsErr}</span>
      {#if onRetrySuggestions}<button type="button" class="linklike" onclick={() => onRetrySuggestions?.()} disabled={busy}>Retry</button>{/if}
    </p>
  {/if}
  {#if recordMode && suggest}
    <p class="rm-note"><IconUsers size={12} /> Save sends your changes to the writers of "{rec.folder_name}" as a suggestion. Nothing changes until one of them accepts it; then everyone gets it with the next sync.</p>
    <label class="rm-doc">Note for the reviewer <span class="dim">(optional, why the change)</span>
      <textarea rows="2" maxlength="2000" bind:value={note} placeholder="e.g. the host moved to a new address"></textarea>
    </label>
    <label class="rm-doc">Documentation <span class="dim">(markdown, shown to everyone; never put secrets here)</span>
      <textarea rows="3" bind:value={doc} placeholder="How to get access, who to ask, what this is for"></textarea>
    </label>
  {:else if recordMode}
    <p class="rm-note"><IconUsers size={12} /> Save changes the record for everyone with access to "{rec.folder_name}"{kind === "folders" ? ", and through the folder outline also readers of every folder below it" : ""}. Your own local settings and bindings stay as they are.</p>
    <label class="rm-doc">Documentation <span class="dim">(markdown, shown to everyone; never put secrets here)</span>
      <textarea rows="3" bind:value={doc} placeholder="How to get access, who to ask, what this is for"></textarea>
    </label>
    {#if stillLocal.length > 0}
      <p class="rm-local"><IconLock size={11} /> Saved for everyone, but your local value still applies on this machine for: {stillLocal.map(label).join(", ")}. Reset it in My settings to follow the catalog.</p>
    {/if}
  {/if}

  {#if offers && offers.length > 0}
    <div class="rm-box offer">
      <p><IconUsers size={12} /> <strong>Set it on "{offerFolder}" instead?</strong> Save changes the record for everyone with access to "{offerFolder}", and through the folder every connection in it:</p>
      {#each offers as o (o.field)}
        <div class="offer-field">
          <p><strong>{label("settings." + o.field)}</strong> on the folder "{o.folder_name}":</p>
          <ul>
            {#if o.gain.length}<li class="gain">inherit it now (had none): {names(o.gain)}</li>{/if}
            {#if o.switch.length}<li class="gain">inherit it instead of the folder's current value: {names(o.switch)}</li>{/if}
            {#if o.clear.length}<li>own value removed (same as the folder): {names(o.clear)}</li>{/if}
            <li>this connection: {o.self_own ? "its own value removed, it inherits from the folder" : "takes it from the folder"}</li>
            {#if o.keep.length}<li class="dim">keep their own different value: {names(o.keep)}</li>{/if}
          </ul>
        </div>
      {/each}
      <div class="rm-actions">
        <button type="button" onclick={() => onOffer?.(false)} disabled={busy}>Only this connection</button>
        <button type="button" class="primary" onclick={() => onOffer?.(true)} disabled={busy}>Set on the folder</button>
      </div>
    </div>
  {/if}

  {#if needSlots.length > 0}
    <div class="rm-box">
      <p><strong>New placeholder{needSlots.length === 1 ? "" : "s"} {slotsOnFolder ? `on the folder "${slotsOnFolder}"` : "for this record"}</strong> <span class="dim">each colleague binds them to their own; yours is bound to what you picked. The name is what they see.</span></p>
      {#each needSlots as s (s.key)}
        <label class="rm-slot">{s.type === "cred" ? "Credential" : s.type === "net" ? "Network" : "Jump host"} for your "{s.bind_name}"
          <input value={slotNames[s.key] ?? s.name} oninput={(e) => (slotNames = { ...slotNames, [s.key]: (e.currentTarget as HTMLInputElement).value })} />
        </label>
      {/each}
      <div class="rm-actions">
        <button type="button" onclick={onDiscard} disabled={busy}>Cancel</button>
        <button type="button" class="primary" onclick={() => { for (const s of needSlots) if (!(s.key in slotNames)) slotNames = { ...slotNames, [s.key]: s.name }; onRetry(); }} disabled={busy}>Create and save</button>
      </div>
    </div>
  {/if}

  {#if conflicts.length > 0}
    <div class="rm-box conflict">
      <p><IconAlertTriangle size={12} /> <strong>Someone saved this record since you opened it.</strong> Your changes, next to what is in the catalog now:</p>
      <table>
        <thead><tr><th>Field</th><th>When you opened it</th><th>Yours</th><th>Now in the catalog</th><th></th></tr></thead>
        <tbody>
          {#each conflicts as c (c.field)}
            <tr class:both={c.both}>
              <td>{label(c.field)}</td>
              <td class="v">{c.base || "(empty)"}</td>
              <td class="v">{c.mine || "(empty)"}</td>
              <td class="v">{c.theirs || "(empty)"}</td>
              <td>
                {#if c.both}
                  <label><input type="radio" name={"r-" + c.field} checked={(resolve[c.field] ?? "mine") === "mine"} onchange={() => (resolve = { ...resolve, [c.field]: "mine" })} /> keep yours</label>
                  <label><input type="radio" name={"r-" + c.field} checked={resolve[c.field] === "theirs"} onchange={() => (resolve = { ...resolve, [c.field]: "theirs" })} /> keep theirs</label>
                {:else}
                  <span class="dim">only you changed it</span>
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
      <div class="rm-actions">
        <button type="button" onclick={onDiscard} disabled={busy}>Discard mine</button>
        <button type="button" class="primary" onclick={onRetry} disabled={busy}>Re-apply my changes</button>
      </div>
    </div>
  {/if}
</div>

<style>
  .rm { display: flex; flex-direction: column; gap: 6px; margin-bottom: 4px; }
  .rm-switch { display: inline-flex; align-self: flex-start; border: 1px solid var(--surface1); border-radius: var(--r-md); overflow: hidden; }
  .rm-switch button { border: 0; border-radius: 0; background: transparent; padding: 3px 10px; display: inline-flex; align-items: center; gap: 4px; font-size: var(--fs-sm); }
  .rm-switch button.active { background: var(--surface0); color: var(--text); }
  .rm.on .rm-switch button.active { background: color-mix(in srgb, var(--peach) 30%, var(--surface0)); }
  .dim { color: var(--subtext0); font-size: var(--fs-sm); }
  .rm-note { margin: 0; font-size: var(--fs-sm); color: var(--peach-text); display: flex; gap: 5px; align-items: flex-start; }
  .rm-sugg { margin: 0; font-size: var(--fs-sm); color: var(--blue-text); display: flex; gap: 5px; align-items: flex-start; }
  .rm-sugg.err { color: var(--red-text); }
  .rm-sugg > span { flex: 1 1 auto; min-width: 0; }
  .rm-sugg .linklike { background: none; border: 0; padding: 0; color: var(--blue-text); cursor: pointer; text-decoration: underline; font-size: var(--fs-sm); }
  .rm-local { margin: 0; font-size: var(--fs-sm); color: var(--teal-text); display: flex; gap: 5px; align-items: flex-start; }
  .rm-doc { display: flex; flex-direction: column; gap: 2px; font-size: var(--fs-sm); }
  .rm-box { border: 1px solid var(--surface1); border-radius: var(--r-md); padding: 6px 8px; font-size: var(--fs-sm); display: flex; flex-direction: column; gap: 6px; }
  .rm-box p { margin: 0; }
  .rm-box.conflict { border-color: color-mix(in srgb, var(--yellow) 55%, var(--surface1)); }
  .rm-slot { display: flex; flex-direction: column; gap: 2px; }
  .rm-box.offer { border-color: color-mix(in srgb, var(--peach) 55%, var(--surface1)); }
  .offer-field ul { margin: 2px 0 0; padding-left: 18px; }
  .offer-field li.gain { color: var(--peach-text); }
  table { border-collapse: collapse; width: 100%; }
  th, td { text-align: left; padding: 2px 6px; vertical-align: top; border-bottom: 1px solid var(--surface0); }
  th { color: var(--subtext0); font-weight: 400; }
  td.v { font-family: var(--font-mono, monospace); overflow-wrap: anywhere; white-space: pre-wrap; }
  tr.both td:first-child { color: var(--yellow-text); font-weight: 600; }
  td label { display: flex; gap: 4px; align-items: center; white-space: nowrap; }
  .rm-actions { display: flex; justify-content: flex-end; gap: 6px; }
  button.primary { background: var(--primary); color: var(--base); border: 0; }
</style>
