<script lang="ts">
  import { sshHostModal, isSshConfigFolder } from "./sshHostModal.svelte.ts";
  import { askOpen } from "./askOpen";
  import CatalogAccessHelp from "./CatalogAccessHelp.svelte";
  import { profileKindTitle, profileRunsHere, NOT_ON_MOBILE_TITLE } from "./networkKind";
  import { hostOverrides, splitHostInput } from "./hostInput";
  import HomePane from "./HomePane.svelte";
  import { tree, credentials, selection, sessions, paneTabs, view, jumpChainHostnames } from "./stores.svelte";
  import { becomeInheritedFrom, encodeBecomeAuth, encodeBecomeMethod, saveBecome, type BecomeInherited } from "./becomeForm";
  import { decodeBool, encodeBool } from "./triState";
  import BecomeFields from "./BecomeFields.svelte";
  import TriState from "./TriState.svelte";
  import SessionEditor from "./SessionEditor.svelte";
  import { treeSessions } from "./treeSessions.svelte";
  import { untrack } from "svelte";
  import { registerUnsaved, confirmLeave } from "./unsaved.svelte.ts";
  import { flipTri } from "./triSwitch";
  import TagInput from "./TagInput.svelte";
  import { isMobile } from "./platform";
  import { shellReachInherited } from "./shellReach";
  import { shellSshSetting } from "./shellReach.svelte";
  import { toast } from "./toast.svelte";
  import { tunnels } from "./tunnels.svelte.ts";
  import { writeClipboard, readClipboard } from "./clipboard";
  import PasswordInput from "./PasswordInput.svelte";
  import { effectiveAuthRef, isKeyAuthKind, isSelectableSSHCred } from "./authWarning";
  import { api, dbEngineInfo, type ResolvedSettings, type JumpHostOverride, type InheritableSettings } from "./api";
  import { showPrompt } from "./promptModal.svelte.ts";
  import JumpChainEditor from "./JumpChainEditor.svelte";
  import { emptyHopMessage, firstEmptyHop, isEmptyHop } from "./jumpChain";
  import { pathSteps, type PathEnv, type PathStep, type StepValue } from "./pathSteps";
  import PortForwards from "./PortForwards.svelte";
  import BatchPanel from "./BatchPanel.svelte";
  import FleetBar from "./FleetBar.svelte";
  import FleetCards from "./FleetCards.svelte";
  import { folderHostIds, unloadedDynamicUnder } from "./fleetStore.svelte";
  import BatchExecModal from "./BatchExecModal.svelte";
  import ColorPicker from "./ColorPicker.svelte";
  import IconPicker from "./IconPicker.svelte";
  import Icon from "./Icon.svelte";
  import { IconFolder, IconHost, IconLock, IconUser, IconClipboardCopy, IconTerminal, IconMonitor, IconStar, IconGlobe, IconBastion, IconTrash, IconKey, IconVpn, IconKafka, IconDb, IconChevronDown, IconX } from "./iconMap";
  import { contextMenu, type MenuItem } from "./contextMenu.svelte.ts";
  import appIcon from "../assets/images/app-icon-64.png";
  import type { TunnelInfo, NetworkProfileInfo } from "./api";
  import DeleteConfirm from "./DeleteConfirm.svelte";
  import { connectionActions, deleteEach } from "./connectionActions.svelte";
  import { explain as explainConnectError, unwrapRaw as unwrapConnectErr, errMsg } from "./connectErrors";
  import { EventsOn } from "./wailsRuntime";
  import { renderMarkdown } from "./markdown";
  import SearchableSelect from "./SearchableSelect.svelte";
  import KeepassEntryPicker from "./KeepassEntryPicker.svelte";
  import BitwardenEntryPicker from "./BitwardenEntryPicker.svelte";
  import InfisicalEntryPicker from "./InfisicalEntryPicker.svelte";
  import PasswordStrengthMeter from "./PasswordStrengthMeter.svelte";
  import CredentialCreate from "./CredentialCreate.svelte";
  import DynamicEntryDetail from "./DynamicEntryDetail.svelte";
  import { networkProfiles, vpnState } from "./networkProfiles.svelte";
  import KafkaSettingsEditor from "./KafkaSettingsEditor.svelte";
  import { applyKafkaDraft, kafkaDraftFrom, kafkaDraftSame, type KafkaDraft } from "./kafkaDraft";
  import { kafkaEnabledFor, kafkaInheritedFrom } from "./kafkaState.svelte";
  import DbSettingsEditor from "./DbSettingsEditor.svelte";
  import { applyDbDraft, dbDraftError, dbDraftFrom, dbDraftSame, type DbDraft } from "./dbDraft";
  import { dbDefaultFor, dbEnabledFor, dbFolderTargets, dbInheritedFrom } from "./dbState.svelte";
  import { connectionCheck } from "./connectionCheck.svelte";
  import CatalogBanner from "./CatalogBanner.svelte";
  import RecordModeBar from "./RecordModeBar.svelte";
  import { IconUsers, IconLink } from "./iconMap";
  import { unlinkConnection } from "./linkModal.svelte.ts";
  import { catalogs, parseMarker } from "./catalog.svelte";
  import type { CatalogRecordInfo, CatalogSaveResult, CatalogEditInput, CatalogEditForm, CatalogFolderOffer, CatalogSuggestion } from "./api";

  // Populate the Network dropdowns; cached after the first load and
  // refreshed via the network_tunnel_changed event inside the store.
  $effect(() => { networkProfiles.load().catch(() => {}); });

  // The numeric editor fields are typed `string` but bound to <input
  // type="number">, which makes Svelte coerce the value to a number as soon
  // as the user types. Calling .trim() on that threw and killed the save
  // handler before it reached the IPC call - the Save button lit up but
  // clicking it did nothing. Normalise to a trimmed string instead of
  // trusting the declared type.
  function numText(v: string | number | undefined | null): string {
    if (v === undefined || v === null) return "";
    return String(v).trim();
  }

  // Blank means "inherit"; anything else is a whole number of milliseconds,
  // clamped so a typo cannot stall a connect for minutes. 0 is a real value
  // (send the lines back to back), not the same as blank.
  const MAX_INITIAL_COMMAND_DELAY_MS = 60000;
  function parseDelayMs(v: string): number | undefined {
    const t = numText(v);
    if (t === "") return undefined;
    const n = parseInt(t, 10);
    if (isNaN(n) || n < 0) return undefined;
    return Math.min(n, MAX_INITIAL_COMMAND_DELAY_MS);
  }

  // Stable option list for the credential dropdown - same shape both
  // editor instances need. flatGrouped() returns { cred, label } items
  // where `label` includes the folder path so duplicates by name are
  // disambiguated.
  // Credentials offerable as SSH auth. api_token is deliberately excluded:
  // those exist for the dynamic-inventory providers (Proxmox, Hetzner, ...)
  // and cannot authenticate an SSH session, so listing them here only invites
  // a connection that fails at connect time.
  //
  // An api_token already set on a connection stays selectable, so an existing
  // (if broken) config does not silently lose its reference when opened.
  function sshCredOptions(keepId: string | undefined) {
    return credentials
      .flatGrouped()
      .filter((g) => isSelectableSSHCred(g.cred.kind, g.cred.id, keepId))
      .map((g) => ({ value: g.cred.id, label: g.label }));
  }

  // "None" in the connection's credential picker: stored as auth_ref "",
  // which stops the folder's credential from being inherited (the backend
  // resolver turns "" into no credential). The connection's own password
  // is then used, or the user is asked at connect.
  const AUTH_NONE = "__none__";
  function encodeAuthRef(v: string | undefined): string {
    return v === "" ? AUTH_NONE : (v ?? "");
  }
  function decodeAuthRef(v: string): string | undefined {
    return v === AUTH_NONE ? "" : (v || undefined);
  }

  function becomeInherited(folderId: string | null): BecomeInherited {
    const layers: { name: string; settings?: InheritableSettings }[] = [];
    let cur = tree.folderById(folderId);
    let guard = 0;
    while (cur && guard++ < 10000) {
      layers.push({ name: cur.name, settings: cur.settings });
      cur = tree.folderById(cur.parent_id ?? null);
    }
    return becomeInheritedFrom(layers);
  }

  const multiCount = $derived(selection.multiCount());
  const folderMultiCount = $derived(selection.folderMultiCount());
  const dynamicMulti = $derived(selection.selectedDynamicEntries());

  const folder = $derived(selection.selectedFolder());
  // Every SSH host under the selected folder, for its Fleet bar.
  const folderFleetIds = $derived(folder ? folderHostIds(folder.id) : []);
  // Load the cached entries of dynamic subfolders nobody expanded, so the
  // Fleet bar counts and runs on their hosts too (folderFleetIds follows).
  $effect(() => {
    const fid = folder?.id;
    if (!fid) return;
    for (const d of unloadedDynamicUnder(fid)) void tree.loadDynamicEntries(d);
  });
  const conn = $derived(selection.selectedConnection());
  // A session row under the connection is selected in the tree: its own
  // editor shows instead of the connection's.
  const selRow = $derived(conn ? treeSessions.selectedRow(conn.id) : null);


  // Shared catalogs: a catalog record's editor shows where it comes from,
  // locks what the catalog owns, marks the fields the user changed (their
  // local layer) and keeps a refused save's message on screen.
  let catRec = $state<CatalogRecordInfo | null>(null);
  // The row catRec was read for: a slower answer for another row must not
  // drive what this row's editor offers.
  let catRecFor = $state("");
  let saveError = $state<string | null>(null);
  const isCatalogConn = $derived(!!conn?.catalog_id);
  const isCatalogFolder = $derived(!!folder?.catalog_id && !!folder?.remote_uuid);
  // Record mode (writers): the form edits the catalog record itself, for
  // everyone with access to its folder. "My settings" is the default.
  let recordMode = $state(false);
  let recordDoc = $state("");
  let recordPending = $state<CatalogSaveResult | null>(null);
  let recordInput = $state<CatalogEditInput | null>(null);
  let recordSlotNames = $state<Record<string, string>>({});
  let recordResolve = $state<Record<string, string>>({});
  let recordStillLocal = $state<string[]>([]);
  let recordBusy = $state(false);
  // Readers: record mode edits a suggestion (PROTOCOL 6.6) instead of the
  // record; a writer of the record decides on the server.
  const suggestMode = $derived(!!catRec && !catRec.can_write && !!catRec.can_suggest);
  let recordNote = $state("");
  let mySuggestions = $state<CatalogSuggestion[]>([]);
  let suggestionsErr = $state("");
  // The user's open suggestions for the record shown. Not in the feed:
  // asked for whenever the record is shown.
  function loadSuggestions(kind: "folders" | "connections", id: string, gen: number) {
    suggestionsErr = "";
    api.catalogSuggestions(kind, id)
      .then((l) => { if (gen === catRecGen) mySuggestions = l ?? []; })
      .catch((e) => { if (gen === catRecGen) suggestionsErr = errMsg(e); });
  }
  function retrySuggestions() {
    const kind = conn?.catalog_id ? "connections" : "folders";
    const id = conn?.catalog_id ? conn.id : folder?.id;
    if (id) loadSuggestions(kind, id, catRecGen);
  }
  const saveWord = $derived(suggestMode && recordMode ? "Suggest" : "Save");
  // Record mode: the icon picked for the record (null = unchanged). Saved
  // with the record; an image goes to the catalog's image store first.
  let recordIcon = $state<{ image_id: string; name: string | null; color: string | null } | null>(null);
  const recIconShown = $derived(recordIcon ?? { image_id: catRec?.form?.icon_image_id ?? "", name: catRec?.form?.icon_name ?? null, color: catRec?.form?.icon_color ?? null });
  function withRecordIcon(f: CatalogEditForm): CatalogEditForm {
    if (!recordIcon) return f;
    return { ...f, icon_image_id: recordIcon.image_id, icon_name: recordIcon.name, icon_color: recordIcon.color };
  }
  // "Set it on the folder instead": the offer shown before a connection's
  // record save, and once chosen, the fields that go on the folder (a
  // retry after naming new slots goes the same way).
  let recordOffers = $state<CatalogFolderOffer[] | null>(null);
  let recordFolderFields = $state<string[] | null>(null);
  let recordFolderName = $state("");
  let recordOfferAnswered = false;
  // Locked: a catalog row outside record mode.
  const connLocked = $derived(isCatalogConn && !recordMode);
  // Record fields this user keeps over the catalog's (the layer's
  // "_record" part: what a publish did not send). Shown as theirs, with
  // reset, instead of under the catalog's lock.
  const keptRec = $derived(((catRec?.layer as Record<string, unknown> | undefined)?._record ?? {}) as Record<string, unknown>);
  const keptNotes = $derived(connLocked && "notes" in keptRec);
  const keptTags = $derived(connLocked && "tags" in keptRec);
  async function resetKept(field: "notes" | "tags") {
    if (!conn) return;
    try {
      await api.catalogResetRecordField("connections", conn.id, field);
      await tree.load();
      await loadCatRec();
      draftEpoch++;
    } catch (e) {
      toast.err("Reset: " + errMsg(e), 8000);
    }
  }
  const folderLocked = $derived(isCatalogFolder && !recordMode);
  // Back to My settings only when another item is selected: a tree reload
  // hands in a new object for the same row, which must not leave record
  // mode (it happens right after a record save).
  let recordFor = "";
  $effect(() => {
    const key = (conn?.id ?? "") + "|" + (folder?.id ?? "");
    if (key === recordFor) return;
    recordFor = key;
    recordMode = false;
    recordPending = null;
    recordStillLocal = [];
    resetFolderOffer();
  });
  function resetFolderOffer() {
    recordOffers = null;
    recordFolderFields = null;
    recordFolderName = "";
    recordOfferAnswered = false;
  }
  function setRecordMode(on: boolean) {
    if (on === recordMode) return;
    recordMode = on;
    recordPending = null;
    recordInput = null;
    recordSlotNames = {};
    recordResolve = {};
    recordStillLocal = [];
    recordIcon = null;
    recordNote = "";
    resetFolderOffer();
    saveError = null;
    recordDoc = catRec?.form?.doc_md ?? "";
    if (on) takeRecordBase();
    draftEpoch++;
  }
  // What the form is built from: the row (local view) or, in record mode,
  // the catalog record without the user's local layer.
  const connSrc = $derived(conn && recordMode && catRec?.form
    ? { ...conn, name: catRec.form.name, hostname: catRec.form.hostname, notes: catRec.form.notes, tags: catRec.form.tags ?? [], overrides: catRec.form.settings }
    : conn);
  const folderSrc = $derived(folder && recordMode && catRec?.form
    ? { ...folder, name: catRec.form.name, settings: catRec.form.settings }
    : folder);
  async function saveRecord(kind: "folders" | "connections", id: string, edited: CatalogEditForm): Promise<boolean> {
    if (!catRec?.form) return false;
    edited = withRecordIcon(edited);
    const input: CatalogEditInput = recordInput
      ? { ...recordInput, edited, slot_names: recordSlotNames, resolve: recordResolve }
      : { kind, local_id: id, rev: recordBase?.rev ?? catRec.rev, loaded: recordBase?.form ?? catRec.form, edited, accept_rev: 0, resolve: {}, slot_names: recordSlotNames };
    if (suggestMode) return runSuggest(input);
    if (recordFolderFields) return runFolderSave(input);
    // A first save of a connection: offer the folder when it would help
    // the connections next to it, before anything is written.
    if (kind === "connections" && !recordInput && !recordOfferAnswered) {
      try {
        const offers = (await api.catalogFolderOffers(input)) ?? [];
        if (offers.length > 0) {
          recordOffers = offers;
          recordInput = input;
          saveError = null;
          void setEdTab("general");
          return false;
        }
      } catch {
        // No offer: save as asked.
      }
    }
    return runRecordSave(input);
  }
  function answerFolderOffer(onFolder: boolean) {
    const input = recordInput;
    const offers = recordOffers;
    recordOffers = null;
    recordOfferAnswered = true;
    if (!input) return;
    if (onFolder && offers) {
      recordFolderFields = offers.map((o) => o.field);
      recordFolderName = offers[0]?.folder_name ?? "";
      void runFolderSave(input);
    } else {
      recordInput = null;
      void runRecordSave(input);
    }
  }
  // The draft as a record save sent it: typing during the save must not be
  // thrown away when the saved record reloads.
  let recordSentDraft = "";
  function draftSnap(): string {
    return JSON.stringify({ c: editing, f: editingFolder, d: recordDoc, i: recordIcon });
  }
  async function afterRecordSaved(stillLocal: string[], warnings: string[]) {
    const typedMeanwhile = recordSentDraft !== "" && recordSentDraft !== draftSnap();
    recordSentDraft = "";
    recordPending = null;
    recordInput = null;
    recordSlotNames = {};
    recordResolve = {};
    recordStillLocal = stillLocal;
    if (!typedMeanwhile) recordIcon = null;
    resetFolderOffer();
    saveError = null;
    await tree.load();
    await loadCatRec();
    takeRecordBase();
    // Changed during the save: keep the draft (it stays unsaved and is
    // measured against the saved record); otherwise reload it.
    if (!typedMeanwhile) draftEpoch++;
    if (warnings.length) toast.info(warnings.join(" "), 10000);
    showSaved();
  }
  async function runFolderSave(input: CatalogEditInput): Promise<boolean> {
    if (!recordFolderFields) return false;
    recordBusy = true;
    recordSentDraft = draftSnap();
    try {
      const r = await api.catalogRecordSaveOnFolder(input, recordFolderFields);
      if (r.saved) {
        // Saved on the folder, with anything that did not complete said.
        const partial = r.message && r.message !== "set on the folder" ? [r.message] : [];
        await afterRecordSaved(r.record?.still_local ?? [], partial);
        return true;
      }
      if (r.folder?.plan?.need_slots?.length) {
        recordPending = r.folder;
        recordInput = input;
        saveError = null;
        void setEdTab("general");
        return false;
      }
      saveError = r.message ?? "not saved";
      return false;
    } catch (e) {
      saveError = errMsg(e);
      return false;
    } finally {
      recordBusy = false;
    }
  }
  async function runRecordSave(input: CatalogEditInput): Promise<boolean> {
    recordBusy = true;
    recordSentDraft = draftSnap();
    try {
      const r = await api.catalogRecordSave(input);
      if (r.saved) {
        await afterRecordSaved(r.still_local ?? [], (r.warnings ?? []).map((w) => w.message));
        return true;
      }
      if (r.plan?.conflicts?.length || r.plan?.need_slots?.length) {
        recordPending = r;
        recordInput = r.plan.conflicts?.length ? { ...input, accept_rev: r.plan.conflict_rev ?? 0 } : input;
        saveError = null;
        void setEdTab("general");
        return false;
      }
      const fe = (r.field_errors ?? []).map((f) => `${f.path}: ${f.message}`).join("; ");
      saveError = (r.message ?? "not saved") + (fe ? ` (${fe})` : "");
      return false;
    } catch (e) {
      saveError = errMsg(e);
      return false;
    } finally {
      recordBusy = false;
    }
  }
  function retryRecord() {
    if (!recordInput) return;
    const input = { ...recordInput, slot_names: recordSlotNames, resolve: recordResolve };
    void (suggestMode ? runSuggest(input) : recordFolderFields ? runFolderSave(input) : runRecordSave(input));
  }
  // A reader's save: the change goes to the writers as a suggestion and
  // the form goes back to the record as it is.
  async function runSuggest(input: CatalogEditInput): Promise<boolean> {
    recordBusy = true;
    try {
      const r = await api.catalogSuggest(input, recordNote);
      if (r.sent) {
        recordPending = null;
        recordInput = null;
        recordIcon = null;
        recordNote = "";
        saveError = null;
        toast.info(`Suggestion sent to the writers of "${catRec?.folder_name ?? "the folder"}".`, 6000);
        await loadCatRec();
        takeRecordBase();
        recordDoc = catRec?.form?.doc_md ?? "";
        draftEpoch++;
        return true;
      }
      if (r.plan?.conflicts?.length) {
        recordPending = { saved: false, message: r.message, plan: r.plan };
        recordInput = { ...input, accept_rev: r.plan.conflict_rev ?? 0 };
        saveError = null;
        void setEdTab("general");
        return false;
      }
      const fe = (r.field_errors ?? []).map((f) => `${f.path}: ${f.message}`).join("; ");
      saveError = (r.message ?? "not sent") + (fe ? ` (${fe})` : "");
      return false;
    } catch (e) {
      saveError = errMsg(e);
      return false;
    } finally {
      recordBusy = false;
    }
  }
  async function withdrawSuggestion(sid: string) {
    const kind = conn?.catalog_id ? "connections" : "folders";
    const id = conn?.catalog_id ? conn.id : folder?.id;
    if (!id) return;
    try {
      await api.catalogSuggestionWithdraw(kind, id, sid);
      mySuggestions = mySuggestions.filter((x) => x.id !== sid);
      toast.info("Suggestion withdrawn.", 4000);
    } catch (e) {
      toast.err("Withdraw: " + errMsg(e), 8000);
    }
  }
  async function discardRecord() {
    recordPending = null;
    recordIcon = null;
    recordInput = null;
    resetFolderOffer();
    recordSlotNames = {};
    recordResolve = {};
    await loadCatRec();
    takeRecordBase();
    recordDoc = catRec?.form?.doc_md ?? "";
    draftEpoch++;
  }
  let catRecGen = 0;
  // Record mode: the record as it was when editing began. A sync that
  // refreshes catRec meanwhile must not become the base of the save, or a
  // colleague's change would be overwritten without a conflict.
  let recordBase: { rev: number; form: CatalogEditForm } | null = null;
  // Record mode after a reload with no edits in the form: the form shows
  // the record as it is now, so later saves are measured against it. Only
  // when the documentation and the icon are untouched too: with either
  // edited, the old base keeps the conflict with the other writer visible.
  function retakeRecordBaseIfClean() {
    if (recordPending || recordIcon !== null) return;
    if (recordDoc !== (recordBase?.form?.doc_md ?? catRec?.form?.doc_md ?? "")) return;
    takeRecordBase();
    recordDoc = catRec?.form?.doc_md ?? "";
  }
  function takeRecordBase() {
    recordBase = catRec?.form ? { rev: catRec.rev, form: catRec.form } : null;
  }
  async function loadCatRec() {
    const kind = conn?.catalog_id ? "connections" : isCatalogFolder ? "folders" : null;
    const id = conn?.catalog_id ? conn.id : folder?.id;
    if (!kind || !id) { catRec = null; catRecFor = ""; return; }
    // A slower answer for an earlier selection must not land here.
    const gen = ++catRecGen;
    let r: CatalogRecordInfo | null = null;
    try { r = await api.catalogRecord(kind, id); } catch { r = null; }
    if (gen !== catRecGen) return;
    catRec = r;
    catRecFor = id;
    mySuggestions = [];
    suggestionsErr = "";
    if (r?.can_suggest && !r.can_write) loadSuggestions(kind, id, gen);
    if (catalogs.openRecordFor === id) {
      catalogs.openRecordFor = "";
      edTabPref = "general";
      if (r?.can_write && r.form) setRecordMode(true);
    }
    const cid = conn?.catalog_id ?? folder?.catalog_id;
    if (cid && !catalogs.slots[cid]) catalogs.loadSlots(cid);
  }
  $effect(() => {
    void conn?.id; void folder?.id; void conn?.remote_rev; void folder?.remote_rev;
    saveError = null;
    loadCatRec();
  });
  function layerHas(key: string): boolean {
    return !!catRec && Object.prototype.hasOwnProperty.call(catRec.layer ?? {}, key);
  }
  async function resetLayerKey(key: string) {
    if (!catRec || !conn) return;
    const next = { ...(catRec.layer ?? {}) } as Record<string, unknown>;
    delete next[key];
    try {
      await api.catalogSetLayer("connections", conn.id, JSON.stringify(next));
      await tree.load();
      await loadCatRec();
    } catch (e) {
      toast.err("Reset: " + errMsg(e), 8000);
    }
  }
  const credList = $derived(credentials.list);

  // Set of credential ids that reference a KeePass entry, so the auth picker
  // can badge them apart from vault-backed passwords.
  const keepassCredIds = $derived(
    new Set(credList.filter((c) => !!c.config?.keepass_ref).map((c) => c.id)),
  );

  // Same, for Bitwarden-backed credentials.
  const bitwardenCredIds = $derived(
    new Set(credList.filter((c) => !!c.config?.bitwarden_ref).map((c) => c.id)),
  );

  // Credentials that can supply a one-time code: only external items
  // (Bitwarden / KeePass) carry a TOTP secret.
  const otpCredOptions = $derived(
    credList
      .filter((c) => !!c.config?.bitwarden_ref || !!c.config?.keepass_ref)
      .map((c) => ({ value: c.id, label: c.name })),
  );

  // Same, for Infisical-backed credentials.
  const infisicalCredIds = $derived(
    new Set(credList.filter((c) => !!c.config?.infisical_ref).map((c) => c.id)),
  );

  // Whether any KeePass database is registered - the "From KeePass" button is
  // hidden entirely when none is, since it would open an empty picker. Checked
  // on mount and re-checked live when a database is added/removed in Settings
  // (keepass_dbs_changed), so the button appears without an app restart.
  let hasKeepass = $state(false);
  async function refreshHasKeepass() {
    try {
      const dbs = await api.keepassList();
      hasKeepass = (dbs?.length ?? 0) > 0;
    } catch {
      /* leave as-is */
    }
  }
  let keepassChecked = false;
  $effect(() => {
    if (keepassChecked) return;
    keepassChecked = true;
    refreshHasKeepass();
    const off = EventsOn("keepass_dbs_changed", () => refreshHasKeepass());
    return off;
  });

  // Whether any Bitwarden server is registered - same live-gate as KeePass.
  let hasBitwarden = $state(false);
  async function refreshHasBitwarden() {
    try {
      const srvs = await api.bitwardenList();
      hasBitwarden = (srvs?.length ?? 0) > 0;
    } catch {
      /* leave as-is */
    }
  }
  let bitwardenChecked = false;
  $effect(() => {
    if (bitwardenChecked) return;
    bitwardenChecked = true;
    refreshHasBitwarden();
    const off = EventsOn("bitwarden_servers_changed", () => refreshHasBitwarden());
    return off;
  });

  // Whether any Infisical server is registered - same live-gate as the others.
  let hasInfisical = $state(false);
  async function refreshHasInfisical() {
    try {
      const srvs = await api.infisicalList();
      hasInfisical = (srvs?.length ?? 0) > 0;
    } catch {
      /* leave as-is */
    }
  }
  let infisicalChecked = false;
  $effect(() => {
    if (infisicalChecked) return;
    infisicalChecked = true;
    refreshHasInfisical();
    const off = EventsOn("infisical_servers_changed", () => refreshHasInfisical());
    return off;
  });

  // KeePass entry-picker modal. `target` says which editor the chosen entry's
  // auto-created credential should be assigned to.
  let kpPickerOpen = $state(false);
  // "-otp" targets fill the One-time code picker instead of the credential.
  type PickerTarget = "folder" | "connection" | "folder-otp" | "connection-otp";
  let kpPickerTarget = $state<PickerTarget | null>(null);
  // assignPicked puts a credential made from a picked external item into
  // the field the picker was opened for.
  function assignPicked(target: PickerTarget | null, id: string) {
    if (target === "folder" && editingFolder) editingFolder = { ...editingFolder, authRef: id };
    else if (target === "folder-otp" && editingFolder) editingFolder = { ...editingFolder, otpRef: id };
    else if (target === "connection" && editing) editing = { ...editing, authRef: id };
    else if (target === "connection-otp" && editing) editing = { ...editing, otpRef: id };
  }

  function openKeepassPicker(target: PickerTarget) {
    kpPickerTarget = target;
    kpPickerOpen = true;
  }

  async function onKeepassPick(r: {
    db_id: string; entry_uuid: string; field: string;
    is_key: boolean; name: string; username: string;
  }) {
    kpPickerOpen = false;
    try {
      // folder_id null lets the backend file the credential under the
      // auto-created "KeePass" credential folder. It must NOT inherit the
      // connection's folder_id: that id lives in the connection tree (folders),
      // while credential.folder_id references credential_folders - a different
      // namespace, so reusing it hits a foreign-key error.
      const cred = await api.keepassEnsureCredential({
        db_id: r.db_id,
        entry_uuid: r.entry_uuid,
        field: r.field,
        is_key: r.is_key,
        name: r.name,
        username: r.username,
        folder_id: null,
      });
      await credentials.load();
      assignPicked(kpPickerTarget, cred.id);
      toast.ok(`Using KeePass entry "${r.name}"`);
    } catch (e) {
      toast.err("KeePass: " + errMsg(e));
    } finally {
      kpPickerTarget = null;
    }
  }

  // Bitwarden item-picker modal, same shape as the KeePass one.
  let bwPickerOpen = $state(false);
  let bwPickerTarget = $state<PickerTarget | null>(null);

  function openBitwardenPicker(target: PickerTarget) {
    bwPickerTarget = target;
    bwPickerOpen = true;
  }

  async function onBitwardenPick(r: {
    server_id: string; cipher_id: string; field: string;
    is_key: boolean; name: string; username: string;
  }) {
    bwPickerOpen = false;
    try {
      // folder_id null: the backend files the credential under the auto-created
      // "Bitwarden" credential folder. Never pass a connection's folder_id here -
      // same credential_folders vs folders namespace trap as KeePass.
      const cred = await api.bitwardenEnsureCredential({
        server_id: r.server_id,
        cipher_id: r.cipher_id,
        field: r.field,
        is_key: r.is_key,
        name: r.name,
        username: r.username,
        folder_id: null,
      });
      await credentials.load();
      assignPicked(bwPickerTarget, cred.id);
      toast.ok(`Using Bitwarden item "${r.name}"`);
    } catch (e) {
      toast.err("Bitwarden: " + errMsg(e));
    } finally {
      bwPickerTarget = null;
    }
  }

  // Infisical secret-picker modal, same shape as the KeePass / Bitwarden ones.
  let infPickerOpen = $state(false);
  let infPickerTarget = $state<"folder" | "connection" | null>(null);

  function openInfisicalPicker(target: "folder" | "connection") {
    infPickerTarget = target;
    infPickerOpen = true;
  }

  async function onInfisicalPick(r: {
    server_id: string; project_id: string; environment: string;
    secret_path: string; key: string; is_key: boolean; name: string;
  }) {
    infPickerOpen = false;
    try {
      // folder_id null: the backend files the credential under the auto-created
      // "Infisical" credential folder. Never pass a connection's folder_id here -
      // same credential_folders vs folders namespace trap as KeePass / Bitwarden.
      const cred = await api.infisicalEnsureCredential({
        server_id: r.server_id,
        project_id: r.project_id,
        environment: r.environment,
        secret_path: r.secret_path,
        key: r.key,
        is_key: r.is_key,
        name: r.name,
        folder_id: null,
      });
      await credentials.load();
      if (infPickerTarget === "folder" && editingFolder) {
        editingFolder = { ...editingFolder, authRef: cred.id };
      } else if (infPickerTarget === "connection" && editing) {
        editing = { ...editing, authRef: cred.id };
      }
      toast.ok(`Using Infisical secret "${r.name}"`);
    } catch (e) {
      toast.err("Infisical: " + errMsg(e));
    } finally {
      infPickerTarget = null;
    }
  }

  // A pasted "host:port" or "user@host:port" in the Hostname field moves
  // its port and user into their own fields.
  function splitHostField() {
    if (!editing) return;
    const t = splitHostInput(editing.hostname);
    if (t.port === undefined && t.user === undefined) return;
    editing.hostname = t.host;
    if (t.port !== undefined) editing.port = String(t.port);
    if (t.user !== undefined) editing.username = t.user;
  }

  // ----- Folder editing -----

  // autoReconnect tri-state encoded as string for <select> bind:value:
  //   "" = inherit (undefined / null in InheritableSettings)
  //   "on" = true
  //   "off" = false
  let editingFolder = $state<{
    name: string;
    username: string;
    port: string;
    authRef: string;
    otpRef: string;
    jumpHost: JumpHostOverride | undefined;
    colorTag: string;
    autoReconnect: string;
    sensitive: string;
    disabled: string;
    confirmOpen: string;
    shellSsh: string;
    llmSudo: string;
    verbose: string;
    probeLiveness: string;
    keepalive: string;
    networkProfile: string;
    initialCommand: string;
    initialCommandDelay: string;
    becomeUser: string;
    becomeMethod: string;
    becomeAuthRef: string;
    tunnelOnly: string;
    tunnelAutostart: string;
    vncDefault: string;
    kafka: KafkaDraft;
    db: DbDraft;
  } | null>(null);

  // Same api_token exclusion as the connection picker, keyed on the folder's
  // own current value so an existing reference is not dropped on open.
  // A catalog folder's credential may be a slot marker: shown by the
  // slot's name, like on a connection.
  const folderCredOptions = $derived([
    ...recordSlotOptions(editingFolder?.authRef),
    ...(parseMarker(editingFolder?.authRef) ? [{ value: editingFolder!.authRef, label: catalogs.markerLabel(editingFolder!.authRef) ?? "catalog placeholder" }] : []),
    ...sshCredOptions(editingFolder?.authRef).filter((o) => !parseMarker(o.value)),
  ]);



  // network_profile_id tri-state for <select>: "" = inherit,
  // "__direct__" = explicit direct (stored as ""), else profile id.
  function encodeNetProfile(v: string | undefined): string {
    if (v === undefined) return "";
    if (v === "") return "__direct__";
    return v;
  }
  function decodeNetProfile(s: string): string | undefined {
    if (s === "") return undefined;
    if (s === "__direct__") return "";
    return s;
  }

  // Unsaved-edit guard: the tree, the editor tabs and the rest ask before
  // a navigation would drop the draft (unsaved.svelte.ts). Discard bumps
  // the epoch so both draft effects below reload from the stored values.
  let draftEpoch = $state(0);
  let draftConnId: string | null = null;
  let draftConnEpoch = 0;
  let draftFolderId: string | null = null;
  let draftFolderEpoch = 0;
  // The stored values each draft started from: what "the user changed it"
  // is measured against when the same item reloads.
  let draftConnOrig: Record<string, unknown> | null = null;
  let draftFolderOrig: Record<string, unknown> | null = null;
  // While a save runs: the draft it sent. Reloads meanwhile leave the
  // draft alone (they may still carry the old values, and the save may
  // fail); once it succeeded, one reconcile runs against what it sent, so
  // a field changed back during the save (B saved, then A again) stays A.
  let draftConnSent: Record<string, unknown> | null = null;
  let draftFolderSent: Record<string, unknown> | null = null;
  let draftConnMergeBase: Record<string, unknown> | null = null;
  let draftFolderMergeBase: Record<string, unknown> | null = null;
  let draftReconcile = $state(0);
  const snapDraft = (d: object) => JSON.parse(JSON.stringify(d)) as Record<string, unknown>;
  // Not while a save runs: its reload would bring back what was discarded.
  function discardDraft() {
    if (connSaving || folderSaving) return;
    // Record mode keeps the documentation and icon outside the drafts.
    if (recordMode) {
      recordDoc = catRec?.form?.doc_md ?? "";
      recordIcon = null;
    } else {
      passwordInput = "";
      vncPasswordInput = "";
    }
    draftEpoch++;
  }
  function edited(cur: object | null, orig: Record<string, unknown> | null): boolean {
    return !!cur && !!orig && JSON.stringify(cur) !== JSON.stringify(orig);
  }
  // Same item reloaded while edits are open: a field the user changed keeps
  // its value, every other field takes the refreshed one (a sync may have
  // changed it), so Save does not write stale values back.
  // The Database and Kafka drafts are groups of separate settings, merged
  // field by field (their lists stay whole); any other field is one value.
  const NESTED_DRAFTS = new Set(["db", "kafka"]);
  function mergeDraft<T extends object>(cur: T, orig: Record<string, unknown>, fresh: T): T {
    const out = { ...fresh } as Record<string, unknown>;
    const c = cur as Record<string, unknown>;
    for (const k of Object.keys(out)) {
      if (JSON.stringify(c[k]) === JSON.stringify(orig[k])) continue;
      const isGroup = NESTED_DRAFTS.has(k) && [c[k], orig[k], out[k]].every((v) => !!v && typeof v === "object" && !Array.isArray(v));
      out[k] = isGroup
        ? mergeDraft(c[k] as object, orig[k] as Record<string, unknown>, out[k] as object)
        : c[k];
    }
    return out as T;
  }
  $effect(() => registerUnsaved({
    label: () => conn?.name ?? folder?.name ?? "",
    dirty: () => (!!conn && dirty) || (!conn && !!folder && folderDirty),
    busy: () => connSaving || folderSaving,
    save: () => (conn ? saveConn() : folder ? saveFolder() : Promise.resolve(true)),
    discard: discardDraft,
  }));

  $effect(() => {
    void draftReconcile;
    if (folder) {
      // A save of this folder is running: its own result settles the draft.
      if (draftFolderSent && folder.id === draftFolderId && draftEpoch === draftFolderEpoch) return;
      const base = draftFolderMergeBase ?? draftFolderOrig;
      draftFolderMergeBase = null;
      const keep = folder.id === draftFolderId && draftEpoch === draftFolderEpoch && untrack(() => edited(editingFolder, base));
      draftFolderId = folder.id;
      draftFolderEpoch = draftEpoch;
      void recordMode;
      const fsrc = folderSrc ?? folder;
      const fresh = {
        name: fsrc.name,
        username: fsrc.settings.username ?? "",
        port: fsrc.settings.port?.toString() ?? "",
        authRef: fsrc.settings.auth_ref ?? "",
        otpRef: fsrc.settings.otp_ref ?? "",
        jumpHost: fsrc.settings.jump_host,
        colorTag: fsrc.settings.color_tag ?? "",
        autoReconnect: encodeBool(fsrc.settings.auto_reconnect),
        sensitive: encodeBool(fsrc.settings.sensitive),
        disabled: encodeBool(fsrc.settings.disabled),
        confirmOpen: encodeBool(fsrc.settings.confirm_open),
        shellSsh: encodeBool(fsrc.settings.shell_ssh),
        llmSudo: encodeBool(fsrc.settings.llm_sudo),
        verbose: encodeBool(fsrc.settings.verbose),
        probeLiveness: encodeBool(fsrc.settings.probe_liveness),
        keepalive: fsrc.settings.keepalive_interval !== undefined
          ? String(fsrc.settings.keepalive_interval)
          : "",
        networkProfile: encodeNetProfile(fsrc.settings.network_profile_id),
        initialCommand: fsrc.settings.initial_command ?? "",
        becomeUser: fsrc.settings.become_user ?? "",
        becomeMethod: encodeBecomeMethod(fsrc.settings),
        becomeAuthRef: encodeBecomeAuth(fsrc.settings),
        initialCommandDelay:
          fsrc.settings.initial_command_line_delay_ms !== undefined
            ? String(fsrc.settings.initial_command_line_delay_ms)
            : "",
        tunnelOnly: encodeBool(fsrc.settings.tunnel_only),
        tunnelAutostart: encodeBool(fsrc.settings.tunnel_autostart),
        vncDefault: encodeBool(fsrc.settings.vnc_default),
        kafka: kafkaDraftFrom(fsrc.settings),
        db: dbDraftFrom(fsrc.settings),
      };
      const prev = untrack(() => editingFolder);
      editingFolder = keep && prev && base ? mergeDraft(prev, base, fresh) : fresh;
      draftFolderOrig = JSON.parse(JSON.stringify(fresh));
      if (recordMode && !keep) untrack(retakeRecordBaseIfClean);
    } else {
      editingFolder = null;
    }
  });

  // Mirrors the connection `dirty` derived so the folder editor shows
  // the same unsaved-changes affordance (Save * / warn on switch).
  const folderDirty = $derived.by(() => {
    if (!folder || !editingFolder) return false;
    const fsrc = folderSrc ?? folder;
    const s = fsrc.settings ?? {};
    return (
      (recordMode && recordDoc !== (catRec?.form?.doc_md ?? "")) ||
      (recordMode && recordIcon !== null) ||
      editingFolder.name !== fsrc.name ||
      editingFolder.username !== (s.username ?? "") ||
      numText(editingFolder.port) !== (s.port?.toString() ?? "") ||
      editingFolder.authRef !== (s.auth_ref ?? "") ||
      editingFolder.otpRef !== (s.otp_ref ?? "") ||
      editingFolder.colorTag !== (s.color_tag ?? "") ||
      editingFolder.autoReconnect !== encodeBool(s.auto_reconnect) ||
      editingFolder.sensitive !== encodeBool(s.sensitive) ||
      editingFolder.disabled !== encodeBool(s.disabled) ||
      editingFolder.confirmOpen !== encodeBool(s.confirm_open) ||
      editingFolder.shellSsh !== encodeBool(s.shell_ssh) ||
      editingFolder.llmSudo !== encodeBool(s.llm_sudo) ||
      editingFolder.verbose !== encodeBool(s.verbose) ||
      editingFolder.probeLiveness !== encodeBool(s.probe_liveness) ||
      editingFolder.tunnelOnly !== encodeBool(s.tunnel_only) ||
      editingFolder.tunnelAutostart !== encodeBool(s.tunnel_autostart) ||
      editingFolder.vncDefault !== encodeBool(s.vnc_default) ||
      !kafkaDraftSame(editingFolder.kafka, s) ||
      !dbDraftSame(editingFolder.db, s) ||
      numText(editingFolder.keepalive) !== (s.keepalive_interval !== undefined ? String(s.keepalive_interval) : "") ||
      editingFolder.networkProfile !== encodeNetProfile(s.network_profile_id) ||
      editingFolder.initialCommand !== (s.initial_command ?? "") ||
      editingFolder.becomeUser !== (s.become_user ?? "") ||
      editingFolder.becomeMethod !== encodeBecomeMethod(s) ||
      editingFolder.becomeAuthRef !== encodeBecomeAuth(s) ||
      numText(editingFolder.initialCommandDelay) !==
        (s.initial_command_line_delay_ms !== undefined
          ? String(s.initial_command_line_delay_ms)
          : "") ||
      JSON.stringify(editingFolder.jumpHost ?? null) !== JSON.stringify(s.jump_host ?? null)
    );
  });

  let folderSaving = $state(false);
  async function saveFolder(): Promise<boolean> {
    // Not while a placeholder switch runs: the field still shows the old
    // credential and would be saved over the catalog's item.
    if (!folder || !editingFolder || folderSaving) return false;
    if (slotBinding) {
      toast.info("A placeholder is being switched to the catalog's item; save again when it is done");
      return false;
    }
    const dbErr = dbDraftError(editingFolder.db);
    if (dbErr) {
      toast.err(dbErr);
      return false;
    }
    const emptyHop = firstEmptyHop(editingFolder.jumpHost);
    if (emptyHop) {
      toast.err(emptyHopMessage(emptyHop));
      return false;
    }
    folderSaving = true;
    draftFolderSent = snapDraft(editingFolder);
    const settings = { ...(folderSrc ?? folder).settings };
    settings.username = editingFolder.username.trim() || undefined;
    {
      const p = numText(editingFolder.port);
      const n = p === "" ? NaN : parseInt(p, 10);
      settings.port = isNaN(n) ? undefined : n;
    }
    settings.auth_ref = editingFolder.authRef || undefined;
    settings.otp_ref = editingFolder.otpRef || undefined;
    settings.jump_host = editingFolder.jumpHost;
    settings.color_tag = editingFolder.colorTag || (isCatalogFolder && !recordMode ? "" : undefined);
    settings.auto_reconnect = decodeBool(editingFolder.autoReconnect);
    settings.sensitive = decodeBool(editingFolder.sensitive);
    // Disabled is the user's own: never part of a catalog record edit.
    settings.disabled = recordMode ? undefined : decodeBool(editingFolder.disabled);
    settings.confirm_open = recordMode ? undefined : decodeBool(editingFolder.confirmOpen);
    settings.shell_ssh = recordMode ? undefined : decodeBool(editingFolder.shellSsh);
    settings.llm_sudo = recordMode ? undefined : decodeBool(editingFolder.llmSudo);
    settings.verbose = decodeBool(editingFolder.verbose);
    settings.probe_liveness = decodeBool(editingFolder.probeLiveness);
    settings.tunnel_only = decodeBool(editingFolder.tunnelOnly);
    settings.tunnel_autostart = decodeBool(editingFolder.tunnelAutostart);
    settings.vnc_default = decodeBool(editingFolder.vncDefault);
    applyKafkaDraft(settings, editingFolder.kafka);
    if (recordMode) settings.kafka_in_tree = undefined; // the user's own, like Disabled
    applyDbDraft(settings, editingFolder.db);
    {
      const k = numText(editingFolder.keepalive);
      if (k === "") {
        settings.keepalive_interval = undefined;
      } else {
        const n = parseInt(k, 10);
        settings.keepalive_interval = isNaN(n) ? undefined : n;
      }
    }
    settings.network_profile_id = decodeNetProfile(editingFolder.networkProfile);
    settings.initial_command = editingFolder.initialCommand.trim() || undefined;
    saveBecome(settings, editingFolder);
    settings.initial_command_line_delay_ms = parseDelayMs(editingFolder.initialCommandDelay);
    let ok = false;
    try {
      if (recordMode && catRec?.form) {
        ok = await saveRecord("folders", folder.id, { ...catRec.form, name: editingFolder.name, settings, doc_md: recordDoc });
        return ok;
      }
      await api.foldersUpdate({ id: folder.id, name: editingFolder.name, settings });
      await tree.load();
      showSaved();
      ok = true;
      return true;
    } catch (e: any) {
      saveError = errMsg(e);
      toast.err(`Save failed: ${errMsg(e)}`, 8000);
      return false;
    } finally {
      folderSaving = false;
      // As in saveConn: reconcile once, against what was sent on success,
      // against the values from before the save on failure.
      if (ok) draftFolderMergeBase = draftFolderSent;
      draftFolderSent = null;
      draftReconcile++;
    }
  }

  async function addSubfolder() {
    if (!folder) return;
    const name = await showPrompt("Subfolder name?");
    if (!name?.trim()) return;
    const created = await api.foldersCreate({ name: name.trim(), parentId: folder.id });
    await tree.load();
    // reveal, not select: selecting alone leaves the row hidden when the
    // parent folder is collapsed.
    if (created?.id) view.reveal("folder", created.id);
    else selection.select({ kind: "folder", id: folder.id });
  }

  async function addConnectionHere() {
    if (!folder) return;
    const name = await showPrompt("Connection name? (a label for the tree)");
    if (!name?.trim()) return;
    const host = await showPrompt("Hostname? (host, host:port or user@host:port)", { allowEmpty: true });
    if (host === null) return;
    const target = splitHostInput(host);
    const conn = await api.connectionsCreate({ folderId: folder.id, name: name.trim(), hostname: target.host, overrides: hostOverrides(target) });
    await tree.load();
    selection.select({ kind: "connection", id: (conn as any).id });
  }

  // ----- Connection editing -----

  let resolved = $state<ResolvedSettings | null>(null);
  // Answers can come in another order than they were asked for: only the last
  // one asked for counts, or the header shows another connection's login.
  let resolveSeq = 0;
  async function resolveNow(id: string) {
    const seq = ++resolveSeq;
    try {
      const r = await api.connectionsResolve(id);
      if (seq !== resolveSeq) return;
      resolved = r;
      resolveErr = null;
    } catch (e) {
      if (seq === resolveSeq) resolveErr = String(e);
    }
  }

  // This connection's tunnel, when it is a tunnel-only connection; the
  // header then offers Start / Stop tunnel ahead of Open terminal.
  const connTunnel = $derived(conn && tunnels.isTunnel(conn.id) ? tunnels.byConnection(conn.id) : undefined);

  // A setting as the folder chain from folderId upwards sets it (the value
  // an "(inherit)" choice gets), with the name of the folder that sets it.
  // Walked live from the tree so the editor reacts to a select before
  // anything is saved.
  function inheritedSetting(folderId: string | null | undefined, key: string): { value: any; from: string | null } {
    for (let i = 0; i < 10000 && folderId; i++) {
      const f = tree.folderById(folderId);
      if (!f) break;
      const v = (f.settings as any)?.[key];
      if (v !== undefined && v !== null && v !== "") return { value: v, from: f.name };
      folderId = f.parent_id;
    }
    return { value: undefined, from: null };
  }
  function inheritedTunnelOnly(folderId: string | null | undefined): boolean {
    return !!inheritedSetting(folderId, "tunnel_only").value;
  }

  // ----- Editor tabs -----
  // One set of tabs for the connection and the folder editor, so a setting
  // sits in the same place in both. The last tab picked is kept (per
  // viewer, browser storage); a tab the current item lacks falls back to
  // General.
  // Database and Kafka share one Services tab; "db" / "kafka" (a stored
  // pick, a tree row asking for its settings) land there.
  type EdTab = "general" | "connection" | "terminal" | "forwards" | "vnc" | "services" | "advanced";
  const ED_TAB_KEY = "ssh-tool.editor.tab";
  function edTabOf(t: string | null | undefined): EdTab | null {
    if (!t) return null;
    return (t === "db" || t === "kafka" ? "services" : t) as EdTab;
  }
  let edTabPref = $state<EdTab>((() => {
    try { return edTabOf(localStorage.getItem(ED_TAB_KEY)) || "general"; } catch { return "general"; }
  })());
  async function setEdTab(t: EdTab) {
    // Only a sub-form inside the tab (the forward form) is lost here; the
    // connection draft itself survives a tab switch.
    if (!(await confirmLeave(["tab"]))) return;
    view.editorTabForce = null;
    edTabPref = t;
    try { localStorage.setItem(ED_TAB_KEY, t); } catch { /* private window */ }
  }

  // "Add database..." from a menu: on in the draft of that connection only.
  $effect(() => {
    const id = view.switchOnDb;
    if (!id || !editing || conn?.id !== id) return;
    view.switchOnDb = null;
    if (editing.db.enabled !== "on") editing = { ...editing, db: { ...editing.db, enabled: "on" } };
  });

  // "Double-click opens": one choice over four stored flags (tunnel_only,
  // vnc_default, kafka_default, db_default), so they can no longer be on
  // together with one silently winning. The editor writes exactly one of
  // them on; a row that has several on from before resolves Tunnel > VNC >
  // Kafka > Database > Terminal, the order connectDefault checks them in.
  type OpenAs = "" | "terminal" | "tunnel" | "vnc" | "kafka" | "db";
  function openAsLabel(m: OpenAs): string {
    return m === "tunnel" ? "Tunnel" : m === "vnc" ? "VNC console" : m === "kafka" ? "Kafka" : m === "db" ? "Database" : "Terminal";
  }
  // The service choices of "Double-click opens", the ones that are on
  // first: the switched-off (greyed) ones sink to the bottom.
  function openAsServices(on: { vnc: boolean; kafka: boolean; db: boolean }, scope: "conn" | "folder") {
    const off = (what: string) => (scope === "conn" ? `turn ${what} on first` : `${what} is not on for this folder`);
    const list = [
      { value: "vnc", label: "VNC console", on: on.vnc, off: off("VNC") },
      { value: "kafka", label: "Kafka", on: on.kafka, off: off("Kafka") },
      { value: "db", label: "Database", on: on.db, off: off("the database") },
    ];
    return [...list.filter((o) => o.on), ...list.filter((o) => !o.on)];
  }
  function inheritedOpenAs(folderId: string | null | undefined): { mode: OpenAs; from: string | null } {
    const t = inheritedSetting(folderId, "tunnel_only");
    if (t.value) return { mode: "tunnel", from: t.from };
    const v = inheritedSetting(folderId, "vnc_default");
    const on = inheritedSetting(folderId, "vnc_enabled");
    if (v.value && on.value) return { mode: "vnc", from: v.from };
    const k = inheritedSetting(folderId, "kafka_default");
    const kOn = inheritedSetting(folderId, "kafka_enabled");
    if (k.value && kOn.value) return { mode: "kafka", from: k.from };
    const d = inheritedSetting(folderId, "db_default");
    const dOn = inheritedSetting(folderId, "db_enabled");
    if (d.value && dOn.value) return { mode: "db", from: d.from };
    return { mode: "terminal", from: t.from ?? v.from ?? k.from ?? d.from };
  }
  function openAsOf(
    tunnelOnly: string, vncDefault: string, kafkaDefault: string, dbDefault: string,
    inh: OpenAs, vncOn: boolean, kafkaOn: boolean, dbOn: boolean,
  ): OpenAs {
    if (tunnelOnly === "" && vncDefault === "" && kafkaDefault === "" && dbDefault === "") return "";
    const tunnel = tunnelOnly === "on" || (tunnelOnly === "" && inh === "tunnel");
    if (tunnel) return "tunnel";
    const vnc = vncDefault === "on" || (vncDefault === "" && inh === "vnc");
    if (vnc && vncOn) return "vnc";
    const kafka = kafkaDefault === "on" || (kafkaDefault === "" && inh === "kafka");
    if (kafka && kafkaOn) return "kafka";
    const db = dbDefault === "on" || (dbDefault === "" && inh === "db");
    return db && dbOn ? "db" : "terminal";
  }
  function openAsFlags(m: OpenAs): { tunnelOnly: string; vncDefault: string; kafkaDefault: string; dbDefault: string } {
    const off = { tunnelOnly: "off", vncDefault: "off", kafkaDefault: "off", dbDefault: "off" };
    if (m === "tunnel") return { ...off, tunnelOnly: "on" };
    if (m === "vnc") return { ...off, vncDefault: "on" };
    if (m === "kafka") return { ...off, kafkaDefault: "on" };
    if (m === "db") return { ...off, dbDefault: "on" };
    if (m === "terminal") return off;
    return { tunnelOnly: "", vncDefault: "", kafkaDefault: "", dbDefault: "" };
  }

  // Tunnel state words and colour, shared by the header pill and the
  // Forwards tab.
  function tunnelTone(t: TunnelInfo): string {
    if (t.state === "error") return "bad";
    if (t.state === "connected") return t.degraded ? "warn" : "ok";
    if (t.state === "stopped") return "idle";
    return "warn";
  }
  function tunnelText(t: TunnelInfo): string {
    const fw = t.forwards ?? [];
    const listening = fw.filter((f) => f.state === "listening").length;
    if (t.state === "connected") return `tunnel up, ${listening}/${fw.length} listening`;
    if (t.state === "error") return "tunnel failed";
    if (t.state === "stopped") return "tunnel stopped";
    return `tunnel ${t.state}`;
  }
  let resolveErr = $state<string | null>(null);
  let editing = $state<{
    name: string;
    hostname: string;
    notes: string;
    username: string;
    port: string;
    authRef: string;
    otpRef: string;
    jumpHost: JumpHostOverride | undefined;
    colorTag: string;
    autoReconnect: string;
    sensitive: string;
    disabled: string;
    confirmOpen: string;
    shellSsh: string;
    llmSudo: string;
    verbose: string;
    keepalive: string;
    vncEnabled: string;
    vncPort: string;
    vncTunnel: string;
    vncDefault: string;
    networkProfile: string;
    initialCommand: string;
    initialCommandDelay: string;
    becomeUser: string;
    becomeMethod: string;
    becomeAuthRef: string;
    tunnelOnly: string;
    tunnelAutostart: string;
    kafka: KafkaDraft;
    db: DbDraft;
    localShellKind: string;
    localShellDir: string;
    openHidden: boolean;
    tags: string[];
  } | null>(null);

  // "Start tunnel on app launch" only means something for a tunnel, so the
  // editors show it only while Tunnel only is in effect.
  const connTunnelOnly = $derived(
    !!editing && (editing.tunnelOnly === "on" ||
      (editing.tunnelOnly === "" && inheritedTunnelOnly(conn?.folder_id)))
  );
  const folderTunnelOnly = $derived(
    !!editingFolder && (editingFolder.tunnelOnly === "on" ||
      (editingFolder.tunnelOnly === "" && inheritedTunnelOnly(folder?.parent_id)))
  );

  // The tabs this kind of connection has: a web bookmark is one page, a
  // local shell has no SSH settings.
  type EdTabDef = { id: EdTab; label: string; warn?: string };
  const edTabs = $derived.by((): EdTabDef[] => {
    if (!conn) return [];
    if (isWeb) return [{ id: "general", label: "General" }];
    if (isLocal) return [{ id: "general", label: "General" }, { id: "terminal", label: "Terminal" }];
    const t = connTunnel;
    const warn = t?.state === "error" ? "The tunnel failed" : t?.degraded ? "A forward is not listening" : undefined;
    const tabs: EdTabDef[] = [
      { id: "general", label: "General" },
      { id: "connection", label: "Connection" },
      { id: "terminal", label: "Terminal" },
      { id: "forwards", label: connTunnelOnly ? "Forwards & tunnel" : "Forwards", warn },
    ];
    if (!isMobile) tabs.push({ id: "vnc", label: "VNC" });
    tabs.push({ id: "services", label: "Services" });
    tabs.push({ id: "advanced", label: "Advanced" });
    return tabs;
  });
  function tabWith(force: string | null): EdTab {
    const forced = edTabOf(force);
    if (forced && edTabs.some((t) => t.id === forced)) return forced;
    return edTabs.some((t) => t.id === edTabPref) ? edTabPref : "general";
  }
  const edTab = $derived.by<EdTab>(() => tabWith(view.editorTabForce));
  view.editorTabFor = (force) => tabWith(force);
  // For view.forceEditorTab: which tab a forced change would leave.
  $effect(() => {
    view.editorTabShown = conn ? edTab : null;
  });

  function folderPathOf(folderId: string | null | undefined): string {
    const names: string[] = [];
    for (let i = 0; i < 10000 && folderId; i++) {
      const f = tree.folderById(folderId);
      if (!f) break;
      names.unshift(f.name);
      folderId = f.parent_id;
    }
    return names.join(" / ");
  }

  // Header: who and where, and what is running for this connection.
  const headSub = $derived.by(() => {
    if (!conn) return "";
    const path = folderPathOf(conn.folder_id);
    let target = "";
    if (isLocal) target = "local shell";
    else if (isWeb) target = conn.hostname;
    else {
      const user = resolved?.username ?? (editing?.username || "");
      const port = resolved?.port ?? 22;
      target = `${user ? user + "@" : ""}${conn.hostname}${port !== 22 ? ":" + port : ""}`;
    }
    return path ? `${target} - ${path}` : target;
  });
  // The stage a tunnel's connect is at (VPN, TCP dial, handshake), from
  // the same connect_progress events a terminal connect shows on its
  // button. Subscribed for as long as the connection has a tunnel, not
  // only once the list says "connecting": the first stage is sent right
  // at the start, before the tunnel list is refreshed. Keyed on the id (a
  // tree reload hands out a new conn object); shown only while dialing.
  let tunnelStage = $state("");
  const tunnelDialing = $derived(!!connTunnel && (connTunnel.state === "connecting" || connTunnel.state === "reconnecting"));
  const tunnelWatchId = $derived(connTunnel ? (conn?.id ?? "") : "");
  $effect(() => {
    const id = tunnelWatchId;
    tunnelStage = "";
    if (!id) return;
    return EventsOn(`connect_progress:${id}`, (stage: string) => { tunnelStage = stage; });
  });
  // A finished attempt leaves no stale stage for the next one.
  $effect(() => { if (!tunnelDialing) tunnelStage = ""; });
  const headPill = $derived.by((): { tone: string; text: string; title: string } | null => {
    if (!conn || isWeb) return null;
    if (connTunnel) {
      const text = tunnelText(connTunnel);
      return { tone: tunnelTone(connTunnel), text: tunnelDialing && tunnelStage ? `${text}: ${tunnelStage}` : text, title: connTunnel.error ?? "" };
    }
    const open = sessions.tabs.filter((t) => t.connectionId === conn.id && t.status === "connected").length;
    if (open > 0) return { tone: "ok", text: open === 1 ? "connected" : `${open} sessions`, title: "Open terminal sessions on this connection" };
    return null;
  });

  // "Double-click opens" for the connection being edited.
  const connInhOpenAs = $derived(inheritedOpenAs(conn?.folder_id));
  const connKafkaOn = $derived(
    !!editing && (editing.kafka.enabled === "on" ||
      (editing.kafka.enabled === "" && kafkaInheritedFrom(conn?.folder_id)))
  );
  const vncInheritedOn = $derived(!!inheritedSetting(conn?.folder_id, "vnc_enabled").value);
  const connVncOn = $derived(
    !!editing && (editing.vncEnabled === "on" ||
      (editing.vncEnabled === "" && !!inheritedSetting(conn?.folder_id, "vnc_enabled").value))
  );
  const connDbOn = $derived(
    !!editing && (editing.db.enabled === "on" ||
      (editing.db.enabled === "" && dbInheritedFrom(conn?.folder_id, "db_enabled") === true))
  );
  const connOpenAs = $derived<OpenAs>(
    editing ? openAsOf(editing.tunnelOnly, editing.vncDefault, editing.kafka.def, editing.db.def, connInhOpenAs.mode, connVncOn, connKafkaOn, connDbOn) : ""
  );
  function setConnOpenAs(m: OpenAs) {
    if (!editing) return;
    const { kafkaDefault, dbDefault, ...flags } = openAsFlags(m);
    editing = { ...editing, ...flags, kafka: { ...editing.kafka, def: kafkaDefault }, db: { ...editing.db, def: dbDefault } };
  }
  const connInhAutostart = $derived(inheritedSetting(conn?.folder_id, "tunnel_autostart"));

  // Jump chain as cards: this computer, each hop with its connection's
  // icon, then this host. The editor opens on demand.
  let chainEditOpen = $state(false);
  type ChainHop = { label: string; title: string; conn: ReturnType<typeof tree.connectionById> | null; empty?: boolean; marker?: string };
  // selfId: a chain that reaches this connection ends there (the resolver
  // dials it directly; a folder sending its hosts through it, say).
  function chainHops(spec: any, selfId?: string): ChainHop[] {
    const out: ChainHop[] = [];
    for (let cur = spec, i = 0; cur && i < 100; cur = cur.via, i++) {
      if (selfId && cur.connection_id && tree.canonicalHop(cur.connection_id) === selfId) break;
      if (isEmptyHop(cur)) {
        // Shown, not skipped: a blank hop still sits in the chain until
        // it is removed, and connecting refuses it.
        out.push({ label: "empty hop", title: "This hop has no host. Open Edit chain to fill it in or remove it.", conn: null, empty: true });
      } else if (parseMarker(cur.connection_id)) {
        // A catalog jump host placeholder: the user's own bastion, not
        // chosen yet (a deleted connection looked the same before).
        out.push({ label: tree.jumpRefLabel(cur.connection_id), title: "A catalog placeholder for a jump host of your own. Click to bind it.", conn: null, marker: cur.connection_id });
      } else if (cur.connection_id) {
        const c = tree.connectionById(tree.canonicalHop(cur.connection_id)) ?? null;
        out.push({ label: tree.jumpRefLabel(cur.connection_id), title: c?.hostname ?? "", conn: c });
      } else if (cur.hostname) {
        out.push({ label: cur.hostname, title: `${cur.username ? cur.username + "@" : ""}${cur.hostname}${cur.port ? ":" + cur.port : ""}`, conn: null });
      }
    }
    return out;
  }
  const connChainState = $derived.by((): { hops: ChainHop[]; note: string } => {
    if (!conn || !editing) return { hops: [], note: "" };
    const own = editing.jumpHost;
    if (own) {
      if (own.kind === "none") return { hops: [], note: "No jump host: the folder's chain is cleared for this connection." };
      const hops = chainHops((own as any).chain, conn.id);
      return { hops, note: hops.length ? "Set on this connection." : "Direct, no jump host." };
    }
    const inh = tree.inheritedFieldForConnection(conn.id, "jump_host");
    const v = inh.value as any;
    if (inh.from && v?.kind === "chain") {
      const hops = chainHops(v.chain, conn.id);
      // The inherited chain runs through this connection itself: it is the
      // bastion of that folder and is dialled directly.
      if (!hops.length && v.chain) return { hops, note: `Direct: ${inh.from.name} sends its connections through this one.` };
      return { hops, note: `Jump host${hops.length === 1 ? "" : "s"} from ${inh.from.name}.` };
    }
    if (inh.from && v?.kind === "none") return { hops: [], note: `Direct: ${inh.from.name} clears the chain.` };
    return { hops: [], note: "Direct, no jump host." };
  });
  // The network profile the first hop dials through, drawn ahead of the
  // chain. Mirrors the backend (resolver.ExpandJumpRefs): the connection's
  // own value, else its folders' ("" = Direct, which stops the walk -
  // inheritedFieldForConnection would skip over it), else, when none is
  // set at all, the profile of the bastion that supplies the first hop.
  function folderSetting(folderId: string | null, key: "network_profile_id" | "jump_host"): { v: any; from: string } | undefined {
    let f = tree.folderById(folderId);
    for (let i = 0; f && i < 10000; i++) {
      const v = (f.settings as any)?.[key];
      if (v !== undefined && v !== null) return { v, from: f.name };
      f = tree.folderById(f.parent_id ?? null);
    }
    return undefined;
  }
  // The network a chain's first hop adopts from the connection (or
  // inventory host) it references, recursing through that one's chain.
  // selfId: a chain that starts at the connection itself supplies no
  // first hop (the resolver cuts it), so no network either.
  function bastionNet(spec: any, depth = 0, selfId?: string): { id: string; from: string } | undefined {
    const raw: string | undefined = spec?.connection_id;
    if (!raw || depth > 16) return undefined;
    // A linked or pinned inventory host is its connection (canonicalHop).
    const ref = tree.canonicalHop(raw);
    if (selfId && ref === selfId) return undefined;
    const name = tree.jumpRefLabel(ref);
    let own: any;
    let folderId: string | null;
    if (ref.startsWith("dyn:")) {
      const rest = ref.slice(4);
      folderId = rest.slice(0, rest.indexOf("/"));
    } else {
      const c = tree.connectionById(ref);
      if (!c) return undefined;
      own = c.overrides;
      folderId = c.folder_id ?? null;
    }
    const net = own?.network_profile_id ?? folderSetting(folderId, "network_profile_id")?.v;
    if (net !== undefined && net !== null) return { id: net, from: `bastion ${name}` };
    const jh = own?.jump_host ?? folderSetting(folderId, "jump_host")?.v;
    return jh?.kind === "chain" ? bastionNet(jh.chain, depth + 1) : undefined;
  }
  const connNet = $derived.by((): { np: NetworkProfileInfo | null; id: string; from: string } | null => {
    if (!conn || !editing) return null;
    let id: string | undefined;
    let from = "";
    if (editing.networkProfile === "__direct__") return null;
    if (editing.networkProfile) id = editing.networkProfile;
    else {
      const inh = folderSetting(conn.folder_id ?? null, "network_profile_id");
      if (inh) { id = inh.v; from = inh.from; }
      else {
        const jh = editing.jumpHost ?? folderSetting(conn.folder_id ?? null, "jump_host")?.v;
        const b = jh?.kind === "chain" ? bastionNet((jh as any).chain, 0, conn.id) : undefined;
        if (b) { id = b.id; from = b.from; }
      }
    }
    if (!id) return null;
    return { np: networkProfiles.list.find((p) => p.id === id) ?? null, id, from };
  });
  // Outside any folder there is nothing to inherit from: the default applies.
  const inheritLabel = $derived(conn?.folder_id ? "(inherit from folder)" : "(not set)");
  let netSelectEl = $state<HTMLSelectElement | null>(null);
  const connChain = $derived(connChainState.hops);
  const connChainNote = $derived(connChainState.note);

  // The steps table under the Path (pathSteps.ts): folded by default, the
  // choice kept per viewer. It reads the draft, so an unsaved edit shows.
  const STEPS_KEY = "ssh-tool.path.steps";
  let stepsOpen = $state((() => { try { return localStorage.getItem(STEPS_KEY) === "1"; } catch { return false; } })());
  function toggleSteps() {
    stepsOpen = !stepsOpen;
    try { localStorage.setItem(STEPS_KEY, stepsOpen ? "1" : "0"); } catch { /* private window */ }
  }
  // What is remembered for an inventory hop (user / credential), fetched
  // once per entry while the steps are shown; the row follows when it lands.
  // Read again whenever the steps open or another connection is shown, so a
  // change made in the host's own editor meanwhile shows. A failed read is
  // not cached as "nothing remembered": it is asked again next time.
  let dynPrefs = $state<Record<string, { username: string; credential_id: string } | null>>({});
  let dynPrefsAsked = new Set<string>();
  function dynPrefFor(entryId: string) {
    if (!(entryId in dynPrefs) && !dynPrefsAsked.has(entryId)) {
      dynPrefsAsked.add(entryId);
      const asked = dynPrefsAsked;
      // Not from inside a derived: that may not write state.
      queueMicrotask(() => void api.dynamicEntryPrefGet(entryId)
        .then((p) => { if (asked === dynPrefsAsked) dynPrefs = { ...dynPrefs, [entryId]: p }; })
        .catch(() => { asked.delete(entryId); }));
    }
    return dynPrefs[entryId] ?? null;
  }
  const dynPrefsEpoch = $derived(stepsOpen ? (conn?.id ?? "") : "");
  $effect(() => {
    void dynPrefsEpoch;
    dynPrefsAsked = new Set();
    dynPrefs = {};
  });
  const pathEnv: PathEnv = {
    connection: (id) => tree.connectionById(id),
    layers: (folderId) => {
      const out: { name: string; settings?: InheritableSettings }[] = [];
      let f = tree.folderById(folderId);
      for (let i = 0; f && i < 10000; i++) { out.push({ name: f.name, settings: f.settings }); f = tree.folderById(f.parent_id ?? null); }
      return out;
    },
    dynEntry: (ref) => {
      const e = tree.jumpRefEntry(ref);
      return e ? { name: e.name, hostname: e.hostname, pref: dynPrefFor(e.id) } : null;
    },
    refLabel: (ref) => tree.jumpRefLabel(ref),
    linkedConn: (ref) => tree.dynLinks[ref] ?? null,
    credential: (id) => credentials.byId(id),
    markerLabel: (ref) => catalogs.markerShort(ref),
    hasPassword: (id) => !!tree.connectionById(id)?.password_vault_key,
  };
  const connSteps = $derived.by((): PathStep[] => {
    if (!conn || !editing || !stepsOpen) return [];
    let chain: any = null;
    let chainFrom = "on this connection";
    const own = editing.jumpHost;
    if (own) chain = own.kind === "chain" ? (own as any).chain : null;
    else {
      const inh = tree.inheritedFieldForConnection(conn.id, "jump_host");
      const v = inh.value as any;
      if (inh.from && v?.kind === "chain") { chain = v.chain; chainFrom = `from ${inh.from.name}`; }
    }
    const portNum = parseInt(editing.port, 10);
    const bec: Pick<InheritableSettings, "become_user" | "become_method" | "become_auth_ref"> = {};
    saveBecome(bec, editing);
    const net = connNet
      ? connNet.np
        ? { name: connNet.np.name, detail: `${profileKindTitle(connNet.np)}${connNet.np.mode === "auto" ? ", only when not reachable directly" : ""}`, from: connNet.from, tone: "" as const }
        : parseMarker(connNet.id)
          ? { name: catalogs.markerShort(connNet.id) ?? "placeholder (not bound)", detail: "not bound", from: connNet.from, tone: "warn" as const, marker: connNet.id }
          : { name: "missing profile", detail: "this network profile no longer exists", from: connNet.from, tone: "warn" as const }
      : null;
    return pathSteps(pathEnv, chain, chainFrom, {
      name: editing.name || conn.name,
      hostname: editing.hostname,
      folderId: conn.folder_id ?? null,
      own: {
        username: editing.username.trim() || undefined,
        port: Number.isFinite(portNum) && portNum > 0 ? portNum : undefined,
        auth_ref: decodeAuthRef(editing.authRef),
        otp_ref: decodeAuthRef(editing.otpRef),
        ...bec,
      },
      hasPassword: passwordHasValue,
      selfIds: [conn.id],
    }, net);
  });

  // The folder editor's tabs: no VNC (its settings live on connections);
  // Kafka is inherited, so a folder can set it for everything below.
  const folderTabs: EdTabDef[] = [
    { id: "general", label: "General" },
    { id: "connection", label: "Connection" },
    { id: "terminal", label: "Terminal" },
    { id: "forwards", label: "Tunnels" },
    { id: "services", label: "Services" },
    { id: "advanced", label: "Advanced" },
  ];
  const folderTab = $derived<EdTab>(folderTabs.some((t) => t.id === edTabPref) ? edTabPref : "general");
  const folderSub = $derived.by(() => {
    if (!folder) return "";
    // An inventory's hosts are no saved connections, but they are what is in it.
    const hosts = tree.isDynamic(folder.id) ? (tree.dynamicEntries[folder.id]?.length ?? null) : undefined;
    const n = tree.connectionsIn(folder.id).length;
    const path = folderPathOf(folder.parent_id);
    const parts = hosts !== undefined ? [hosts === null ? "inventory" : `${hosts} host${hosts === 1 ? "" : "s"}`] : [];
    if (n > 0 || !parts.length) parts.push(`${n} connection${n === 1 ? "" : "s"}`);
    const count = parts.join(", ");
    return path ? `${count} - in ${path}` : count;
  });
  const folderInhOpenAs = $derived(inheritedOpenAs(folder?.parent_id));
  const folderVncOn = $derived(!!inheritedSetting(folder?.id, "vnc_enabled").value);
  const folderKafkaOn = $derived(
    !!editingFolder && (editingFolder.kafka.enabled === "on" ||
      (editingFolder.kafka.enabled === "" && kafkaInheritedFrom(folder?.parent_id)))
  );
  const folderDbOn = $derived(
    !!editingFolder && (editingFolder.db.enabled === "on" ||
      (editingFolder.db.enabled === "" && dbInheritedFrom(folder?.parent_id, "db_enabled") === true))
  );
  const folderOpenAs = $derived<OpenAs>(
    editingFolder ? openAsOf(editingFolder.tunnelOnly, editingFolder.vncDefault, editingFolder.kafka.def, editingFolder.db.def, folderInhOpenAs.mode, folderVncOn, folderKafkaOn, folderDbOn) : ""
  );
  function setFolderOpenAs(m: OpenAs) {
    if (!editingFolder) return;
    const { kafkaDefault, dbDefault, ...flags } = openAsFlags(m);
    editingFolder = { ...editingFolder, ...flags, kafka: { ...editingFolder.kafka, def: kafkaDefault }, db: { ...editingFolder.db, def: dbDefault } };
  }
  const folderInhAutostart = $derived(inheritedSetting(folder?.parent_id, "tunnel_autostart"));

  // Rare actions live behind the header's "..." button.
  // The header's Open button: the default database (or Kafka when there is
  // no database); its arrow lists every database and Kafka.
  const openItems = $derived(conn ? connectionActions.openMenuItems(conn.id) : []);
  function openDefaultService() {
    if (!conn) return;
    if (dbEnabledFor(conn)) {
      connectionActions.openDb(conn.id, dbDefaultFor(conn));
    } else {
      connectionActions.openKafka(conn.id);
    }
  }

  function openMoreMenu(e: MouseEvent) {
    if (!conn) return;
    const items: MenuItem[] = [];
    if (!isLocal && !isWeb) {
      items.push({
        label: showOverride ? "Hide the different credential" : "Use a different credential...",
        iconComponent: IconKey,
        onSelect: () => (showOverride = !showOverride),
      });
    }
    items.push({ label: "Delete connection", iconComponent: IconTrash, danger: true, onSelect: () => deleteConn() });
    contextMenu.show(e, items);
  }

  // SSH auth credentials for the connection picker. api_token is filtered out
  // (see sshCredOptions) but a value already stored on this connection is
  // kept, so opening an existing config cannot silently drop its reference.
  // Binding a catalog slot from the editor: one of the user's own
  // credentials. It binds the slot for every record using it.
  const slotBindOptions = $derived(
    credentials.list
      .filter((c) => !c.id.startsWith("catcred-") && c.kind !== "api_token" && c.kind !== "certificate")
      .map((c) => ({ value: c.id, label: c.name })),
  );
  // One bind at a time: two in flight for the same slot could land in
  // either order, leaving it bound to the older choice.
  let slotBinding = $state(false);
  // A credential made from the placeholder row, then bound to it.
  let slotCreate = $state<{ catalogId: string; uuid: string; name: string } | null>(null);

  async function useCatalogItem(catalogId: string, uuid: string) {
    if (slotBinding) return;
    // A save in flight would store the old credential after the switch.
    if (connSaving || folderSaving) {
      toast.info("Saving; switch again when the save is done");
      return;
    }
    slotBinding = true;
    try {
      await api.catalogUseExternal(catalogId, uuid);
      const [loaded] = await Promise.all([tree.load(), credentials.load(), catalogs.load(), catalogs.loadSlots(catalogId)]);
      if (!loaded) {
        // The editor may still show the old credential; a save now would
        // store it as the user's own over the catalog's item.
        toast.err("Switched, but the tree did not reload. Reload before saving this editor.", 10000);
        return;
      }
      toast.ok("Using the catalog's item");
    } catch (e) {
      toast.err(errMsg(e), 8000);
      // Refused: the binding may have changed meanwhile (another window).
      // The editor follows what is stored before saves are allowed again.
      if (!(await tree.load())) toast.err("The tree did not reload. Reload before saving this editor.", 10000);
    } finally {
      slotBinding = false;
    }
  }
  async function bindSlotFromEditor(catalogId: string, uuid: string, target: string) {
    if (!target) return;
    if (slotBinding) {
      toast.info("The placeholder is still being bound; pick again when it is done");
      return;
    }
    slotBinding = true;
    try {
      await api.catalogBind(catalogId, uuid, target);
      await Promise.all([tree.load(), catalogs.load(), catalogs.loadSlots(catalogId)]);
      toast.ok("Bound");
    } catch (e) {
      toast.err("Bind: " + errMsg(e), 8000);
    } finally {
      slotBinding = false;
    }
  }

  // The catalog's own credential placeholders, for the record: one nobody
  // has bound here yet could not be picked at all (only what it is bound to
  // was listed).
  function recordSlotOptions(current: string | undefined) {
    const cid = conn ? conn.catalog_id : folder?.catalog_id;
    if (!recordMode || !cid) return [];
    // A folder's own placeholders count for the folder itself too.
    const above = new Set<string>();
    for (let f = tree.folderById(conn ? (conn.folder_id ?? null) : (folder?.id ?? null)), i = 0; f && i < 1000; f = tree.folderById(f.parent_id ?? null), i++) if (f.remote_uuid) above.add(f.remote_uuid);
    return (catalogs.slots[cid] ?? [])
      .filter((s) => s.type === "cred" && s.state === "unbound" && (!s.folder_uuid || above.has(s.folder_uuid)))
      .map((s) => ({ value: `cat-unbound:${cid}/${s.uuid}`, label: `${s.name} - each person's own (placeholder)` }))
      .filter((o) => o.value !== current);
  }

  // "New credential..." in the credential list of a connection or a folder.
  let credCreate = $state<{ connId?: string; folderId?: string; name: string } | null>(null);

  const credOptions = $derived([
    { value: AUTH_NONE, label: "None - do not inherit, ask at connect" },
    ...recordSlotOptions(editing?.authRef),
    ...(parseMarker(editing?.authRef) ? [{ value: editing!.authRef, label: catalogs.markerLabel(editing!.authRef) ?? "catalog placeholder" }] : []),
    ...sshCredOptions(editing?.authRef).filter((o) => !parseMarker(o.value)),
  ]);

  // A local-shell connection ("telnet", serial console, "claude", ...):
  // no SSH host/port/auth/jump/VNC - just a shell kind + a command. The
  // editor hides the SSH-only fields when this is true.
  const isLocal = $derived(conn?.protocol === "local");
  // A web bookmark: name, address, Network (which VPN browser opens it).
  const isWeb = $derived(conn?.protocol === "web");

  // Shell-kind options for a local connection, per platform (mirrors the
  // nav launcher's list in App.svelte). "" = auto. resolveShell validates
  // these on the backend.
  const localShellKindOptions: { value: string; label: string }[] = (() => {
    const nav =
      typeof navigator !== "undefined"
        ? (((navigator as any).userAgentData?.platform ?? navigator.platform ?? navigator.userAgent) as string).toLowerCase()
        : "";
    if (nav.includes("win")) {
      return [
        { value: "", label: "Auto (WSL if present, else PowerShell)" },
        { value: "wsl", label: "WSL" },
        { value: "powershell", label: "PowerShell" },
        { value: "cmd", label: "Command Prompt" },
      ];
    }
    if (nav.includes("mac")) {
      return [
        { value: "", label: "Auto ($SHELL, else zsh)" },
        { value: "zsh", label: "zsh" },
        { value: "bash", label: "bash" },
        { value: "sh", label: "sh" },
      ];
    }
    return [
      { value: "", label: "Auto ($SHELL, else bash)" },
      { value: "bash", label: "bash" },
      { value: "zsh", label: "zsh" },
      { value: "sh", label: "sh" },
    ];
  })();

  // Dial order, bastion-first; saved-connection hops by name.
  function jumpChainNames(spec: any): string[] {
    return jumpChainHostnames(spec);
  }

  // Reset the per-connect credential override when the selected
  // connection changes. Without this, opening "Use different
  // credential" on one connection left the panel open (and its values
  // staged) when you clicked another connection, so the override
  // silently applied to the wrong host on the next connect. Keyed on id
  // so a background tree reload (same connection) doesn't wipe an
  // override the user is mid-way through typing.
  let lastOverrideConnId: string | null = null;
  $effect(() => {
    const id = conn?.id ?? null;
    if (id !== lastOverrideConnId) {
      lastOverrideConnId = id;
      showOverride = false;
      chainEditOpen = false;
      overrideCredId = "";
      overrideUsername = "";
      overridePassword = "";
    }
  });

  $effect(() => {
    void draftReconcile;
    if (conn) {
      // A save of this connection is running: its own result settles the
      // draft (and resolves the settings again).
      if (draftConnSent && conn.id === draftConnId && draftEpoch === draftConnEpoch) return;
      resolved = null;
      resolveErr = null;
      void resolveNow(conn.id);
      // A tree reload (sync, a refresh) hands in a new object for the same
      // connection: edits in progress stay. Discard bumps draftEpoch.
      const base = draftConnMergeBase ?? draftConnOrig;
      draftConnMergeBase = null;
      const keep = conn.id === draftConnId && draftEpoch === draftConnEpoch && untrack(() => edited(editing, base));
      draftConnId = conn.id;
      draftConnEpoch = draftEpoch;
      void recordMode;
      const src = connSrc ?? conn;
      const fresh = {
        name: src.name,
        hostname: src.hostname,
        notes: src.notes,
        username: src.overrides?.username ?? "",
        port: src.overrides?.port?.toString() ?? "",
        authRef: encodeAuthRef(src.overrides?.auth_ref),
        otpRef: encodeAuthRef(src.overrides?.otp_ref),
        jumpHost: src.overrides?.jump_host,
        colorTag: src.overrides?.color_tag ?? "",
        autoReconnect: encodeBool(src.overrides?.auto_reconnect),
        sensitive: encodeBool(src.overrides?.sensitive),
        disabled: encodeBool(src.overrides?.disabled),
        confirmOpen: encodeBool(src.overrides?.confirm_open),
        shellSsh: encodeBool(src.overrides?.shell_ssh),
        llmSudo: encodeBool(src.overrides?.llm_sudo),
        verbose: encodeBool(src.overrides?.verbose),
        keepalive: src.overrides?.keepalive_interval !== undefined
          ? String(src.overrides.keepalive_interval)
          : "",
        vncEnabled: encodeBool(src.overrides?.vnc_enabled),
        vncPort: src.overrides?.vnc_port !== undefined
          ? String(src.overrides.vnc_port)
          : "",
        vncTunnel: encodeBool(src.overrides?.vnc_use_tunnel),
        vncDefault: encodeBool(src.overrides?.vnc_default),
        networkProfile: encodeNetProfile(src.overrides?.network_profile_id),
        initialCommand: src.overrides?.initial_command ?? "",
        becomeUser: src.overrides?.become_user ?? "",
        becomeMethod: encodeBecomeMethod(src.overrides),
        becomeAuthRef: encodeBecomeAuth(src.overrides),
        initialCommandDelay:
          src.overrides?.initial_command_line_delay_ms !== undefined
            ? String(src.overrides.initial_command_line_delay_ms)
            : "",
        tunnelOnly: encodeBool(src.overrides?.tunnel_only),
        tunnelAutostart: encodeBool(src.overrides?.tunnel_autostart),
        kafka: kafkaDraftFrom(src.overrides),
        db: dbDraftFrom(src.overrides),
        openHidden: !!src.open_hidden,
        localShellKind: src.local_shell_kind ?? "",
        localShellDir: src.local_shell_dir ?? "",
        tags: [...(src.tags ?? [])],
      };
      const prev = untrack(() => editing);
      editing = keep && prev && base ? mergeDraft(prev, base, fresh) : fresh;
      draftConnOrig = JSON.parse(JSON.stringify(fresh));
      // Record mode with no edits: the form now shows the record as it is
      // (a sync brought a new revision), so a save is measured against it.
      if (recordMode && !keep) untrack(retakeRecordBaseIfClean);
    } else {
      resolveSeq++;
      resolved = null;
      editing = null;
    }
  });

  // Dirty tracking: does the edit snapshot differ from the saved
  // connection? Drives the "unsaved changes" indicator on Save and the
  // warn-before-leave prompt. Compares the same fields saveConn writes.
  const fieldsDirty = $derived.by(() => {
    if (!conn || !editing) return false;
    const src = connSrc ?? conn;
    const o = src.overrides ?? {};
    const tagsEq =
      editing.tags.length === (src.tags?.length ?? 0) &&
      editing.tags.every((t, i) => t === src.tags?.[i]);
    return (
      (recordMode && recordDoc !== (catRec?.form?.doc_md ?? "")) ||
      (recordMode && recordIcon !== null) ||
      editing.name !== src.name ||
      editing.hostname !== src.hostname ||
      editing.notes !== (src.notes ?? "") ||
      editing.username !== (o.username ?? "") ||
      numText(editing.port) !== (o.port?.toString() ?? "") ||
      editing.authRef !== encodeAuthRef(o.auth_ref) ||
      editing.otpRef !== encodeAuthRef(o.otp_ref) ||
      editing.colorTag !== (o.color_tag ?? "") ||
      editing.autoReconnect !== encodeBool(o.auto_reconnect) ||
      editing.sensitive !== encodeBool(o.sensitive) ||
      editing.disabled !== encodeBool(o.disabled) ||
      editing.confirmOpen !== encodeBool(o.confirm_open) ||
      editing.shellSsh !== encodeBool(o.shell_ssh) ||
      editing.llmSudo !== encodeBool(o.llm_sudo) ||
      editing.verbose !== encodeBool(o.verbose) ||
      numText(editing.keepalive) !== (o.keepalive_interval !== undefined ? String(o.keepalive_interval) : "") ||
      editing.vncEnabled !== encodeBool(o.vnc_enabled) ||
      numText(editing.vncPort) !== (o.vnc_port !== undefined ? String(o.vnc_port) : "") ||
      editing.vncTunnel !== encodeBool(o.vnc_use_tunnel) ||
      editing.vncDefault !== encodeBool(o.vnc_default) ||
      editing.tunnelOnly !== encodeBool(o.tunnel_only) ||
      editing.tunnelAutostart !== encodeBool(o.tunnel_autostart) ||
      !kafkaDraftSame(editing.kafka, o) ||
      !dbDraftSame(editing.db, o) ||
      editing.networkProfile !== encodeNetProfile(o.network_profile_id) ||
      editing.initialCommand !== (o.initial_command ?? "") ||
      editing.becomeUser !== (o.become_user ?? "") ||
      editing.becomeMethod !== encodeBecomeMethod(o) ||
      editing.becomeAuthRef !== encodeBecomeAuth(o) ||
      numText(editing.initialCommandDelay) !==
        (o.initial_command_line_delay_ms !== undefined
          ? String(o.initial_command_line_delay_ms)
          : "") ||
      editing.openHidden !== !!src.open_hidden ||
      editing.localShellKind !== (src.local_shell_kind ?? "") ||
      editing.localShellDir !== (src.local_shell_dir ?? "") ||
      JSON.stringify(editing.jumpHost ?? null) !== JSON.stringify(o.jump_host ?? null) ||
      !tagsEq
    );
  });

  // One save at a time, whoever calls (button, Ctrl+S, the leave prompt),
  // as the folder editor already does.
  let connSaving = $state(false);
  async function saveConn(): Promise<boolean> {
    if (!conn || !editing || connSaving) return false;
    if (slotBinding) {
      toast.info("A placeholder is being switched to the catalog's item; save again when it is done");
      return false;
    }
    connSaving = true;
    draftConnSent = snapDraft(editing);
    let ok = false;
    try {
      // Taken before the save: it reloads the row.
      const id = conn.id, pass = recordMode ? "" : passwordInput, vnc = recordMode ? "" : vncPasswordInput;
      // With only a password typed the row itself has nothing to save.
      ok = !fieldsDirty && (pass || vnc) ? true : await saveConnNow(!!(pass || vnc));
      if (!ok || !(pass || vnc)) return ok;
      const stored = await savePasswords(id, pass, vnc);
      if (stored) { saveError = null; showSaved(); }
      return stored;
    } finally {
      connSaving = false;
      // Reconcile once now: saved - against what was sent; failed - against
      // the values from before the save (draftConnOrig), so the edits stay
      // and untouched fields take a reload skipped meanwhile.
      if (ok) draftConnMergeBase = draftConnSent;
      draftConnSent = null;
      draftReconcile++;
    }
  }
  let passwordInput = $state("");
  let vncPasswordInput = $state("");
  // Passwords typed and not saved yet. They live in the vault, never in a
  // catalog record, so record mode neither shows nor saves them.
  const passwordsDirty = $derived(!!conn && !recordMode && (!!passwordInput || !!vncPasswordInput));
  const dirty = $derived(fieldsDirty || passwordsDirty);

  async function savePasswords(id: string, pass: string, vnc: string): Promise<boolean> {
    try {
      if (pass) await savePassword(id, pass);
      if (vnc) await saveVncPassword(id, vnc);
      return true;
    } catch (e) {
      saveError = "Password: " + errMsg(e);
      toast.err(`Password not saved: ${errMsg(e)}`, 8000);
      return false;
    }
  }

  // passwordsFollow: the caller still has passwords to store and says "Saved"
  // itself once they are in.
  async function saveConnNow(passwordsFollow = false): Promise<boolean> {
    if (!conn || !editing) return false;
    const dbErr = dbDraftError(editing.db);
    if (dbErr) {
      toast.err(dbErr);
      return false;
    }
    const emptyHop = firstEmptyHop(editing.jumpHost);
    if (emptyHop) {
      chainEditOpen = true;
      toast.err(emptyHopMessage(emptyHop));
      return false;
    }
    const overrides = { ...(connSrc ?? conn).overrides };
    overrides.username = editing.username.trim() || undefined;
    {
      const p = numText(editing.port);
      const n = p === "" ? NaN : parseInt(p, 10);
      overrides.port = isNaN(n) ? undefined : n;
    }
    overrides.auth_ref = decodeAuthRef(editing.authRef);
    overrides.otp_ref = decodeAuthRef(editing.otpRef);
    overrides.jump_host = editing.jumpHost;
    // On a catalog row an empty colour is "none for me": undefined would
    // drop the key from My settings and bring the catalog's colour back.
    // Not in record mode: there "" would be a change of the record itself
    // (sent with every record save or suggestion as "colour: none").
    overrides.color_tag = editing.colorTag || (isCatalogConn && !recordMode ? "" : undefined);
    overrides.auto_reconnect = decodeBool(editing.autoReconnect);
    overrides.sensitive = decodeBool(editing.sensitive);
    overrides.disabled = recordMode ? undefined : decodeBool(editing.disabled);
    overrides.confirm_open = recordMode ? undefined : decodeBool(editing.confirmOpen);
    overrides.shell_ssh = recordMode ? undefined : decodeBool(editing.shellSsh);
    overrides.llm_sudo = recordMode ? undefined : decodeBool(editing.llmSudo);
    overrides.verbose = decodeBool(editing.verbose);
    {
      const k = numText(editing.keepalive);
      if (k === "") {
        overrides.keepalive_interval = undefined;
      } else {
        const n = parseInt(k, 10);
        overrides.keepalive_interval = isNaN(n) ? undefined : n;
      }
    }
    overrides.vnc_enabled = decodeBool(editing.vncEnabled);
    {
      const p = numText(editing.vncPort);
      if (p === "") {
        overrides.vnc_port = undefined;
      } else {
        const n = parseInt(p, 10);
        overrides.vnc_port = isNaN(n) ? undefined : n;
      }
    }
    overrides.vnc_use_tunnel = decodeBool(editing.vncTunnel);
    overrides.vnc_default = decodeBool(editing.vncDefault);
    overrides.tunnel_only = decodeBool(editing.tunnelOnly);
    overrides.tunnel_autostart = decodeBool(editing.tunnelAutostart);
    applyKafkaDraft(overrides, editing.kafka);
    if (recordMode) overrides.kafka_in_tree = undefined;
    applyDbDraft(overrides, editing.db, dbFolderTargets(conn?.folder_id).map((t) => t.id));
    overrides.network_profile_id = decodeNetProfile(editing.networkProfile);
    overrides.initial_command = editing.initialCommand.trim() || undefined;
    saveBecome(overrides, editing);
    overrides.initial_command_line_delay_ms = parseDelayMs(editing.initialCommandDelay);
    if (recordMode && catRec?.form) {
      return saveRecord("connections", conn.id, { ...catRec.form, name: editing.name, hostname: editing.hostname, notes: editing.notes, tags: editing.tags, settings: overrides, doc_md: recordDoc });
    }
    const localKind = editing.localShellKind.trim();
    const localDir = editing.localShellDir.trim();
    return api.connectionsUpdate({
      id: conn.id,
      name: editing.name,
      hostname: editing.hostname,
      notes: editing.notes,
      overrides,
      tags: editing.tags,
      // For a local connection, persist the chosen shell kind ("" = auto
      // -> clear back to NULL). Harmless for SSH connections (they never
      // read it), but only send it when local to avoid touching the column.
      localShellKind: isLocal ? (localKind || null) : undefined,
      clearLocalShellKind: isLocal && localKind === "",
      localShellDir: isLocal ? (localDir || null) : undefined,
      clearLocalShellDir: isLocal && localDir === "",
      openHidden: editing.openHidden,
    }).then(async () => {
      saveError = null;
      await tree.load();
      if (conn) {
        await resolveNow(conn.id);
      }
      await loadCatRec();
      if (!passwordsFollow) showSaved();
      return true;
    }).catch((e) => {
      // Kept on screen until the next save or another selection: a toast
      // alone is gone before the user looks (a refused catalog save).
      saveError = errMsg(e);
      toast.err(`Save failed: ${errMsg(e)}`, 8000);
      return false;
    });
  }

  // Save feedback - green pill above the form for a couple of seconds
  // after a successful save. Same hint surfaces folder + conn paths.
  let savedHint = $state<string | null>(null);
  let savedTimer: ReturnType<typeof setTimeout> | null = null;
  function showSaved(msg = "Saved") {
    connectionActions.clearConnectErrors();
    savedHint = msg;
    if (savedTimer) clearTimeout(savedTimer);
    savedTimer = setTimeout(() => { savedHint = null; }, 1800);
    // Mirror to the global toast so the user sees confirmation even
    // when the inline pill is scrolled off-screen (typical after
    // Ctrl+S triggered far from the Save button).
    toast.ok(msg);
  }

  // Ctrl/Cmd+S anywhere in the DetailPane saves the active editor.
  // Used by power users; the explicit Save button stays in place.
  // We listen on window AND on the section so the shortcut works
  // even when focus lands inside a child portal-y element (the
  // SearchableSelect dropdown and the JumpChainEditor's internal
  // inputs were eating the section-scoped handler - focus was on
  // the child input, the section never saw the keydown bubble).
  function onPaneKey(e: KeyboardEvent) {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s") {
      // Only intercept when the focused element is somewhere inside
      // this pane; otherwise other views (Settings, Credentials)
      // would lose their own Ctrl+S if they had one.
      if (!isFocusInsideDetail()) return;
      e.preventDefault();
      if (editing && conn) saveConn();
      else if (editingFolder && folder) saveFolder();
    }
  }

  function isFocusInsideDetail(): boolean {
    const sec = document.querySelector("section.detail");
    if (!sec) return false;
    const ae = document.activeElement;
    if (!ae) return false;
    return sec.contains(ae) || ae === document.body;
  }

  $effect(() => {
    if (!conn && !folder) return;
    window.addEventListener("keydown", onPaneKey);
    return () => window.removeEventListener("keydown", onPaneKey);
  });

  // Delete confirm modal state - used by every delete path (single
  // folder/conn, multi-select). The pending action runs on confirm.
  let deleteItems = $state<Array<{ kind: "folder" | "connection"; name: string; detail?: string; warn?: string }>>([]);
  let deletePending: (() => Promise<void>) | null = null;

  // Walk a folder subtree to collect the names of everything that
  // cascades. The list shown to the user mirrors what the SQLite FK
  // ON DELETE CASCADE will actually nuke.
  function collectFolderVictims(
    folderId: string,
    out: Array<{ kind: "folder" | "connection"; name: string; detail?: string; warn?: string }>
  ) {
    const f = tree.folderById(folderId);
    if (!f) return;
    const childFolders = tree.childrenOf(folderId);
    const childConns = tree.connectionsIn(folderId);
    out.push({
      kind: "folder",
      name: f.name,
      detail: childFolders.length || childConns.length
        ? `${childFolders.length + childConns.length} item${childFolders.length + childConns.length === 1 ? "" : "s"} inside`
        : undefined,
    });
    for (const c of childConns) {
      out.push({ kind: "connection", name: c.name, detail: c.hostname, warn: tree.deleteWarn(c) });
    }
    for (const sub of childFolders) {
      collectFolderVictims(sub.id, out);
    }
  }

  function openFolderDelete(selected: string[]) {
    // A subfolder of another selected folder goes with its parent (the
    // DB cascades); deleting it again would only report "not found".
    const chosen = new Set(selected);
    const folderIds = selected.filter((id) => {
      for (let p = tree.folderById(id)?.parent_id ?? null; p; p = tree.folderById(p)?.parent_id ?? null) {
        if (chosen.has(p)) return false;
      }
      return true;
    });
    const items: typeof deleteItems = [];
    for (const id of folderIds) collectFolderVictims(id, items);
    deleteItems = items;
    deletePending = async () => {
      // Top-level folders only - children are cascade-deleted by the DB.
      // What went (cascades included) leaves the selection after the
      // reload, without a prompt; a folder that failed keeps it.
      const gone = await deleteEach(folderIds, (id) => api.foldersDelete(id));
      await tree.load();
      selection.dropMissing(gone);
    };
  }


  function openConnDelete(connIds: string[]) {
    const items: typeof deleteItems = [];
    for (const id of connIds) {
      const c = tree.connectionById(id);
      if (c) items.push({ kind: "connection", name: c.name, detail: c.hostname, warn: tree.deleteWarn(c) });
    }
    deleteItems = items;
    deletePending = async () => {
      const gone = await deleteEach(connIds, (id) => api.connectionsDelete(id));
      await tree.load();
      selection.dropMissing(gone);
    };
  }

  async function confirmDelete() {
    const fn = deletePending;
    deletePending = null;
    deleteItems = [];
    if (fn) await fn();
  }
  function cancelDelete() {
    deletePending = null;
    deleteItems = [];
  }

  function deleteFolder() {
    if (!folder) return;
    openFolderDelete([folder.id]);
  }
  function deleteConn() {
    if (!conn) return;
    openConnDelete([conn.id]);
  }

  // ----- Per-connection password -----

  // Owned by a connection id: a probe or save that finishes after the
  // selection moved on must not report the previous connection's password
  // for this one (the Credential hint and the Path steps read it).
  let passwordState = $state<{ id: string; has: boolean }>({ id: "", has: false });
  const passwordHasValue = $derived(!!conn && passwordState.id === conn.id && passwordState.has);
  // A saved password alongside key-based auth is offered to the server as a
  // FALLBACK: x/crypto/ssh tries the key first, and if the server rejects it,
  // sends the password. A malicious or impersonated host can therefore fail
  // the pubkey step on purpose and harvest the password. This cannot be gated
  // when the config is built (the fallback is what makes the password useful
  // on hosts where the key is not installed), so the user is warned instead.
  // The credential that will actually authenticate this connection, whether
  // set here or inherited from a folder. Inheritance matters: a connection
  // with no auth_ref of its own still authenticates with the folder's key,
  // and carries exactly the same risk.
  const effectiveAuthCred = $derived.by(() => {
    if (editing?.authRef === AUTH_NONE) return null;
    const inherited = conn
      ? tree.inheritedFieldForConnection(conn.id, "auth_ref")
      : { value: undefined, from: null };
    const ref = effectiveAuthRef(
      editing?.authRef,
      inherited.from ? (inherited.value as string | undefined) : null,
    );
    return ref ? credentials.byId(ref) : null;
  });

  const keyAuthCredKind = $derived(
    isKeyAuthKind(effectiveAuthCred?.kind) ? effectiveAuthCred!.kind : null,
  );


  // By id, not by row: a tree reload (after Set, say) hands in a new object
  // for the same connection and must not drop what is being typed.
  const passwordConnId = $derived(conn?.id);
  $effect(() => {
    void passwordConnId;
    passwordInput = "";
  });
  // Read again when the row's password mark changes too: a connect prompt
  // may have saved one while this editor is open.
  const passwordMark = $derived(conn?.password_vault_key);
  let passwordProbe = 0; // only the newest read, or a Set / Clear after it, counts
  $effect(() => {
    const id = passwordConnId;
    void passwordMark;
    const gen = ++passwordProbe;
    if (!id) return;
    void api.getConnectionHasPassword(id).then((v) => {
      if (conn?.id === id && gen === passwordProbe) passwordState = { id, has: v };
    });
  });

  async function savePassword(id: string, sent: string) {
    await api.setConnectionPassword(id, sent);
    if (conn?.id === id) passwordProbe++;
    connectionActions.clearConnectErrors();
    void tree.load(); // the row knows it has a password (Show steps)
    // Only for the connection still shown, and only if nothing was typed
    // meanwhile: the field may already belong to the next connection.
    if (conn?.id === id) {
      passwordState = { id, has: true };
      if (passwordInput === sent) passwordInput = "";
    }
  }

  async function clearPassword() {
    if (!conn) return;
    const id = conn.id;
    try {
      await api.clearConnectionPassword(id);
    } catch (e) {
      toast.err(`Password not removed: ${errMsg(e)}`, 8000);
      return;
    }
    if (conn?.id === id) passwordProbe++;
    void tree.load();
    if (conn?.id === id) passwordState = { id, has: false };
  }

  // ----- Per-connection VNC password (RFB auth) -----

  let vncPasswordHasValue = $state(false);

  $effect(() => {
    // VNC is desktop-only (the backend IPC is excluded on mobile), so skip
    // the has-password probe there - it would reject on a missing binding.
    // By id: a reload of the same row must not drop what is being typed.
    const id = passwordConnId;
    vncPasswordInput = "";
    vncPasswordHasValue = false;
    if (id && !isMobile) {
      api.getConnectionHasVncPassword(id).then((v) => { if (conn?.id === id) vncPasswordHasValue = v; });
    }
  });

  async function saveVncPassword(id: string, sent: string) {
    await api.setConnectionVncPassword(id, sent);
    if (conn?.id === id) {
      vncPasswordHasValue = true;
      if (vncPasswordInput === sent) vncPasswordInput = "";
    }
  }

  async function clearVncPassword() {
    if (!conn) return;
    const id = conn.id;
    try {
      await api.clearConnectionVncPassword(id);
    } catch (e) {
      toast.err(`VNC password not removed: ${errMsg(e)}`, 8000);
      return;
    }
    if (conn?.id === id) vncPasswordHasValue = false;
  }

  function openVncConsole() {
    if (conn) connectionActions.openVncConnection(conn.id);
  }

  // In flight from anywhere: this pane's button, a tree double-click,
  // Enter, a multi-select connect. The store tracks every attempt with the
  // stage the backend last reported ("" = no stage yet).
  let connectingHere = $state(false);
  const storeStage = $derived(conn ? connectionActions.connectStage[conn.id] : undefined);
  const connecting = $derived(connectingHere || storeStage !== undefined);
  const connectStage = $derived(storeStage || null);
  let copiedHint = $state<string | null>(null);
  let connectErrEl = $state<HTMLElement | null>(null);

  // Per-attempt override knobs. All in-memory; reset after each
  // Connect press so an override never carries over without the
  // user being able to see it. Empty values fall through to
  // normal resolution.
  let overrideCredId = $state<string>("");
  let overrideUsername = $state<string>("");
  let overridePassword = $state<string>("");
  let showOverride = $state(false);

  // Notes Edit/Preview toggle. Default to edit so a fresh selection
  // doesn't render an empty preview block; preview is opt-in.
  let notesMode = $state<"edit" | "preview">("edit");
  const renderedNotes = $derived(renderMarkdown(editing?.notes ?? ""));

  // When the user clicks a markdown link in preview mode, intercept
  // the navigation and route to the system browser instead of letting
  // the webview try to load the URL inside the app.
  function onNotesPreviewClick(e: MouseEvent) {
    const t = e.target as HTMLElement | null;
    if (!t) return;
    const a = t.closest("a[data-md-link]") as HTMLAnchorElement | null;
    if (!a) return;
    e.preventDefault();
    const href = a.getAttribute("href");
    if (href) api.openURL(href);
  }

  // Switching to a different connection resets the preview toggle so
  // we don't carry over preview mode from the previous selection.
  $effect(() => {
    void conn?.id;
    notesMode = "edit";
  });

  async function toggleFavorite() {
    if (!conn) return;
    await api.connectionsUpdate({ id: conn.id, favorite: !conn.favorite });
    await tree.load();
  }

  async function copySystemSshCommand() {
    if (!conn) return;
    try {
      const cmd = await api.sshSystemCommand(conn.id);
      await writeClipboard(cmd);
      copiedHint = "Copied: " + cmd;
      setTimeout(() => { copiedHint = null; }, 3500);
    } catch (e: any) {
      copiedHint = "Error: " + errMsg(e);
      setTimeout(() => { copiedHint = null; }, 4000);
    }
  }

  async function launchInSystemTerminal() {
    if (!conn) return;
    const id = conn.id;
    if (!(await askOpen([id]))) return;
    try {
      await api.sshLaunchInSystemTerminal(id);
      copiedHint = "Launched system terminal";
      setTimeout(() => { copiedHint = null; }, 3000);
    } catch (e: any) {
      copiedHint = "Launch failed: " + errMsg(e);
      setTimeout(() => { copiedHint = null; }, 5000);
    }
  }

  // Quick-copy fields. Mirrors PaneNode's per-pane copy buttons but
  // works straight off the connection record - no live session
  // required (useful for sudo password copy from the editor pane).
  async function copyField(field: "username" | "hostname" | "password") {
    if (!conn) return;
    try {
      if (field === "password") {
        const pw = await api.connectionRevealPassword(conn.id);
        await writeClipboard(pw);
        copiedHint = "Password copied (clears in 30s)";
        // Self-clearing clipboard. Schedule a wipe; if the user copied
        // something else in between, leave it alone.
        setTimeout(async () => {
          try {
            const cur = await readClipboard();
            if (cur === pw) await writeClipboard("");
          } catch { /* best-effort */ }
        }, 30_000);
      } else {
        const info = await api.connectionCopyInfo(conn.id);
        const val = field === "username" ? info.username : info.hostname;
        if (!val) {
          copiedHint = `${field === "username" ? "Username" : "Host"}: (empty)`;
        } else {
          await writeClipboard(val);
          copiedHint = `${field === "username" ? "Username" : "Host"} copied`;
        }
      }
      setTimeout(() => { copiedHint = null; }, 3000);
    } catch (e: any) {
      // Reveal explains a missing password in a full sentence (key auth,
      // agent, opkssh); prefixing "Error:" both stutters and overstates it -
      // a key-auth host having no password is normal, not a failure.
      // errMsg, not e.message: Wails wraps the Go error in a JSON envelope
      // and e.message IS that envelope, so the raw JSON reached the hint.
      copiedHint = errMsg(e);
      setTimeout(() => { copiedHint = null; }, 5000);
    }
  }

  // The currently selected connection's failure record (if any).
  // Populated by connectionActions.connectOne from any callsite
  // (the editor's Connect button, double-click in the tree, Enter,
  // Connect-all in BatchPanel, …). Reactive so a fresh failure for
  // the same conn updates instantly. Keyed by conn.id, so selecting
  // another connection naturally drops the previous error.
  const lastError = $derived(conn ? connectionActions.lastConnectError[conn.id] : undefined);
  const connectErr = $derived(lastError?.message ?? null);
  const connectDebugLines = $derived<string[]>(lastError?.debug ?? []);

  // Scroll the error banner into view when a new failure shows up.
  // Keyed on conn?.id + lastError so it fires on a fresh failure for
  // the current connection, but not just on selection change.
  $effect(() => {
    const _trigger = connectErr;
    if (_trigger && connectErrEl) {
      connectErrEl.scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  });

  // Bulk-connect to every selected dynamic entry. Each call is
  // its own sshConnectDynamic - fire them in parallel so a slow
  // bastion in one hop doesn't gate the others. Each successful
  // entry pushes its own terminal tab; failures land in the
  // existing per-connection error store via recordFailure-equivalent.
  async function connectDynamicMany() {
    const sel = selection.selectedDynamicEntries();
    if (sel.length === 0) return;
    // Delegate to the shared action so dynamic hosts get the same
    // network-profile take-over prompt as everything else (their first
    // hop routes through the folder's profile too).
    await connectionActions.connectDynamicMany(sel);
  }

  // Batch-exec a command across selected dynamic entries. We reuse
  // the existing BatchExecModal which expects connection-id-shaped
  // entries; dynamic ones get "dyn:<entryId>" synthetic ids that
  // the backend accepts.
  let batchExecOpen = $state(false);
  let batchExecHosts = $state<Array<{ connection_id: string; name: string; hostname: string }>>([]);
  function batchExecDynamic() {
    const sel = selection.selectedDynamicEntries();
    if (sel.length === 0) return;
    batchExecHosts = sel.map(({ folderId, entryId }) => {
      const entry = (tree.dynamicEntries[folderId] ?? []).find((e) => e.id === entryId);
      return {
        connection_id: "dyn:" + entryId,
        name: entry?.name ?? entryId,
        hostname: entry?.hostname ?? "",
      };
    });
    batchExecOpen = true;
  }

  async function cancelConnect() {
    if (!conn) return;
    // Abort the in-flight connect on the backend (e.g. hung on opkssh
    // OIDC login). The awaited connect() then rejects and its finally
    // clears `connecting`; we don't flip it here to avoid a double-path.
    // Still queued behind a bulk connect: nothing reached the backend yet.
    if (connectionActions.cancelQueued(conn.id)) return;
    try { await api.sshCancelConnect(conn.id); } catch (e) { console.warn(e); }
  }

  // Show a connect failure as a toast (in addition to the inline banner at
  // the top of the form), so it's visible even when the user has scrolled the
  // form down. Accepts a raw error or an already-explained message string.
  function notifyConnectFailure(err: unknown) {
    const msg = typeof err === "string" ? err : errMsg(err);
    const name = conn?.name ? `${conn.name}: ` : "";
    toast.err(`${name}${msg}`);
  }

  // What the local shell calls this connection. Read again when the tree
  // changes: a second one of the same name makes the name longer.
  let shellName = $state("");
  $effect(() => {
    const id = conn?.id;
    void tree.connections;
    void tree.folders;
    void shellSshSetting.changes;
    shellName = "";
    if (!id || isMobile) return;
    let stale = false; // the tree changed again meanwhile
    api.shellSshName(id).then((n) => { if (!stale) shellName = n; }).catch(console.warn);
    return () => { stale = true; };
  });

  async function connect() {
    if (!conn || connecting) return;
    // connectOne asks for itself; the one-off login below goes past it.
    if (overrideCredId || overrideUsername || overridePassword) {
      const id = conn.id;
      if (!(await askOpen([id])) || conn?.id !== id || connecting) return; // another one is shown by now
    }
    connectingHere = true;
    const cid = overrideCredId;
    const ouser = overrideUsername;
    const opass = overridePassword;
    // Reset before the await so the picker visually clears even
    // if the connect takes a while.
    overrideCredId = "";
    overrideUsername = "";
    overridePassword = "";
    try {
      const hasAdvanced = cid || ouser || opass;
      if (hasAdvanced) {
        // Inline-equivalent of connectOne but using the advanced
        // IPC so all three knobs ride through. Failure flow
        // mirrors connectOne so the inline-error block keeps
        // working.
        const untrack = connectionActions.trackConnect(conn.id);
        try {
          const r = await api.sshConnectAdvanced(conn.id, cid, ouser, opass);
          sessions.add({
            sessionId: r.session_id,
            connectionId: conn.id,
            name: conn.name,
            hostname: conn.hostname ?? "",
            status: "connected",
          });
          paneTabs.addTab(r.session_id, conn.name);
          view.setTab("terminal");
          connectionActions.clearConnectError(conn.id);
        } catch (e) {
          connectionActions.recordConnectError(conn.id, e);
          notifyConnectFailure(e);
        } finally {
          untrack();
        }
      } else {
        // connectOne swallows the error (records the inline banner, returns
        // false). Surface a toast on failure too, so it's visible when the
        // user has scrolled the form down past the top-of-form banner.
        const ok = await connectionActions.connectOne(conn.id);
        if (!ok && connectErr) notifyConnectFailure(connectErr);
      }
      await tree.load();
    } finally {
      connectingHere = false;
    }
  }
</script>

<!-- A catalog slot behind a credential field: bind it here (for every
     record that uses it) or open it in Settings. -->
{#snippet stepVal(v: StepValue)}
  {#if v.marker}
    {@const m = parseMarker(v.marker)}
    <button type="button" class="linklike ps-warn" title="Bind this placeholder in Settings -> Catalogs" onclick={() => m && catalogs.open(m.catalogId, "slots", m.uuid)}>{v.text}</button>
  {:else}
    <span class={v.tone ? `ps-${v.tone}` : ""}>{v.text}</span>
  {/if}
{/snippet}

{#snippet slotBind(m: ReturnType<typeof parseMarker>, onFolder = false)}
  {#if m && m.uuid}
    {@const slotInfo = catalogs.slots[m.catalogId]?.find((x) => x.uuid === m.uuid)}
    <div class="slot-inline">
      {#if m.unbound && slotInfo}
        <span class="inh-hint">The catalog asks for your own credential here: placeholder <strong>"{slotInfo.name}"</strong>, not bound yet. Bind it once and every connection that uses it ({slotInfo.used_by}) works; {onFolder ? "the Credential field sets this folder's own credential, inherited below it." : "the Credential field above is only for this connection."}</span>
        <div class="cred-picker-row">
          <SearchableSelect value="" options={slotBindOptions} placeholder="Pick a credential..." emptyLabel="(not bound)"
            onChange={(v: string) => bindSlotFromEditor(m.catalogId, m.uuid, v)} />
          {#if !isMobile}
            <button type="button" class="kp-btn" onclick={() => (slotCreate = { catalogId: m.catalogId, uuid: m.uuid, name: slotInfo.name })}>New credential...</button>
          {/if}
        </div>
      {/if}
      <button type="button" class="linklike bind-link" onclick={() => catalogs.open(m.catalogId, "slots", m.uuid)}>placeholder in Settings</button>
    </div>
  {/if}
{/snippet}

<!-- The credential here is the user's own binding of a catalog placeholder
     that the catalog now backs with a Bitwarden / Vaultwarden item: say so,
     and offer to follow the catalog's item. -->
{#snippet slotOverride(catalogId: string | null | undefined, credId: string)}
  {#if catalogId && credId && catRec?.auth_slot && catRecFor === (conn?.catalog_id ? conn.id : folder?.id)}
    <!-- The record's own placeholder (from the catalog chain), and only
         while the credential in use is the one bound to it. -->
    {@const ov = catalogs.slots[catalogId]?.find((x) => x.uuid === catRec?.auth_slot && x.type === "cred" && x.state === "bound" && x.overrides_external && x.target_id === credId)}
    {#if ov}
      <div class="slot-inline">
        <span class="inh-hint">This is your own credential for the catalog's placeholder <strong>"{ov.name}"</strong>; the catalog now names a shared Bitwarden / Vaultwarden item for it.{ov.vault_servers ? "" : " Add your team's server under Settings -> External secrets to use it."}</span>
        {#if ov.vault_servers}
          <button type="button" class="kp-btn" disabled={slotBinding} onclick={() => void useCatalogItem(catalogId, ov.uuid)}
            title="Drop your own credential for this placeholder (every connection that uses it) and use the catalog's item. If your servers cannot read it, your credential stays.">Use the catalog's item</button>
        {/if}
        <button type="button" class="linklike bind-link" onclick={() => catalogs.open(catalogId, "slots", ov.uuid)}>placeholder in Settings</button>
      </div>
    {/if}
  {/if}
{/snippet}

<!-- svelte-ignore a11y_no_static_element_interactions -->
<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<!-- Ctrl+S is handled by the window listener in $effect; binding it
     here too made the keydown fire onPaneKey twice (section + window),
     double-saving and double-toasting. -->
<section class="detail">
  {#if folderMultiCount > 1}
    <header>
      <h1>{folderMultiCount} folders selected</h1>
      <div class="head-actions">
        <button class="danger" onclick={() => openFolderDelete(selection.selectedFolderIds())}>
          Delete {folderMultiCount} folders
        </button>
        <button onclick={() => selection.select({ kind: "none" })}>Clear</button>
      </div>
    </header>
    <p class="hint">
      Folder multi-select. Deleting removes each folder and every
      connection or subfolder inside it (cascade). Other batch ops on
      folders aren't wired yet.
    </p>
  {:else if multiCount > 1}
    <BatchPanel onDelete={(ids) => openConnDelete(ids)} />
  {:else if dynamicMulti.length > 1}
    <header>
      <h1>{dynamicMulti.length} dynamic entries selected</h1>
      <div class="head-actions">
        <button class="primary" onclick={() => connectDynamicMany()}>
          Connect all
        </button>
        <button onclick={() => batchExecDynamic()}>Batch exec…</button>
        <button onclick={() => selection.select({ kind: "none" })}>Clear</button>
      </div>
    </header>
    <FleetBar ids={selection.fleetHostIds()} label={selection.fleetHostIds().length === dynamicMulti.length ? `${dynamicMulti.length} dynamic entries` : `${selection.fleetHostIds().length} selected hosts`} />
    <p class="hint">
      Ctrl-click adds / removes; Shift-click selects a range. Connect
      all opens N tabs in parallel. Batch exec runs one command
      across every selection and shows per-host stdout / exit.
    </p>
  {:else if selection.current.kind === "dynamicEntry" && treeSessions.selectedRow("dyn:" + selection.current.entryId)}
    {@const dynRow = treeSessions.selectedRow("dyn:" + selection.current.entryId)!}
    {#key dynRow.id}<SessionEditor row={dynRow} />{/key}
  {:else if selection.current.kind === "dynamicEntry"}
    <DynamicEntryDetail
      folderId={selection.current.folderId}
      entryId={selection.current.entryId}
    />
  {:else if !folder && !conn}
    <HomePane />
  {:else if folder && folder.catalog_id && !folder.remote_uuid}
    {@const cat = catalogs.byId(folder.catalog_id)}
    <header>
      <div class="ed-title"><h1><IconUsers size={18} /> <span class="ed-name">{folder.name}</span></h1></div>
      <div class="head-actions"><button onclick={() => catalogs.open(folder.catalog_id)}>Catalog settings</button></div>
    </header>
    <p class="hint">A shared catalog{cat?.account_name ? `, signed in as ${cat.account_name}` : ""}. Its connections stay in step with the catalog server; bind its placeholders once to use them.</p>
    {#if cat && cat.unbound > 0}
      <p><button class="primary" onclick={() => catalogs.open(cat.id, "slots")}>Bind {cat.unbound} placeholder{cat.unbound === 1 ? "" : "s"}</button></p>
    {/if}
  {:else if folder && folder.catalog_skeleton}
    <header class="ed-head">
      <div class="ed-title"><h1><IconLock size={16} /> <span class="ed-name skeleton-name">{folder.name}</span></h1><span class="ed-sub">Outline only</span></div>
    </header>
    <p class="hint">You see this folder because something inside it is shared with you. You cannot open it; the settings it hands down still apply to what is shared below it.</p>
    <CatalogAccessHelp text={catalogs.byId(folder.catalog_id ?? "")?.access_help ?? ""} />
  {:else if folder && editingFolder}
    <header class="ed-head">
      <div class="ed-title">
        <h1><IconFolder size={18} /> <input class="title-input" aria-label="Folder name" bind:value={editingFolder.name} readonly={!!folder.catalog_id && !recordMode} title={folder.catalog_id && !recordMode ? "The catalog's name" : ""} /></h1>
        {#if folderSub}<span class="ed-sub">{folderSub}</span>{/if}
      </div>
      <div class="head-actions">
        {#if folderDirty}
          <button onclick={discardDraft} disabled={connSaving || folderSaving} title="Throw the unsaved changes away">Discard</button>
        {/if}
        <button
          class="save-btn"
          class:dirty={folderDirty}
          class:just-saved={savedHint && !folderDirty}
          disabled={!folderDirty}
          title={folderDirty ? "Save unsaved changes" : "No unsaved changes"}
          onclick={saveFolder}
        >
          {#if savedHint && !folderDirty}✓ Saved{:else if folderDirty}{saveWord} *{:else}{saveWord}{/if}
        </button>
        {#if !folder.catalog_id}
          {#if isSshConfigFolder(folder.id) && !isMobile}
            <button onclick={() => sshHostModal.add(folder!.id)} title="Add a host to the ssh config this folder follows">+ Host</button>
          {/if}
          <button onclick={addSubfolder} title="New subfolder">+ Folder</button>
          <button onclick={addConnectionHere} title="New connection here">+ Connection</button>
          <button class="danger" onclick={deleteFolder}>Delete</button>
        {/if}
      </div>
      <div class="ed-tabs" role="tablist" aria-label="Folder settings">
        {#each folderTabs as t (t.id)}
          <button role="tab" aria-selected={folderTab === t.id} class:active={folderTab === t.id} onclick={() => setEdTab(t.id)}>{t.label}</button>
        {/each}
      </div>
    </header>

    <FleetBar ids={folderFleetIds} label={folder.name} folderId={folder.id} />
    {#if folderTab === "general"}
    {@const inhSens = tree.inheritedFieldForFolder(folder.id, "sensitive")}
    <FleetCards folderId={folder.id} ids={folderFleetIds} label={folder.name} />
    {#if saveError}<div class="err save-err">{saveError}</div>{/if}
    <div class="form">
      {#if catalogs.matchParkFolders.has(folder.id)}
        <p class="hint span-2">Your copies of connections that Match my connections replaced with catalog ones. They still work, but tree search and Ctrl+K leave them out. Undo last match in the catalog's Match dialog brings back the copies still in this folder; once you delete the folder, they are gone for good.</p>
      {/if}
      {#if isCatalogFolder && catRec}
        <CatalogBanner showDoc={false} kind="folders" id={folder.id} name={folder.name} rec={catRec} {recordMode} onChanged={async () => { await tree.load(); await loadCatRec(); }} />
        {#if catRec.can_write || catRec.can_suggest}
          <RecordModeBar rec={catRec} kind="folders" {recordMode} onMode={setRecordMode} bind:doc={recordDoc} pending={recordPending}
            suggest={suggestMode} bind:note={recordNote} suggestions={mySuggestions} {suggestionsErr} onRetrySuggestions={retrySuggestions} onWithdraw={withdrawSuggestion}
            bind:slotNames={recordSlotNames} bind:resolve={recordResolve} stillLocal={recordStillLocal} busy={recordBusy} onRetry={retryRecord} onDiscard={discardRecord} />
        {/if}
        {#if catRec.doc_md}
          <!-- The catalog's documentation: for someone new, the first thing
               to read (who to ask, maintenance windows), so full width. -->
          <section class="span-2 cat-doc">
            <h4>Documentation <span>from the catalog</span></h4>
            <!-- eslint-disable-next-line svelte/no-at-html-tags -->
            <div class="md" role="presentation" onclick={onNotesPreviewClick}>{@html renderMarkdown(catRec.doc_md)}</div>
          </section>
        {/if}
      {/if}
      <p class="section-label span-2">Inherited by the connections and subfolders in this folder unless they set their own value.</p>
      <div class="row">
        <label class="grow">Default username
          <input bind:value={editingFolder.username} placeholder="(not set)" />
        </label>
        <label class="port">Default port
          <input type="number" bind:value={editingFolder.port} min="1" max="65535" placeholder="22" />
        </label>
      </div>
      <label>Credential
        <div class="cred-picker-row">
          <SearchableSelect
            bind:value={editingFolder.authRef}
            options={folderCredOptions}
            placeholder="Search credentials…"
            onNew={isMobile || !folder ? undefined : () => (credCreate = { folderId: folder!.id, name: folder!.name })}
            newLabel="New credential..."
          />
        </div>
        <div class="cred-foot">
          <div class="cred-hints">
        {#if editingFolder.authRef && keepassCredIds.has(editingFolder.authRef)}
          <span class="kp-badge">KeePass-backed - secret read from the .kdbx at connect</span>
        {/if}
        {#if editingFolder.authRef && bitwardenCredIds.has(editingFolder.authRef)}
          <span class="kp-badge">Bitwarden-backed - secret read from the server at connect</span>
        {/if}
        {#if editingFolder.authRef && infisicalCredIds.has(editingFolder.authRef)}
          <span class="kp-badge">Infisical-backed - secret read from the server at connect</span>
        {/if}
          </div>
          <div class="cred-btns">
          {#if hasKeepass}
            <button type="button" class="kp-btn" onclick={() => openKeepassPicker("folder")}
              title="Pick a secret straight from a KeePass database">
              From KeePass
            </button>
          {/if}
          {#if hasBitwarden}
            <button type="button" class="kp-btn" onclick={() => openBitwardenPicker("folder")}
              title="Pick a secret straight from a Bitwarden server">
              From Bitwarden
            </button>
          {/if}
          {#if hasInfisical}
            <button type="button" class="kp-btn" onclick={() => openInfisicalPicker("folder")}
              title="Pick a secret straight from an Infisical server">
              From Infisical
            </button>
          {/if}
          </div>
        </div>
      </label>
      {@render slotBind(parseMarker(editingFolder.authRef), true)}
      {#if folder && (editingFolder.authRef ?? "") === (folder.settings?.auth_ref ?? "")}
        {@render slotOverride(folder.catalog_id, editingFolder.authRef || String(tree.inheritedFieldForFolder(folder.id, "auth_ref").value ?? ""))}
      {/if}
      {#if otpCredOptions.length > 0 || editingFolder.otpRef || hasKeepass || hasBitwarden}
        <label>One-time code from
          <div class="cred-picker-row">
            <SearchableSelect
              bind:value={editingFolder.otpRef}
              options={otpCredOptions}
              placeholder="(none)"
            />
          </div>
          <div class="cred-foot">
            <div class="cred-hints">
          <span class="inh-hint">Answers the server's verification-code question from this item's TOTP, next to the credential above.</span>
            </div>
            <div class="cred-btns">
            {#if hasKeepass}
              <button type="button" class="kp-btn" onclick={() => openKeepassPicker("folder-otp")}
                title="Use the TOTP of a KeePass entry">From KeePass</button>
            {/if}
            {#if hasBitwarden}
              <button type="button" class="kp-btn" onclick={() => openBitwardenPicker("folder-otp")}
                title="Use the TOTP of a Bitwarden item">From Bitwarden</button>
            {/if}
            </div>
          </div>
        </label>
      {/if}
      <p class="section-label span-2">Options</p>
      <label title="What a double-click or Enter does on the connections in this folder.">
        Double-click opens
        <select value={folderOpenAs} onchange={(e) => setFolderOpenAs(e.currentTarget.value as OpenAs)}>
          <option value="">(inherit: {openAsLabel(folderInhOpenAs.mode)}{folderInhOpenAs.from ? `, from ${folderInhOpenAs.from}` : ""})</option>
          <option value="terminal">Terminal</option>
          <option value="tunnel">Tunnel - no shell, only the forwards</option>
          {#each openAsServices({ vnc: folderVncOn, kafka: folderKafkaOn, db: folderDbOn }, "folder") as o (o.value)}
            <option value={o.value} disabled={!o.on}>{o.label}{o.on ? "" : ` (${o.off})`}</option>
          {/each}
        </select>
      </label>
      {#if !recordMode}
        {@const inhOff = tree.inheritedFieldForFolder(folder.id, "disabled")}
        <TriState label="Disabled" bind:value={editingFolder.disabled} inherited={!!inhOff.value} from={inhOff.from?.name}
          title="Parked: not in use now, kept for later. Everything here is greyed out in the tree and cannot be opened, and the LLM (MCP) does not see it, until it is enabled again. One connection can opt out. Only on this profile: never sent to a catalog."
          note="On: greyed out, cannot be opened, hidden from the LLM." />
        {@const inhAsk = tree.inheritedFieldForFolder(folder.id, "confirm_open")}
        <TriState label="Ask before opening" bind:value={editingFolder.confirmOpen} inherited={!!inhAsk.value} from={inhAsk.from?.name}
          title="A question before a terminal, tunnel, console, database or Kafka tab is opened here, so production is not opened by a slip. Covers every connection and subfolder here; one can opt out. Reconnecting or duplicating an open session does not ask, nor does what starts by itself. Only on this profile: never sent to a catalog."
          note="On: asks first, however it is opened. Run command asks too." />
      {/if}
      <TriState label="Sensitive" bind:value={editingFolder.sensitive} inherited={!!inhSens.value} from={inhSens.from?.name}
        title="Production or otherwise critical. The LLM (MCP) cannot list, open, change or route through it; a Database tab asks before statements that change data; Kafka asks for the name before a delete. Covers every connection and subfolder here; one can opt out."
        note="On: off limits to the LLM, writes and deletes confirmed." />
      {#if !recordMode && !isMobile}
        {@const inhSudo = tree.inheritedFieldForFolder(folder.id, "llm_sudo")}
        <TriState label="LLM may use sudo" bind:value={editingFolder.llmSudo} inherited={!!inhSudo.value} from={inhSudo.from?.name}
          title="For a login whose sudo asks for a password. When a command the LLM (MCP) runs calls sudo, the app gives sudo the saved password: the Become password where one is chosen for sudo, otherwise the connection's own. It is not shown to the LLM. You approve such a command, on an auto-run (YOLO) session too; there you can let it be for the rest of the session. An auto-run LLM can change the login's start files, and with them catch the password. Only on this profile: never sent to a catalog."
          note="On: the saved password answers sudo, once you approve." />
        {@const inhShell = shellReachInherited(decodeBool(editingFolder.sensitive), tree.foldersAbove(folder.parent_id))}
        <TriState label="Use in the local shell" bind:value={editingFolder.shellSsh} inherited={inhShell.value} from={inhShell.from}
          title="Whether ssh, scp, sftp and git in the app's local shell may go to the servers here by name, with the logins the app has. git@ with the server's own address uses your own ssh keys instead, unless On is picked here or on a folder above (Inherit with the default is not enough), or the server signs in as git with a credential of its own. Works only when it is switched on in Settings > Shells. Off by itself where Sensitive is on. Only on this profile: never sent to a catalog."
          note="Needs Connections in the local shell on in Settings > Shells." />
      {/if}
      <div class="span-2"><ColorPicker
        value={editingFolder.colorTag}
        onChange={(v) => { if (editingFolder) editingFolder = { ...editingFolder, colorTag: v }; }}
        label="Color tag (inherited by children)"
      /></div>
      {#if folder && recordMode && catRec?.form}
        <div class="span-2"><IconPicker
          kind="folder"
          targetId={folder.id}
          deferred
          allowImages={!!catRec.images}
          currentIconId={recIconShown.image_id || null}
          currentIconName={recIconShown.name}
          currentIconColor={recIconShown.color}
          fallbackEmoji=""
          onChange={(id) => (recordIcon = { image_id: id ?? "", name: null, color: null })}
          onNamedChange={(name, color) => (recordIcon = { image_id: "", name: name || null, color: name ? color || null : null })}
        /></div>
      {:else if folder}
        <div class="span-2"><IconPicker
          kind="folder"
          targetId={folder.id}
          currentIconId={folder.icon_image_id}
          currentIconName={folder.icon_name}
          currentIconColor={folder.icon_color}
          fallbackEmoji=""
          onChange={() => tree.load()}
          onNamedChange={() => tree.load()}
        /></div>
      {/if}
      {#if savedHint}
        <div class="span-2 save-row"><span class="saved-pill">✓ {savedHint}</span></div>
      {/if}
    </div>
    {:else if folderTab === "connection"}
    <div class="form">
      <p class="section-label span-2">Inherited by the connections and subfolders in this folder unless they set their own value.</p>
      <div class="span-2"><JumpChainEditor
        topLevel={!folder.parent_id}
        value={editingFolder.jumpHost}
        onChange={(v) => { if (editingFolder) editingFolder = { ...editingFolder, jumpHost: v }; }}
      /></div>
      <label title="Route the first SSH hop of every connection in this folder through a userspace VPN tunnel (WireGuard, NetBird, Tailscale, OpenConnect, OpenVPN or Check Point).">
        Network (inherited by children)
        <select bind:value={editingFolder.networkProfile}>
          <option value="">(inherit from parent)</option>
          <option value="__direct__">Direct - no tunnel</option>
          {#each networkProfiles.list as np (np.id)}
            <option value={np.id}>via {np.name} ({profileKindTitle(np)})</option>
          {/each}
        </select>
        <span class="field-note">
          {networkProfiles.list.length === 0 ? "No network profiles yet - " : "Network profiles live in "}
          <button class="linklike" onclick={(e) => { e.preventDefault(); view.setTabSettingsSection("network"); }}>
            Settings -&gt; Network profiles</button>.
        </span>
      </label>
      <label>Auto-reconnect
        <select bind:value={editingFolder.autoReconnect}>
          <option value="">(inherit from parent)</option>
          <option value="on">On - retry with backoff after drop</option>
          <option value="off">Off - drop = closed</option>
        </select>
      </label>
      <label title="Anti-idle: send an SSH keepalive every N seconds so a bastion or firewall doesn't drop connections under this folder when they're quiet. Inherited by connections; blank inherits the parent folder, 0 sends nothing. A dead connection is still detected either way - with 0 it just takes up to a minute longer.">
        Keepalive / anti-idle (s)
        <input
          type="number"
          min="0"
          max="3600"
          step="5"
          bind:value={editingFolder.keepalive}
          placeholder="(inherit · 0 = off)"
        />
        <span class="field-note">Stops idle drops. Inherited by connections. Blank = inherit, 0 = send nothing (a dead link is still detected, just slower).</span>
      </label>
      <label title="Show a reachability dot (TCP connect to the SSH port) on connections in this folder while it is expanded. Needs the global liveness probe enabled in Settings.">
        Liveness probe
        <select bind:value={editingFolder.probeLiveness}>
          <option value="">(inherit from parent)</option>
          <option value="on">On - probe hosts in this folder</option>
          <option value="off">Off - never probe this folder</option>
        </select>
      </label>
      {#if savedHint}
        <div class="span-2 save-row"><span class="saved-pill">✓ {savedHint}</span></div>
      {/if}
    </div>
    {:else if folderTab === "terminal"}
    <div class="form">
      <p class="section-label span-2">Inherited by the connections and subfolders in this folder unless they set their own value.</p>
      <p class="section-label span-2">Switch user</p>
      <BecomeFields bind:f={editingFolder} inh={becomeInherited(folder?.parent_id ?? null)} note="Switches to this user after login, before the initial command. Blank = inherit." />
      <p class="section-label span-2">Startup</p>
      <label class="span-2" title="A command run in the shell right after connect - e.g. cd /var/www, tmux new -A -s main, source venv/bin/activate. Inherited by connections; blank inherits the parent folder.">
        Initial command
        <textarea
          class="cmd-input"
          rows="2"
          bind:value={editingFolder.initialCommand}
          placeholder="(inherit) e.g. cd /var/www"
        ></textarea>
        {#if recordMode}<span class="field-note rec-hint">Goes to everyone with access to "{catRec?.folder_name}", and through the folder outline to readers of every folder below it. Never put secrets here.</span>{/if}
        <span class="field-note">Run in the shell on connect. Inherited by connections. Blank = inherit. One command per line.</span>
      </label>
      <label title="Wait this long between the lines of a multi-line command. Needed when a line replaces the shell that reads the next one.">
        Delay between lines (ms)
        <input
          type="number"
          min="0"
          max="60000"
          bind:value={editingFolder.initialCommandDelay}
          placeholder="(inherit)"
        />
        <span class="field-note">Blank = inherit, 0 = no pause. Raise it when a line starts a new shell (<code>sudo su - user</code>) and the lines after it get swallowed.</span>
      </label>
      {#if savedHint}
        <div class="span-2 save-row"><span class="saved-pill">✓ {savedHint}</span></div>
      {/if}
    </div>
    {:else if folderTab === "forwards"}
    <div class="form">
      <p class="section-label span-2">Inherited by the connections and subfolders in this folder unless they set their own value.</p>
      {#if folderTunnelOnly}
      <label title="Start these tunnels when the app starts (once the vault is open). Only applies to tunnel-only connections.">Start with the app
        <select bind:value={editingFolder.tunnelAutostart}>
          <option value="">(inherit: {folderInhAutostart.value ? "on" : "off"}{folderInhAutostart.from ? `, from ${folderInhAutostart.from}` : ""})</option>
          <option value="on">On</option>
          <option value="off">Off</option>
        </select>
      </label>
        <p class="span-2 field-note">Connections here open as tunnels: no shell and no tab, and starting one brings up every forward it has. Their forwards are set on each connection.</p>
      {:else}
        <p class="span-2 field-note">Connections here open as terminals. Pick <strong>Tunnel</strong> under General -&gt; Double-click opens to run them as tunnels.</p>
      {/if}
      {#if savedHint}
        <div class="span-2 save-row"><span class="saved-pill">✓ {savedHint}</span></div>
      {/if}
    </div>
    {:else if folderTab === "services"}
    <div class="form">
      <p class="section-label span-2">Inherited by the connections and subfolders in this folder unless they set their own value.</p>
      <DbSettingsEditor
        bind:draft={editingFolder.db}
        inheritLabel="(inherit from parent)"
        inheritedOn={dbInheritedFrom(folder?.parent_id, "db_enabled") === true}
        savedEnabled={encodeBool(folder?.settings.db_enabled)}
        effectiveOn={editingFolder.db.enabled === "on" || (editingFolder.db.enabled === "" && dbInheritedFrom(folder?.parent_id, "db_enabled") === true)}
        effectiveEngine={dbInheritedFrom(folder?.parent_id, "db_engine") ?? ""}
        inheritedReadOnly={dbInheritedFrom(folder?.parent_id, "db_read_only") === true}
        inheritedTimeout={dbInheritedFrom(folder?.parent_id, "db_query_timeout")}
        showTargets
        isFolder
        inheritedTargets={dbFolderTargets(folder?.parent_id)}
      />
      <KafkaSettingsEditor
        bind:draft={editingFolder.kafka}
        inheritLabel="(inherit from parent)"
        inheritedOn={kafkaInheritedFrom(folder?.parent_id)}
        savedEnabled={encodeBool(folder?.settings.kafka_enabled)}
        effectiveOn={editingFolder.kafka.enabled === "on" || (editingFolder.kafka.enabled === "" && kafkaInheritedFrom(folder?.parent_id))}
        inheritedReadOnly={dbInheritedFrom(folder?.parent_id, "kafka_read_only") === true}
        inheritedInTree={dbInheritedFrom(folder?.parent_id, "kafka_in_tree") !== false}
        isFolder
        ownChoice={!recordMode}
      />
      <p class="span-2 field-note">To open the database or Kafka on a double-click instead of a terminal, pick it under General -&gt; Double-click opens.</p>
      {#if savedHint}
        <div class="span-2 save-row"><span class="saved-pill">✓ {savedHint}</span></div>
      {/if}
    </div>
    {:else if folderTab === "advanced"}
    <div class="form">
      <p class="section-label span-2">Inherited by the connections and subfolders in this folder unless they set their own value.</p>
      <label>Verbose connect log
        <select bind:value={editingFolder.verbose}>
          <option value="">(inherit from parent)</option>
          <option value="on">On - show TCP / handshake / auth diagnostics</option>
          <option value="off">Off</option>
        </select>
      </label>
      {#if savedHint}
        <div class="span-2 save-row"><span class="saved-pill">✓ {savedHint}</span></div>
      {/if}
    </div>
    {/if}
  {:else if conn && selRow}
    {#key selRow.id}<SessionEditor row={selRow} />{/key}
  {:else if conn && editing}
    <header class="ed-head">
      <div class="ed-title">
        <h1>
          <button
            class="fav-toggle"
            class:active={conn.favorite}
            title={conn.favorite ? "Remove from favourites" : "Mark as favourite"}
            onclick={toggleFavorite}
          ><IconStar size={16} fill={conn.favorite ? "currentColor" : "none"} /></button>
          <Icon imageId={conn.icon_image_id} iconName={conn.icon_name} iconColor={conn.icon_color} size={18}>
            {#if isLocal}<IconTerminal size={18} />{:else if isWeb}<IconGlobe size={18} />{:else}<IconHost size={18} />{/if}
          </Icon>
          <span class="ed-name">{conn.name}</span>
          {#if headPill}
            <span class="ed-pill {headPill.tone}" title={headPill.title}><span class="ed-dot"></span>{headPill.text}</span>
          {/if}
        </h1>
        {#if headSub}<span class="ed-sub" title={headSub}>{headSub}</span>{/if}
      </div>
      <div class="head-actions">
        {#if dirty}
          <button onclick={discardDraft} disabled={connSaving || folderSaving} title="Throw the unsaved changes away">Discard</button>
        {/if}
        <button
          class="save-btn"
          class:dirty
          class:just-saved={savedHint && !dirty}
          disabled={!dirty}
          title={dirty ? "Save unsaved changes" : "No unsaved changes"}
          onclick={saveConn}
        >
          {#if savedHint && !dirty}✓ Saved{:else if dirty}{saveWord} *{:else}{saveWord}{/if}
        </button>
        {#if isWeb}
          <button class="primary" onclick={() => connectionActions.openWeb(conn!.id)} title="Open in the browser of the folder's network profile (its VPN), else your normal browser">Open</button>
        {:else if connTunnel && !overrideCredId}
          <!-- A tunnel connection: the header offers the tunnel first, a
               terminal second. A credential override stays a terminal
               connect (the branch below). -->
          {#if tunnels.running(connTunnel)}
            <button class="primary" onclick={() => tunnels.stop(conn!.id)}
              title="Stop this connection's tunnel ({connTunnel.state})">Stop tunnel</button>
          {:else}
            <button class="primary" onclick={() => tunnels.start(conn!.id)}
              title={connTunnel.state === "error" ? "Try the tunnel again" : "Start this connection's tunnel: no shell, no tab, just its port forwards"}>
              {connTunnel.state === "error" ? "Try again" : "Start tunnel"}
            </button>
          {/if}
          <button class="connect-btn" disabled={connecting} onclick={connect} title={connecting ? (connectStage ?? "Connecting...") : "Open a terminal on this host, next to the tunnel"}>
            {connecting ? (connectStage ?? "Connecting…") : "Terminal"}
          </button>
        {:else}
        <button class="primary connect-btn" disabled={connecting} onclick={connect} title={connecting ? (connectStage ?? "Connecting...") : undefined}>
          {connecting ? (connectStage ?? "Connecting…") : (overrideCredId ? "Connect (override)" : "Connect")}
        </button>
        {/if}
        {#if conn.overrides?.vnc_enabled}
          <button class="vnc-btn" title="Open the VNC console for this host" onclick={openVncConsole}>
            <IconMonitor size={13} /> VNC
          </button>
        {/if}
        {#if openItems.length > 0}
          <span class="open-split">
            <button class="vnc-btn" title={dbEnabledFor(conn) ? "Open the default database of this connection" : "Open the Kafka tab of this connection"} onclick={openDefaultService}>
              {#if dbEnabledFor(conn)}<IconDb size={13} />{:else}<IconKafka size={13} />{/if} Open
            </button>
            {#if openItems.length > 1}
              <button class="vnc-btn open-more" aria-label="Open a service" aria-haspopup="menu" title="Every database and Kafka of this connection" onclick={(e) => contextMenu.show(e, openItems)}>
                <IconChevronDown size={13} />
              </button>
            {/if}
          </span>
        {/if}
        {#if connecting}
          <!-- Abort a connect stuck on opkssh OIDC login (closed browser /
               wrong config) without restarting the app. -->
          <button class="ghost cancel-connect" title="Cancel the connection attempt" onclick={cancelConnect}>
            Cancel
          </button>
        {/if}
        <button class="ghost more-btn" aria-label="More actions" title="More actions" onclick={openMoreMenu}><svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8"></circle><circle cx="12" cy="12" r="1.8"></circle><circle cx="19" cy="12" r="1.8"></circle></svg></button>
      </div>
      {#if edTabs.length > 1}
        <div class="ed-tabs" role="tablist" aria-label="Connection settings">
          {#each edTabs as t (t.id)}
            <button role="tab" aria-selected={edTab === t.id} class:active={edTab === t.id} onclick={() => setEdTab(t.id)}>
              {t.label}{#if t.warn}<span class="ed-warn" title={t.warn}>!</span>{/if}
            </button>
          {/each}
        </div>
      {/if}
    </header>
    {#if showOverride}
      <div class="cred-override">
        <div class="ov-head">
          <strong>Different credential for the next connect</strong>
          <button type="button" class="ov-close" title="Hide these fields" onclick={() => (showOverride = false)}><IconX size={12} /> Close</button>
        </div>
        <label class="cred-row">
          <span>Credential</span>
          <select bind:value={overrideCredId}>
            <option value="">(use the connection's credential)</option>
            {#each credentials.list as c (c.id)}
              <option value={c.id}>{c.name} ({c.kind})</option>
            {/each}
          </select>
        </label>
        <label class="cred-row">
          <span>Username</span>
          <input
            type="text"
            placeholder="(leave blank to inherit)"
            bind:value={overrideUsername}
            autocomplete="off"
          />
        </label>
        <label class="cred-row">
          <span>Password</span>
          <PasswordInput
            placeholder="(leave blank to use the credential)"
            bind:value={overridePassword}
            autocomplete="off"
          />
        </label>
        <p class="hint inline">
          All three fields are independent and reset after the next
          Connect press - nothing is saved. Jump-hosts keep their
          inherited credentials. The password is plain text in
          memory for the duration of the call.
        </p>
      </div>
    {/if}
    {#if connectErr}
      {@const friendly = explainConnectError(connectErr)}
      {@const raw = unwrapConnectErr(connectErr)}
      <div class="err connect-err" bind:this={connectErrEl}>
        <div class="err-summary">⚠ {friendly.summary}</div>
        {#if friendly.hint}<div class="err-hint">{friendly.hint}</div>{/if}
        {#if friendly.summary !== raw}
          <details class="err-raw">
            <summary>Show raw error</summary>
            <pre>{raw}</pre>
          </details>
        {/if}
        {#if conn && (conn.protocol === "ssh" || !conn.protocol)}
          <button class="err-check" onclick={() => void connectionCheck.open(conn!.id)}
            title="Try the VPN, every jump host and the login one by one, and see where it stops">Check connection</button>
        {/if}
      </div>
    {/if}
    {#if connectDebugLines.length > 0}
      <details class="debug-log" open>
        <summary>Connect diagnostics ({connectDebugLines.length} lines)</summary>
        <pre>{connectDebugLines.join("\n")}</pre>
      </details>
    {/if}
    {#if copiedHint}<div class="ok-hint">{copiedHint}</div>{/if}
    {@const inhUser = tree.inheritedFieldForConnection(conn.id, "username")}
    {@const inhPort = tree.inheritedFieldForConnection(conn.id, "port")}
    {@const inhAuth = tree.inheritedFieldForConnection(conn.id, "auth_ref")}
    {@const inhJump = tree.inheritedFieldForConnection(conn.id, "jump_host")}
    {#if edTab === "general"}
    {#if saveError}<div class="err save-err">{saveError}</div>{/if}
    <div class="form">
      {#if isCatalogConn && catRec}
        <CatalogBanner showDoc={false} kind="connections" id={conn.id} name={conn.name} rec={catRec} {recordMode} onChanged={async () => { await tree.load(); await loadCatRec(); }} />
        {#if catRec.can_write || catRec.can_suggest}
          <RecordModeBar rec={catRec} kind="connections" {recordMode} onMode={setRecordMode} bind:doc={recordDoc} pending={recordPending} offers={recordOffers} onOffer={answerFolderOffer} slotsOnFolder={recordFolderName}
            suggest={suggestMode} bind:note={recordNote} suggestions={mySuggestions} {suggestionsErr} onRetrySuggestions={retrySuggestions} onWithdraw={withdrawSuggestion}
            bind:slotNames={recordSlotNames} bind:resolve={recordResolve} stillLocal={recordStillLocal} busy={recordBusy} onRetry={retryRecord} onDiscard={discardRecord} />
        {/if}
        {#if catRec.doc_md}
          <!-- The catalog's documentation: for someone new, the first thing
               to read (who to ask, maintenance windows), so full width. -->
          <section class="span-2 cat-doc">
            <h4>Documentation <span>from the catalog</span></h4>
            <!-- eslint-disable-next-line svelte/no-at-html-tags -->
            <div class="md" role="presentation" onclick={onNotesPreviewClick}>{@html renderMarkdown(catRec.doc_md)}</div>
          </section>
        {/if}
      {/if}
      <label title={isCatalogConn ? "The catalog's name for it" : "A label for this connection in the tree - any text you like."}>Name{#if connLocked} <span class="lock-mark"><IconLock size={10} /> catalog</span>{/if}<input bind:value={editing.name} placeholder="My server" readonly={connLocked} class:locked={connLocked} /></label>
      {#if isLocal}
        <label class="span-2" title="Which local shell to launch. Auto picks a sensible default for this OS. The Initial command below runs inside it.">
          Shell
          <select bind:value={editing.localShellKind}>
            {#each localShellKindOptions as opt (opt.value)}
              <option value={opt.value}>{opt.label}</option>
            {/each}
          </select>
          <span class="field-note">A local-shell connection runs on this machine - no host, no SSH. The Initial command below is what it runs (e.g. <code>telnet 10.0.0.5</code>, <code>claude</code>).</span>
        </label>
        <label class="span-2" title="Where this shell starts. Empty uses the app-wide setting, then your home directory.">
          Start in directory
          <input bind:value={editing.localShellDir} placeholder="Leave empty for the app default" />
          <span class="field-note">Empty falls back to the app-wide setting in Settings, and then to your home directory. <strong>WSL</strong> takes a Linux path (<code>/srv/app</code>).</span>
        </label>
      {:else if isWeb}
        <label class="span-2" title="The page to open. It goes through the network profile below (inherited from the folder) when there is one.">Address<input bind:value={editing.hostname} placeholder="https://grafana.customer.lan" /></label>
      <label title={isWeb ? "Which VPN's browser opens this page. Direct = your normal browser." : "Route the first SSH hop through a userspace VPN tunnel (no TUN adapter, no admin rights)."}>
        Network
        <select bind:value={editing.networkProfile}>
          <option value="">{inheritLabel}</option>
          <option value="__direct__">Direct - no tunnel</option>
          {#each networkProfiles.list as np (np.id)}
            <option value={np.id}>via {np.name} ({profileKindTitle(np)})</option>
          {/each}
        </select>
        <span class="field-note">
          {networkProfiles.list.length === 0 ? "No network profiles yet - " : "Network profiles live in "}
          <button class="linklike" onclick={(e) => { e.preventDefault(); view.setTabSettingsSection("network"); }}>
            Settings -&gt; Network profiles</button>.
        </span>
      </label>
      {:else}
      <div class="row">
        <label class="grow" title="The address to connect to: a DNS hostname or an IP. This is what SSH dials, not the display name above.">Hostname / IP address{#if connLocked} <span class="lock-mark"><IconLock size={10} /> catalog</span>{/if}<input bind:value={editing.hostname} placeholder="host.example.com or 10.0.0.5" onblur={splitHostField} readonly={connLocked} class:locked={connLocked} /></label>
        <label class="port">
          Port{#if layerHas("port")} <span class="ov-mark" title="Changed on this machine; the catalog says {catRec?.catalog.port ?? 'nothing'}">yours <button type="button" onclick={(e) => { e.preventDefault(); resetLayerKey("port"); }}>reset</button></span>{/if}
          <input
            type="number"
            bind:value={editing.port}
            min="1"
            max="65535"
            placeholder={inhPort.value ? String(inhPort.value) : "22"}
          />
          {#if inhPort.from && !editing.port}
            <span class="inh-hint">from <strong>{inhPort.from.name}</strong>: {inhPort.value}</span>
          {/if}
        </label>
      </div>
      <label>
        Username{#if layerHas("username")} <span class="ov-mark" title="Changed on this machine; the catalog says {catRec?.catalog.username ?? 'nothing'}">yours <button type="button" onclick={(e) => { e.preventDefault(); resetLayerKey("username"); }}>reset</button></span>{/if}
        <input
          bind:value={editing.username}
          placeholder={inhUser.value ? String(inhUser.value) : "(no inherited value)"}
        />
        {#if inhUser.from && !editing.username}
          <span class="inh-hint">inherited from <strong>{inhUser.from.name}</strong>: {inhUser.value}</span>
        {/if}
      </label>
      <label>Credential{#if layerHas("auth_ref")} <span class="ov-mark" title="Changed on this machine">yours <button type="button" onclick={(e) => { e.preventDefault(); resetLayerKey("auth_ref"); }}>reset</button></span>{/if}
        <div class="cred-picker-row">
          <SearchableSelect
            bind:value={editing.authRef}
            options={credOptions}
            placeholder="Search credentials…"
            onNew={isMobile || !conn ? undefined : () => (credCreate = { connId: conn!.id, name: conn!.name })}
            newLabel="New credential..."
          />
        </div>
        <div class="cred-foot">
          <div class="cred-hints">
        {#if editing.authRef && keepassCredIds.has(editing.authRef)}
          <span class="kp-badge">KeePass-backed - secret read from the .kdbx at connect</span>
        {/if}
        {#if editing.authRef && bitwardenCredIds.has(editing.authRef)}
          <span class="kp-badge">Bitwarden-backed - secret read from the server at connect</span>
        {/if}
        {#if editing.authRef && infisicalCredIds.has(editing.authRef)}
          <span class="kp-badge">Infisical-backed - secret read from the server at connect</span>
        {/if}
        {#if inhAuth.from && !editing.authRef}
          {@const inhCredName = credentials.byId(String(inhAuth.value))?.name ?? catalogs.markerLabel(String(inhAuth.value)) ?? String(inhAuth.value)}
          <span class="inh-hint">inherited from <strong>{inhAuth.from.name}</strong>: {inhCredName}</span>
        {/if}
        {#if editing.authRef === AUTH_NONE}
          <span class="inh-hint">
            No credential{#if inhAuth.from}{" "}(not inheriting <strong>{inhAuth.from.name}</strong>){/if}:
            {passwordHasValue ? "this connection's password is used" : "username and password are asked at connect when not set here"}.
          </span>
        {:else if passwordHasValue && effectiveAuthCred?.kind === "password"}
          <span class="inh-hint"><strong>Password overridden</strong> - this connection's password is tried first, the credential's only if it fails.</span>
        {/if}
          </div>
          <div class="cred-btns">
          {#if hasKeepass}
            <button type="button" class="kp-btn" onclick={() => openKeepassPicker("connection")}
              title="Pick a secret straight from a KeePass database">
              From KeePass
            </button>
          {/if}
          {#if hasBitwarden}
            <button type="button" class="kp-btn" onclick={() => openBitwardenPicker("connection")}
              title="Pick a secret straight from a Bitwarden server">
              From Bitwarden
            </button>
          {/if}
          {#if hasInfisical}
            <button type="button" class="kp-btn" onclick={() => openInfisicalPicker("connection")}
              title="Pick a secret straight from an Infisical server">
              From Infisical
            </button>
          {/if}
          </div>
        </div>
      </label>
      {@render slotBind(parseMarker(editing.authRef) ?? (!editing.authRef && inhAuth.from ? parseMarker(String(inhAuth.value ?? "")) : null))}
      {#if (editing.authRef ?? "") === (conn.overrides?.auth_ref ?? "")}
        <!-- Saved values only: a switch with an unsaved Credential choice
             would leave that choice to be saved over the placeholder. -->
        {@render slotOverride(conn.catalog_id, editing.authRef || (inhAuth.from ? String(inhAuth.value ?? "") : ""))}
      {/if}
      {#if otpCredOptions.length > 0 || editing.otpRef || hasKeepass || hasBitwarden}
        {@const inhOtp = tree.inheritedFieldForConnection(conn.id, "otp_ref")}
        <label>One-time code from
          <div class="cred-picker-row">
            <SearchableSelect
              bind:value={editing.otpRef}
              options={[{ value: AUTH_NONE, label: "None - do not inherit" }, ...otpCredOptions]}
              placeholder="(none)"
            />
          </div>
          <div class="cred-foot">
            <div class="cred-hints">
          {#if inhOtp.from && !editing.otpRef}
            <span class="inh-hint">inherited from <strong>{inhOtp.from.name}</strong>: {credentials.byId(String(inhOtp.value))?.name ?? String(inhOtp.value)}</span>
          {:else}
            <span class="inh-hint">Answers the server's verification-code question from this item's TOTP, next to the credential above.</span>
          {/if}
            </div>
            <div class="cred-btns">
            {#if hasKeepass}
              <button type="button" class="kp-btn" onclick={() => openKeepassPicker("connection-otp")}
                title="Use the TOTP of a KeePass entry">From KeePass</button>
            {/if}
            {#if hasBitwarden}
              <button type="button" class="kp-btn" onclick={() => openBitwardenPicker("connection-otp")}
                title="Use the TOTP of a Bitwarden item">From Bitwarden</button>
            {/if}
            </div>
          </div>
        </label>
      {/if}
      {#if !recordMode}
      <label class="span-2">Password
        <div class="row pass-row">
          <PasswordInput
            bind:value={passwordInput}
            placeholder={passwordHasValue ? "(saved - type to change)" : "(not set)"}
          />
          {#if passwordHasValue}
            <button class="danger" onclick={clearPassword}>Clear</button>
          {/if}
        </div>
        {#if passwordInput}
          <PasswordStrengthMeter password={passwordInput} showFeedback={false} />
        {/if}
        {#if passwordHasValue && keyAuthCredKind}
          <span class="pass-hint warn">
            This connection also authenticates with a {keyAuthCredKind === "opkssh" ? "certificate" : keyAuthCredKind}.
            The key is tried first; if the server rejects it, this password is sent as a
            fallback - so a host impersonating this one can make the key fail on purpose
            and collect the password. Keep it only if you need it on hosts where the key
            is not installed.
          </span>
        {:else if passwordHasValue}
          <span class="pass-hint">Password saved - will be used for auth</span>
        {/if}
      </label>
      {/if}
      {/if}
      <p class="section-label span-2">Options</p>
      {#if !isLocal && !isWeb}
        <label title="What a double-click or Enter on this connection does. The other actions stay in the header and the right-click menu.">
          Double-click opens
          <select value={connOpenAs} onchange={(e) => setConnOpenAs(e.currentTarget.value as OpenAs)}>
            <option value="">(inherit: {openAsLabel(connInhOpenAs.mode)}{connInhOpenAs.from ? `, from ${connInhOpenAs.from}` : ""})</option>
            <option value="terminal">Terminal</option>
            <option value="tunnel">Tunnel - no shell, only the forwards</option>
            {#each openAsServices({ vnc: connVncOn, kafka: connKafkaOn, db: connDbOn }, "conn") as o (o.value)}
              <option value={o.value} disabled={!o.on}>{o.label}{o.on ? "" : ` (${o.off})`}</option>
            {/each}
          </select>
        </label>
      {/if}
      {#if !recordMode}
        {@const inhOff = tree.inheritedFieldForConnection(conn.id, "disabled")}
        <TriState label="Disabled" bind:value={editing.disabled} inherited={!!inhOff.value} from={inhOff.from?.name}
          title="Parked: not in use now, kept for later. Greyed out in the tree, cannot be opened (by hand, as a tunnel or from a workspace) and the LLM (MCP) does not see it, until it is enabled again. Only on this profile: never sent to a catalog."
          note="On: greyed out, cannot be opened, hidden from the LLM." />
        {@const inhAsk = tree.inheritedFieldForConnection(conn.id, "confirm_open")}
        <TriState label="Ask before opening" bind:value={editing.confirmOpen} inherited={!!inhAsk.value} from={inhAsk.from?.name}
          title="A question before a terminal, tunnel, console, database or Kafka tab is opened here, so production is not opened by a slip. Reconnecting or duplicating an open session does not ask, nor does what starts by itself. Only on this profile: never sent to a catalog."
          note="On: asks first, however it is opened. Run command asks too." />
      {/if}
      {#if !isLocal && !isWeb}
        {@const inhSens = tree.inheritedFieldForConnection(conn.id, "sensitive")}
        <TriState label="Sensitive" bind:value={editing.sensitive} inherited={!!inhSens.value} from={inhSens.from?.name}
          title="Production or otherwise critical. The LLM (MCP) cannot list, open, change or route through it; a Database tab asks before statements that change data; Kafka asks for the name before a delete."
          note="On: off limits to the LLM, writes and deletes confirmed." />
        {#if !recordMode && !isMobile}
          {@const inhSudo = tree.inheritedFieldForConnection(conn.id, "llm_sudo")}
          <TriState label="LLM may use sudo" bind:value={editing.llmSudo} inherited={!!inhSudo.value} from={inhSudo.from?.name}
            title="For a login whose sudo asks for a password. When a command the LLM (MCP) runs calls sudo, the app gives sudo the saved password: the Become password where one is chosen for sudo, otherwise the connection's own. It is not shown to the LLM. You approve such a command, on an auto-run (YOLO) session too; there you can let it be for the rest of the session. An auto-run LLM can change the login's start files, and with them catch the password. Only on this profile: never sent to a catalog."
            note="On: the saved password answers sudo, once you approve." />
          {@const inhShell = shellReachInherited(decodeBool(editing.sensitive), tree.foldersAbove(conn.folder_id))}
          <TriState label="Use in the local shell" bind:value={editing.shellSsh} inherited={inhShell.value} from={inhShell.from}
            title="Whether ssh, scp, sftp and git in the app's local shell may go here by name, with the login the app has. git@ with the server's own address uses your own ssh keys instead, unless On is picked here or on a folder above (Inherit with the default is not enough), or the server signs in as git with a credential of its own. Works only when it is switched on in Settings > Shells. Off by itself where Sensitive is on. Only on this profile: never sent to a catalog."
            note={shellName ? `There it is: ssh ${shellName}` : "Needs Connections in the local shell on in Settings > Shells."} />
        {/if}
      {/if}
      <div class="span-2"><ColorPicker
        value={editing.colorTag}
        onChange={(v) => { if (editing) editing = { ...editing, colorTag: v }; }}
      /></div>
      {#if isCatalogConn && recordMode && catRec?.form}<div class="span-2"><IconPicker
        kind="connection"
        targetId={conn.id}
        deferred
        allowImages={!!catRec.images}
        currentIconId={recIconShown.image_id || null}
        currentIconName={recIconShown.name}
        currentIconColor={recIconShown.color}
        fallbackEmoji=""
        onChange={(id) => (recordIcon = { image_id: id ?? "", name: null, color: null })}
        onNamedChange={(name, color) => (recordIcon = { image_id: "", name: name || null, color: name ? color || null : null })}
      /></div>{/if}
      {#if !isCatalogConn}<div class="span-2"><IconPicker
        kind="connection"
        targetId={conn.id}
        currentIconId={conn.icon_image_id}
        currentIconName={conn.icon_name}
        currentIconColor={conn.icon_color}
        fallbackEmoji=""
        onChange={() => tree.load()}
        onNamedChange={() => tree.load()}
      /></div>{/if}
      <div class="tag-editor span-2">
        <span class="tag-label">Tags{#if keptTags} <span class="lock-mark kept">Your own tags, kept on this machine (not in the catalog) <button type="button" class="linklike" onclick={() => resetKept("tags")}>reset</button></span>{:else if connLocked} <span class="lock-mark"><IconLock size={10} /> catalog</span>{/if}</span>
        {#if connLocked}
          <span class="locked-tags">{(conn.tags ?? []).join(", ") || "none"}</span>
        {:else}
          <TagInput bind:tags={editing.tags} known={tree.allTags()} />
        {/if}
      </div>
      <div class="span-2 notes-block">
        <div class="notes-head">
          <span>Notes</span>
          {#if keptNotes}<span class="lock-mark kept">Your own notes, kept on this machine (not in the catalog) <button type="button" class="linklike" onclick={() => resetKept("notes")}>reset</button></span>
          {:else if connLocked}<span class="lock-mark"><IconLock size={10} /> catalog</span>{:else}
          <div class="notes-mode">
            <button
              type="button"
              class:active={notesMode === "edit"}
              onclick={() => (notesMode = "edit")}
            >Edit</button>
            <button
              type="button"
              class:active={notesMode === "preview"}
              disabled={!editing.notes}
              onclick={() => (notesMode = "preview")}
            >Preview</button>
          </div>{/if}
        </div>
        {#if connLocked}
          <!-- svelte-ignore a11y_no_static_element_interactions -->
          <!-- svelte-ignore a11y_click_events_have_key_events -->
          <div class="notes-preview selectable" onclick={onNotesPreviewClick}>{#if editing.notes}{@html renderedNotes}{:else}<span class="hint">No notes in the catalog.</span>{/if}</div>
        {:else if notesMode === "edit"}
          <textarea bind:value={editing.notes} rows="6" placeholder="Markdown: # heading, **bold**, `code`, fenced ```, - lists, [link](https://…)" readonly={connLocked} class:locked={connLocked}></textarea>
          {#if recordMode}<span class="field-note rec-hint">Goes to everyone with access to "{catRec?.folder_name}". Never put secrets here.</span>{/if}
        {:else}
          <!-- svelte-ignore a11y_no_static_element_interactions -->
          <!-- svelte-ignore a11y_click_events_have_key_events -->
          <div class="notes-preview selectable" onclick={onNotesPreviewClick}>{@html renderedNotes}</div>
        {/if}
      </div>
      {#if dirty}
        <div class="span-2 dirty-hint">
          <span class="dirty-pill">Unsaved changes</span>
          <button class="link-save" onclick={saveConn}>{suggestMode && recordMode ? "Send suggestion" : "Save now"}</button>
          <button class="link-save" onclick={discardDraft} disabled={connSaving || folderSaving}>Discard</button>
        </div>
      {/if}
    </div>
    {#if !isLocal && !isWeb}
    <div class="quick-actions">
      <h2>Quick actions</h2>
      <div class="actions-row">
        <button onclick={() => copyField("hostname")} title="Copy host to clipboard">
          <IconHost size={13} /> Host
        </button>
        <button onclick={() => copyField("username")} title="Copy username to clipboard">
          <IconUser size={13} /> User
        </button>
        <button onclick={() => copyField("password")} title="Copy password (clears clipboard after 30s)">
          <IconLock size={13} /> Password
        </button>
        <span class="actions-sep" aria-hidden="true"></span>
        <button onclick={copySystemSshCommand} title="Copy `ssh …` invocation to clipboard">
          <IconClipboardCopy size={13} /> ssh command
        </button>
        <button onclick={launchInSystemTerminal} title="Open this connection in your OS terminal (Windows Terminal / Terminal.app / gnome-terminal / …)">
          <IconTerminal size={13} /> Launch in system terminal
        </button>
      </div>
      {#if copiedHint}<div class="ok-hint">{copiedHint}</div>{/if}
    </div>
    {/if}
    {:else if edTab === "connection"}
    <div class="form">
      {#if conn && tree.dynLinkByConn[conn.id]}
        {@const lk = tree.dynLinkByConn[conn.id]}
        <div class="span-2 dyn-link-note">
          <IconLink size={13} />
          <span>Stands for the inventory host <strong>{lk.name || lk.external_id}</strong> in {tree.folderById(lk.folder_id)?.name ?? "an inventory folder"}: the host is not listed there, and jump chains through it use this connection.</span>
          <button type="button" class="link-save" onclick={() => unlinkConnection(conn!.id)}>Unlink</button>
        </div>
      {/if}
      <div class="span-2 chain-field">
        <span class="chain-label">Path</span>
        <div class="chain-view">
          <img class="chain-app" src={appIcon} alt="This computer" title="This computer (ssh-tool)" />
          {#if connNet}
            {@const np = connNet.np}
            <svg class="chain-arrow" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 6l6 6-6 6"></path></svg>
            <button
              type="button"
              class="chain-hop chain-net"
              class:missing={!np}
              class:unbound={!np && !!parseMarker(connNet.id)}
              title={np
                ? `The first hop dials through the ${profileKindTitle(np)} profile ${np.name}${np.mode === "auto" ? ", only when the host is not reachable directly" : ""}${connNet.from ? ` (from ${connNet.from})` : ""}. Click to change it.`
                : parseMarker(connNet.id)
                  ? "A catalog placeholder for a network profile of your own. Click to bind it."
                  : "This network profile no longer exists. Click to pick another."}
              onclick={() => {
                const m = !np ? parseMarker(connNet.id) : null;
                if (m) { catalogs.open(m.catalogId, "slots", m.uuid); return; }
                netSelectEl?.scrollIntoView({ block: "nearest" }); netSelectEl?.focus();
              }}
            >
              <IconVpn size={14} />
              {#if np}
                <span>{np.name}</span>
                <span class="net-meta">{profileKindTitle(np)}{np.mode === "auto" ? " - auto" : ""}</span>
                {#if profileRunsHere(np)}
                  {@const st = vpnState(np)}
                  <span class="net-state {st.tone}" title={st.title}>{st.text}</span>
                {:else}
                  <span class="net-state warn" title={NOT_ON_MOBILE_TITLE}>{np.mode === "auto" ? "direct on mobile" : "not on mobile"}</span>
                {/if}
              {:else if parseMarker(connNet.id)}
                <span>{catalogs.markerShort(connNet.id)}</span>
              {:else}
                <span>missing profile</span>
              {/if}
            </button>
          {/if}
          {#each connChain as hop, i (i)}
            <svg class="chain-arrow" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 6l6 6-6 6"></path></svg>
            {#if hop.marker}
              {@const m = parseMarker(hop.marker)}
              <button type="button" class="chain-hop unbound" title={hop.title} onclick={() => m && catalogs.open(m.catalogId, "slots", m.uuid)}>
                <IconBastion size={14} />
                <span>{hop.label}</span>
              </button>
            {:else}
            <span class="chain-hop" class:missing={hop.empty} title={hop.title}>
              {#if hop.conn}
                <Icon imageId={hop.conn.icon_image_id} iconName={hop.conn.icon_name} iconColor={hop.conn.icon_color} size={14}><IconBastion size={14} /></Icon>
              {:else}
                <IconBastion size={14} />
              {/if}
              <span>{hop.label}</span>
            </span>
            {/if}
          {/each}
          <svg class="chain-arrow" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 6l6 6-6 6"></path></svg>
          <span class="chain-hop self">
            <Icon imageId={conn.icon_image_id} iconName={conn.icon_name} iconColor={conn.icon_color} size={14}><IconHost size={14} /></Icon>
            <span>{conn.name}</span>
          </span>
          <span class="chain-spacer"></span>
          <button type="button" class="chain-edit" onclick={() => (chainEditOpen = !chainEditOpen)}>{chainEditOpen ? "Done" : "Edit chain"}</button>
        </div>
        <span class="inh-hint path-hint">{connChainNote}{connNet?.from ? ` Network from ${connNet.from}.` : ""}
          <button type="button" class="linklike steps-toggle" aria-expanded={stepsOpen} onclick={toggleSteps}
            title="Each step's address, what it signs in with, and where each value comes from">{stepsOpen ? "Hide steps" : "Show steps"}</button>
          {#if conn.protocol === "ssh" || !conn.protocol}
            <button type="button" class="linklike steps-toggle" onclick={() => conn && void connectionCheck.open(conn.id)}
              title="Try the VPN, every jump host and the login, step by step, without opening a shell. Uses the saved settings.">Check connection</button>
          {/if}
        </span>
        {#if stepsOpen}
          <table class="path-steps">
            <tbody>
              {#each connSteps as st, i (i)}
                <tr class:target={st.kind === "target"}>
                  <td class="ps-step">
                    <span class="ps-name">
                      {#if st.kind === "network"}<IconVpn size={13} />{:else if st.kind === "jump"}<IconBastion size={13} />{:else}<IconHost size={13} />{/if}
                      {#if st.marker}
                        {@const m = parseMarker(st.marker)}
                        <button type="button" class="linklike ps-warn" title="Bind this placeholder" onclick={() => m && catalogs.open(m.catalogId, "slots", m.uuid)}>{st.name}</button>
                      {:else}
                        <span>{st.name}</span>
                      {/if}
                    </span>
                    <span class="ps-sub">{st.kind === "network" ? "network" : st.kind === "jump" ? (st.note ?? "jump host") : "target"}</span>
                  </td>
                  <td class="ps-addr">
                    {#if st.address}
                      <span class={st.address.tone ? `ps-${st.address.tone}` : ""}>{st.address.text}</span>
                      {#if st.address.from}<span class="ps-sub">{st.address.from}</span>{/if}
                    {/if}
                  </td>
                  <td class="ps-auth">
                    {#if st.signIn}
                      <span><span class="ps-sub">signs in with</span> {@render stepVal(st.signIn)}</span>
                      {#if st.signIn.from}<span class="ps-sub">{st.signIn.from}</span>{/if}
                    {/if}
                    {#each st.extra as x (x.label)}
                      <span><span class="ps-sub">{x.label}</span> {@render stepVal(x.value)}</span>
                      {#if x.value.from}<span class="ps-sub">{x.value.from}</span>{/if}
                    {/each}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        {/if}
        {#if chainEditOpen}
          <div class="chain-editor">
            <JumpChainEditor selfId={conn?.id} value={editing.jumpHost} onChange={(v) => { if (editing) editing = { ...editing, jumpHost: v }; }} />
          </div>
        {/if}
      </div>
      <label title={isWeb ? "Which VPN's browser opens this page. Direct = your normal browser." : "Route the first SSH hop through a userspace VPN tunnel (no TUN adapter, no admin rights)."}>
        Network
        <select bind:this={netSelectEl} bind:value={editing.networkProfile}>
          <option value="">{inheritLabel}</option>
          <option value="__direct__">Direct - no tunnel</option>
          {#each networkProfiles.list as np (np.id)}
            <option value={np.id}>via {np.name} ({profileKindTitle(np)})</option>
          {/each}
        </select>
        <span class="field-note">
          {networkProfiles.list.length === 0 ? "No network profiles yet - " : "Network profiles live in "}
          <button class="linklike" onclick={(e) => { e.preventDefault(); view.setTabSettingsSection("network"); }}>
            Settings -&gt; Network profiles</button>.
        </span>
      </label>
      <label>Auto-reconnect
        <select bind:value={editing.autoReconnect}>
          <option value="">{inheritLabel}</option>
          <option value="on">On - retry with backoff after drop</option>
          <option value="off">Off - drop = closed</option>
        </select>
      </label>
      <label title="Anti-idle: send an SSH keepalive every N seconds so a bastion or firewall doesn't drop the connection when it's quiet. Blank inherits the folder's value; 0 sends nothing. A dead connection is still detected either way - with 0 it just takes up to a minute longer.">
        Keepalive / anti-idle (s)
        <input
          type="number"
          min="0"
          max="3600"
          step="5"
          bind:value={editing.keepalive}
          placeholder="(inherit · 0 = off)"
        />
        <span class="field-note">Stops idle drops. Blank = inherit folder, 0 = send nothing (a dead link is still detected, just slower).</span>
      </label>
      {#if dirty}
        <div class="span-2 dirty-hint">
          <span class="dirty-pill">Unsaved changes</span>
          <button class="link-save" onclick={saveConn}>{suggestMode && recordMode ? "Send suggestion" : "Save now"}</button>
          <button class="link-save" onclick={discardDraft} disabled={connSaving || folderSaving}>Discard</button>
        </div>
      {/if}
    </div>
    {:else if edTab === "terminal"}
    <div class="form">
      {#if !isLocal}
        <p class="section-label span-2">Switch user</p>
        <BecomeFields bind:f={editing} inh={becomeInherited(conn.folder_id ?? null)} note="Switches to this user after login, before the initial command. Blank = inherit." />
        <p class="section-label span-2">Startup</p>
      {/if}
      <label class="span-2" title="A command run in the shell right after connect - e.g. cd /var/www, tmux new -A -s main, source venv/bin/activate. Blank inherits the folder's value.">
        {isLocal ? "Command" : "Initial command"}
        <textarea
          class="cmd-input"
          rows="2"
          bind:value={editing.initialCommand}
          placeholder={isLocal ? "e.g. telnet 10.0.0.5   ·   claude   ·   screen /dev/ttyUSB0" : "(inherit) e.g. cd /var/www"}
        ></textarea>
        {#if recordMode}<span class="field-note rec-hint">Goes to everyone with access to "{catRec?.folder_name}". Never put secrets here.</span>{/if}
        <span class="field-note">
          {#if isLocal}
            The command this connection runs in the shell (the point of a local connection). Blank = just an interactive shell. One command per line.
          {:else}
            Run in the shell on connect. Blank = inherit folder. One command per line.
          {/if}
        </span>
      </label>
      <label title="Wait this long between the lines of a multi-line command. Needed when a line replaces the shell that reads the next one.">
        Delay between lines (ms)
        <input
          type="number"
          min="0"
          max="60000"
          bind:value={editing.initialCommandDelay}
          placeholder={isLocal ? "0" : "(inherit)"}
        />
        <span class="field-note">{isLocal ? "0 = no pause." : "Blank = inherit folder, 0 = no pause."} Raise it when a line starts a new shell (<code>sudo su - user</code>) and the lines after it get swallowed.</span>
      </label>
      <label class="span-2 inline-check" title="Connect as usual, but leave the tab out of the tab bar. For background helpers - a keepalive loop, a tail, a watcher - where the point is that it runs, not that you watch it.">
        <input type="checkbox" bind:checked={editing.openHidden} />
        <span class="inline-check-text">
          Open in the background
          <span class="field-note">
            The session connects and keeps running; its tab is hidden. The tab
            bar shows a count of hidden tabs, and Ctrl+K finds them.
          </span>
        </span>
      </label>
      {#if dirty}
        <div class="span-2 dirty-hint">
          <span class="dirty-pill">Unsaved changes</span>
          <button class="link-save" onclick={saveConn}>{suggestMode && recordMode ? "Send suggestion" : "Save now"}</button>
          <button class="link-save" onclick={discardDraft} disabled={connSaving || folderSaving}>Discard</button>
        </div>
      {/if}
    </div>
    {:else if edTab === "forwards"}
    {#if connTunnelOnly}
      <div class="form tunnel-card">
        <div class="span-2 tunnel-state">
          {#if connTunnel}
            <span class="ed-pill {tunnelTone(connTunnel)}"><span class="ed-dot"></span>{tunnelText(connTunnel)}</span>
          {/if}
          <span class="field-note">A tunnel has no shell and no tab: starting it brings up every forward below.</span>
          <span class="chain-spacer"></span>
          {#if connTunnel && tunnels.running(connTunnel)}
            <button onclick={() => tunnels.stop(conn!.id)}>Stop tunnel</button>
          {:else}
            <button class="primary" onclick={() => tunnels.start(conn!.id)}>{connTunnel?.state === "error" ? "Try again" : "Start tunnel"}</button>
          {/if}
        </div>
        <label title="Start this tunnel when the app starts (once the vault is open).">Start with the app
          <select bind:value={editing.tunnelAutostart}>
            <option value="">(inherit: {connInhAutostart.value ? "on" : "off"}{connInhAutostart.from ? `, from ${connInhAutostart.from}` : ""})</option>
            <option value="on">On</option>
            <option value="off">Off</option>
          </select>
        </label>
      </div>
    {/if}
    <div class="form-width"><PortForwards connection={conn} /></div>
    <div class="form">
      {#if dirty}
        <div class="span-2 dirty-hint">
          <span class="dirty-pill">Unsaved changes</span>
          <button class="link-save" onclick={saveConn}>{suggestMode && recordMode ? "Send suggestion" : "Save now"}</button>
          <button class="link-save" onclick={discardDraft} disabled={connSaving || folderSaving}>Discard</button>
        </div>
      {/if}
    </div>
    {:else if edTab === "vnc"}
    <div class="form">
      <div class="span-2 vnc-section" class:on={connVncOn}>
        <div class="vnc-head">
          <button type="button"
            class="vnc-switch"
            role="switch"
            aria-label="Enable VNC console"
            aria-checked={connVncOn}
            onclick={() => { if (editing) editing = { ...editing, vncEnabled: flipTri(editing.vncEnabled, encodeBool(conn?.overrides?.vnc_enabled), vncInheritedOn) }; }}
          >
            <span class="vnc-knob"></span>
          </button>
          <span class="vnc-title">VNC console</span>
          <span class="vnc-spacer"></span>
          {#if connVncOn}
            <button type="button" class="vnc-open" onclick={openVncConsole}>Open console</button>
          {/if}
        </div>
        {#if connVncOn}
        <div class="vnc-grid">
          <label>RFB port
            <input
              type="number"
              min="1"
              max="65535"
              bind:value={editing.vncPort}
              placeholder="(inherit · 5900)"
            />
          </label>
          <label>Reach the port
            <select bind:value={editing.vncTunnel}>
              <option value="">{inheritLabel}</option>
              <option value="off">Direct - dial host:port</option>
              <option value="on">Through SSH - dial 127.0.0.1:port on the remote</option>
            </select>
          </label>
          {#if !recordMode}
          <label class="span-2">VNC password
            <div class="row pass-row">
              <PasswordInput
                bind:value={vncPasswordInput}
                placeholder={vncPasswordHasValue ? "(saved - type to change)" : "(none - noVNC prompts if required)"}
              />
              {#if vncPasswordHasValue}
                <button type="button" class="danger" onclick={clearVncPassword}>Clear</button>
              {/if}
            </div>
          </label>
      {/if}
        </div>
        {/if}
      </div>
      <p class="span-2 field-note">To open VNC on a double-click instead of a terminal, pick <strong>VNC console</strong> under General -&gt; Double-click opens.</p>
      {#if dirty}
        <div class="span-2 dirty-hint">
          <span class="dirty-pill">Unsaved changes</span>
          <button class="link-save" onclick={saveConn}>{suggestMode && recordMode ? "Send suggestion" : "Save now"}</button>
          <button class="link-save" onclick={discardDraft} disabled={connSaving || folderSaving}>Discard</button>
        </div>
      {/if}
    </div>
    {:else if edTab === "services"}
    <div class="form">
      <DbSettingsEditor
        bind:draft={editing.db}
        {inheritLabel}
        inheritedOn={dbInheritedFrom(conn?.folder_id, "db_enabled") === true}
        savedEnabled={encodeBool(conn?.overrides?.db_enabled)}
        effectiveOn={connDbOn}
        effectiveEngine={dbInheritedFrom(conn?.folder_id, "db_engine") ?? ""}
        inheritedReadOnly={dbInheritedFrom(conn?.folder_id, "db_read_only") === true}
        inheritedTimeout={dbInheritedFrom(conn?.folder_id, "db_query_timeout")}
        onOpen={() => { if (conn) connectionActions.openDb(conn.id); }}
        showTargets
        inheritedTargets={dbFolderTargets(conn?.folder_id)}
        connName={conn?.name ?? ""}
        onOpenTarget={(id) => { if (conn) connectionActions.openDb(conn.id, id); }}
      />
      <KafkaSettingsEditor
        bind:draft={editing.kafka}
        {inheritLabel}
        inheritedOn={kafkaInheritedFrom(conn?.folder_id)}
        savedEnabled={encodeBool(conn?.overrides?.kafka_enabled)}
        effectiveOn={editing.kafka.enabled === "on" || (editing.kafka.enabled === "" && kafkaInheritedFrom(conn?.folder_id))}
        inheritedReadOnly={dbInheritedFrom(conn?.folder_id, "kafka_read_only") === true}
        inheritedInTree={dbInheritedFrom(conn?.folder_id, "kafka_in_tree") !== false}
        ownChoice={!recordMode}
        onOpen={() => { if (conn) connectionActions.openKafka(conn.id); }}
      />
      <p class="span-2 field-note">To open the database or Kafka on a double-click instead of a terminal, pick it under General -&gt; Double-click opens. Changes apply to the next tab you open.</p>
      {#if dirty}
        <div class="span-2 dirty-hint">
          <span class="dirty-pill">Unsaved changes</span>
          <button class="link-save" onclick={saveConn}>{suggestMode && recordMode ? "Send suggestion" : "Save now"}</button>
          <button class="link-save" onclick={discardDraft} disabled={connSaving || folderSaving}>Discard</button>
        </div>
      {/if}
    </div>
    {:else if edTab === "advanced"}
    <div class="form">
      <label>Verbose connect log
        <select bind:value={editing.verbose}>
          <option value="">{inheritLabel}</option>
          <option value="on">On - show TCP / handshake / auth diagnostics</option>
          <option value="off">Off</option>
        </select>
      </label>
      {#if dirty}
        <div class="span-2 dirty-hint">
          <span class="dirty-pill">Unsaved changes</span>
          <button class="link-save" onclick={saveConn}>{suggestMode && recordMode ? "Send suggestion" : "Save now"}</button>
          <button class="link-save" onclick={discardDraft} disabled={connSaving || folderSaving}>Discard</button>
        </div>
      {/if}
    </div>
    {@const jumpUsers = tree.bastionMap.get(conn.id) ?? []}
    {#if jumpUsers.length}
      <div class="jump-users">
        <h2>Jump host for ({jumpUsers.length})</h2>
        <ul>
          {#each jumpUsers as u (u.kind + u.id)}
            <li>
              <button class="usage-link" type="button" title={`Reveal ${u.label} in the connections tree`}
                onclick={() => view.reveal(u.kind, u.id)}>
                {#if u.kind === "folder"}
                  <IconFolder size={13} /> <strong>{tree.folderById(u.id)?.name ?? u.label}</strong> <span class="muted">(folder - everything in it)</span>
                {:else}
                  <IconHost size={13} /> <strong>{u.label}</strong> <span class="muted">- {tree.connectionById(u.id)?.hostname ?? ""}</span>
                {/if}
              </button>
            </li>
          {/each}
        </ul>
      </div>
    {/if}
    <details class="resolved">
      <summary><h2>Resolved &amp; inherited</h2></summary>
      {#if resolveErr}
        <div class="err">{resolveErr}</div>
      {:else if resolved}
        {@const ovr = conn.overrides ?? {}}
        <table class="resolved-table">
          <thead>
            <tr>
              <th>Field</th>
              <th>Effective value</th>
              <th>Source</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>username</td>
              <td>{resolved.username ?? "-"}</td>
              <td>{ovr.username ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>port</td>
              <td>{resolved.port}</td>
              <td>{ovr.port !== undefined ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>credential</td>
              <td>{resolved.auth_ref ? (credentials.byId(resolved.auth_ref)?.name ?? resolved.auth_ref) : "-"}</td>
              <td>{ovr.auth_ref === "" ? "none (override)" : ovr.auth_ref ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>jump chain</td>
              <td>
                {#if resolved.jump_host}
                  {@const chain = jumpChainNames(resolved.jump_host)}
                  {chain.length > 0 ? chain.join(" → ") : "-"}
                {:else}
                  none
                {/if}
              </td>
              <td>{ovr.jump_host ? `override (${ovr.jump_host.kind})` : "inherited"}</td>
            </tr>
            <tr>
              <td>auto-reconnect</td>
              <td>{resolved.auto_reconnect ? "on" : "off"}</td>
              <td>{ovr.auto_reconnect !== undefined ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>verbose</td>
              <td>{resolved.verbose ? "on" : "off"}</td>
              <td>{ovr.verbose !== undefined ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>tunnel only</td>
              <td>{resolved.tunnel_only ? (resolved.tunnel_autostart ? "on, starts on launch" : "on") : "off"}</td>
              <td>{ovr.tunnel_only !== undefined || ovr.tunnel_autostart !== undefined ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>database</td>
              <td>{resolved.db_enabled ? `${dbEngineInfo(resolved.db_engine).short} ${resolved.db_addr || "127.0.0.1"}${resolved.db_name ? "/" + resolved.db_name : ""} · ${resolved.db_use_tunnel ? "through SSH" : "direct"}${resolved.db_read_only ? " · read-only" : ""}${resolved.db_tls !== "disable" ? ` · TLS ${resolved.db_tls}` : ""}${resolved.db_credential_ref ? "" : " · no login"}` : "off"}</td>
              <td>{Object.keys(ovr).some((k) => k.startsWith("db_")) ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>kafka</td>
              <td>{resolved.kafka_enabled ? `${resolved.kafka_bootstrap || "(no bootstrap)"} · ${resolved.kafka_use_tunnel ? "through SSH" : "direct"}${resolved.kafka_read_only ? " · read-only" : ""}${resolved.kafka_tls ? " · TLS" : ""}${resolved.kafka_sasl ? ` · SASL ${resolved.kafka_sasl}` : ""}` : "off"}</td>
              <td>{Object.keys(ovr).some((k) => k.startsWith("kafka_")) ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>keepalive</td>
              <td>{resolved.keepalive_interval ? `${resolved.keepalive_interval}s` : "default"}</td>
              <td>{ovr.keepalive_interval !== undefined ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>terminal type</td>
              <td>{resolved.terminal_type || "-"}</td>
              <td>{ovr.terminal_type ? "override" : "inherited"}</td>
            </tr>
            <tr>
              <td>color tag</td>
              <td>
                {#if resolved.color_tag}
                  <span class="tag-swatch" style:background={resolved.color_tag}></span>
                  {resolved.color_tag}
                {:else}-{/if}
              </td>
              <td>{ovr.color_tag ? "override" : "inherited"}</td>
            </tr>
          </tbody>
        </table>
        <details class="resolved-raw">
          <summary>Raw JSON</summary>
          <pre>{JSON.stringify(resolved, null, 2)}</pre>
        </details>
      {:else}
        <div class="muted">resolving…</div>
      {/if}
    </details>
    {/if}

  {/if}
</section>

{#if deleteItems.length > 0}
  <DeleteConfirm
    items={deleteItems}
    onConfirm={confirmDelete}
    onCancel={cancelDelete}
  />
{/if}

{#if batchExecOpen}
  <BatchExecModal
    onClose={() => (batchExecOpen = false)}
    hostsOverride={batchExecHosts}
  />
{/if}

{#if kpPickerOpen}
  <KeepassEntryPicker
    onClose={() => { kpPickerOpen = false; kpPickerTarget = null; }}
    onPick={onKeepassPick}
  />
{/if}

{#if bwPickerOpen}
  <BitwardenEntryPicker
    onClose={() => { bwPickerOpen = false; bwPickerTarget = null; }}
    onPick={onBitwardenPick}
  />
{/if}

{#if infPickerOpen}
  <InfisicalEntryPicker
    onClose={() => { infPickerOpen = false; infPickerTarget = null; }}
    onPick={onInfisicalPick}
  />
{/if}

{#if credCreate}
  {@const t = credCreate}
  <CredentialCreate stacked loginOnly defaultName={t.name}
    onCreated={async (id) => { await credentials.load(); if (t.connId ? conn?.id === t.connId : folder?.id === t.folderId) assignPicked(t.connId ? "connection" : "folder", id); }}
    onClose={() => (credCreate = null)} />
{/if}

{#if slotCreate}
  {@const t = slotCreate}
  <CredentialCreate stacked loginOnly defaultName={t.name}
    onCreated={(id) => void bindSlotFromEditor(t.catalogId, t.uuid, id)}
    onClose={() => (slotCreate = null)} />
{/if}

<style>
  /* Shared catalogs. */
  .rec-hint { color: var(--peach-text); }
  .lock-mark { font-size: 10px; opacity: 0.7; display: inline-flex; align-items: center; gap: 2px; margin-left: 4px; }
  .lock-mark.kept { opacity: 1; color: var(--teal-text); gap: 6px; }
  input.locked, textarea.locked { background: repeating-linear-gradient(135deg, transparent 0 6px, color-mix(in srgb, var(--border, #333) 35%, transparent) 6px 7px); cursor: not-allowed; opacity: 0.85; }
  .ov-mark { font-size: 10px; color: var(--teal-text); border: 1px solid color-mix(in srgb, var(--teal) 50%, transparent); border-radius: 999px; padding: 0 2px 0 6px; margin-left: 4px; display: inline-flex; align-items: center; gap: 2px; }
  .slot-inline { display: flex; flex-direction: column; gap: 4px; margin: -4px 0 6px; }
  .slot-inline .bind-link { align-self: flex-start; }
  .ov-mark button, .bind-link { background: none; border: none; padding: 0 2px; color: var(--sapphire-text); cursor: pointer; font-size: 10px; }
  .locked-tags { font-size: var(--fs-sm); opacity: 0.85; }
  .save-err { margin: 6px 0; }
  .skeleton-name { opacity: 0.6; font-style: italic; }

  /* No top padding: the scrollport top must equal the content top so the
     sticky header can sit flush at top:0 with no gap for content to show
     through. The header supplies its own top padding. */
  .detail { padding: 0 1.25rem 1rem; overflow: auto; color: var(--text); }
  /* Small explanatory note under a form field (e.g. keepalive). */
  .linklike {
    background: none;
    border: none;
    padding: 0;
    font: inherit;
    color: var(--blue-text);
    cursor: pointer;
    text-decoration: underline;
  }
  /* The initial command is a textarea so a multi-line snippet (a loop, a
     couple of setup lines) can be pasted as-is. Monospace because the
     content is shell, and vertically resizable only - horizontal growth
     would break the two-column grid. */
  .cmd-input {
    font-family: ui-monospace, monospace;
    font-size: var(--fs-sm);
    resize: vertical;
    min-height: 2.2rem;
  }
  .field-note {
    display: block;
    margin-top: 0.15rem;
    font-size: var(--fs-xs);
    color: var(--overlay1, var(--subtext0));
    line-height: 1.3;
  }
  .title-input {
    background: transparent;
    border: none;
    border-bottom: 1px solid var(--surface0);
    color: var(--text);
    font: inherit;
    font-size: var(--fs-lg);
    font-weight: 600;
    padding: 0.1rem 0.2rem;
    width: 100%;
    max-width: 320px;
  }
  .title-input:focus { outline: none; border-bottom-color: var(--blue); }
  .section-label {
    font-size: var(--fs-sm);
    color: var(--overlay0);
    margin: 0 0 0.5rem;
    line-height: 1.4;
  }
  .muted { color: var(--overlay0); }
  header {
    display: flex; align-items: center; justify-content: space-between;
    border-bottom: 1px solid var(--surface0);
    padding-bottom: 0.5rem; margin-bottom: 1rem;
    /* Keep the name + Save / Connect / Use-different-credential / Delete
       actions visible while the form scrolls. The .detail container has
       1rem top / 1.25rem side padding; pull the sticky header out to the
       container edges and re-pad it so its background covers the full width
       and it sits flush at the top. */
    position: sticky;
    top: 0;
    z-index: 5;
    background: var(--base);
    /* .detail has no top padding now; pull out to the side edges only and
       supply the top spacing here so the header sits flush at top:0 with no
       gap above it for scrolling content to show through. */
    margin: 0 -1.25rem 1rem;
    padding: 1rem 1.25rem 0.5rem;
    flex-wrap: wrap;
    gap: 0.4rem 0.5rem;
  }
  .head-actions { display: flex; gap: 0.5rem; flex-wrap: wrap; }
  /* Editor header: title + who/where on the left, actions on the right,
     the tab bar under both. The tabs sit in the sticky header so they stay
     reachable while a long tab scrolls. */
  header.ed-head { padding-bottom: 0; }
  .ed-title { display: flex; flex-direction: column; gap: 0.15rem; min-width: 0; }
  .ed-title h1 { display: flex; align-items: center; gap: 0.4rem; flex-wrap: wrap; }
  .ed-name { overflow: hidden; text-overflow: ellipsis; }
  .ed-sub {
    font-size: var(--fs-sm); color: var(--subtext0);
    font-family: ui-monospace, monospace;
    overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  }
  .ed-pill {
    display: inline-flex; align-items: center; gap: 0.35rem;
    font-size: var(--fs-xs); font-weight: 500;
    padding: 0.1rem 0.55rem; border-radius: 999px;
    border: 1px solid var(--surface1); color: var(--subtext0);
  }
  .ed-dot { width: 7px; height: 7px; border-radius: 50%; background: currentColor; }
  .ed-pill.ok { color: var(--green-text); }
  .ed-pill.warn { color: var(--yellow-text); }
  .ed-pill.bad { color: var(--red-text); }
  .ed-pill.idle { color: var(--overlay1); }
  .more-btn { display: inline-flex; align-items: center; padding-inline: 0.45rem; }
  /* The stage text ("Not reachable directly - starting VPN ...") can be
     long; the full text is in the tooltip. */
  .connect-btn { max-width: 24rem; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .ed-tabs {
    flex-basis: 100%;
    display: flex; flex-wrap: wrap; gap: 0.1rem;
    margin-top: 0.35rem;
  }
  .ed-tabs button {
    background: transparent; border: 0; border-radius: 0;
    border-bottom: 2px solid transparent;
    color: var(--subtext0);
    padding: 0.45rem 0.75rem;
    font: inherit; font-size: var(--fs-sm);
    cursor: pointer;
  }
  .ed-tabs button:hover { color: var(--text); }
  .ed-tabs button.active { color: var(--text); border-bottom-color: var(--primary); font-weight: 600; }
  .ed-warn {
    margin-left: 0.35rem; font-size: var(--fs-xs); font-weight: 700;
    color: var(--on-yellow); background: var(--yellow);
    border-radius: 999px; padding: 0 0.4rem;
  }
  /* Jump chain as cards: this computer -> hops -> this host. */
  .chain-field { display: flex; flex-direction: column; gap: 0.3rem; }
  .path-hint .steps-toggle { margin-left: 0.4rem; }
  .dyn-link-note {
    display: flex; align-items: center; gap: 0.5rem;
    font-size: var(--fs-sm); color: var(--subtext0);
    padding: 0.35rem 0.6rem; border-radius: var(--r-sm);
    background: color-mix(in srgb, var(--blue) 10%, transparent);
  }
  .dyn-link-note span { flex: 1; }
  .path-steps { width: 100%; border-collapse: collapse; font-size: var(--fs-sm); }
  .path-steps td { vertical-align: top; padding: 0.3rem 0.5rem; border-top: 1px solid var(--surface0); }
  .path-steps td > span { display: block; }
  .path-steps tr.target td { border-top-color: var(--surface1); }
  .path-steps .ps-step { width: 30%; }
  .path-steps .ps-addr { width: 35%; font-family: ui-monospace, monospace; word-break: break-all; }
  .path-steps .ps-addr .ps-sub { font-family: inherit; }
  .path-steps .ps-name { display: inline-flex !important; align-items: center; gap: 0.35rem; }
  .path-steps .ps-sub { color: var(--overlay1); font-size: var(--fs-xs, 0.75rem); }
  .path-steps .ps-warn { color: var(--peach-text); }
  .path-steps .ps-muted { color: var(--overlay1); }
  .chain-label { font-size: var(--fs-sm); color: var(--subtext0); }
  .chain-view {
    display: flex; align-items: center; flex-wrap: wrap; gap: 0.4rem;
    background: var(--mantle); border: 1px solid var(--surface0);
    border-radius: var(--r-md); padding: 0.45rem 0.6rem;
  }
  .chain-app { width: 22px; height: 22px; display: block; }
  .chain-arrow { color: var(--overlay1); flex: none; }
  .chain-hop {
    display: inline-flex; align-items: center; gap: 0.35rem;
    background: var(--surface0); border-radius: var(--r-md);
    padding: 0.15rem 0.5rem 0.15rem 0.35rem;
    font-size: var(--fs-sm); font-family: ui-monospace, monospace;
  }
  .chain-hop.self { outline: 1px solid var(--blue); }
  /* The network profile: transport under the chain, not an SSH hop. */
  .chain-net {
    background: transparent; border: 1px dashed var(--mauve, #b675f0); color: var(--text);
    cursor: pointer; font: inherit; font-size: var(--fs-sm); font-family: ui-monospace, monospace;
  }
  .chain-net :global(svg) { color: var(--mauve, #b675f0); }
  .chain-net:hover { background: var(--surface0); }
  .chain-net.missing, .chain-hop.missing { border-color: var(--red); color: var(--red-text); }
  /* A catalog placeholder not bound yet: to do, not broken. */
  .chain-net.unbound, .chain-hop.unbound { border: 1px dashed var(--peach); color: var(--peach-text); }
  button.chain-hop.unbound { background: transparent; cursor: pointer; font: inherit; font-size: var(--fs-sm); font-family: ui-monospace, monospace; }
  button.chain-hop.unbound:hover { background: var(--surface0); }
  .net-meta { color: var(--overlay1); font-family: ui-sans-serif, system-ui, sans-serif; font-size: var(--fs-xs); }
  .net-state { font-family: ui-sans-serif, system-ui, sans-serif; font-size: var(--fs-xs); font-weight: 600; }
  .net-state.ok { color: var(--green-text); }
  .net-state.warn { color: var(--yellow-text); }
  .net-state.off { color: var(--overlay0); }
  .chain-spacer { flex: 1; }
  .chain-edit { font-size: var(--fs-sm); padding: 0.2rem 0.6rem; }
  .chain-editor { margin-top: 0.3rem; }
  /* Forwards tab: the tunnel's own controls above the forward list. */
  .tunnel-card {
    background: var(--mantle); border: 1px solid var(--surface0);
    border-radius: var(--r-md); padding: 0.75rem 0.9rem; margin-bottom: 1rem;
  }
  .tunnel-state { display: flex; align-items: center; gap: 0.6rem; flex-wrap: wrap; }
  .fav-toggle {
    display: inline-flex;
    align-items: center;
    background: transparent;
    border: 0;
    color: var(--surface2);
    cursor: pointer;
    font: inherit;
    padding: 0 0.3rem;
    margin-right: 0.1rem;
  }
  .fav-toggle:hover { color: var(--yellow-text); }
  .fav-toggle.active { color: var(--yellow-text); }
  h1 { margin: 0; font-size: var(--fs-lg); font-weight: 600; }
  h2 {
    margin-top: 2rem; font-size: var(--fs-sm);
    text-transform: uppercase; letter-spacing: 0.05em; color: var(--subtext0);
  }
  /* Resolved-settings is opt-in noise - collapse it by default so the
     editor doesn't end with a wall of JSON. The h2 stays as the
     visible summary; <details>'s native marker reads as the toggle. */
  .resolved summary { cursor: pointer; }
  .resolved summary h2 { display: inline-block; margin: 0; padding: 0 0.3rem; }
  .resolved { margin-top: 2rem; }
  .resolved-table {
    width: 100%;
    border-collapse: collapse;
    margin-top: 0.5rem;
    font-size: var(--fs-sm);
  }
  .resolved-table th {
    text-align: left;
    color: var(--overlay0);
    font-weight: 600;
    font-size: var(--fs-xs);
    text-transform: uppercase;
    letter-spacing: 0.05em;
    border-bottom: 1px solid var(--surface0);
    padding: 0.3rem 0.5rem 0.3rem 0;
  }
  .resolved-table td {
    padding: 0.3rem 0.5rem 0.3rem 0;
    border-bottom: 1px solid var(--surface0);
    vertical-align: top;
  }
  .resolved-table td:first-child {
    color: var(--subtext0);
    font-family: ui-monospace, monospace;
    font-size: var(--fs-sm);
    width: 9rem;
  }
  .resolved-table td:last-child {
    color: var(--overlay0);
    font-size: var(--fs-xs);
    text-align: right;
  }
  .resolved-raw {
    margin-top: 0.6rem;
  }
  .resolved-raw summary {
    color: var(--overlay0);
    font-size: var(--fs-sm);
    cursor: pointer;
    padding: 0.3rem 0;
  }
  .resolved-raw pre {
    background: var(--mantle);
    padding: 0.6rem;
    border-radius: var(--r-sm);
    overflow: auto;
    font-size: var(--fs-xs);
    margin: 0.3rem 0 0;
  }
  .tag-swatch {
    display: inline-block;
    width: 0.8rem;
    height: 0.8rem;
    border-radius: var(--r-sm);
    vertical-align: middle;
    margin-right: 0.3rem;
    border: 1px solid var(--surface0);
  }
  pre {
    background: var(--crust); padding: 0.5rem 0.75rem;
    border-radius: var(--r-sm); font-size: var(--fs-sm); overflow: auto;
  }
  /* Grid lets fields land 2-up on wide screens - auto-fit keeps it
     single-column under ~620px so phone-skinny windows stay readable.
     Items that need full width (.row, jump editor, batch warnings)
     declare `grid-column: 1 / -1`. */
  .form {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
    gap: 0.6rem 1rem;
    max-width: 1080px;
  }
  .cat-doc { border: 1px solid var(--surface0); border-left: 3px solid var(--sapphire); border-radius: var(--r-md); padding: 6px 12px; }
  .cat-doc h4 { margin: 0 0 4px; font-size: var(--fs-sm); }
  .cat-doc h4 span { font-weight: 400; color: var(--overlay1); }
  .cat-doc .md { font-size: var(--fs-sm); }
  .form > .row,
  .form > .span-2 { grid-column: 1 / -1; }
  .save-row {
    display: flex;
    align-items: center;
    gap: 0.6rem;
  }
  .saved-pill {
    color: var(--green-text);
    font-size: var(--fs-sm);
    font-weight: 600;
  }
  /* Save lives in the header next to Connect/Delete. It's disabled
     (greyed) when there's nothing to save, and tinted yellow when there
     are unsaved edits so it stands out as the thing to click. */
  .save-btn {
    font-weight: 600;
  }
  .save-btn:disabled {
    opacity: 0.45;
    cursor: default;
  }
  .save-btn.dirty {
    background: var(--yellow);
    color: var(--on-yellow);
  }
  .save-btn.dirty:hover:not(:disabled) {
    background: var(--peach);
  }
  /* Just-saved confirmation: disabled (nothing to save) but shown in
     full-opacity green so the "✓ Saved" reads clearly for its 1.8s. */
  .save-btn.just-saved:disabled {
    opacity: 1;
    color: var(--green-text);
  }
  /* In-form reminder near the bottom that there are unsaved edits, with
     a shortcut to save without scrolling back up to the header. */
  .dirty-hint {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    margin-top: 0.2rem;
  }
  .dirty-pill {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    color: var(--yellow-text);
    font-size: var(--fs-sm);
    font-weight: 600;
  }
  .dirty-pill::before {
    content: "";
    width: 7px; height: 7px;
    border-radius: 50%;
    background: var(--yellow);
  }
  .link-save {
    background: transparent;
    border: 0;
    color: var(--blue-text);
    font: inherit;
    font-size: var(--fs-sm);
    text-decoration: underline;
    cursor: pointer;
    padding: 0;
  }
  .link-save:hover { color: var(--lavender); }
  .form label {
    display: flex; flex-direction: column; gap: 0.25rem;
    font-size: var(--fs-sm); color: var(--subtext0);
  }
  .form .row { display: flex; gap: 0.6rem; }
  .form .grow { flex: 1; }
  .form .port { width: 5rem; }
  .notes-block { display: flex; flex-direction: column; gap: 0.25rem; }
  .notes-head {
    display: flex;
    justify-content: space-between;
    align-items: center;
    font-size: var(--fs-sm);
    color: var(--subtext0);
  }
  .notes-mode { display: flex; gap: 0.2rem; }
  .notes-mode button {
    background: transparent;
    color: var(--subtext0);
    border: 1px solid var(--surface0);
    padding: 0.15rem 0.55rem;
    font-size: var(--fs-xs);
    border-radius: var(--r-sm);
  }
  .notes-mode button:hover:not(:disabled) { background: var(--surface0); color: var(--text); }
  .notes-mode button.active {
    background: var(--surface0);
    color: var(--text);
    border-color: var(--surface1);
  }
  .notes-preview {
    background: var(--mantle);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.6rem 0.8rem;
    color: var(--text);
    font-size: var(--fs-sm);
    line-height: 1.5;
    min-height: 5rem;
    max-height: 18rem;
    overflow-y: auto;
  }
  .notes-preview :global(h1),
  .notes-preview :global(h2),
  .notes-preview :global(h3),
  .notes-preview :global(h4),
  .notes-preview :global(h5),
  .notes-preview :global(h6) {
    margin: 0.6rem 0 0.3rem;
    color: var(--text);
    font-weight: 600;
  }
  .notes-preview :global(h1) { font-size: var(--fs-md); }
  .notes-preview :global(h2) { font-size: var(--fs-md); }
  .notes-preview :global(h3) { font-size: var(--fs-md); }
  .notes-preview :global(h4),
  .notes-preview :global(h5),
  .notes-preview :global(h6) { font-size: var(--fs-sm); color: var(--subtext0); }
  .notes-preview :global(p) { margin: 0.35rem 0; }
  .notes-preview :global(ul),
  .notes-preview :global(ol) { margin: 0.35rem 0; padding-left: 1.4rem; }
  .notes-preview :global(li) { margin: 0.1rem 0; }
  .notes-preview :global(code) {
    background: var(--surface0);
    color: var(--pink-text);
    padding: 0.05rem 0.35rem;
    border-radius: var(--r-sm);
    font-family: ui-monospace, monospace;
    font-size: var(--fs-sm);
  }
  .notes-preview :global(pre) {
    background: var(--crust);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.5rem 0.7rem;
    overflow-x: auto;
    margin: 0.4rem 0;
  }
  .notes-preview :global(pre code) {
    background: transparent;
    color: var(--text);
    padding: 0;
    font-size: var(--fs-sm);
  }
  .notes-preview :global(hr) {
    border: 0;
    border-top: 1px solid var(--surface0);
    margin: 0.6rem 0;
  }
  .notes-preview :global(.md-link) {
    color: var(--blue-text);
    text-decoration: underline;
    cursor: pointer;
  }
  .notes-preview :global(.md-link:hover) { color: var(--lavender); }
  .notes-preview :global(strong) { color: var(--peach-text); }
  .notes-preview :global(em) { color: var(--yellow-text); font-style: italic; }
  input, textarea, select {
    background: var(--mantle); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.35rem 0.5rem; font: inherit;
  }
  input:focus, textarea:focus, select:focus { outline: 1px solid var(--blue); border-color: var(--blue); }
  button {
    background: var(--surface0); color: var(--text);
    /* 1px transparent border so .ghost (which paints a real border)
       doesn't grow 2px taller than .primary / .danger and break
       the head-actions row alignment. */
    border: 1px solid transparent;
    padding: 0.4rem 0.85rem; border-radius: var(--r-sm);
    cursor: pointer; font: inherit;
    line-height: 1.2;
  }
  button:hover:not(:disabled) { background: var(--surface1); }
  button:disabled { opacity: 0.5; cursor: not-allowed; }
  button.primary {
    background: var(--primary); color: var(--on-accent); font-weight: 600;
    align-self: flex-start;
  }
  button.primary:hover:not(:disabled) { background: var(--primary-hover); }
  button.danger { background: transparent; color: var(--red-text); }
  button.danger:hover { background: var(--red); color: var(--on-accent); }
  .err {
    color: var(--red-text); background: var(--crust);
    padding: 0.5rem 0.75rem; border-radius: var(--r-sm);
    border-left: 3px solid var(--red);
  }
  .tag-editor { display: flex; flex-direction: column; gap: 0.3rem; margin: 0.4rem 0; }
  .tag-label { font-size: var(--fs-sm); color: var(--subtext0); }

  /* Same cap as .form, so the forward cards line up with the fields above
     instead of stretching across a wide window. */
  .form-width { max-width: 1080px; }
  .jump-users { margin: 1rem 0; max-width: 1080px; }
  .jump-users h2 { margin: 0 0 0.4rem 0; }
  .jump-users ul { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 0.15rem; }
  .usage-link {
    display: inline-flex; align-items: center; gap: 0.35rem;
    background: none; border: 0; padding: 0.1rem 0.2rem; color: var(--text);
    font: inherit; font-size: var(--fs-sm); cursor: pointer; border-radius: var(--r-sm);
  }
  .usage-link:hover { background: var(--surface0); }
  .quick-actions {
    margin: 1rem 0;
    max-width: 1080px;
  }
  .quick-actions h2 {
    margin: 0 0 0.4rem 0;
  }
  .actions-row { display: flex; gap: 0.4rem; flex-wrap: wrap; align-items: center; }
  /* Tint the leading icon in each quick-action button so eyes find
     the right one without reading. Matches the pane-toolbar palette
     (Catppuccin host/user/pass/copy). */
  .actions-row > button:nth-child(1) :global(svg) { color: var(--blue); }
  .actions-row > button:nth-child(2) :global(svg) { color: var(--mauve); }
  .actions-row > button:nth-child(3) :global(svg) { color: var(--peach); }
  .actions-row > button:nth-child(5) :global(svg) { color: var(--green); }
  .actions-sep {
    display: inline-block;
    width: 1px;
    height: 1.4em;
    background: var(--surface0);
    margin: 0 0.3rem;
  }
  .ghost {
    background: transparent;
    border: 1px solid var(--surface1);
    color: var(--subtext0);
  }
  .ghost:hover { background: var(--surface0); color: var(--text); }

  .cred-override {
    margin-bottom: 0.75rem;
    padding: 0.5rem 0.75rem;
    background: var(--crust);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    font-size: var(--fs-sm);
  }
  .ov-head { display: flex; align-items: center; justify-content: space-between; gap: 0.5rem; margin-bottom: 0.3rem; }
  .ov-close {
    display: inline-flex; align-items: center; gap: 0.3rem;
    background: none; border: 0; border-radius: var(--r-sm); padding: 0.15rem 0.4rem;
    color: var(--subtext0); font-size: var(--fs-sm); cursor: pointer;
  }
  .ov-close:hover { background: var(--surface0); color: var(--text); }
  .cred-override label {
    display: flex; gap: 0.5rem; align-items: center;
    flex-wrap: wrap;
  }
  .cred-row {
    margin: 0.25rem 0;
  }
  .cred-row > span:first-child {
    display: inline-block;
    min-width: 80px;
    color: var(--subtext0);
    font-size: var(--fs-sm);
  }
  .cred-override select,
  .cred-override input {
    background: var(--mantle);
    color: var(--text);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.25rem 0.4rem;
    font: inherit;
    font-size: var(--fs-sm);
    min-width: 220px;
  }

  .connect-err {
    margin-bottom: 0.75rem;
    font-size: var(--fs-sm);
    word-break: break-word;
  }
  .err-summary { font-weight: 600; }
  .err-hint {
    font-weight: 400;
    color: var(--pink-text);
    margin-top: 0.2rem;
    font-size: var(--fs-sm);
  }
  .err-raw {
    margin-top: 0.35rem;
    font-size: var(--fs-sm);
  }
  .err-raw summary {
    cursor: pointer;
    color: var(--subtext0);
    font-weight: 400;
    user-select: none;
  }
  .err-raw summary:hover { color: var(--text); }
  .err-raw pre {
    margin: 0.3rem 0 0;
    padding: 0.4rem 0.55rem;
    background: var(--mantle);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    color: var(--red-text);
    white-space: pre-wrap;
    word-break: break-word;
  }
  .debug-log {
    background: var(--mantle);
    border: 1px solid var(--surface0);
    border-radius: var(--r-sm);
    padding: 0.4rem 0.6rem;
    margin-bottom: 0.75rem;
    font-size: var(--fs-sm);
  }
  .debug-log summary {
    cursor: pointer;
    color: var(--yellow-text);
    font-weight: 500;
  }
  .debug-log pre {
    color: var(--text);
    background: var(--mantle);
    padding: 0.4rem 0;
    margin: 0.3rem 0 0;
    overflow-x: auto;
    white-space: pre-wrap;
    word-break: break-word;
    font-family: ui-monospace, monospace;
    font-size: var(--fs-sm);
    line-height: 1.5;
  }
  .ok-hint {
    color: var(--green-text); background: var(--crust);
    padding: 0.45rem 0.75rem; border-radius: var(--r-sm);
    border-left: 3px solid var(--green);
    font-family: ui-monospace, monospace;
    font-size: var(--fs-sm);
    margin-top: 0.4rem;
    /* break-all suits a copied value (a long ssh command, a host); it
       mangles a sentence by snapping words mid-character, and the
       no-password explanation is prose. break-word wraps both sanely. */
    overflow-wrap: break-word;
    word-break: normal;
  }
  .pass-row { align-items: center; }
  /* The password field is now a PasswordInput wrapper, not a bare input. */
  .pass-row > :global(.pw-wrap) { flex: 1; min-width: 0; }
  .pass-row button { flex-shrink: 0; }
  .pass-hint { font-size: var(--fs-sm); color: var(--green-text); margin-top: 0.15rem; }
  /* The password is a credential-disclosure risk here, not a completed
     setting, so it must not read as the green confirmation above. */
  .pass-hint.warn { color: var(--yellow-text); line-height: 1.45; }

  .vnc-section {
    border: 1px solid var(--border);
    border-radius: var(--r-md);
    padding: 0.6rem 0.75rem;
    background: var(--bg-card);
  }
  .vnc-head {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    font-size: var(--fs-sm);
    color: var(--text);
  }
  .vnc-head .vnc-spacer { flex: 1 1 auto; }
  .vnc-title { font-weight: 600; }
  /* Checkbox row inside the two-column grid. `.form label` sets column flex
     (label above field) and outranks a single class, which left the box
     stranded above its own text - so this needs the same two-class weight to
     win. Matches the VNC checkbox row: box left, label beside it. */
  .form label.inline-check {
    display: flex;
    flex-direction: row;
    align-items: flex-start;
    gap: 0.45rem;
    text-align: left;
    cursor: pointer;
  }
  .form label.inline-check input[type="checkbox"] {
    width: auto;
    flex: none;
    margin-top: 0.1rem;
  }
  .inline-check-text {
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
    /* Same size as the VNC checkbox row rather than the smaller field labels -
       this is a statement to read, not a field caption. */
    font-size: var(--fs-sm);
    color: var(--text);
  }
  .inline-check-text .field-note { font-size: var(--fs-sm); }

  /* Toggle switch (matches a modern on/off control). */
  .vnc-switch {
    position: relative;
    width: 34px;
    height: 18px;
    border-radius: var(--r-pill);
    border: 1px solid var(--surface2);
    background: var(--surface2);
    padding: 0;
    cursor: pointer;
    flex: 0 0 auto;
    transition: background 0.15s ease, border-color 0.15s ease;
  }
  .vnc-section.on .vnc-switch {
    background: var(--accent, #4a8);
    border-color: var(--accent, #4a8);
  }
  .vnc-knob {
    position: absolute;
    top: 1px;
    left: 1px;
    width: 14px;
    height: 14px;
    border-radius: 50%;
    background: #fff;
    box-shadow: 0 1px 2px rgba(0, 0, 0, 0.25);
    transition: transform 0.15s ease;
  }
  .vnc-section.on .vnc-knob {
    transform: translateX(16px);
    background: #fff;
  }
  .vnc-open {
    font-size: var(--fs-sm);
    padding: 0.2rem 0.6rem;
    background: var(--bg-card-button);
    color: var(--text);
    border: 1px solid var(--border);
    border-radius: var(--r-sm);
    cursor: pointer;
  }
  .vnc-open:hover { background: var(--surface3, var(--surface2)); }
  /* VNC quick-launch in the connection header, next to Connect. */
  .vnc-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    font-size: var(--fs-sm);
    padding: 0.35rem 0.7rem;
    background: var(--surface1);
    color: var(--text);
    border: 1px solid var(--surface2);
    border-radius: var(--r-sm);
    cursor: pointer;
  }
  .vnc-btn:hover { background: var(--surface2); border-color: var(--overlay0); }
  .open-split { display: inline-flex; }
  .open-split .vnc-btn:has(+ .open-more) { border-top-right-radius: 0; border-bottom-right-radius: 0; }
  .open-split .open-more { border-top-left-radius: 0; border-bottom-left-radius: 0; border-left: none; padding-left: 0.3rem; padding-right: 0.3rem; }
  .vnc-grid {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.6rem;
    margin-top: 0.6rem;
  }
  .vnc-grid .span-2 { grid-column: 1 / -1; }
  /* The credential cell keeps its normal single-column width (same as the
     Name field). The picker fills that width; the compact "From KeePass"
     button sits on its own line just below, right-aligned - so the picker
     width is never touched. */
  .cred-picker-row {
    display: flex;
    flex-direction: column;
    align-items: stretch;
    gap: 4px;
    margin-top: 4px;
  }
  .cred-picker-row :global(.search-select) {
    width: 100%;
  }
  /* Under the picker: the hint on the left, the From KeePass / Bitwarden
     buttons on the right, on one line. */
  .cred-foot {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .cred-foot:empty { display: none; }
  .cred-hints { display: flex; flex-direction: column; min-width: 0; flex: 1; }
  .cred-btns { display: flex; gap: 4px; flex-shrink: 0; }
  .kp-btn {
    align-self: flex-end;
    width: auto;
    white-space: nowrap;
    font-size: var(--fs-sm);
    padding: 0.2rem 0.5rem;
  }
  .kp-badge {
    display: inline-block;
    font-size: var(--fs-xs);
    color: var(--overlay1, #9399b2);
    margin-top: 0.2rem;
  }
  .inh-hint {
    font-size: var(--fs-xs);
    color: var(--overlay0);
    margin-top: 0.15rem;
    font-style: italic;
  }
  .inh-hint strong {
    color: var(--subtext0);
    font-weight: 600;
    font-style: normal;
  }

  /* Narrow / phone: single-column form, tighter padding, and relax the
     wide min-widths that would overflow a ~360px viewport. */
  @media (max-width: 640px) {
    .detail { padding: 0.7rem 0.8rem; }
    .form {
      grid-template-columns: 1fr;
      gap: 0.55rem;
    }
    /* Inputs/selects fill the column instead of holding a fixed width. */
    .form :global(input),
    .form :global(select),
    .form :global(textarea) {
      max-width: 100%;
    }
  }
</style>
