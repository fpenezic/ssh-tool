// Shared connection catalogs on the frontend: the list with each catalog's
// state (kept live from the backend's catalog_status / catalog_changed
// events), the attention signals, and helpers for the catalog markers a
// materialised setting can hold.
//
// A catalog's rows are ordinary folders / connections / forwards carrying
// catalog_id; its root folder carries catalog_id without remote_uuid. The
// tree, the editor and the forwards list ask this store what to show.

import { EventsOn } from "./wailsRuntime";
import { api, type CatalogInfo, type CatalogState, type CatalogSlotInfo } from "./api";
import { toast } from "./toast.svelte";
import { tree, view } from "./stores.svelte";
import { isMobile } from "./platform";

export { catalogStateLabel, parseMarker, type CatalogMarker } from "./catalogMarks";
import { catalogStateLabel, parseMarker, stillDismissed } from "./catalogMarks";

const DISMISSED_KEY = "ssh-tool.catalog.dismissedSyncIssues";

function loadDismissed(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(DISMISSED_KEY) ?? "[]");
    return Array.isArray(v) ? v.filter((x) => typeof x === "string") : [];
  } catch {
    return [];
  }
}

class CatalogStore {
  list = $state<CatalogInfo[]>([]);
  // Slots per catalog, loaded on demand (the editor's marker labels, the
  // slots panel).
  slots = $state<Record<string, CatalogSlotInfo[]>>({});
  // Which catalog the Settings section should open on (deep link from
  // the tree or a toast).
  // slot: one slot to show (the editor's "bind the slot" link).
  focus = $state<{ id: string; panel: "slots" | ""; slot?: string } | null>(null);
  // An enrollment waiting for the user's confirmation (a link, or the
  // "Add with a code" form). Nothing is redeemed until they confirm.
  enroll = $state<{ url: string; code: string; network?: string } | null>(null);
  // Icon images a publish held back for the catalog's upload limit, being
  // sent in the background (per catalog). Shown in the status bar.
  iconUploads = $state<Record<string, { name: string; left: number; total: number; waitingUntil?: number; message?: string }>>({});
  // Catalogs whose "cannot sync" issue the user dismissed: kept across
  // restarts, until the catalog syncs again (stillDismissed).
  private dismissed = $state<string[]>(loadDismissed());
  private wired = false;
  private notified = new Set<string>();

  // The local top-level "Matched to <catalog>" folders Match my connections
  // parks the replaced copies in (app_catalog_match.go matchParkName). Their
  // connections duplicate catalog ones, so tree search and Ctrl-K leave them
  // out; the folder itself stays in the tree.
  matchParkFolders = $derived.by(() => {
    void tree.version;
    const names = new Set(this.list.map((c) => "Matched to " + c.name));
    const out = new Set<string>();
    if (names.size === 0) return out;
    for (const f of tree.folders) {
      if (f.parent_id === null && !f.catalog_id && names.has(f.name)) out.add(f.id);
    }
    return out;
  });

  // inMatchPark: the folder is a "Matched to" folder or sits inside one.
  inMatchPark(folderId: string | null | undefined): boolean {
    const parks = this.matchParkFolders;
    if (!folderId || parks.size === 0) return false;
    let id: string | null = folderId;
    for (let guard = 0; id && guard < 64; guard++) {
      if (parks.has(id)) return true;
      id = tree.folderById(id)?.parent_id ?? null;
    }
    return false;
  }

  get byRoot(): Map<string, CatalogInfo> {
    return new Map(this.list.map((c) => [c.root_folder_id, c]));
  }
  byId(id: string | undefined | null): CatalogInfo | undefined {
    return id ? this.list.find((c) => c.id === id) : undefined;
  }

  async load() {
    // The list is a snapshot: a state change announced while it was on its
    // way is newer than what it says (a publish reloads the list as its
    // sync starts, and "syncing" from that read stayed on after the sync
    // had ended). Those rows keep the announced state.
    const before = this.statusSeq;
    let next: CatalogInfo[] = [];
    try {
      next = (await api.catalogList()) ?? [];
    } catch { /* shown as none */ }
    this.list = next.map((c) => {
      const s = this.lastStatus[c.id];
      return s && s.seq > before ? { ...c, state: s.state, error: s.error } : c;
    });
    this.setDismissed(stillDismissed(this.dismissed, this.list));
    this.attention();
  }

  async loadSlots(id: string): Promise<CatalogSlotInfo[]> {
    try {
      const s = (await api.catalogSlots(id)) ?? [];
      this.slots = { ...this.slots, [id]: s };
      return s;
    } catch {
      return this.slots[id] ?? [];
    }
  }

