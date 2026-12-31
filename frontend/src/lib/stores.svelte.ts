import { jumpReferrers, bastionUsage } from "./jumpRefs";
import { catalogVisibility } from "./catalogVisibility.svelte";
import { credMatches } from "./credFilter";
import { api, type Folder, type Connection, type CredentialRef, type CredentialFolder, type CredentialStoreIssue, type InheritableSettings } from "./api";
import { rebalanceEven } from "./paneSplit";
import { expandedConnections, expandedCredentials } from "./treeState.svelte";
import { tagFilter } from "./tagFilter.svelte.ts";
import { resolveColorTag } from "./palette";
import { terminalPrefs } from "./terminalPrefs.svelte.ts";
import { focusActivePane } from "./paneFocus";
import { takeNetworkVia } from "./networkVia";
import { hasUnsaved, hasBusy, confirmLeave } from "./unsaved.svelte.ts";

// A detached window shows terminals only: no tree, no Settings. What it
// is asked to reveal or open there goes to the main window instead
// (RevealInMainWindow -> reveal_in_tree, handled in App.svelte).
export const inDetachedWindow = typeof window !== "undefined" &&
  (new URLSearchParams(window.location.search).has("detached") ||
    // The hash forms App.svelte's routeParams reads: #detached=, #/detached=,
    // #?detached=, #/?detached=, or after another param.
    /^#\/?\??(?:[^#]*&)?detached=/.test(window.location.hash));
import { loudestMcpLevel } from "./mcpLevel";

const byOrder = <T extends { sort_order: number; name: string }>(a: T, b: T) =>
  a.sort_order - b.sort_order || a.name.localeCompare(b.name);

class TreeStore {
  // Raw, not deep proxies: load() replaces the arrays and nothing edits a
  // folder or connection object in place, so the indexes below can be
  // rebuilt from the array alone. Deep proxies made every row's lookups
  // proxied reads (O(N^2) per filter keystroke at a few hundred rows).
  folders = $state.raw<Folder[]>([]);
  connections = $state.raw<Connection[]>([]);
  // Everything, hidden catalog folders included: checks that must see
  // every row (jump referrers before a delete) and the by-id lookups read
  // these. Hiding a folder takes it out of the tree, search and Quick
  // Connect only; a workspace or tab that opens one of its connections
  // still finds it.
  private allFolders = $state.raw<Folder[]>([]);
  private allConnections = $state.raw<Connection[]>([]);
  // Lookups by id and by parent, rebuilt when load() replaces the arrays.
  private folderIdx = $derived(new Map(this.allFolders.map((f) => [f.id, f])));
  private connIdx = $derived(new Map(this.allConnections.map((c) => [c.id, c])));
  private childIdx = $derived.by(() => {
    const m = new Map<string | null, Folder[]>();
    for (const f of this.folders) {
      const k = f.parent_id ?? null;
      const l = m.get(k);
      if (l) l.push(f); else m.set(k, [f]);
    }
    for (const l of m.values()) l.sort(byOrder);
    return m;
  });
  private inIdx = $derived.by(() => {
    const m = new Map<string | null, Connection[]>();
    for (const c of this.connections) {
      const k = c.folder_id ?? null;
      const l = m.get(k);
      if (l) l.push(c); else m.set(k, [c]);
    }
    for (const l of m.values()) l.sort(byOrder);
    return m;
  });
  // Dynamic-inventory folder side-data: provider + refresh state.
  // Indexed by folder_id. Only folders that have an entry here are
  // "dynamic". Renderers check membership to swap the icon / show
  // refresh button / disable manual children CRUD.
  dynamicFolders = $state<Record<string, {
    provider: string;
    refresh_seconds: number;
    last_pulled_at: number | null;
    last_error: string;
    config: Record<string, any>;
  }>>({});
  // Cached entries per dynamic folder - populated lazily when a
  // dynamic folder expands, refreshed via the dynamic_folder_refreshed
  // event from the backend.
  dynamicEntries = $state<Record<string, Array<{
    id: string;
    external_id: string;
    name: string;
    hostname: string;
    kind: string;
    status: string;
    tags: string[];
    raw?: any;
    disabled?: boolean;
    shell_ssh?: boolean;
  }>>>({});
  // Entry id -> its own disabled flag, rebuilt when dynamicEntries changes,
  // so a tree row's disabled check is a lookup rather than a scan of its
  // folder's entries (quadratic in a large provider folder).
  private dynDisabledIdx = $derived.by(() => {
    const m = new Map<string, boolean>();
    for (const list of Object.values(this.dynamicEntries)) {
      for (const e of list) m.set(e.id, !!e.disabled);
    }
    return m;
  });
  loading = $state(false);
  error = $state<string | null>(null);
  // Bumped every load() - derived consumers that want a guaranteed
  // re-run after a refresh can read this and Svelte will register the
  // dependency. Belt-and-braces over the implicit $state array deps,
  // since class-method-wrapped reads sometimes get optimised away.
  version = $state(0);
  // When each connection was last connected on this machine (unix
  // seconds). Recency is machine-local state in the backend; the
  // connections' last_used_at column is legacy and only a fallback.
  recentTimes = $state<Record<string, number>>({});
  private recentsWired = false;
  // A tree reload and a recents_changed event can overlap; only the newest
  // request may write, so an older answer arriving last cannot win.
  private recentSeq = 0;

  async loadRecent() {
    // Listen before the first read, so a connect that lands while it is
    // in flight is not missed.
    if (!this.recentsWired) {
      this.recentsWired = true;
      EventsOn("recents_changed", () => { void this.loadRecent(); });
    }
    const seq = ++this.recentSeq;
    try {
      const times = (await api.connectionsRecentTimes()) ?? {};
      if (seq === this.recentSeq) this.recentTimes = times;
    } catch (e) {
      console.warn("recents load:", e);
    }
  }

  lastUsed(c: Connection): number | null {
    return this.recentTimes[c.id] ?? c.last_used_at ?? null;
  }

  // Loads overlap (events, saves, refreshes): an answer is published only
  // when no later load has been published, so an older snapshot never
  // replaces a newer one.
  private loadSeq = 0;
  private publishedSeq = 0;
  /** Resolves true when the tree shown is at least as new as this call's
   *  snapshot (its own, or a later load's); false when this call failed
   *  (`error` is shared with every other load). */
  async load(): Promise<boolean> {
    void this.loadRecent();
    const seq = ++this.loadSeq;
    this.loading = true;
    this.error = null;
    try {
      const [folders, conns] = await Promise.all([
        api.foldersList(),
        api.connectionsList(),
        catalogVisibility.load(),
      ]);
      if (seq < this.publishedSeq) return true; // a later load is shown
      this.publishedSeq = seq;
      // Catalog folders the user keeps out of their tree (a preference;
      // they still sync): gone from the tree, search and Quick Connect.
      this.allFolders = folders ?? [];
      this.allConnections = conns ?? [];
      const shown = catalogVisibility.filter(this.allFolders, this.allConnections);
      this.folders = shown.folders;
      this.connections = shown.connections;
      // Pull the dynamic-folder side data in parallel. Errors swallowed
      // because the feature is optional: a fresh DB has no
      // dynamic_folders rows and the IPC simply returns [].
      try {
        const dyn = (await api.dynamicFoldersList()) ?? [];
        const m: typeof this.dynamicFolders = {};
        for (const d of dyn) {
          m[d.folder_id] = {
            provider: d.provider,
            refresh_seconds: d.refresh_seconds,
            last_pulled_at: d.last_pulled_at ?? null,
            last_error: d.last_error ?? "",
            config: d.config ?? {},
          };
        }
        // Still the newest published load: a later one's metadata wins.
        if (seq === this.publishedSeq) this.dynamicFolders = m;
      } catch (e) {
        console.warn("dynamic folders load:", e);
        if (seq === this.publishedSeq) this.dynamicFolders = {};
      }
      this.version++;
      await this.loadDynLinks();
      await expandedConnections.load();
      // Against every folder: a hidden one keeps its expansion for when it
      // is shown again; a deleted one is pruned.
      expandedConnections.prune(new Set(this.allFolders.map((f) => f.id)));
      await tagFilter.load();
      return true;
    } catch (e) {
      this.error = String(e);
      return false;
    } finally {
      this.loading = false;
    }
  }

  // Sorted children; a copy, so a caller may sort or splice it.
  childrenOf(parentId: string | null): Folder[] {
    return this.childIdx.get(parentId)?.slice() ?? [];
  }

  /** Inventory hosts linked to a connection: "dyn:<folder>/<external id>"
   *  -> the connection's local id (resolver.DynamicLinkedConn), and the
   *  link by connection id for its banner. Loaded with the tree and after a
   *  folder refresh. */
  dynLinks = $state<Record<string, string>>({});
  dynLinkByConn = $state<Record<string, import("./api").DynamicEntryLink>>({});

  private dynLinksSeq = 0;
  async loadDynLinks() {
    // Loads can overlap (a refresh event, an unlink): only the newest one
    // applies, so an older answer cannot bring back a removed link.
    const seq = ++this.dynLinksSeq;
    try {
      const ls = (await api.dynamicEntryLinksList()) ?? [];
      if (seq !== this.dynLinksSeq) return;
      const byRef: Record<string, string> = {};
      const byConn: Record<string, import("./api").DynamicEntryLink> = {};
      for (const l of ls) {
        if (!l.local_id) continue;
        byRef[`dyn:${l.folder_id}/${l.external_id}`] = l.local_id;
        if (!l.pinned) byConn[l.local_id] = l;
      }
      this.dynLinks = byRef;
      this.dynLinkByConn = byConn;
    } catch (e) {
      console.warn("inventory links load:", e);
    }
  }

  isDynamic(folderId: string): boolean {
    return !!this.dynamicFolders[folderId];
  }

  // Fetch entries for a dynamic folder on demand and cache them.
  // Idempotent: existing entries are replaced. Also refreshes the
  // folder's metadata (last_error, last_pulled_at) so the red `!`
  // dot disappears after a successful refresh - previously only
  // the entries array updated and the stale error sat there until
  // the next full tree.load().
  // Per-folder load sequence: two overlapping loads (an unlink notifies
  // before and after its refresh) must not let the older answer land last.
  private entriesSeq: Record<string, number> = {};

  /** Reads the hosts of the inventories nothing in this window has shown yet. */
  async loadInventories(): Promise<void> {
    await Promise.all(Object.keys(this.dynamicFolders).filter((id) => !this.dynamicEntries[id]).map((id) => this.loadDynamicEntries(id)));
  }

  async loadDynamicEntries(folderId: string) {
    const seq = (this.entriesSeq[folderId] ?? 0) + 1;
    this.entriesSeq[folderId] = seq;
    try {
      const list = (await api.dynamicEntriesList(folderId)) ?? [];
      if (seq !== this.entriesSeq[folderId]) return; // a later load owns it
      this.dynamicEntries = { ...this.dynamicEntries, [folderId]: list };
      // Re-pull folder meta so last_error clears after a successful
      // refresh and last_pulled_at moves forward.
      try {
        const dyn = (await api.dynamicFoldersList()) ?? [];
        if (seq !== this.entriesSeq[folderId]) return; // stale meta too
        const m: typeof this.dynamicFolders = {};
        for (const d of dyn) {
          m[d.folder_id] = {
            provider: d.provider,
            refresh_seconds: d.refresh_seconds,
            last_pulled_at: d.last_pulled_at ?? null,
            last_error: d.last_error ?? "",
            config: d.config ?? {},
          };
        }
        this.dynamicFolders = m;
      } catch { /* keep stale meta if reload fails */ }
      await this.loadDynLinks();
      this.version++;
    } catch (e) {
      console.warn("dynamic entries load:", folderId, e);
    }
  }

  /** All of them, those of a hidden catalog too. */
  everyConnection(): readonly Connection[] { return this.allConnections; }
  everyFolder(): readonly Folder[] { return this.allFolders; }

  connectionsIn(folderId: string | null): Connection[] {
    return this.inIdx.get(folderId)?.slice() ?? [];
  }

  folderById(id: string | null): Folder | null {
    if (!id) return null;
    return this.folderIdx.get(id) ?? null;
  }

  // Who jumps through each host, for the tree's bastion marks. Keyed by
  // connection id or "dyn:<folderId>/<externalId>". Recomputed with the
  // tree; inventory hosts count once their folder's entries are loaded.
  // A linked or pinned inventory host is its connection: its users move
  // onto the connection's key (canonicalHop).
  bastionMap = $derived.by(() => {
    const m = bastionUsage(this.folders, this.connections as any, this.dynamicEntries, this.dynamicFolders);
    for (const [ref, id] of Object.entries(this.dynLinks)) {
      const users = m.get(ref);
      if (!users) continue;
      m.delete(ref);
      // The connection is not its own bastion (its chain through the host
      // it stands for is cut at itself).
      const into = m.get(id) ?? [];
      for (const u of users) {
        if (u.kind === "connection" && u.id === id) continue;
        if (!into.some((w) => w.kind === u.kind && w.id === u.id)) into.push(u);
      }
      if (into.length) m.set(id, into);
    }
    return m;
  });

  // Display name for a jump-hop reference: a saved connection by name, an
  // inventory host ("dyn:<folderId>/<externalId>") by its entry name once
  // that folder's entries are loaded.
  // Set by the catalog store: the label of a catalog placeholder marker
  // ("cat-unbound:..."), which is no connection id.
  markerLabel: ((v: string) => string | null) | null = null;

  /** The id a jump hop stands for: an inventory host linked to (or pinned
   *  into) a saved connection is that connection (resolver.canonicalHop). */
  canonicalHop(ref: string): string {
    return ref.startsWith("dyn:") ? (this.dynLinks[ref] ?? ref) : ref;
  }

  jumpRefLabel(ref: string): string {
    if (ref.startsWith("cat-unbound:") || ref.startsWith("cat-missing:")) {
      return this.markerLabel?.(ref) ?? "placeholder (not bound)";
    }
    ref = this.canonicalHop(ref);
    if (ref.startsWith("dyn:")) {
      const rest = ref.slice(4);
      const i = rest.indexOf("/");
      const fid = rest.slice(0, i);
      const ext = rest.slice(i + 1);
      const list = this.dynamicEntries[fid];
      if (!list) return `${ext} (inventory)`;
      return list.find((e) => e.external_id === ext)?.name ?? `${ext} (gone from inventory)`;
    }
    return this.connectionById(ref)?.name ?? "(deleted connection)";
  }

  // The inventory entry a "dyn:" jump reference points at, if loaded.
  jumpRefEntry(ref: string) {
    if (!ref.startsWith("dyn:")) return null;
    const rest = ref.slice(4);
    const i = rest.indexOf("/");
    return this.dynamicEntries[rest.slice(0, i)]?.find((e) => e.external_id === rest.slice(i + 1)) ?? null;
  }

  // Names of the folders and connections whose own jump chain uses this
  // connection as a bastion. Shown before a delete: those chains would
  // fail with "the jump host connection was deleted" afterwards.
  jumpReferrers(connectionId: string): string[] {
    return jumpReferrers(connectionId, this.allFolders, this.allConnections);
  }

  // Delete-dialog warning for a connection other chains jump through:
  // after the delete those connections fail with "the jump host connection
  // was deleted".
  deleteWarn(c: Connection): string | undefined {
    const refs = this.jumpReferrers(c.id);
    if (!refs.length) return undefined;
    const shown = refs.slice(0, 5).join(", ") + (refs.length > 5 ? ` and ${refs.length - 5} more` : "");
    return `Jump host for ${shown} - they will fail to connect.`;
  }

  connectionById(id: string | null): Connection | null {
    if (!id) return null;
    return this.connIdx.get(id) ?? null;
  }

  // All distinct tags in the tree, with a count of how many connections
  // wear each. Sorted by count desc so the most-useful filter chips
  // surface first.
  allTags(): Array<{ tag: string; count: number }> {
    const m = new Map<string, number>();
    for (const c of this.connections) {
      for (const t of c.tags) m.set(t, (m.get(t) ?? 0) + 1);
    }
    return [...m.entries()]
      .map(([tag, count]) => ({ tag, count }))
      .sort((a, b) => (b.count - a.count) || a.tag.localeCompare(b.tag));
  }

  // Connections flagged favorite=true, sorted by name. Used by the
  // Quick access panel.
  favorites(): Connection[] {
    return this.connections
      .filter((c) => c.favorite)
      .sort((a, b) => a.name.localeCompare(b.name));
  }

  // Top N most-recently used connections (by last use on this machine,
  // ties by name). Skips connections never connected so the panel
  // doesn't show "never-touched" entries.
  recent(limit: number): Connection[] {
    return this.connections
      .filter((c) => this.lastUsed(c) != null)
      .sort((a, b) => {
        const at = this.lastUsed(a) ?? 0;
        const bt = this.lastUsed(b) ?? 0;
        if (at !== bt) return bt - at;
        return a.name.localeCompare(b.name);
      })
      .slice(0, limit);
  }

  // Flat list of every connection currently visible in the tree, in
  // render order (depth-first traversal honouring folder sort_order
  // and the expand state). Used by Shift+click to compute a range
  // that spans folders.
  //
  // Collapsed folders contribute nothing - selecting a connection
  // inside a hidden subtree would surprise the user.
  flatVisibleConnectionIds(predicate?: (connectionID: string) => boolean): string[] {
    const out: string[] = [];
    // Order must match TreeNode.svelte's render: at every level,
    // subfolders are rendered FIRST (their contents are rendered when
    // expanded), THEN sibling connections. A flat order mismatched
    // with rendering breaks Shift+click ranges across parent and
    // grandchild because indexOf(anchor) and indexOf(target) end up
    // swapped relative to the visual flow.
    //
    // Optional predicate lets the caller skip rows the active name /
    // tag filter has hidden - shift-click range should only walk
    // entries the user can actually see, not invisible ones between
    // anchor and target.
    const visit = (parentId: string | null) => {
      for (const f of this.childrenOf(parentId)) {
        if (expandedConnections.isExpanded(f.id)) visit(f.id);
      }
      for (const c of this.connectionsIn(parentId)) {
        if (predicate && !predicate(c.id)) continue;
        out.push(c.id);
      }
    };
    visit(null);
    return out;
  }

  // Same shape as flatVisibleConnectionIds but for folders - used by
  // Shift+click on a folder row. Folder rows are emitted in render
  // order: parent first, then descended subfolders (only if expanded).
  // Optional predicate filters by active name / tag filter so the
  // range walker doesn't pick up hidden folders.
  flatVisibleFolderIds(predicate?: (folderID: string) => boolean): string[] {
    const out: string[] = [];
    const visit = (parentId: string | null) => {
      for (const f of this.childrenOf(parentId)) {
        if (!predicate || predicate(f.id)) out.push(f.id);
        if (expandedConnections.isExpanded(f.id)) visit(f.id);
      }
    };
    visit(null);
    return out;
  }

  // Resolve color_tag through the folder ancestor chain. Connection
  // override wins; otherwise walk up parents until one has color_tag.
  // Returns empty string when nothing in the chain set a color.
  resolveColorForConnection(id: string): string {
    const c = this.connectionById(id);
    if (!c) return "";
    // "" is set too: "no colour" of the user's own on a catalog row
    // (local rows never store it), so the folders' colour does not show.
    const own = c.overrides?.color_tag;
    if (own != null) return own ? resolveColorTag(own) : "";
    return this.resolveColorForFolder(c.folder_id ?? null);
  }

  // Disabled resolves like the backend: the connection's own value wins
  // (false opts it out of a disabled folder), else the nearest folder
  // above that sets it.
  isConnectionDisabled(id: string): boolean {
    const c = this.connectionById(id);
    if (!c) return false;
    const own = c.overrides?.disabled;
    if (own != null) return own;
    return this.isFolderDisabled(c.folder_id ?? null);
  }

  // isFolderDisabled: the folder's own value, else its nearest ancestor's.
  isFolderDisabled(id: string | null): boolean {
    let cur = this.folderById(id);
    let guard = 0;
    while (cur && guard++ < 10000) {
      const v = cur.settings?.disabled;
      if (v != null) return v;
      cur = this.folderById(cur.parent_id ?? null);
    }
    return false;
  }

  // An inventory host is disabled on its own or through its folder.
  isDynamicEntryDisabled(folderId: string, entryId: string): boolean {
    if (this.dynDisabledIdx.get(entryId)) return true;
    return this.isFolderDisabled(folderId);
  }

  // An inventory host's own flag, without its folder's.
  isDynamicEntryOwnDisabled(entryId: string): boolean {
    return this.dynDisabledIdx.get(entryId) ?? false;
  }

  // The folder whose flag disables folderId (itself or the nearest
  // ancestor that sets it), or null when it is not disabled.
  disablingFolder(id: string | null) {
    let cur = this.folderById(id);
    let guard = 0;
    while (cur && guard++ < 10000) {
      const v = cur.settings?.disabled;
      if (v != null) return v ? cur : null;
      cur = this.folderById(cur.parent_id ?? null);
    }
    return null;
  }

  // What to tell the user who tries to open a disabled connection: one
  // disabled on its own is enabled on itself (its menu can opt it out of a
  // disabled folder too), one disabled through a folder on that folder.
  disabledHint(name: string, own: boolean, folderId: string | null): string {
    if (own) return `${name} is disabled - right-click it and choose Enable to use it`;
    return this.folderFirstHint(name, folderId);
  }

  // The same for an inventory host. Its menu offers no Enable while a
  // folder above disables it, so the folder comes first even when the host
  // is disabled on its own as well.
  dynamicDisabledHint(name: string, folderId: string): string {
    return this.folderFirstHint(name, folderId);
  }

  private folderFirstHint(name: string, folderId: string | null): string {
    const f = this.disablingFolder(folderId);
    return f
      ? `${name} is in the disabled folder ${f.name} - right-click the folder and choose Enable to use it`
      : `${name} is disabled - right-click it and choose Enable to use it`;
  }

  // Tooltip of a disabled inventory host row: where it is enabled again.
  dynamicDisabledTitle(folderId: string): string {
    const f = this.disablingFolder(folderId);
    return f ? `Disabled by the folder ${f.name} - enable the folder to use it` : "Disabled - right-click to enable";
  }

  // The hint for the connection id an open session carries (a saved
  // connection or "dyn:<entryId>"); null when it is not disabled.
  sessionDisabledHint(connectionId: string, name: string): string | null {
    if (!connectionId.startsWith("dyn:")) {
      if (!this.isConnectionDisabled(connectionId)) return null;
      const c = this.connectionById(connectionId);
      return this.disabledHint(c?.name ?? name, c?.overrides?.disabled === true, c?.folder_id ?? null);
    }
    const entryId = connectionId.slice(4);
    for (const [fid, list] of Object.entries(this.dynamicEntries)) {
      if (!list.some((e) => e.id === entryId)) continue;
      return this.isDynamicEntryDisabled(fid, entryId) ? this.dynamicDisabledHint(name, fid) : null;
    }
    return null;
  }

  resolveColorForFolder(id: string | null): string {
    let cur = this.folderById(id);
    let guard = 0;
    while (cur && guard++ < 10000) {
      const tag = cur.settings?.color_tag;
      if (tag != null) {
        if (tag) return resolveColorTag(tag);
        if (cur.catalog_id) return "";
      }
      cur = this.folderById(cur.parent_id ?? null);
    }
    return "";
  }

  // Frontend mirror of the backend's jump-host inheritance walk.
  // Used only for hover tooltips so the user can preview the chain
  // ("bastion1 -> bastion2 -> target") without opening the editor.
  // The connection.overrides.jump_host wins outright if set; clear
  // ("none") wins too; "inherit" falls back to ancestor folders.
  // Returns the resolved chain as a list of hostnames in order
  // bastion-first, target-last. Empty array = direct connection.
  // Inheritance source: for a per-field connection lookup, return
  // {value, fromFolder} where fromFolder is the folder whose
  // settings supplied the value (null when no ancestor set it).
  // Used by the detail editor to render hints like
  // "inherited from <folder>" right under each field.
  inheritedFieldForConnection<K extends keyof InheritableSettings>(
    connectionID: string,
    field: K,
  ): { value: InheritableSettings[K] | undefined; from: Folder | null } {
    const c = this.connectionById(connectionID);
    if (!c) return { value: undefined, from: null };
    let cur = this.folderById(c.folder_id ?? null);
    let guard = 0;
    while (cur && guard++ < 10000) {
      const v = cur.settings?.[field];
      if (v !== undefined && v !== null && v !== "") {
        return { value: v as InheritableSettings[K], from: cur };
      }
      cur = this.folderById(cur.parent_id ?? null);
    }
    return { value: undefined, from: null };
  }

  // inheritedFieldForConnection for a folder: the value its ancestors
  // pass down (the folder's own setting not counted).
  inheritedFieldForFolder<K extends keyof InheritableSettings>(
    folderID: string,
    field: K,
  ): { value: InheritableSettings[K] | undefined; from: Folder | null } {
    let cur = this.folderById(this.folderById(folderID)?.parent_id ?? null);
    let guard = 0;
    while (cur && guard++ < 10000) {
      const v = cur.settings?.[field];
      if (v !== undefined && v !== null && v !== "") {
        return { value: v as InheritableSettings[K], from: cur };
      }
      cur = this.folderById(cur.parent_id ?? null);
    }
    return { value: undefined, from: null };
  }

  /** The folders above, the nearest first. */
  foldersAbove(folderID: string | null | undefined): Folder[] {
    const out: Folder[] = [];
    let cur = this.folderById(folderID ?? null);
    for (let guard = 0; cur && guard < 10000; guard++) {
      out.push(cur);
      cur = this.folderById(cur.parent_id ?? null);
    }
    return out;
  }

  resolveJumpChainForConnection(id: string): string[] {
    const c = this.connectionById(id);
    if (!c) return [];
    const override = c.overrides?.jump_host;
    if (override) {
      if (override.kind === "none") return [];
      if (override.kind === "chain" && override.chain) {
        return jumpChainHostnames(override.chain);
      }
    }
    let cur = this.folderById(c.folder_id ?? null);
    let guard = 0;
    while (cur && guard++ < 10000) {
      const fjh = cur.settings?.jump_host;
      if (fjh) {
        if (fjh.kind === "none") return [];
        if (fjh.kind === "chain" && fjh.chain) {
          return jumpChainHostnames(fjh.chain);
        }
      }
      cur = this.folderById(cur.parent_id ?? null);
    }
    return [];
  }
}

// jumpChainHostnames flattens a JumpHostSpec linked list into the order the
// backend dials it: the spec itself first, then each `via` (see
// buildHopChain in internal/ssh/session.go). A hop that references a saved
// connection shows that connection's name.
export function jumpChainHostnames(spec: { hostname?: string; connection_id?: string; via?: any } | undefined | null): string[] {
  const out: string[] = [];
  let cur: any = spec;
  let guard = 0;
  while (cur && guard++ < 100) {
    if (cur.connection_id) out.push(tree.jumpRefLabel(cur.connection_id));
    else if (cur.hostname) out.push(cur.hostname);
    cur = cur.via;
  }
  return out;
}

export const tree = new TreeStore();

class CredentialStore {
  folders = $state<CredentialFolder[]>([]);
  list = $state<CredentialRef[]>([]);
  loading = $state(false);
  error = $state<string | null>(null);

  // Distinct credential tags with counts, most used first (the tag editor's
  // suggestions). Same shape as tree.allTags().
  allTags(): Array<{ tag: string; count: number }> {
    const m = new Map<string, number>();
    for (const c of this.list) {
      for (const t of c.tags ?? []) m.set(t, (m.get(t) ?? 0) + 1);
    }
    return [...m.entries()]
      .map(([tag, count]) => ({ tag, count }))
      .sort((a, b) => (b.count - a.count) || a.tag.localeCompare(b.tag));
  }

  // Loads overlap (a picker creating a credential reloads while another
  // reload runs): an answer is applied only when no later load has been
  // applied already, so an older list never replaces a newer one, and a
  // failed newer load does not throw away an older good answer.
  private loadSeq = 0;
  private appliedSeq = 0;
  async load() {
    const seq = ++this.loadSeq;
    this.loading = true;
    this.error = null;
    try {
      const [folders, creds] = await Promise.all([
        api.credentialFoldersList(),
        api.credentialsList(),
      ]);
      if (seq < this.appliedSeq) return;
      this.appliedSeq = seq;
      this.folders = folders ?? [];
      this.list = creds ?? [];
      void this.refreshStoreIssues();
      await expandedCredentials.load();
      expandedCredentials.prune(new Set(this.folders.map((f) => f.id)));
    } catch (e) {
      this.error = String(e);
    } finally {
      this.loading = false;
    }
  }

  // Credentials whose external store is not registered on this machine,
  // by id: the list badge, the editor note and the issues panel read it.
  storeIssues = $state<Map<string, CredentialStoreIssue>>(new Map());

  async refreshStoreIssues() {
    try {
      const list = (await api.credentialStoreIssues()) ?? [];
      this.storeIssues = new Map(list.map((i) => [i.credential_id, i]));
    } catch {
      // Best effort: a failed read keeps the last answer.
    }
  }

  byId(id: string | null): CredentialRef | null {
    if (!id) return null;
    return this.list.find((c) => c.id === id) ?? null;
  }

  folderById(id: string | null): CredentialFolder | null {
    if (!id) return null;
    return this.folders.find((f) => f.id === id) ?? null;
  }

  foldersIn(parentId: string | null): CredentialFolder[] {
    return this.folders
      .filter((f) => (f.parent_id ?? null) === parentId)
      .sort((a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name));
  }

  credsIn(folderId: string | null): CredentialRef[] {
    return this.list
      .filter((c) => (c.folder_id ?? null) === folderId)
      .sort((a, b) => a.name.localeCompare(b.name));
  }

  // ----- search (the filter box above the credentials tree) -----
  query = $state("");

  searching(): boolean {
    return this.query.trim() !== "";
  }

  private folderNamesOf(folderId: string | null): string[] {
    const out: string[] = [];
    let f = this.folderById(folderId);
    let guard = 0;
    while (f && guard++ < 1000) {
      out.push(f.name);
      f = this.folderById(f.parent_id ?? null);
    }
    return out;
  }

  // credsIn narrowed by the search.
  visibleCredsIn(folderId: string | null): CredentialRef[] {
    const all = this.credsIn(folderId);
    if (!this.searching()) return all;
    const names = this.folderNamesOf(folderId);
    return all.filter((c) => credMatches(c, this.query, names));
  }

  // foldersIn narrowed to folders with a match somewhere inside.
  visibleFoldersIn(parentId: string | null): CredentialFolder[] {
    const all = this.foldersIn(parentId);
    if (!this.searching()) return all;
    return all.filter((f) => this.folderHasMatch(f.id));
  }

  folderHasMatch(folderId: string): boolean {
    if (this.visibleCredsIn(folderId).length > 0) return true;
    return this.foldersIn(folderId).some((f) => this.folderHasMatch(f.id));
  }

  // A search opens every folder it shows; the saved expand state is left
  // alone and comes back when the box is cleared.
  isFolderOpen(folderId: string): boolean {
    return this.searching() || expandedCredentials.isExpanded(folderId);
  }

  // Depth-first list of every credential id currently visible in the
  // tree, honouring expand state. Used by Shift+click to compute a
  // range that crosses folder boundaries. Root credentials lead, then
  // each folder's contents in render order.
  flatVisibleCredentialIds(): string[] {
    const out: string[] = [];
    const visit = (parentId: string | null) => {
      for (const c of this.visibleCredsIn(parentId)) out.push(c.id);
      for (const f of this.visibleFoldersIn(parentId)) {
        if (this.isFolderOpen(f.id)) visit(f.id);
      }
    };
    visit(null);
    return out;
  }

  // Depth-first list of every credential FOLDER id visible in the
  // tree, honouring expand state. Shift+click range source for
  // folder multi-select.
  flatVisibleCredentialFolderIds(): string[] {
    const out: string[] = [];
    const visit = (parentId: string | null) => {
      for (const f of this.visibleFoldersIn(parentId)) {
        out.push(f.id);
        if (this.isFolderOpen(f.id)) visit(f.id);
      }
    };
    visit(null);
    return out;
  }

  // Full folder ancestry path like "DBs/Prod/MySQL" for a credential.
  // Empty string if the credential is at the root.
  folderPath(folderId: string | null): string {
    if (!folderId) return "";
    const parts: string[] = [];
    let cur = this.folderById(folderId);
    let guard = 0;
    while (cur && guard++ < 10000) {
      parts.unshift(cur.name);
      cur = this.folderById(cur.parent_id ?? null);
    }
    return parts.join("/");
  }

  // Flatten into a sorted list grouped by folder for dropdown rendering.
  // Each item has the cred + a display label that mimics the tree:
  //   "rootcred - password"
  //   "  DBs/Prod/MySQL - password"
  // The "  " indent helps the eye anchor to siblings under the same
  // folder; <optgroup> would be cleaner but doesn't nest.
  flatGrouped(): Array<{ cred: CredentialRef; label: string }> {
    // Sort: root first; then by folder path; within a folder by name.
    const decorated = this.list.map((c) => ({
      cred: c,
      path: this.folderPath(c.folder_id ?? null),
    }));
    decorated.sort((a, b) => {
      if (a.path !== b.path) return a.path.localeCompare(b.path);
      return a.cred.name.localeCompare(b.cred.name);
    });
    return decorated.map(({ cred, path }) => ({
      cred,
      label: path
        ? `${path} / ${cred.name} - ${cred.kind}`
        : `${cred.name} - ${cred.kind}`,
    }));
  }
}

export const credentials = new CredentialStore();

type Selection =
  | { kind: "none" }
  | { kind: "folder"; id: string }
  | { kind: "connection"; id: string }
  | { kind: "credential"; id: string }
  | { kind: "credentialFolder"; id: string }
  | { kind: "dynamicEntry"; folderId: string; entryId: string };

class SelectionStore {
  current = $state<Selection>({ kind: "none" });
  // Extras live in two separate buckets so we can keep folder vs.
  // connection multi-selects homogeneous: when the anchor switches type,
  // we clear the buckets to avoid mixed batch operations. (Folders can
  // host connections; mass-deleting a "folders + some loose conns"
  // selection has unobvious semantics, so we just refuse.)
  extras = $state<Set<string>>(new Set());         // connection ids
  folderExtras = $state<Set<string>>(new Set());   // folder ids
  credentialExtras = $state<Set<string>>(new Set());       // credential ids
  credentialFolderExtras = $state<Set<string>>(new Set()); // credential folder ids
  // Multi-select for dynamic-inventory entries. Keyed as
  // "<folderId>:<entryId>" so the set can hold entries from a
  // single folder cleanly (we don't currently mix multi-folder
  // dynamic selection; if it ever happens, the bulk actions need
  // to look up the right (folderId, entryId) pair from the key).
  dynamicExtras = $state<Set<string>>(new Set());

  // An editor with unsaved edits holds the selection: the change waits
  // for the Save / Discard / Stay prompt and runs again once it may.
  // Re-selecting what is already selected is not a change.
  // held() answers null when nothing holds the change (it runs at once),
  // else the prompt's outcome: true once the change ran, false on Stay.
  private bypass = false;
  private held(retry: () => void): Promise<boolean> | null {
    // A save still running counts too: its form may already look clean
    // while it reloads, and the change waits for it (confirmLeave says so).
    if (this.bypass || (!hasUnsaved() && !hasBusy())) return null;
    return confirmLeave().then((ok) => {
      if (!ok) return false;
      this.bypass = true;
      try { retry(); } finally { this.bypass = false; }
      return true;
    });
  }

  // After a delete and the reload: whatever is selected and no longer
  // exists (deleted, or gone with a deleted folder) leaves the selection.
  // An anchor that went gives way to a remaining item, or none. No prompt:
  // a deleted item's draft has nothing left to save into.
  // gone: ids known to be deleted, dropped even when the reload failed and
  // the stores still hold them.
  dropMissing(gone: string[] = []) {
    const deleted = new Set(gone);
    // A deleted folder takes its subtree with it: add what the stores still
    // hold under it, for when the reload failed and they hold it all.
    const under = (parentOf: (id: string) => string | null | undefined, id: string) => {
      for (let p = parentOf(id), n = 0; p && n < 10000; p = parentOf(p), n++) if (deleted.has(p)) return true;
      return false;
    };
    // Parent maps built once: a walk per item over array lookups would be
    // quadratic on a big tree.
    const fp = new Map(tree.folders.map((f) => [f.id, f.parent_id] as const));
    const cfp = new Map(credentials.folders.map((f) => [f.id, f.parent_id] as const));
    const folderParent = (id: string) => fp.get(id) ?? null;
    const credFolderParent = (id: string) => cfp.get(id) ?? null;
    for (const f of tree.folders) if (under(folderParent, f.id)) deleted.add(f.id);
    for (const c of tree.connections) if (c.folder_id && (deleted.has(c.folder_id) || under(folderParent, c.folder_id))) deleted.add(c.id);
    for (const f of credentials.folders) if (under(credFolderParent, f.id)) deleted.add(f.id);
    for (const c of credentials.list) if (c.folder_id && (deleted.has(c.folder_id) || under(credFolderParent, c.folder_id))) deleted.add(c.id);
    const exists = (kind: string, id: string) => !deleted.has(id) && (
      kind === "connection" ? !!tree.connectionById(id)
      : kind === "folder" ? !!tree.folderById(id)
      : kind === "credential" ? !!credentials.byId(id)
      : credentials.folders.some((f) => f.id === id));
    const keep = (kind: string, set: Set<string>) => new Set([...set].filter((id) => exists(kind, id)));
    this.extras = keep("connection", this.extras);
    this.folderExtras = keep("folder", this.folderExtras);
    this.credentialExtras = keep("credential", this.credentialExtras);
    this.credentialFolderExtras = keep("credentialFolder", this.credentialFolderExtras);
    const c = this.current;
    if (c.kind === "none" || c.kind === "dynamicEntry" || exists(c.kind, c.id)) return;
    const pool = c.kind === "connection" ? this.extras : c.kind === "folder" ? this.folderExtras
      : c.kind === "credential" ? this.credentialExtras : this.credentialFolderExtras;
    const next = pool.values().next().value;
    if (next) {
      const rest = new Set(pool);
      rest.delete(next);
      if (c.kind === "connection") this.extras = rest;
      else if (c.kind === "folder") this.folderExtras = rest;
      else if (c.kind === "credential") this.credentialExtras = rest;
      else this.credentialFolderExtras = rest;
      this.current = { kind: c.kind, id: next };
    } else {
      this.current = { kind: "none" };
    }
  }


  // Resolves true once the selection is s (at once when nothing is
  // unsaved), false when the user chose Stay: a caller that does more than
  // select (a row highlight, a double-click connect) waits for it.
  select(s: Selection): Promise<boolean> {
    const same = JSON.stringify(s) === JSON.stringify(this.current) &&
      this.extras.size + this.folderExtras.size + this.credentialExtras.size +
      this.credentialFolderExtras.size + this.dynamicExtras.size === 0;
    const held = same ? null : this.held(() => this.select(s));
    if (held) return held;
    this.current = s;
    this.extras = new Set();
    this.folderExtras = new Set();
    this.credentialExtras = new Set();
    this.credentialFolderExtras = new Set();
    this.dynamicExtras = new Set();
    return Promise.resolve(true);
  }

  static dynKey(folderId: string, entryId: string): string {
    return folderId + ":" + entryId;
  }
  static parseDynKey(key: string): { folderId: string; entryId: string } {
    const i = key.indexOf(":");
    return { folderId: key.slice(0, i), entryId: key.slice(i + 1) };
  }

  // Ctrl/Cmd+click on a dynamic entry: toggle it in/out of the set.
  toggleDynamic(folderId: string, entryId: string) {
    if (this.held(() => this.toggleDynamic(folderId, entryId))) return;
    const key = SelectionStore.dynKey(folderId, entryId);
    if (this.current.kind === "dynamicEntry" &&
        this.current.folderId === folderId && this.current.entryId === entryId) {
      // Removing the anchor: promote first extra.
      const first = this.dynamicExtras.values().next().value;
      if (first) {
        const next = new Set(this.dynamicExtras);
        next.delete(first);
        this.dynamicExtras = next;
        const p = SelectionStore.parseDynKey(first);
        this.current = { kind: "dynamicEntry", folderId: p.folderId, entryId: p.entryId };
      } else {
        this.current = { kind: "none" };
      }
      return;
    }
    const next = new Set(this.dynamicExtras);
    if (next.has(key)) {
      next.delete(key);
    } else {
      if (this.current.kind !== "dynamicEntry") {
        // Same as toggleConnection: a saved-connection anchor stays selected.
        if (this.current.kind === "connection") {
          const c = new Set(this.extras);
          c.add(this.current.id);
          this.extras = c;
        }
        this.current = { kind: "dynamicEntry", folderId, entryId };
        return;
      }
      // Anchor stays; this becomes an extra.
      next.add(key);
    }
    this.dynamicExtras = next;
  }

  // Shift+click on a dynamic entry: select a range within the same
  // folder, using orderedEntryIds as the visual order. If the anchor
  // isn't a dynamic entry of the same folder, fall back to single-
  // click semantics.
  rangeDynamic(folderId: string, entryId: string, orderedEntryIds: string[]) {
    if (this.held(() => this.rangeDynamic(folderId, entryId, orderedEntryIds))) return;
    if (this.current.kind !== "dynamicEntry" || this.current.folderId !== folderId) {
      this.select({ kind: "dynamicEntry", folderId, entryId });
      return;
    }
    const anchor = this.current.entryId;
    const i = orderedEntryIds.indexOf(anchor);
    const j = orderedEntryIds.indexOf(entryId);
    if (i < 0 || j < 0) {
      this.select({ kind: "dynamicEntry", folderId, entryId });
      return;
    }
    const [lo, hi] = i < j ? [i, j] : [j, i];
    const next = new Set<string>();
    for (let k = lo; k <= hi; k++) {
      if (k === i) continue;
      next.add(SelectionStore.dynKey(folderId, orderedEntryIds[k]));
    }
    this.dynamicExtras = next;
  }

  // All currently-selected dynamic entries (anchor + extras), as
  // (folderId, entryId) pairs. Used by bulk-connect / batch-exec.
  selectedDynamicEntries(): Array<{ folderId: string; entryId: string }> {
    const out: Array<{ folderId: string; entryId: string }> = [];
    if (this.current.kind === "dynamicEntry") {
      out.push({ folderId: this.current.folderId, entryId: this.current.entryId });
    }
    for (const key of this.dynamicExtras) {
      const p = SelectionStore.parseDynKey(key);
      out.push(p);
    }
    return out;
  }

  // Every selected SSH host for the fleet tools, saved connections and
  // inventory hosts ("dyn:<entryId>") together. Local shells are left out.
  fleetHostIds(): string[] {
    const conns = this.selectedConnectionIds().filter(
      (id) => (tree.connectionById(id)?.protocol || "ssh") === "ssh",
    );
    return [...conns, ...this.selectedDynamicEntries().map((d) => "dyn:" + d.entryId)];
  }

  // Single-click on a connection: clear multi, anchor here.
  selectConnection(id: string): Promise<boolean> {
    return this.select({ kind: "connection", id });
  }

  // Ctrl/Cmd+click: toggle one connection in/out of the multi-set.
  toggleConnection(id: string) {
    if (this.held(() => this.toggleConnection(id))) return;
    if (this.current.kind === "connection" && this.current.id === id) {
      // Removing the anchor: promote first extra (if any) to anchor.
      const first = this.extras.values().next().value;
      if (first) {
        const next = new Set(this.extras);
        next.delete(first);
        this.extras = next;
        this.current = { kind: "connection", id: first };
      } else {
        this.current = { kind: "none" };
      }
      return;
    }
    const next = new Set(this.extras);
    if (next.has(id)) {
      next.delete(id);
    } else {
      // First multi-click without a connection anchor: become anchor. A
      // dynamic host that was the anchor stays selected (as an extra), so
      // a fleet tool can run over saved and inventory hosts together.
      if (this.current.kind !== "connection") {
        if (this.current.kind === "dynamicEntry") {
          const d = new Set(this.dynamicExtras);
          d.add(SelectionStore.dynKey(this.current.folderId, this.current.entryId));
          this.dynamicExtras = d;
        }
        this.current = { kind: "connection", id };
        return;
      }
      next.add(id);
    }
    this.extras = next;
  }

  // Shift+click: select range between anchor and `id` within the same folder.
  // If anchor isn't a connection, behave like single-click.
  rangeConnection(id: string, orderedIds: string[]) {
    if (this.held(() => this.rangeConnection(id, orderedIds))) return;
    if (this.current.kind !== "connection") {
      this.select({ kind: "connection", id });
      return;
    }
    const anchor = this.current.id;
    const i = orderedIds.indexOf(anchor);
    const j = orderedIds.indexOf(id);
    if (i < 0 || j < 0) {
      // Fallback: cross-folder range not supported, just toggle.
      this.toggleConnection(id);
      return;
    }
    const [lo, hi] = i < j ? [i, j] : [j, i];
    const next = new Set<string>();
    for (let k = lo; k <= hi; k++) {
      if (orderedIds[k] !== anchor) next.add(orderedIds[k]);
    }
    this.extras = next;
  }

  // All selected connection IDs (anchor + extras), de-duplicated.
  selectedConnectionIds(): string[] {
    const out: string[] = [];
    if (this.current.kind === "connection") out.push(this.current.id);
    for (const id of this.extras) {
      if (!out.includes(id)) out.push(id);
    }
    return out;
  }

  isConnectionSelected(id: string): boolean {
    if (this.current.kind === "connection" && this.current.id === id) return true;
    return this.extras.has(id);
  }

  multiCount(): number {
    return this.selectedConnectionIds().length;
  }

  // ----- folder multi-select (mirrors the connection helpers) -----

  selectFolderById(id: string): Promise<boolean> {
    return this.select({ kind: "folder", id });
  }

  toggleFolder(id: string) {
    if (this.held(() => this.toggleFolder(id))) return;
    if (this.current.kind === "folder" && this.current.id === id) {
      const first = this.folderExtras.values().next().value;
      if (first) {
        const next = new Set(this.folderExtras);
        next.delete(first);
        this.folderExtras = next;
        this.current = { kind: "folder", id: first };
      } else {
        this.current = { kind: "none" };
      }
      return;
    }
    const next = new Set(this.folderExtras);
    if (next.has(id)) {
      next.delete(id);
    } else {
      if (this.current.kind !== "folder") {
        this.current = { kind: "folder", id };
        // Clear connection extras since we're switching modes.
        this.extras = new Set();
        return;
      }
      next.add(id);
    }
    this.folderExtras = next;
  }

  selectedFolderIds(): string[] {
    const out: string[] = [];
    if (this.current.kind === "folder") out.push(this.current.id);
    for (const id of this.folderExtras) {
      if (!out.includes(id)) out.push(id);
    }
    return out;
  }

  isFolderSelected(id: string): boolean {
    if (this.current.kind === "folder" && this.current.id === id) return true;
    return this.folderExtras.has(id);
  }

  folderMultiCount(): number {
    return this.selectedFolderIds().length;
  }

  // Shift+click range across the visible folder list. Mirrors
  // rangeConnection: anchor is the current folder selection, target
  // is `id`, and orderedIds is the depth-first flat list from
  // tree.flatVisibleFolderIds(). Falls back to plain select when the
  // anchor isn't a folder.
  rangeFolder(id: string, orderedIds: string[]) {
    if (this.held(() => this.rangeFolder(id, orderedIds))) return;
    if (this.current.kind !== "folder") {
      this.select({ kind: "folder", id });
      return;
    }
    const anchor = this.current.id;
    const i = orderedIds.indexOf(anchor);
    const j = orderedIds.indexOf(id);
    if (i < 0 || j < 0) {
      this.toggleFolder(id);
      return;
    }
    const [lo, hi] = i < j ? [i, j] : [j, i];
    const next = new Set<string>();
    for (let k = lo; k <= hi; k++) {
      if (orderedIds[k] !== anchor) next.add(orderedIds[k]);
    }
    this.folderExtras = next;
  }

  // ----- credential multi-select -----

  selectCredentialById(id: string) { this.select({ kind: "credential", id }); }

  toggleCredential(id: string) {
    if (this.held(() => this.toggleCredential(id))) return;
    if (this.current.kind === "credential" && this.current.id === id) {
      const first = this.credentialExtras.values().next().value;
      if (first) {
        const next = new Set(this.credentialExtras);
        next.delete(first);
        this.credentialExtras = next;
        this.current = { kind: "credential", id: first };
      } else {
        this.current = { kind: "none" };
      }
      return;
    }
    const next = new Set(this.credentialExtras);
    if (next.has(id)) next.delete(id);
    else {
      if (this.current.kind !== "credential") {
        this.current = { kind: "credential", id };
        this.credentialFolderExtras = new Set();
        return;
      }
      next.add(id);
    }
    this.credentialExtras = next;
  }

  selectedCredentialIds(): string[] {
    const out: string[] = [];
    if (this.current.kind === "credential") out.push(this.current.id);
    for (const id of this.credentialExtras) if (!out.includes(id)) out.push(id);
    return out;
  }

  isCredentialSelected(id: string): boolean {
    if (this.current.kind === "credential" && this.current.id === id) return true;
    return this.credentialExtras.has(id);
  }

  credentialMultiCount(): number {
    return this.selectedCredentialIds().length;
  }

  rangeCredential(id: string, orderedIds: string[]) {
    if (this.held(() => this.rangeCredential(id, orderedIds))) return;
    if (this.current.kind !== "credential") {
      this.select({ kind: "credential", id });
      return;
    }
    const anchor = this.current.id;
    const i = orderedIds.indexOf(anchor);
    const j = orderedIds.indexOf(id);
    if (i < 0 || j < 0) {
      this.toggleCredential(id);
      return;
    }
    const [lo, hi] = i < j ? [i, j] : [j, i];
    const next = new Set<string>();
    for (let k = lo; k <= hi; k++) {
      if (orderedIds[k] !== anchor) next.add(orderedIds[k]);
    }
    this.credentialExtras = next;
  }

  // ----- credential-folder multi-select (mirrors the folder helpers) -----

  toggleCredentialFolder(id: string) {
    if (this.held(() => this.toggleCredentialFolder(id))) return;
    if (this.current.kind === "credentialFolder" && this.current.id === id) {
      const first = this.credentialFolderExtras.values().next().value;
      if (first) {
        const next = new Set(this.credentialFolderExtras);
        next.delete(first);
        this.credentialFolderExtras = next;
        this.current = { kind: "credentialFolder", id: first };
      } else {
        this.current = { kind: "none" };
      }
      return;
    }
    const next = new Set(this.credentialFolderExtras);
    if (next.has(id)) {
      next.delete(id);
    } else {
      if (this.current.kind !== "credentialFolder") {
        this.current = { kind: "credentialFolder", id };
        // Keep the multi-select homogeneous - switching to folder
        // mode drops any credential extras.
        this.credentialExtras = new Set();
        return;
      }
      next.add(id);
    }
    this.credentialFolderExtras = next;
  }

  selectedCredentialFolderIds(): string[] {
    const out: string[] = [];
    if (this.current.kind === "credentialFolder") out.push(this.current.id);
    for (const id of this.credentialFolderExtras) if (!out.includes(id)) out.push(id);
    return out;
  }

  isCredentialFolderSelected(id: string): boolean {
    if (this.current.kind === "credentialFolder" && this.current.id === id) return true;
    return this.credentialFolderExtras.has(id);
  }

  credentialFolderMultiCount(): number {
    return this.selectedCredentialFolderIds().length;
  }

  rangeCredentialFolder(id: string, orderedIds: string[]) {
    if (this.held(() => this.rangeCredentialFolder(id, orderedIds))) return;
    if (this.current.kind !== "credentialFolder") {
      this.select({ kind: "credentialFolder", id });
      return;
    }
    const anchor = this.current.id;
    const i = orderedIds.indexOf(anchor);
    const j = orderedIds.indexOf(id);
    if (i < 0 || j < 0) {
      this.toggleCredentialFolder(id);
      return;
    }
    const [lo, hi] = i < j ? [i, j] : [j, i];
    const next = new Set<string>();
    for (let k = lo; k <= hi; k++) {
      if (orderedIds[k] !== anchor) next.add(orderedIds[k]);
    }
    this.credentialFolderExtras = next;
  }

  selectedFolder(): Folder | null {
    if (this.current.kind !== "folder") return null;
    return tree.folderById(this.current.id);
  }

  selectedConnection(): Connection | null {
    if (this.current.kind !== "connection") return null;
    return tree.connectionById(this.current.id);
  }

  selectedCredential(): CredentialRef | null {
    if (this.current.kind !== "credential") return null;
    return credentials.byId(this.current.id);
  }

  selectedCredentialFolder(): CredentialFolder | null {
    if (this.current.kind !== "credentialFolder") return null;
    return credentials.folderById(this.current.id);
  }

  selectDynamicEntry(folderId: string, entryId: string): Promise<boolean> {
    return this.select({ kind: "dynamicEntry", folderId, entryId });
  }

  isDynamicEntrySelected(folderId: string, entryId: string): boolean {
    if (this.current.kind === "dynamicEntry"
        && this.current.folderId === folderId
        && this.current.entryId === entryId) {
      return true;
    }
    return this.dynamicExtras.has(SelectionStore.dynKey(folderId, entryId));
  }
}

export const selection = new SelectionStore();

type ViewTab = "connections" | "credentials" | "terminal" | "settings";

class ViewStore {
  tab = $state<ViewTab>("connections");
  // pendingSettingsSection is consumed by Settings.svelte to jump to
  // a specific section when the user enters Settings from a deep
  // link (e.g. the status-bar version pill → About). Settings picks
  // it up via $effect, applies it, then nulls it back out so the
  // next plain "open Settings" lands on the user's last section.
  pendingSettingsSection = $state<string | null>(null);
  // Network profile to open once Settings shows the Network profiles
  // section (a credential's "Used by" link). Consumed and cleared there.
  pendingNetworkProfileId = $state<string | null>(null);
  // An editor tab a tree row under a connection shows instead of the last
  // one picked: "db" for a database row, "forwards" for a bookmark. Not
  // remembered; a click on the connection row or on an editor tab clears it.
  editorTabForce = $state<string | null>(null);
  // The editor tab on screen, kept by DetailPane, so forceEditorTab knows
  // whether the forward form (the only sub-form an editor tab holds) is
  // the one a change would close.
  editorTabShown = $state<string | null>(null);
  // Which tab the editor would show with a given forced tab (the forced one
  // when it exists there, else the user's last pick). Set by DetailPane.
  editorTabFor: ((force: string | null) => string) | null = null;

  // Sets (or clears) the forced editor tab. With the Forwards tab on screen
  // and a half-edited forward form, a change that leaves it asks first
  // (Save / Discard / Stay); false on Stay. Every writer of editorTabForce
  // outside the editor itself goes through here.
  async forceEditorTab(t: string | null): Promise<boolean> {
    if (t === this.editorTabForce) return true;
    const next = this.editorTabFor ? this.editorTabFor(t) : t;
    if (this.editorTabShown === "forwards" && next !== "forwards" && !(await confirmLeave(["tab"]))) return false;
    this.editorTabForce = t;
    return true;
  }

  // "Add database..." in a connection's menu: DetailPane switches the database
  // on in that connection's draft, once.
  switchOnDb = $state<string | null>(null);

  // Set by reveal() to ask the connections Sidebar to scroll a row
  // into view once the tree has re-rendered with the ancestors
  // expanded. Sidebar consumes it in an $effect and nulls it back out.
  pendingTreeReveal = $state<{ kind: "folder" | "connection" | "dynamic"; id: string } | null>(null);

  // Jump from elsewhere (e.g. a credential's "Used by" list) to a
  // connection or folder in the connections tree: switch to that
  // view, expand the ancestor folders so the row is rendered, select
  // it, and queue a scroll-into-view. Lazy imports avoid a circular
  // module ref at the top of the file.
  // The selection goes first: on Stay in the unsaved prompt the view stays
  // where it is (no tab switch, no folders expanded).
  async reveal(kind: "folder" | "connection", id: string) {
    if (inDetachedWindow) {
      api.revealInMainWindow(kind, id).catch(console.error);
      return;
    }
    if (kind === "connection" && id.startsWith("dyn:")) {
      void this.revealDynamic(id.slice(4));
      return;
    }
    // Expand every ancestor folder so the target row exists in the DOM.
    let folderId: string | null;
    if (kind === "connection") {
      const c = tree.connectionById(id);
      folderId = c?.folder_id ?? null;
      if (c && !(await selection.select({ kind: "connection", id }))) return;
    } else {
      const f = tree.folderById(id);
      folderId = f?.parent_id ?? null;
      if (f && !(await selection.select({ kind: "folder", id }))) return;
    }
    this.tab = "connections";
    for (let i = 0; i < 10000 && folderId; i++) {
      expandedConnections.set(folderId, true);
      folderId = tree.folderById(folderId)?.parent_id ?? null;
    }
    this.pendingTreeReveal = { kind, id };
  }

  // reveal() for an inventory host ("dyn:<entryId>" sessions): find the
  // dynamic folder holding the entry - loading the cached entries of
  // folders nobody expanded yet - then expand down to it and select it.
  async revealDynamic(entryId: string) {
    const owner = () => {
      for (const [fid, list] of Object.entries(tree.dynamicEntries)) {
        if (list.some((e) => e.id === entryId)) return fid;
      }
      return null;
    };
    let folderId = owner();
    for (const fid of Object.keys(tree.dynamicFolders)) {
      if (folderId) break;
      if (!tree.dynamicEntries[fid]) {
        await tree.loadDynamicEntries(fid);
        folderId = owner();
      }
    }
    if (!folderId) return; // the host left the inventory since connecting
    // As in reveal(): the view moves only once the selection went through.
    if (!(await selection.selectDynamicEntry(folderId, entryId))) return;
    this.tab = "connections";
    let f: string | null = folderId;
    for (let i = 0; i < 10000 && f; i++) {
      expandedConnections.set(f, true);
      f = tree.folderById(f)?.parent_id ?? null;
    }
    this.pendingTreeReveal = { kind: "dynamic", id: "dyn:" + entryId };
  }

  setTab(t: ViewTab) {
    this.tab = t;
    if (t === "connections" && selection.current.kind === "credential") {
      selection.select({ kind: "none" });
    } else if (
      t === "credentials" &&
      (selection.current.kind === "folder" ||
        selection.current.kind === "connection" ||
        selection.current.kind === "dynamicEntry")
    ) {
      selection.select({ kind: "none" });
    }
  }

  // Deep-link helper: jump to Settings and request a specific
  // section. Settings restores the section from settings_active_section
  // on its own mount; this stays valid through subsequent re-mounts
  // because we also persist the pin to that setting.
  setTabSettingsSection(section: string) {
    if (inDetachedWindow) {
      api.revealInMainWindow("settings", section).catch(console.error);
      return;
    }
    this.pendingSettingsSection = section;
    this.tab = "settings";
  }

  // Settings - Network profiles on its New profile form, the name filled
  // in (a catalog placeholder asked for a VPN type the quick form has not).
  openNewNetworkProfile(name: string) {
    if (inDetachedWindow) {
      api.revealInMainWindow("settings", "network").catch(console.error);
      return;
    }
    this.pendingNetworkProfileId = "new:" + name;
    this.setTabSettingsSection("network");
  }

  // Open one network profile, on its Settings tab, in Settings.
  openNetworkProfile(id: string) {
    if (inDetachedWindow) {
      api.revealInMainWindow("network-profile", id).catch(console.error);
      return;
    }
    this.pendingNetworkProfileId = id;
    this.setTabSettingsSection("network");
  }
}

export const view = new ViewStore();

export interface SessionTab {
  sessionId: string;
  connectionId: string;
  name: string;
  hostname: string;
  // Differentiates SSH and local-shell sessions so the Terminal
  // component knows which IPCs to call for write / resize / scrollback
  // and so panel toolbars hide SSH-only controls (broadcast, port
  // forwards, SFTP, opkssh refresh) on local tabs. Defaults to "ssh"
  // for backward compatibility.
  // "kafka": a Kafka cluster tab; sessionId is the backend cluster handle
  // and connectionId the connection it was opened from.
  // "db": a Database tab, sessionId the backend database handle.
  kind?: "ssh" | "local" | "vnc" | "kafka" | "db";
  // The named persistent session row this ssh tab is attached to; a
  // reconnect or restore goes back into the same one.
  terminalSessionId?: string;
  status: "connecting" | "connected" | "disconnected" | "error" | "reconnecting";
  statusHint?: string;
  // While status === "reconnecting", the most recent retry attempt and
  // the delay before the *next* attempt fires. Used to render the
  // pane-title countdown.
  reconnectAttempt?: number;
  reconnectMaxAttempts?: number;
  reconnectDelay?: number;
  // Wall-clock timestamp (ms) when the session first reported
  // "connected". Used by the optional tab uptime indicator. Cleared
  // on disconnect.
  connectedAt?: number;
  // Name of the WireGuard network profile the first hop ACTUALLY
  // dialed through. Unset for plain dials and when an auto/paused
  // policy went direct. Drives the pane VPN badge.
  networkVia?: string;
}

// PaneNode is a binary tree: each tab has a root node which is either a
// leaf (one terminal) or a split (two children oriented horizontally or
// vertically with a resize ratio in [0,1]).
// PaneNode / PaneLeaf / PaneSplit / SerializedPaneTab live in panetypes.ts so
// the guest bundle can import the shape without pulling in this store (and the
// Wails runtime it depends on). Re-exported here so existing import sites are
// unchanged.
export type { PaneNode, PaneLeaf, PaneSplit, SerializedPaneTab } from "./panetypes";
import type { PaneNode, PaneLeaf, SerializedPaneTab } from "./panetypes";

export interface PaneTab {
  tabId: string;          // stable per tab so the bar doesn't lose track
  title: string;          // displayed in the tab bar
  rootPaneId: string;     // initial leaf id, kept for activate-on-click
  root: PaneNode;
  activePaneId: string;
  // Optional grouping metadata - set when a tab belongs to a saved
  // workspace, or when the user manually groups tabs together. groupName
  // shows as a small chip in the tab bar; groupColor tints the row.
  groupName?: string;
  groupColor?: string;
  // locked tabs refuse splits and view toggles. Set for VNC consoles:
  // a remote desktop wants the whole tab, never an SFTP-style side pane.
  locked?: boolean;
  // hidden tabs keep running - sessions stay connected, output keeps
  // arriving - but are left out of the tab bar to keep it readable. The
  // count is surfaced in the bar so a hidden session can never be silently
  // forgotten, and Ctrl+K still finds them.
  hidden?: boolean;
  // Set when the user renamed the tab by hand. `title` alone cannot carry
  // this: it is also filled automatically from the first session's name on
  // restore, so without the flag the bar has no way to tell a chosen name
  // from a generated one and would keep overwriting the chosen one with
  // live pane names.
  titleCustom?: boolean;
  // Set when the tab was opened by (or saved into) a workspace. Those tabs
  // are drawn inside the workspace's frame in the tab bar, and "Save
  // changes" writes exactly them - not every tab that happens to be open.
  workspaceId?: string;
}

import { EventsOn } from "./wailsRuntime";

function genId(prefix: string): string {
  return prefix + "_" + Math.random().toString(36).slice(2, 10);
}

// PaneTreeStore tracks per-tab pane layouts. Lives alongside SessionStore;
// when a tab is added we create a single-leaf tree. Splits and replacements
// happen in-place.
class PaneTreeStore {
  tabs = $state<PaneTab[]>([]);
  activeTabId = $state<string | null>(null);
  // Bumped on every structural layout change (split, close pane, ungroup, pop).
  // A share auto-resync watches this rather than diffing tree signatures, which
  // proved unreliable.
  layoutVersion = $state(0);
  bumpLayout() {
    this.layoutVersion++;
  }

  addTab(sessionId: string, title: string): PaneTab {
    const leafId = genId("pane");
    const tab: PaneTab = {
      tabId: genId("tab"),
      title,
      rootPaneId: leafId,
      root: { kind: "pane", id: leafId, sessionId },
      activePaneId: leafId,
    };
    this.tabs.push(tab);
    this.activeTabId = tab.tabId;
    return tab;
  }

  // addVncTab adds a locked single-leaf VNC console tab. Locked = no
  // splits, no SFTP toggle; the leaf renders VncPane full-bleed.
  addVncTab(sessionId: string, title: string): PaneTab {
    const leafId = genId("pane");
    const tab: PaneTab = {
      tabId: genId("tab"),
      title,
      rootPaneId: leafId,
      root: { kind: "pane", id: leafId, sessionId, view: "vnc" },
      activePaneId: leafId,
      locked: true,
    };
    this.tabs.push(tab);
    this.activeTabId = tab.tabId;
    return tab;
  }

  // addKafkaTab adds a single-leaf Kafka tab. Not locked: a split beside it
  // opens a terminal on the connection's host (splitLeaf reopens the
  // connection), which is the usual "watch the topic, tail the broker log"
  // layout.
  addKafkaTab(sessionId: string, title: string): PaneTab {
    const leafId = genId("pane");
    const tab: PaneTab = {
      tabId: genId("tab"),
      title,
      rootPaneId: leafId,
      root: { kind: "pane", id: leafId, sessionId, view: "kafka" },
      activePaneId: leafId,
    };
    this.tabs.push(tab);
    this.activeTabId = tab.tabId;
    return tab;
  }

  // addDbTab adds a single-leaf Database tab; splits like a Kafka tab.
  addDbTab(sessionId: string, title: string): PaneTab {
    const leafId = genId("pane");
    const tab: PaneTab = {
      tabId: genId("tab"),
      title,
      rootPaneId: leafId,
      root: { kind: "pane", id: leafId, sessionId, view: "db" },
      activePaneId: leafId,
    };
    this.tabs.push(tab);
    this.activeTabId = tab.tabId;
    return tab;
  }

  // addTabFromLayout restores a previously serialized pane tree (e.g.
  // from a detach/redock round-trip). Regenerates tabId + every internal
  // pane/split id so the restored tab can't collide with existing ids
  // in this window. Sessions referenced in the layout must already
  // exist in SessionStore before this is called.
  addTabFromLayout(layout: SerializedPaneTab): PaneTab {
    const root = cloneWithFreshIds(layout.root);
    const firstLeaf = firstLeafIn(root);
    const tab: PaneTab = {
      tabId: genId("tab"),
      title: layout.title,
      rootPaneId: firstLeaf?.id ?? genId("pane"),
      root,
      activePaneId: firstLeaf?.id ?? "",
      groupName: layout.groupName,
      groupColor: layout.groupColor,
      locked: layout.locked,
      workspaceId: layout.workspaceId,
    };
    // A workspace tab lands at the end of its frame, not the end of the bar,
    // so a redocked tab rejoins its workspace instead of starting a second
    // frame for it.
    let lastOfWs = -1;
    if (tab.workspaceId) {
      this.tabs.forEach((t, i) => { if (t.workspaceId === tab.workspaceId) lastOfWs = i; });
    }
    if (lastOfWs >= 0) this.tabs.splice(lastOfWs + 1, 0, tab);
    else this.tabs.push(tab);
    this.activeTabId = tab.tabId;
    return tab;
  }

  // moveTabBefore re-inserts tabId immediately before beforeTabId.
  // When beforeTabId is null, append to the end. No-op if the
  // result wouldn't change the order. Used by the tab-bar reorder
  // drag in TerminalArea.svelte.
  moveTabBefore(tabId: string, beforeTabId: string | null) {
    const cur = this.tabs;
    const fromIdx = cur.findIndex((t) => t.tabId === tabId);
    if (fromIdx < 0) return;
    const moving = cur[fromIdx];
    const without = cur.filter((_, i) => i !== fromIdx);
    let insertAt: number;
    if (beforeTabId === null) {
      insertAt = without.length;
    } else {
      insertAt = without.findIndex((t) => t.tabId === beforeTabId);
      if (insertAt < 0) insertAt = without.length;
    }
    const next = [...without.slice(0, insertAt), moving, ...without.slice(insertAt)];
    this.tabs = next;
  }

  // Tabs shown in the bar, in bar order. Focus moves (close, Ctrl+Tab,
  // Ctrl+N) walk this list: a hidden tab only comes back through the
  // hidden-tabs menu, never by landing on it.
  get visibleTabs(): PaneTab[] {
    return this.tabs.filter((t) => !t.hidden);
  }

  removeTab(tabId: string) {
    const fallback = this.focusFallbackFor(tabId);
    this.tabs = this.tabs.filter((t) => t.tabId !== tabId);
    if (this.activeTabId === tabId) this.activeTabId = fallback;
  }

  // Put tabs into a workspace frame, or take them out (id undefined).
  setWorkspace(tabIds: Iterable<string>, workspaceId: string | undefined) {
    const ids = new Set(tabIds);
    this.tabs = this.tabs.map((t) => (ids.has(t.tabId) ? { ...t, workspaceId } : t));
  }

  // Menu path for frame membership: move the tabs to the end of the
  // workspace's frame, or (id undefined) out of their frame to just behind
  // it, so every frame stays one unbroken run in the bar.
  moveToWorkspace(tabIds: string[], workspaceId: string | undefined) {
    const ids = new Set(tabIds);
    const moving = this.tabs.filter((t) => ids.has(t.tabId)).map((t) => ({ ...t, workspaceId }));
    if (!moving.length) return;
    const anchorWs = workspaceId ?? this.tabs.find((t) => ids.has(t.tabId))?.workspaceId;
    const rest = this.tabs.filter((t) => !ids.has(t.tabId));
    let at = rest.length;
    if (anchorWs) {
      let last = -1;
      rest.forEach((t, i) => { if (t.workspaceId === anchorWs) last = i; });
      if (last >= 0) at = last + 1;
    }
    this.tabs = [...rest.slice(0, at), ...moving, ...rest.slice(at)];
  }

  activateTab(tabId: string) {
    this.activeTabId = tabId;
  }

  // The tab that would take focus if `tabId` went away - same rule
  // removeTab() uses (last in the bar), just without actually removing
  // anything. Dragging a tab uses this to reveal a drop target
  // immediately: the dragged tab's own pane refuses its own drop, so
  // with it in focus there is nowhere to drop until the user hovers
  // another tab first. Returns null when `tabId` is the only tab.
  focusFallbackFor(tabId: string): string | null {
    const others = this.visibleTabs.filter((t) => t.tabId !== tabId);
    return others[others.length - 1]?.tabId ?? null;
  }

  // cycleActive moves the active tab pointer forward (delta=+1) or
  // backward (delta=-1) with wrap-around. No-op when zero or one tab.
  // Used by Ctrl+Tab / Ctrl+Shift+Tab.
  cycleActive(delta: 1 | -1): string | null {
    const vis = this.visibleTabs;
    if (vis.length === 0) return this.activeTabId;
    const idx = vis.findIndex((t) => t.tabId === this.activeTabId);
    if (idx < 0) {
      this.activeTabId = vis[0].tabId;
      return this.activeTabId;
    }
    const next = (idx + delta + vis.length) % vis.length;
    this.activeTabId = vis[next].tabId;
    return this.activeTabId;
  }

  // activateIndex jumps to the tab at position `idx` (0-based). Out-of-
  // range indices are ignored. Used by Ctrl+1..8 (and Ctrl+9 for the
  // last tab, handled by the caller).
  activateIndex(idx: number): boolean {
    const vis = this.visibleTabs;
    if (idx < 0 || idx >= vis.length) return false;
    this.activeTabId = vis[idx].tabId;
    return true;
  }

  // `custom` marks a name the user typed, which the tab bar then shows
  // instead of the live pane names. Restore paths leave it unset: they are
  // reconstructing a generated title, not a chosen one.
  setTitle(tabId: string, title: string, custom = false) {
    this.tabs = this.tabs.map((t) =>
      t.tabId === tabId ? { ...t, title, ...(custom ? { titleCustom: true } : {}) } : t
    );
  }

  // A human title for a leaf: the session's name (or hostname), falling back to
  // the sessionId only if the session is unknown. Used when a split is broken
  // into per-leaf tabs (pop / ungroup) so the new tabs get a real name instead
  // of a raw session UUID. `sessions` is defined later in this module but this
  // runs at call time, so the reference resolves.
  private leafTitle(leaf: PaneLeaf): string {
    const s = sessions.tabs.find((x) => x.sessionId === leaf.sessionId);
    return s?.name ?? s?.hostname ?? leaf.sessionId;
  }

  // Title for the OS window/taskbar, or null when no tab is active. A split
  // tab shows the FOCUSED pane - where keystrokes go - plus how many other
  // panes share the tab ("web-04 +3"); the tab's own title would name only
  // its first session.
  activeTitle(): string | null {
    const t = this.tabs.find((t) => t.tabId === this.activeTabId);
    if (!t) return null;
    const n = countLeaves(t.root);
    if (n < 2) return t.title ?? null;
    const focused = findLeaf(t.root, t.activePaneId) ?? firstLeafIn(t.root);
    return focused ? `${this.leafTitle(focused)} +${n - 1}` : t.title ?? null;
  }

  setHidden(tabId: string, hidden: boolean) {
    this.tabs = this.tabs.map((t) => (t.tabId === tabId ? { ...t, hidden } : t));
    // Hiding the tab you are on would leave the terminal area showing a tab
    // that is no longer in the bar, so move to the first visible one.
    if (hidden && this.activeTabId === tabId) {
      this.activeTabId = this.tabs.find((t) => !t.hidden)?.tabId ?? null;
    }
    this.bumpLayout();
  }

  unhideAll() {
    if (!this.tabs.some((t) => t.hidden)) return;
    this.tabs = this.tabs.map((t) => (t.hidden ? { ...t, hidden: false } : t));
    this.bumpLayout();
  }

  get hiddenCount(): number {
    return this.tabs.filter((t) => t.hidden).length;
  }

  setGroup(tabId: string, name: string | undefined, color: string | undefined) {
    this.tabs = this.tabs.map((t) =>
      t.tabId === tabId ? { ...t, groupName: name, groupColor: color } : t
    );
  }

  activePane(tabId: string): PaneLeaf | null {
    const t = this.tabs.find((x) => x.tabId === tabId);
    if (!t) return null;
    return findLeaf(t.root, t.activePaneId);
  }

  setPaneView(tabId: string, paneId: string, view: "terminal" | "sftp") {
    this.tabs = this.tabs.map((t) => {
      if (t.tabId !== tabId) return t;
      const newRoot = replaceLeaf(t.root, paneId, (leaf) => ({ ...leaf, view }));
      return { ...t, root: newRoot };
    });
  }

  // Split an existing leaf so the new sibling reuses the SAME session.
  // Used when we want a second view (e.g. SFTP) on the same connection
  // without firing a fresh sshConnect - the SFTP client layers on top of
  // the existing ssh.Client. The new leaf can have a different `view`.
  splitPaneShareSession(
    tabId: string,
    paneId: string,
    direction: "horizontal" | "vertical",
    view: "terminal" | "sftp",
    side: "a" | "b" = "b",
  ) {
    this.tabs = this.tabs.map((t) => {
      if (t.tabId !== tabId) return t;
      const newLeafId = genId("pane");
      const newRoot = replaceLeaf(t.root, paneId, (leaf) => {
        const newLeaf: PaneLeaf = {
          kind: "pane",
          id: newLeafId,
          sessionId: leaf.sessionId,
          view,
        };
        return {
          kind: "split",
          id: genId("split"),
          direction,
          ratio: 0.5,
          a: side === "a" ? newLeaf : leaf,
          b: side === "b" ? newLeaf : leaf,
        };
      });
      return { ...t, root: rebalanceEven(newRoot), activePaneId: newLeafId };
    });
    this.bumpLayout();
  }

  setActivePane(tabId: string, paneId: string) {
    this.tabs = this.tabs.map((t) =>
      t.tabId === tabId ? { ...t, activePaneId: paneId } : t
    );
  }

  // Split the given pane along `direction`. The new pane starts with
  // `added`: a session, or the panes of a tab as they are, with what each
  // shows (database, files) and their own splits. `side` controls whether it
  // is placed as `a` (left/top) or `b` (right/bottom, default); `active` is
  // the pane of an added tab that keeps the focus. False: that pane is gone.
  splitPane(tabId: string, paneId: string, direction: "horizontal" | "vertical", added: string | PaneNode, side: "a" | "b" = "b", active = ""): boolean {
    const tab = this.tabs.find((t) => t.tabId === tabId);
    if (!tab || !findLeaf(tab.root, paneId)) return false;
    this.tabs = this.tabs.map((t) => {
      if (t.tabId !== tabId) return t;
      const newLeaf: PaneNode = typeof added === "string" ? { kind: "pane", id: genId("pane"), sessionId: added } : added;
      const newLeafId = active || (firstLeafIn(newLeaf)?.id ?? "");
      const newRoot = replaceLeaf(t.root, paneId, (leaf) => ({
        kind: "split",
        id: genId("split"),
        direction,
        ratio: 0.5,
        a: side === "a" ? newLeaf : leaf,
        b: side === "b" ? newLeaf : leaf,
      }));
      // Re-divide evenly-sized rows so N panes end up 1/N each instead of
      // halving whichever pane was dropped on. Hand-resized rows are left
      // exactly as the user set them - see rebalanceEven. A split tab gets half
      // of the pane it lands on, on any side, and keeps its own proportions.
      return { ...t, root: newLeaf.kind === "split" ? newRoot : rebalanceEven(newRoot), activePaneId: newLeafId };
    });
    this.bumpLayout();
    return true;
  }

  // Remove a pane from the tree. If the pane is the last one in the tab,
  // remove the tab. If the pane's sibling becomes the only child, collapse
  // the parent split.
  closePane(tabId: string, paneId: string): { tabRemoved: boolean } {
    const tab = this.tabs.find((t) => t.tabId === tabId);
    if (!tab) return { tabRemoved: false };
    if (tab.root.kind === "pane" && tab.root.id === paneId) {
      this.removeTab(tabId);
      return { tabRemoved: true };
    }
    const newRoot = removePane(tab.root, paneId);
    if (!newRoot) {
      this.removeTab(tabId);
      return { tabRemoved: true };
    }
    // Pick a new active pane: the first leaf we find.
    const firstLeaf = firstLeafIn(newRoot);
    this.tabs = this.tabs.map((t) =>
      t.tabId === tabId ? { ...t, root: newRoot, activePaneId: firstLeaf?.id ?? "" } : t
    );
    this.bumpLayout();
    return { tabRemoved: false };
  }

  // Pop ONE pane out of a split tab into its own new tab, leaving the rest of
  // the split intact. Unlike ungroupTab (which splits every pane into its own
  // tab) this moves a single connection out. The session stays live - it just
  // moves to a new tab. No-op if the pane isn't in a split.
  movePaneToOwnTab(tabId: string, paneId: string) {
    const tab = this.tabs.find((t) => t.tabId === tabId);
    if (!tab || tab.root.kind !== "split") return;
    const leaf = findLeaf(tab.root, paneId);
    if (!leaf) return;
    const remaining = removePane(tab.root, paneId);
    if (!remaining) return; // shouldn't happen for a split with >1 leaf
    const firstLeaf = firstLeafIn(remaining);
    const newTab: PaneTab = {
      tabId: genId("tab"),
      title: this.leafTitle(leaf),
      rootPaneId: leaf.id,
      root: leaf,
      activePaneId: leaf.id,
      // Carry the group label so a popped pane keeps its group.
      groupName: tab.groupName,
      groupColor: tab.groupColor,
      workspaceId: tab.workspaceId,
    };
    this.tabs = [
      ...this.tabs.map((t) =>
        t.tabId === tabId ? { ...t, root: remaining, activePaneId: firstLeaf?.id ?? "" } : t
      ),
      newTab,
    ];
    this.bumpLayout();
  }

  // Adjust the ratio of a split node.
  setSplitRatio(tabId: string, splitId: string, ratio: number) {
    const clamped = Math.max(0.1, Math.min(0.9, ratio));
    this.tabs = this.tabs.map((t) => {
      if (t.tabId !== tabId) return t;
      return { ...t, root: adjustRatio(t.root, splitId, clamped) };
    });
  }

  // Split a multi-pane tab into one tab per leaf pane.
  // Merge several tabs into one, arranging their panes as a grid.
  //
  // The pane tree is binary, so a grid is built by splitting into columns and
  // then splitting each column into rows: 4 leaves become 2x2, 6 become 3x2.
  // Column-major keeps tab-bar order readable left to right. Ratios are the
  // even 1/n chain (see paneSplit.ts), so every cell is the same size.
  //
  // Only single-pane tabs are folded in - a tab that is already split keeps
  // its own tree and is placed in one cell whole, which preserves layouts the
  // user built deliberately.
  mergeTabsIntoGrid(tabIds: string[], colsWanted?: number, rowsWanted?: number) {
    const tabs = tabIds
      .map((id) => this.tabs.find((t) => t.tabId === id))
      .filter((t): t is PaneTab => !!t && !t.locked);
    if (tabs.length < 2) return;

    const roots = tabs.map((t) => t.root);
    // Caller-chosen shape (the grid picker) wins; fall back to the squarest
    // arrangement. Clamped so a shape too small to hold every pane can't drop
    // one on the floor.
    let cols = colsWanted && colsWanted > 0 ? colsWanted : Math.ceil(Math.sqrt(roots.length));
    let rows = rowsWanted && rowsWanted > 0 ? rowsWanted : Math.ceil(roots.length / cols);
    if (cols * rows < roots.length) {
      cols = Math.ceil(Math.sqrt(roots.length));
      rows = Math.ceil(roots.length / cols);
    }

    // Distribute leaves column-major, then build each column as a vertical
    // chain and join the columns horizontally.
    //
    // The remainder is spread across the LEADING columns rather than dumped in
    // the last one. Filling greedily (rows per column, last column takes what
    // is left) gives 5 panes as 2+2+1, where the lone pane is a full-height
    // column twice the height of its neighbours. Spreading gives the same
    // 2+2+1 counts for 5, but for 7-in-3 it is 3+2+2 instead of 3+3+1, and for
    // 10-in-4 it is 3+3+2+2 instead of 3+3+3+1 - no column is left holding a
    // single stretched pane.
    //
    // A short column still stretches its panes to full height: the tree is
    // binary with no empty cells, so a count that does not divide evenly
    // cannot produce a perfect rectangle. The picker shows which slots fill,
    // so the shape is visible before committing.
    const perColumn: number[] = [];
    const base = Math.floor(roots.length / cols);
    const extra = roots.length % cols;
    for (let c = 0; c < cols; c++) perColumn.push(base + (c < extra ? 1 : 0));

    const columns: PaneNode[][] = [];
    let taken = 0;
    for (const size of perColumn) {
      if (size <= 0) continue;
      columns.push(roots.slice(taken, taken + size));
      taken += size;
    }

    // Chain nodes into an even split tree of one orientation.
    const chain = (nodes: PaneNode[], direction: "horizontal" | "vertical"): PaneNode => {
      if (nodes.length === 1) return nodes[0];
      const [head, ...tail] = nodes;
      return {
        kind: "split",
        id: genId("split"),
        direction,
        ratio: 1 / nodes.length,
        a: head,
        b: chain(tail, direction),
      };
    };

    const root = chain(columns.map((col) => chain(col, "vertical")), "horizontal");

    // First tab in bar order survives and takes the merged tree; the rest are
    // dropped WITHOUT touching their sessions - every session is still
    // referenced by a leaf in the new tree.
    const keep = tabs[0];
    const dropped = new Set(tabs.slice(1).map((t) => t.tabId));
    const firstLeaf = (n: PaneNode): PaneLeaf => (n.kind === "pane" ? n : firstLeaf(n.a));

    this.tabs = this.tabs
      .filter((t) => !dropped.has(t.tabId))
      .map((t) =>
        t.tabId === keep.tabId
          ? { ...t, root, rootPaneId: firstLeaf(root).id, activePaneId: firstLeaf(root).id }
          : t
      );
    this.activeTabId = keep.tabId;
    this.bumpLayout();
  }

  ungroupTab(tabId: string) {
    const tab = this.tabs.find((t) => t.tabId === tabId);
    if (!tab || tab.root.kind !== "split") return;

    const leaves: PaneLeaf[] = [];
    function collect(node: PaneNode) {
      if (node.kind === "pane") leaves.push(node);
      else { collect(node.a); collect(node.b); }
    }
    collect(tab.root);
    if (leaves.length <= 1) return;

    const [first, ...rest] = leaves;
    const newTabs: PaneTab[] = rest.map((leaf) => ({
      tabId: genId("tab"),
      title: this.leafTitle(leaf),
      rootPaneId: leaf.id,
      root: leaf,
      activePaneId: leaf.id,
    }));

    this.tabs = [
      ...this.tabs.map((t) =>
        t.tabId === tabId
          ? { ...t, root: first, rootPaneId: first.id, activePaneId: first.id }
          : t
      ),
      ...newTabs,
    ];
    this.bumpLayout();
  }

  // Remove the tab and return all sessionIds it contained.
  // Caller must call api.sshDisconnect + sessions.remove for each returned id.
  popTab(tabId: string): string[] {
    const tab = this.tabs.find((t) => t.tabId === tabId);
    if (!tab) return [];
    const sids: string[] = [];
    function collect(node: PaneNode) {
      if (node.kind === "pane") sids.push(node.sessionId);
      else { collect(node.a); collect(node.b); }
    }
    collect(tab.root);
    this.removeTab(tabId);
    return sids;
  }

  // Rewrite every leaf that references oldId to reference newId. Used
  // when a session is reconnected under a fresh backend id and the
  // pane tree should keep pointing at "the same logical pane".
  swapSessionId(oldId: string, newId: string) {
    function rewrite(node: PaneNode): PaneNode {
      if (node.kind === "pane") {
        return node.sessionId === oldId ? { ...node, sessionId: newId } : node;
      }
      return { ...node, a: rewrite(node.a), b: rewrite(node.b) };
    }
    this.tabs = this.tabs.map((t) => ({ ...t, root: rewrite(t.root) }));
  }

  // Replace the session referenced by one specific leaf node (by
  // leaf id, not session id) without touching any other leaf that
  // happens to share the same sessionId. Used by the "center drop"
  // gesture so that swapping into a pane doesn't accidentally
  // rewrite an unrelated SFTP-share split that points at the same
  // session.
  replaceLeafSession(tabId: string, paneId: string, newSessionId: string) {
    function rewrite(node: PaneNode): PaneNode {
      if (node.kind === "pane") {
        return node.id === paneId ? { ...node, sessionId: newSessionId } : node;
      }
      return { ...node, a: rewrite(node.a), b: rewrite(node.b) };
    }
    this.tabs = this.tabs.map((t) =>
      t.tabId === tabId ? { ...t, root: rewrite(t.root) } : t
    );
  }

  // How many leaves across all tabs currently reference this sessionId.
  // SFTP can split-share a session with the terminal pane, so closing one
  // shouldn't disconnect the underlying SSH session if any other leaf
  // still uses it.
  // Tabs on their way out (TerminalArea's closeTab waits for their sessions to
  // end): what they still show does not keep a session.
  closing = new Set<string>();
  countLeavesForSession(sessionId: string): number {
    let n = 0;
    const walk = (node: PaneNode) => {
      if (node.kind === "pane") {
        if (node.sessionId === sessionId) n++;
      } else {
        walk(node.a); walk(node.b);
      }
    };
    for (const t of this.tabs) if (!this.closing.has(t.tabId)) walk(t.root);
    return n;
  }

  // Find the tab that owns the given sessionId. Used by SessionStore to
  // route session_state events back to the right pane tab.
  findTabForSession(sessionId: string): PaneTab | null {
    for (const t of this.tabs) {
      if (containsSession(t.root, sessionId)) return t;
    }
    return null;
  }

  // Jump to a session: activate the tab holding it and focus its pane.
  // Returns false if the session isn't in this window's tree (e.g. it
  // lives in a detached window).
  revealSession(sessionId: string): boolean {
    const tab = this.findTabForSession(sessionId);
    if (!tab) return false;
    this.activateTab(tab.tabId);
    const leaf = leafForSession(tab.root, sessionId);
    if (leaf) this.setActivePane(tab.tabId, leaf.id);
    return true;
  }
}
// Multi-selection over the tab bar, so a bulk action (broadcast, close, LLM
// share) can hit several tabs at once. Deliberately separate from
// SelectionStore: that one is typed over tree nodes (connection / folder /
// dynamic entry) and its anchor doubles as "what the detail pane shows",
// neither of which fits a tab.
//
// The active tab is NOT implicitly selected. Selection is an explicit
// ctrl/shift gesture and a plain click clears it, so a bulk action can never
// quietly include a tab the user only happened to be looking at.
class TabSelectionStore {
  private ids = $state<Set<string>>(new Set());
  // Last tab touched by a ctrl/shift click - the fixed end of a shift range.
  private anchor = $state<string | null>(null);

  has(tabId: string): boolean {
    return this.ids.has(tabId);
  }
  get size(): number {
    return this.ids.size;
  }
  // Selected tabs in bar order; callers iterate this for bulk actions.
  ordered(orderedTabIds: string[]): string[] {
    return orderedTabIds.filter((id) => this.ids.has(id));
  }
  clear() {
    if (this.ids.size === 0 && this.anchor === null) return;
    this.ids = new Set();
    this.anchor = null;
  }
  // Ctrl/Cmd+click: add or remove one tab.
  toggle(tabId: string) {
    const next = new Set(this.ids);
    if (next.has(tabId)) next.delete(tabId);
    else next.add(tabId);
    this.ids = next;
    this.anchor = next.has(tabId) ? tabId : null;
  }
  // Shift+click: select the span between the anchor and this tab.
  //
  // With no anchor yet, the ACTIVE tab is used as one - shift-clicking left or
  // right of where you already are selects everything in between, which is
  // what every tab bar and file manager does. Requiring a shift-click to set
  // the anchor first made the common "these five" gesture take two clicks and
  // silently selected one tab on the first.
  range(tabId: string, orderedTabIds: string[], activeTabId?: string | null) {
    if (this.anchor === null && activeTabId && orderedTabIds.includes(activeTabId)) {
      this.anchor = activeTabId;
    }
    if (this.anchor === null) {
      this.ids = new Set([tabId]);
      this.anchor = tabId;
      return;
    }
    const i = orderedTabIds.indexOf(this.anchor);
    const j = orderedTabIds.indexOf(tabId);
    if (i < 0 || j < 0) {
      this.toggle(tabId);
      return;
    }
    const [lo, hi] = i < j ? [i, j] : [j, i];
    this.ids = new Set(orderedTabIds.slice(lo, hi + 1));
  }
  // Drop ids that no longer exist (tabs closed, moved to another window).
  prune(existingTabIds: string[]) {
    const live = new Set(existingTabIds);
    let changed = false;
    const next = new Set<string>();
    for (const id of this.ids) {
      if (live.has(id)) next.add(id);
      else changed = true;
    }
    if (changed) this.ids = next;
    if (this.anchor !== null && !live.has(this.anchor)) this.anchor = null;
  }
}
export const tabSelection = new TabSelectionStore();

export const paneTabs = new PaneTreeStore();

// ClosedTabEntry remembers just enough about a closed tab to let
// Ctrl+Shift+T reopen it: which SSH connections it carried (we drop
// local-shell entries because their identity is the PID, gone after
// disconnect), the tab title, and group meta. We do not preserve the
// pane tree - reopen creates flat one-session-per-pane layout. Refining
// to full layout restore would require keeping the connectionId on
// every leaf, which is a bigger change.
export interface ClosedTabEntry {
  title: string;
  connectionIds: string[];
  // Per connectionIds entry: the persistent session the pane showed, so a
  // reopen attaches to it again ("" / missing = a plain shell).
  terminalSessionIds?: string[];
  groupName?: string;
  groupColor?: string;
  closedAt: number;
}

class ClosedTabStore {
  // Cap the stack so a long-running session with hundreds of opens
  // doesn't grow this unbounded. 32 is plenty for "oops, reopen".
  private static CAP = 32;
  stack = $state<ClosedTabEntry[]>([]);

  push(e: ClosedTabEntry) {
    if (e.connectionIds.length === 0) return; // nothing reopenable
    this.stack = [e, ...this.stack].slice(0, ClosedTabStore.CAP);
  }

  pop(): ClosedTabEntry | null {
    if (this.stack.length === 0) return null;
    const [top, ...rest] = this.stack;
    this.stack = rest;
    return top;
  }

  clear() { this.stack = []; }
}
export const closedTabs = new ClosedTabStore();

// SerializedPaneTab is the wire format used to ship a tab across
// windows (detach → detached window URL, detached → main on redock).
// Only the structural state lives here; sessions themselves are
// global (backend pool) and looked up by id on restore.
export function serializePaneTab(t: PaneTab): SerializedPaneTab {
  return {
    title: t.title,
    root: t.root,
    groupName: t.groupName,
    groupColor: t.groupColor,
    locked: t.locked,
    workspaceId: t.workspaceId,
  };
}

// encodePaneLayout / decodePaneLayout wrap the SerializedPaneTab in
// URL-safe base64 so it survives the ?layout=... query string and the
// opaque-string TabDragPayload field. We use the URL-safe base64
// alphabet to avoid '+' / '/' getting percent-encoded into noise.
export function encodePaneLayout(t: PaneTab): string {
  const json = JSON.stringify(serializePaneTab(t));
  // btoa needs latin-1; round-trip via TextEncoder for utf-8 safety.
  const bytes = new TextEncoder().encode(json);
  let s = "";
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function decodeLayoutJSON(raw: string): any | null {
  if (!raw) return null;
  try {
    let b64 = raw.replace(/-/g, "+").replace(/_/g, "/");
    while (b64.length % 4) b64 += "=";
    const binStr = atob(b64);
    const bytes = new Uint8Array(binStr.length);
    for (let i = 0; i < binStr.length; i++) bytes[i] = binStr.charCodeAt(i);
    return JSON.parse(new TextDecoder().decode(bytes));
  } catch {
    return null;
  }
}

export function decodePaneLayout(raw: string): SerializedPaneTab | null {
  const parsed = decodeLayoutJSON(raw);
  // A multi-tab blob ({tabs:[...]}) decodes to just its first tab here so old
  // single-tab callers keep working.
  const single = parsed && Array.isArray(parsed.tabs) ? parsed.tabs[0] : parsed;
  if (!single || !single.root || typeof single.title !== "string") return null;
  return single as SerializedPaneTab;
}

// encodePaneLayouts / decodePaneLayoutsMulti carry MULTIPLE tabs (a whole
// window's worth) in one blob so redocking a detached window with several
// tabs doesn't lose all but the first. Backward compatible: the decoder also
// accepts a legacy single-tab blob.
export function encodePaneLayouts(tabs: PaneTab[]): string {
  const payload = { tabs: tabs.map(serializePaneTab) };
  const json = JSON.stringify(payload);
  const bytes = new TextEncoder().encode(json);
  let s = "";
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function decodePaneLayoutsMulti(raw: string): SerializedPaneTab[] {
  const parsed = decodeLayoutJSON(raw);
  if (!parsed) return [];
  const arr: any[] = Array.isArray(parsed.tabs) ? parsed.tabs : [parsed];
  return arr.filter((t) => t && t.root && typeof t.title === "string") as SerializedPaneTab[];
}

// cloneWithFreshIds deep-copies a pane tree and replaces every
// internal id (pane.id, split.id) with a freshly generated one. The
// sessionId on each leaf is preserved - that's the link back to the
// SessionStore entry. Used when restoring a tab into a window where
// the original ids might collide with an existing tab.
function cloneWithFreshIds(node: PaneNode): PaneNode {
  if (node.kind === "pane") {
    return { kind: "pane", id: genId("pane"), sessionId: node.sessionId, view: node.view };
  }
  return {
    kind: "split",
    id: genId("split"),
    direction: node.direction,
    ratio: node.ratio,
    a: cloneWithFreshIds(node.a),
    b: cloneWithFreshIds(node.b),
  };
}

// ----- pure tree helpers -----

function findLeaf(node: PaneNode, id: string): PaneLeaf | null {
  if (node.kind === "pane") return node.id === id ? node : null;
  return findLeaf(node.a, id) ?? findLeaf(node.b, id);
}

function countLeaves(node: PaneNode): number {
  return node.kind === "pane" ? 1 : countLeaves(node.a) + countLeaves(node.b);
}

function firstLeafIn(node: PaneNode): PaneLeaf | null {
  if (node.kind === "pane") return node;
  return firstLeafIn(node.a) ?? firstLeafIn(node.b);
}

function containsSession(node: PaneNode, sessionId: string): boolean {
  if (node.kind === "pane") return node.sessionId === sessionId;
  return containsSession(node.a, sessionId) || containsSession(node.b, sessionId);
}

function leafForSession(node: PaneNode, sessionId: string): PaneLeaf | null {
  if (node.kind === "pane") return node.sessionId === sessionId ? node : null;
  return leafForSession(node.a, sessionId) ?? leafForSession(node.b, sessionId);
}

function replaceLeaf(
  node: PaneNode,
  id: string,
  replacer: (leaf: PaneLeaf) => PaneNode
): PaneNode {
  if (node.kind === "pane") {
    return node.id === id ? replacer(node) : node;
  }
  return {
    ...node,
    a: replaceLeaf(node.a, id, replacer),
    b: replaceLeaf(node.b, id, replacer),
  };
}

// Remove a pane from the tree. Returns the new root (collapsing the split
// if its other child becomes the only survivor) or null if the entire tree
// is gone.
function removePane(node: PaneNode, id: string): PaneNode | null {
  if (node.kind === "pane") {
    return node.id === id ? null : node;
  }
  const newA = removePane(node.a, id);
  const newB = removePane(node.b, id);
  if (newA === null && newB === null) return null;
  if (newA === null) return newB;
  if (newB === null) return newA;
  return { ...node, a: newA, b: newB };
}

function adjustRatio(node: PaneNode, splitId: string, ratio: number): PaneNode {
  if (node.kind === "pane") return node;
  if (node.id === splitId) return { ...node, ratio };
  return {
    ...node,
    a: adjustRatio(node.a, splitId, ratio),
    b: adjustRatio(node.b, splitId, ratio),
  };
}

class DragStore {
  // Source identity. Exactly one of these is set while a drag is in flight.
  connectionId       = $state<string | null>(null);
  folderId           = $state<string | null>(null);
  tabId              = $state<string | null>(null);
  credentialId       = $state<string | null>(null);
  credentialFolderId = $state<string | null>(null);
  // For multi-drag: when the user grabbed something that's in the current
  // multi-selection, we record every id the gesture should move. The
  // primary connectionId/folderId stays set to the row the user actually
  // grabbed (so existing single-drag code paths still work for the
  // "compute target / validity" step), and applyDrop iterates this list
  // when present.
  multiConnIds   = $state<string[]>([]);
  multiFolderIds = $state<string[]>([]);
  // Same idea for the credentials tree: every selected credential id
  // the gesture should move. credentialId stays the grabbed row.
  multiCredIds   = $state<string[]>([]);
  multiCredFolderIds = $state<string[]>([]);

  // Tree drop intent: while hovering over a tree row, where will the drop
  // land? 'before' / 'after' / 'inside' (folders only). Drives the row's
  // visual drop indicator.
  overTreeKind   = $state<"folder" | "connection" | null>(null);
  overTreeId     = $state<string | null>(null);
  overTreeIntent = $state<"before" | "after" | "inside" | null>(null);

  // Credential-tree hover: the folder that receives the drop ("ROOT" for
  // the top level, null for none). Separate from overTreeKind/Id because
  // credentials sort by name: a drop picks a folder, never a slot.
  overCredFolderId = $state<string | null | "ROOT">(null);

  get active() {
    return (
      this.connectionId !== null ||
      this.folderId !== null ||
      this.tabId !== null ||
      this.credentialId !== null ||
      this.credentialFolderId !== null
    );
  }

  startConnection(connectionId: string, alsoMoving: string[] = []) {
    this.clearSources();
    this.connectionId = connectionId;
    this.multiConnIds = alsoMoving;
  }
  startFolder(folderId: string, alsoMoving: string[] = []) {
    this.clearSources();
    this.folderId = folderId;
    this.multiFolderIds = alsoMoving;
  }
  startTab(tabId: string) {
    this.clearSources();
    // Fresh gesture - drop the previous drag's outcome so a stale `true`
    // can't suppress this drag's focus restore. Not cleared in end(),
    // which is what sets it.
    this.consumed = false;
    this.tabId = tabId;
  }
  startCredential(id: string, alsoMoving: string[] = []) {
    this.clearSources();
    this.credentialId = id;
    this.multiCredIds = alsoMoving;
  }
  startCredentialFolder(id: string, alsoMoving: string[] = []) {
    this.clearSources();
    this.credentialFolderId = id;
    this.multiCredFolderIds = alsoMoving;
  }
  private clearSources() {
    this.connectionId = null;
    this.folderId = null;
    this.tabId = null;
    this.credentialId = null;
    this.credentialFolderId = null;
    this.multiConnIds = [];
    this.multiFolderIds = [];
    this.multiCredIds = [];
    this.multiCredFolderIds = [];
  }
  hoverCredFolder(id: string | null | "ROOT") {
    this.overCredFolderId = id;
  }
  hoverTree(
    kind: "folder" | "connection" | null,
    id: string | null,
    intent: "before" | "after" | "inside" | null,
  ) {
    this.overTreeKind = kind;
    this.overTreeId = id;
    this.overTreeIntent = intent;
  }
  // Set by a drop target that actually consumed the drag. ondragend fires
  // for BOTH a successful drop and a cancelled one, and end() has already
  // run by then either way, so this is the only way the tab bar can tell
  // them apart (it restores pre-drag focus only on a cancel).
  consumed = $state(false);

  end(consumed = false) {
    this.consumed = consumed;
    this.clearSources();
    this.overTreeKind = null; this.overTreeId = null; this.overTreeIntent = null;
    this.overCredFolderId = null;
  }
}
export const drag = new DragStore();

/** A tab with an SSH session behind it: a terminal, not a database, Kafka or VNC
 *  tab of the same connection. */
export const isSshTab = (t: SessionTab): boolean => (t.kind ?? "ssh") === "ssh";

class SessionStore {
  tabs = $state<SessionTab[]>([]);
  activeId = $state<string | null>(null);

  private unsubs = new Map<string, () => void>();

  add(t: SessionTab) {
    if (t.status === "connected" && !t.connectedAt) {
      t = { ...t, connectedAt: Date.now() };
    }
    // Connect wrappers stash which WG profile the dial went through;
    // the add always runs after the connect promise resolved.
    if (!t.networkVia) {
      const via = takeNetworkVia(t.sessionId);
      if (via) t = { ...t, networkVia: via };
    }
    this.tabs.push(t);
    this.activeId = t.sessionId;
    this.subscribe(t.sessionId);
  }

  // subscribe wires the three event streams for a given sessionId. We
  // separate it from add() so the reconnect-success path can resubscribe
  // under the new id after a swap. Old subs are released first.
  private subscribe(sessionId: string) {
    const old = this.unsubs.get(sessionId);
    if (old) old();
    const unsubs: Array<() => void> = [];
    const onState = (p: any) => {
        const state = p?.state;
        console.log(`[session_state ${sessionId.slice(0, 8)}] ${state}`, p);
        if (state === "connecting" || state === "auth_in_progress") {
          this.setStatus(sessionId, "connecting", p.hint);
        } else if (state === "connected") {
          this.setStatus(sessionId, "connected");
        } else if (state === "disconnected") {
          // Only the active reconnect-attempt path should hold the
          // "reconnecting" status. A naked disconnected event always
          // wins after that: the previous behaviour swallowed
          // legitimate disconnects whenever reconnect was running
          // briefly and then failed, leaving the UI green forever.
          const cur = this.tabs.find((x) => x.sessionId === sessionId);
          const inFlightReconnect =
            cur?.status === "reconnecting" &&
            cur.reconnectAttempt !== undefined &&
            (cur.reconnectMaxAttempts ?? 0) > 0 &&
            cur.reconnectAttempt <= (cur.reconnectMaxAttempts ?? 0);
          if (!inFlightReconnect) {
            this.setStatus(sessionId, "disconnected", p.reason);
            // Auto-close on clean exit (Ctrl+D, `exit 0`). Backend
            // sets p.clean=true only for normal shell exits; abnormal
            // closes leave the tab open so the user sees the reason.
            if (p.clean && terminalPrefs.closeOnCleanExit) {
              // Defer so the disconnect message renders briefly first.
              setTimeout(() => this.autoCloseSession(sessionId), 250);
            }
          }
        } else if (state === "error") {
          this.setStatus(sessionId, "error", p.message);
        }
    };
    unsubs.push(EventsOn(`session_state:${sessionId}`, onState));
    unsubs.push(
      EventsOn(`session_reconnect_attempt:${sessionId}`, (p: any) => {
        this.tabs = this.tabs.map((t) =>
          t.sessionId === sessionId
            ? {
                ...t,
                status: "reconnecting",
                statusHint: `attempt ${p.attempt}/${p.max_attempts}`,
                reconnectAttempt: p.attempt,
                reconnectMaxAttempts: p.max_attempts,
                reconnectDelay: p.delay_seconds,
              }
            : t
        );
      })
    );
    unsubs.push(
      EventsOn(`session_reconnect_success:${sessionId}`, (p: any) => {
        const newId: string = p.new_session_id;
        // Swap the session id across SessionStore and the pane tree.
        this.swapSessionId(sessionId, newId);
        paneTabs.swapSessionId(sessionId, newId);
        // The fresh session may have taken a different path (auto
        // mode: on-site direct vs remote tunnel) - refresh the badge.
        this.setNetworkVia(newId, p.network_via || undefined);
      })
    );
    unsubs.push(
      EventsOn(`session_reconnect_failed:${sessionId}`, (p: any) => {
        this.tabs = this.tabs.map((t) =>
          t.sessionId === sessionId
            ? { ...t, status: "disconnected", statusHint: p.reason,
                reconnectAttempt: undefined, reconnectDelay: undefined,
                reconnectMaxAttempts: undefined }
            : t
        );
      })
    );
    const un = () => unsubs.forEach((fn) => fn());
    this.unsubs.set(sessionId, un);
    // A server that refuses the shell closes the session as soon as it is open,
    // which can be before this listened.
    const tab = this.tabs.find((t) => t.sessionId === sessionId);
    if (tab && (tab.kind ?? "ssh") === "ssh") {
      api.sshEndedState(sessionId).then((p) => {
        const now = this.tabs.find((t) => t.sessionId === sessionId);
        if (!p || this.unsubs.get(sessionId) !== un || now?.status !== "connected") return;
        if (p.next) { // a reconnect was quicker still
          this.swapSessionId(sessionId, p.next);
          paneTabs.swapSessionId(sessionId, p.next);
          this.setNetworkVia(p.next, undefined); // not known here; no badge rather than a wrong one
        } else onState(p);
      }).catch(() => {});
    }
  }

  // swapSessionId rebinds the SessionTab on the old id to use a new id.
  // Releases the old subscriptions and resubscribes under the new id so
  // future session_state events route correctly.
  swapSessionId(oldId: string, newId: string) {
    this.tabs = this.tabs.map((t) =>
      t.sessionId === oldId
        ? {
            ...t,
            sessionId: newId,
            status: "connected",
            statusHint: "reconnected",
            reconnectAttempt: undefined,
            reconnectDelay: undefined,
            reconnectMaxAttempts: undefined,
          }
        : t
    );
    if (this.activeId === oldId) this.activeId = newId;
    const oldUnsub = this.unsubs.get(oldId);
    if (oldUnsub) {
      oldUnsub();
      this.unsubs.delete(oldId);
    }
    this.subscribe(newId);
  }
  setNetworkVia(sessionId: string, via: string | undefined) {
    this.tabs = this.tabs.map((t) =>
      t.sessionId === sessionId ? { ...t, networkVia: via } : t
    );
  }
  setStatus(sessionId: string, status: SessionTab["status"], hint?: string) {
    // Reassign the whole array so $derived consumers re-run. In Svelte 5
    // mutating a single $state array element doesn't notify derived state
    // that filters on a property of the element.
    this.tabs = this.tabs.map((t) => {
      if (t.sessionId !== sessionId) return t;
      const next: SessionTab = { ...t, status, statusHint: hint };
      // Stamp connectedAt on the first transition into "connected";
      // clear it on disconnect / error so the uptime restarts on the
      // next connect attempt.
      if (status === "connected" && t.status !== "connected") {
        next.connectedAt = Date.now();
      } else if (status === "disconnected" || status === "error") {
        next.connectedAt = undefined;
      }
      return next;
    });
  }
  // Stop listening to a session's backend events but keep its tab: a
  // Reconnect tears the old session down and must not let that
  // teardown's late "disconnected" (or a clean-exit auto-close) touch the
  // tab it is about to reuse or mark failed itself.
  detachEvents(sessionId: string) {
    const un = this.unsubs.get(sessionId);
    if (un) {
      un();
      this.unsubs.delete(sessionId);
    }
  }
  // Being closed: nothing that happens to it now, a reconnect that succeeds
  // least of all, may bring it back. Until remove().
  private closing = new Set<string>();
  startClosing(sessionId: string) {
    this.closing.add(sessionId);
    this.detachEvents(sessionId);
  }
  /** Its tab is there and not on its way out. */
  wanted(sessionId: string): boolean {
    return !this.closing.has(sessionId) && this.tabs.some((t) => t.sessionId === sessionId);
  }
  remove(sessionId: string) {
    this.closing.delete(sessionId);
    const un = this.unsubs.get(sessionId);
    if (un) {
      un();
      this.unsubs.delete(sessionId);
    }
    this.tabs = this.tabs.filter((t) => t.sessionId !== sessionId);
    if (this.activeId === sessionId) {
      this.activeId = this.tabs[this.tabs.length - 1]?.sessionId ?? null;
    }
  }
  activate(sessionId: string) {
    this.activeId = sessionId;
  }

  // Wired from the disconnected handler when terminalPrefs.closeOnCleanExit
  // is on and the backend reported a clean shell exit. Drops the leaf
  // (or whole tab if it was alone) and removes the session entry.
  // stay: closed from another page, which keeps the view and the focus.
  autoCloseSession(sessionId: string, stay = false) {
    // Find every pane that pointed at this session and close them.
    // countLeavesForSession returns 0 once all leaves are gone, at
    // which point the tab is already removed by closePane.
    for (const tab of paneTabs.tabs) {
      const leaves = findLeavesForSession(tab.root, sessionId);
      for (const leafId of leaves) {
        paneTabs.closePane(tab.tabId, leafId);
      }
    }
    // Route the disconnect to the right backend. For a local shell the
    // PTY is usually already reaped (this path is triggered by its own
    // exit), so this is a best-effort no-op - but firing sshDisconnect at
    // a local session id is just wrong.
    const kind = this.tabs.find((t) => t.sessionId === sessionId)?.kind;
    if (kind === "local") api.localShellDisconnect(sessionId).catch(() => {});
    else if (kind === "kafka") api.kafkaClose(sessionId).catch(() => {});
    else if (kind === "db") api.dbClose(sessionId).catch(() => {});
    else api.sshDisconnect(sessionId).catch(() => {});
    this.remove(sessionId);
    if (stay) return;
    if (paneTabs.tabs.length === 0) {
      // Match closeTab() behaviour: bounce to Connections if nothing
      // left to look at.
      view.setTab("connections");
    } else {
      // The close promoted another tab/pane to active, but keyboard
      // focus stayed on the now-unmounted xterm. Punt it into the
      // newly visible terminal so the user can type immediately.
      focusActivePane();
    }
  }
}
export const sessions = new SessionStore();

// Live sessions as the tree shows them, computed once for all rows: the
// connection ids with a connected session (inventory hosts as
// "dyn:<entryID>", gotcha 50), how many sit under each folder (its own
// rows and every subfolder's), and the connection behind the focused
// pane. Each TreeNode used to build the set itself and walk its subtree.
class LiveTreeStore {
  ids = $derived(
    new Set(sessions.tabs.filter((t) => t.status === "connected").map((t) => t.connectionId)),
  );
  private counts = $derived.by(() => {
    const m = new Map<string, number>();
    if (this.ids.size === 0) return m;
    const bump = (folderId: string | null | undefined) => {
      let id = folderId ?? null;
      // Bounded like the other ancestor walks: a parent cycle in the
      // folder data must not hang the UI.
      for (let guard = 0; id && guard < 10000; guard++) {
        m.set(id, (m.get(id) ?? 0) + 1);
        id = tree.folderById(id)?.parent_id ?? null;
      }
    };
    for (const id of this.ids) {
      if (!id.startsWith("dyn:")) bump(tree.connectionById(id)?.folder_id);
    }
    // Inventory entries count once their folder's entries are loaded,
    // same as the folder's row count.
    for (const [fid, list] of Object.entries(tree.dynamicEntries)) {
      for (const e of list ?? []) {
        if (this.ids.has("dyn:" + e.id)) bump(fid);
      }
    }
    return m;
  });
  inFolder(folderId: string): number {
    return this.counts.get(folderId) ?? 0;
  }
  activeConnId = $derived.by(() => {
    const tabId = paneTabs.activeTabId;
    if (!tabId) return "";
    const leaf = paneTabs.activePane(tabId);
    if (!leaf) return "";
    return sessions.tabs.find((s) => s.sessionId === leaf.sessionId)?.connectionId ?? "";
  });
}

export const liveTree = new LiveTreeStore();

// Walk a pane tree and collect every leaf id whose sessionId matches.
function findLeavesForSession(node: PaneNode, sessionId: string): string[] {
  const out: string[] = [];
  function walk(n: PaneNode) {
    if (n.kind === "pane") {
      if (n.sessionId === sessionId) out.push(n.id);
    } else {
      walk(n.a); walk(n.b);
    }
  }
  walk(node);
  return out;
}

export interface HostKeyChallenge {
  challengeId: string;
  hostname: string;
  port: number;
  keyType: string;
  fingerprint: string;
  status: "unknown" | "changed";
  oldFingerprint?: string;
  keyB64: string;
}

// FIFO queue. Batch connects (Connect-all on N selected) fire N
// host-key callbacks in parallel from the backend; each emits a
// host_key_challenge event with its own challenge_id. We surface them
// one at a time - the modal shows the head and the user responds;
// the next one slides up. Backend keeps the goroutines blocked on
// their per-challenge channels until SshRespondHostKey unblocks
// exactly the one with the matching id, so order doesn't have to
// match emission order.
class HostKeyStore {
  queue = $state<HostKeyChallenge[]>([]);

  // The legacy `pending` API is preserved as a getter so existing
  // call sites (App.svelte's `hostKeyStore.pending`) keep working
  // while we migrate. Returns the head of the queue or null.
  get pending(): HostKeyChallenge | null {
    return this.queue[0] ?? null;
  }

  enqueue(c: HostKeyChallenge) {
    // Defensive: drop duplicate challenge ids (unlikely but cheap).
    if (this.queue.some((q) => q.challengeId === c.challengeId)) return;
    this.queue = [...this.queue, c];
  }
  // Legacy alias.
  set(c: HostKeyChallenge) { this.enqueue(c); }

  shift() {
    if (this.queue.length === 0) return;
    this.queue = this.queue.slice(1);
  }
  // Legacy alias - clears just the head, not the whole queue.
  clear() { this.shift(); }

  clearAll() { this.queue = []; }
}
export const hostKeyStore = new HostKeyStore();

// Prompts of a connect under way. Three kinds share one FIFO queue and one modal:
//  - "username": the hop has no configured user; ask for one before handshake.
//  - "auth": the server issued a keyboard-interactive (or plain password)
//    challenge - a typed password and/or a 2FA code - after the configured
//    methods were offered. questions carry the server's prompt lines.
//  - "vpn": a VPN set to ask is needed; name is the VPN's, no questions.
//  - "shell": a command in a local shell goes to a connection that asks
//    first; name is the connection's, label its path.
// The backend blocks the connect on a per-prompt channel until
// SshRespondAuthPrompt delivers the answers (or a cancel).
export interface AuthPromptQuestion {
  echo: boolean; // show the answer as typed (name) vs masked (password/code)
  text: string;
}

export interface AuthPrompt {
  promptId: string;
  kind: "username" | "auth" | "vpn" | "shell";
  label: string;
  host: string;
  port: number;
  user?: string; // the account being authenticated (auth kind)
  name?: string; // server-provided title (auth kind)
  instruction?: string; // server-provided instruction (auth kind)
  // username kind: the dynamic host being connected; the prompt offers
  // to remember the username for it.
  rememberFor?: string;
  // auth prompt: name of the connection / host whose password can be saved.
  saveFor?: string;
  saveLocked?: boolean;
  // username prompt: the Remember box starts unticked.
  rememberOff?: boolean;
  // What was offered before this prompt and refused, one sentence.
  refused?: string;
  // password prompt: the account can be changed next to the password.
  canSwitchUser?: boolean;
  // A jump host's place in the chain; step 0 = the connection's own host.
  jumpName?: string;
  jumpStep?: number;
  jumpSteps?: number;
  // vpn kind: nobody opened anything, a tab or a program needs it.
  onItsOwn?: boolean;
  fromShell?: boolean;
  questions: AuthPromptQuestion[];
}

class AuthPromptStore {
  queue = $state<AuthPrompt[]>([]);
  get pending(): AuthPrompt | null {
    return this.queue[0] ?? null;
  }
  enqueue(p: AuthPrompt) {
    if (this.queue.some((q) => q.promptId === p.promptId)) return;
    this.queue = [...this.queue, p];
  }
  // The backend gave up on a prompt (connect cancelled, timed out).
  remove(promptId: string) {
    this.queue = this.queue.filter((q) => q.promptId !== promptId);
  }
  shift() {
    if (this.queue.length === 0) return;
    this.queue = this.queue.slice(1);
  }
  clearAll() {
    this.queue = [];
  }
}
export const authPromptStore = new AuthPromptStore();

// Pending MCP command-approval requests. When the bridge is active and an LLM
// asks to run a non-allowlisted command or type into the terminal, the backend
// emits mcp_approval_request and blocks on a channel until McpApprovalRespond.
// Same FIFO surfacing as host-key challenges.
export interface McpApproval {
  approvalId: string;
  sessionId: string;
  sessionName: string;
  kind: "run" | "type" | "connect" | "file";
  command: string;
  explanation?: string;
  risks?: string[];
  sudoPassword?: boolean;
  sudoRemember?: boolean;
}

class McpApprovalStore {
  queue = $state<McpApproval[]>([]);
  get pending(): McpApproval | null {
    return this.queue[0] ?? null;
  }
  enqueue(a: McpApproval) {
    if (this.queue.some((q) => q.approvalId === a.approvalId)) return;
    this.queue = [...this.queue, a];
  }
  shift() {
    if (this.queue.length === 0) return;
    this.queue = this.queue.slice(1);
  }
  drop(approvalId: string) {
    this.queue = this.queue.filter((q) => q.approvalId !== approvalId);
  }
}
export const mcpApprovalStore = new McpApprovalStore();

// Tracks which session ids are currently shared with the LLM (MCP bridge), so
// the terminal tabs can show a "shared" marker. Kept live off the
// mcp_grants_changed event; also seeded on demand.
class McpSharedStore {
  // sessionId -> grant level. The level drives the robot icon's colour in the
  // pane header, so we keep it rather than collapsing to a Set of ids.
  private byId = $state<Map<string, string>>(new Map());

  has(sessionId: string): boolean {
    return this.byId.has(sessionId);
  }
  // "" when not shared - callers use it to pick the indicator colour.
  levelOf(sessionId: string): string {
    return this.byId.get(sessionId) ?? "";
  }
  // Replace the whole map (from mcp_grants_changed payload or a fetch).
  setFrom(grants: { session_id: string; level?: string }[]) {
    this.byId = new Map(grants.map((g) => [g.session_id, g.level ?? ""]));
  }
  get size(): number {
    return this.byId.size;
  }
  // The loudest grant currently held by any shared session, "" when none are
  // shared. Drives the status-bar counter, which stands for all of them at
  // once and would otherwise report the calmest reading by default.
  get highestLevel(): string {
    let out = "";
    for (const level of this.byId.values()) out = loudestMcpLevel(out, level);
    return out;
  }
}
export const mcpShared = new McpSharedStore();

// ----- browser session sharing -----

export interface ShareApproval {
  approvalId: string;
  shareId: string;
  remoteIp: string;
  joinCode: string; // this connection's words; the guest reads them out
  fingerprint: string; // certificate words
  level: string;
  tabs: string[];
}

// FIFO queue of pending guest-join approvals (clone of McpApprovalStore).
class ShareApprovalStore {
  queue = $state<ShareApproval[]>([]);
  get pending(): ShareApproval | null {
    return this.queue[0] ?? null;
  }
  enqueue(a: ShareApproval) {
    if (this.queue.some((q) => q.approvalId === a.approvalId)) return;
    this.queue = [...this.queue, a];
  }
  shift() {
    if (this.queue.length === 0) return;
    this.queue = this.queue.slice(1);
  }
  drop(approvalId: string) {
    this.queue = this.queue.filter((q) => q.approvalId !== approvalId);
  }
}
export const shareApprovalStore = new ShareApprovalStore();

// Tracks which sessions currently have a browser guest attached, and whether
// any guest on that session can type (control) - drives the tab badge (quiet)
// and the loud control indicator. Fed by the share_changed event.
interface ShareStatusLite {
  share_id: string;
  level: string;
  session_ids: string[];
  guests: { remote_ip: string }[];
}
class ShareSharedStore {
  private sessionsWithGuest = $state<Set<string>>(new Set());
  private sessionsControlled = $state<Set<string>>(new Set());
  private slotOwners = new Map<string, Set<string>>(); // shareId -> its real sessionIds
  // shareId -> the tabIds it shares, IN ORDER, so a host tab switch can be
  // reported to guests as the tab's index within that share.
  private tabOrder = new Map<string, string[]>();
  // tabIds a guest is currently looking at (reported by any guest that clicked
  // away from follow mode). Drives the "your guest is here" tab marker.
  private guestViewing = $state<Set<string>>(new Set());
  // shareId -> its stable slot assignment (real sessionId -> slot), carried
  // across re-projections so a session keeps its slot / uninterrupted stream.
  private slotMaps = new Map<string, Map<string, string>>();

  has(sessionId: string): boolean {
    return this.sessionsWithGuest.has(sessionId);
  }
  isControlled(sessionId: string): boolean {
    return this.sessionsControlled.has(sessionId);
  }
  get guestCount(): number {
    return this.sessionsWithGuest.size;
  }
  // True when any guest anywhere can type. The status-bar counter stands for
  // every shared session at once, so it has to report the loudest of them:
  // a calm green "2" while one of those guests holds the keyboard is the
  // wrong summary.
  get anyControlled(): boolean {
    return this.sessionsControlled.size > 0;
  }
  // The share_changed payload is the full active-share list. Since the payload
  // doesn't carry which real session each share covers, the caller supplies a
  // resolver mapping shareId -> real session ids (known when the share started).
  // Fed by share_changed. session_ids in the payload is authoritative, so any
  // window (main or detached) attributes badges without local share state.
  setFrom(shares: ShareStatusLite[]) {
    const withGuest = new Set<string>();
    const controlled = new Set<string>();
    const alive = new Set(shares.map((sh) => sh.share_id));
    for (const sh of shares) {
      if (sh.guests.length === 0) continue;
      for (const rid of sh.session_ids ?? []) {
        withGuest.add(rid);
        if (sh.level === "control") controlled.add(rid);
      }
    }
    this.sessionsWithGuest = withGuest;
    this.sessionsControlled = controlled;
    // Forget shares that no longer exist - otherwise their tab badges, the
    // "Add to share" menu entries, and the auto-resync effect all keep firing
    // for a share that's already gone.
    for (const shareId of [...this.tabOrder.keys()]) {
      if (!alive.has(shareId)) this.forgetShare(shareId);
    }
    if (alive.size === 0) this.guestViewing = new Set();
  }
  // Remember which sessions a share covers, so setFrom can attribute guests.
  recordShare(shareId: string, realIds: string[], tabIds: string[], slotMap?: Map<string, string>) {
    this.slotOwners.set(shareId, new Set(realIds));
    this.tabOrder.set(shareId, tabIds);
    if (slotMap) this.slotMaps.set(shareId, new Map(slotMap));
  }
  slotMapFor(shareId: string): Map<string, string> | undefined {
    return this.slotMaps.get(shareId);
  }
  // Every active share and the tab ids it covers, for re-sync on layout change.
  activeShareTabs(): { shareId: string; tabIds: string[] }[] {
    return [...this.tabOrder].map(([shareId, tabIds]) => ({ shareId, tabIds }));
  }
  tabsOf(shareId: string): string[] {
    return [...(this.tabOrder.get(shareId) ?? [])];
  }
  // Add a tab to a live share's coverage (append; keeps order).
  addTabToShare(shareId: string, tabId: string, realIds: string[]) {
    const tabs = this.tabOrder.get(shareId) ?? [];
    if (!tabs.includes(tabId)) this.tabOrder.set(shareId, [...tabs, tabId]);
    const owners = this.slotOwners.get(shareId) ?? new Set<string>();
    for (const r of realIds) owners.add(r);
    this.slotOwners.set(shareId, owners);
  }
  realIdsFor(shareId: string): string[] {
    return [...(this.slotOwners.get(shareId) ?? [])];
  }
  forgetShare(shareId: string) {
    this.slotOwners.delete(shareId);
    this.tabOrder.delete(shareId);
    this.slotMaps.delete(shareId);
  }
  // For a host tab switch: every (shareId, index) pair where the switched-to
  // tab appears in that share. Guests of those shares get an active_tab frame.
  shareIndexFor(tabId: string): { shareId: string; index: number }[] {
    const out: { shareId: string; index: number }[] = [];
    for (const [shareId, tabIds] of this.tabOrder) {
      const idx = tabIds.indexOf(tabId);
      if (idx >= 0) out.push({ shareId, index: idx });
    }
    return out;
  }

  // A guest reported it's looking at index `idx` within share `shareId`. Map it
  // back to the host's tabId so the tab bar can show where the guest is.
  guestViewingTab(shareId: string, idx: number) {
    const tabIds = this.tabOrder.get(shareId) ?? [];
    const tabId = tabIds[idx];
    if (!tabId) return;
    const next = new Set(this.guestViewing);
    // A guest can only be on one tab of a given share at a time; clear this
    // share's other tabs first.
    for (const t of tabIds) next.delete(t);
    next.add(tabId);
    this.guestViewing = next;
  }
  isGuestViewing(tabId: string): boolean {
    return this.guestViewing.has(tabId);
  }
  clearGuestViewing() {
    this.guestViewing = new Set();
  }
}
export const shareShared = new ShareSharedStore();

// Whether session sharing is enabled (share_enabled setting). Gates the share
// affordances (the "Share to browser" menu item, the status-bar share segment).
class ShareBridgeStore {
  enabled = $state(false);
  setEnabled(v: boolean) {
    this.enabled = v;
  }
}
export const shareBridge = new ShareBridgeStore();

// Whether the MCP bridge is enabled (mcp_bridge_enabled setting). Drives
// whether the robot affordances (pane Share-with-LLM button, status-bar robot)
// are shown at all - no point offering LLM sharing when the bridge is off.
// Seeded on demand and kept live via the mcp_bridge_toggled event.
class McpBridgeStore {
  enabled = $state(false);
  setEnabled(v: boolean) { this.enabled = v; }
}
export const mcpBridge = new McpBridgeStore();

class ExpandedFoldersStore {
  // Explicit per-ID override. Absent = fall back to depth default (depth 0 → expanded).
  private map = $state<Map<string, boolean>>(new Map());

  constructor() {
    try {
      const raw = localStorage.getItem("ssh-tool:expanded-folders");
      if (raw) {
        const entries = JSON.parse(raw) as [string, boolean][];
        this.map = new Map(entries);
      }
    } catch {}
  }

  isExpanded(id: string, depth: number): boolean {
    if (this.map.has(id)) return this.map.get(id)!;
    return depth === 0;
  }

  toggle(id: string, depth: number) {
    this.set(id, !this.isExpanded(id, depth));
  }

  set(id: string, expanded: boolean) {
    const next = new Map(this.map);
    next.set(id, expanded);
    this.map = next;
    try {
      localStorage.setItem("ssh-tool:expanded-folders", JSON.stringify([...next.entries()]));
    } catch {}
  }
}
export const expandedFolders = new ExpandedFoldersStore();