  /**
   * Short name for a marker where a host or profile name would stand (the
   * Path, the tree's "via"): `your-bastion (not bound)`. The catalog's
   * slots are fetched once when not loaded yet; the label follows.
   */
  markerShort(v: string | null | undefined): string | null {
    void this.slotsRetry;
    const m = parseMarker(v);
    if (!m) return null;
    if (!m.unbound) return "not available to you";
    const list = this.slots[m.catalogId];
    if (!list && this.byId(m.catalogId) && !this.slotsAsked.has(m.catalogId)) {
      this.slotsAsked.add(m.catalogId);
      const id = m.catalogId;
      // Not from inside a render or a derived: that may not write state.
      // A failed load is asked again after a pause (not on every render).
      queueMicrotask(() => void this.loadSlots(id).then(() => {
        if (this.slots[id]) return;
        setTimeout(() => {
          this.slotsAsked.delete(id);
          this.slotsRetry++; // labels read again, and ask again
        }, 30_000);
      }));
    }
    const slot = list?.find((s) => s.uuid === m.uuid);
    return slot ? `${slot.name} (not bound)` : "placeholder (not bound)";
  }
  private slotsAsked = new Set<string>();
  private slotsRetry = $state(0);

  /** Text for a marker: the slot's name when known. */
  markerLabel(v: string | null | undefined): string | null {
    const m = parseMarker(v);
    if (!m) return null;
    if (!this.byId(m.catalogId)) return "not set - choose one";
    const slot = this.slots[m.catalogId]?.find((s) => s.uuid === m.uuid);
    if (!m.unbound) return "not available to you - set your own";
    return slot ? `placeholder "${slot.name}" not bound` : "catalog placeholder not bound";
  }

  private statusSeq = 0;
  private lastStatus: Record<string, { seq: number; state: CatalogState; error: string }> = {};

  // A connection just made in the catalog: its editor opens on the record.
  openRecordFor = "";

  init() {
    if (this.wired) return;
    this.wired = true;
    EventsOn("catalog_status", (e: any) => {
      const id = String(e?.catalog_id ?? "");
      const state = String(e?.state ?? "") as CatalogState;
      this.lastStatus[id] = { seq: ++this.statusSeq, state, error: e?.error ?? "" };
      this.list = this.list.map((c) => (c.id === id ? { ...c, state, error: e?.error ?? "" } : c));
      this.setDismissed(stillDismissed(this.dismissed, this.list));
      if (state === "signed_out" || state === "error") this.attention();
    });
    EventsOn("catalog_changed", async () => {
      await Promise.all([this.load(), tree.load()]);
      for (const id of Object.keys(this.slots)) this.loadSlots(id);
    });
    EventsOn("profile_reloaded", () => this.load());
    EventsOn("catalog_icon_uploads", (e: any) => {
      const id = String(e?.catalog_id ?? "");
      const left = Number(e?.left ?? 0);
      const next = { ...this.iconUploads };
      const was = next[id];
      if (left <= 0) {
        delete next[id];
        if (was && Number(e?.total ?? 0) > 0) toast.info(`${was.name}: icon images sent to the catalog`);
      } else {
        next[id] = { name: String(e?.catalog_name ?? ""), left, total: Number(e?.total ?? left),
          waitingUntil: e?.waiting_until ? Number(e.waiting_until) : undefined, message: e?.message || undefined };
      }
      this.iconUploads = next;
    });
    this.load();
  }

  /** Show the enrollment confirmation (code may be empty: typed there). */
  startEnroll(url: string, code: string, network = "") {
    this.enroll = { url, code, network };
  }

  /** Open the Catalogs section in Settings, optionally on one catalog's slots. */
  open(id?: string, panel: "slots" | "" = "", slot = "") {
    this.focus = id ? { id, panel, slot: slot || undefined } : null;
    view.setTabSettingsSection("catalogs");
  }

  // A failing sync (server out of reach, VPN down) is no toast: it shows in
  // the status bar's issues badge (issues.svelte.ts) for as long as it
  // lasts and goes away with the next good pass, however often the sync
  // runs. A dead session needs the user, so it also gets one toast per
  // session. Unbound slots get none: the connect dialog asks for them when
  // a connection needs them (catalogBindGate), and the root's chip is the
  // standing hint.
  private attention() {
    for (const c of this.list) {
      if (c.state !== "signed_out") continue;
      const key = c.id + ":signed_out";
      if (this.notified.has(key)) continue;
      this.notified.add(key);
      const msg = isMobile ? `${c.name}: signed out - sign in again with a code from the catalog` : `${c.name}: signed out - click to sign in again`;
      toast.push("err", msg, 10000, () => this.open(c.id, ""));
    }
  }

  /** Hide a catalog's "cannot sync" issue until it has synced again. */
  dismissSyncIssue(id: string) {
    if (!this.dismissed.includes(id)) this.setDismissed([...this.dismissed, id]);
  }

  private setDismissed(ids: string[]) {
    if (ids.length === this.dismissed.length && ids.every((id) => this.dismissed.includes(id))) return;
    this.dismissed = ids;
    try { localStorage.setItem(DISMISSED_KEY, JSON.stringify(ids)); } catch { /* private window */ }
  }

  /**
   * Catalogs whose last pass failed (unless dismissed) or whose session
   * ended, for the issues badge.
   */
  get troubled(): CatalogInfo[] {
    return this.list.filter((c) => c.state === "signed_out" || (c.state === "error" && !this.dismissed.includes(c.id)));
  }
}

export const catalogs = new CatalogStore();
// Every window: the tree's jump labels read the slot names through this.
tree.markerLabel = (v) => catalogs.markerShort(v);
