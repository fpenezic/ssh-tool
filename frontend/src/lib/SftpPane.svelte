<script lang="ts">
  import { folderOf, openTarget } from "./askOpen";
  import { sessions, tree } from "./stores.svelte";
  import { deleteQuestion } from "./sftpDelete";
  import { onMount, onDestroy, untrack } from "svelte";
  import { errMsg } from "./connectErrors";
  import { api, type SftpEntry, type SftpTransferProgress } from "./api";
  import { dropClosedPanes, sftpPaneState, type ActiveTransfer } from "./sftpPaneState.svelte";
  import { etaSeconds, fmtEta, pushSample, rateBps, summarizeBatch } from "./transferRate";
  import { EventsOn } from "./wailsRuntime";
  import { IconFolder, IconFile, IconLink } from "./iconMap";
  import { showPrompt } from "./promptModal.svelte.ts";
  import { showConfirm } from "./confirmModal.svelte.ts";
  import SftpCopyModal from "./SftpCopyModal.svelte";
  import { itemsLabel, SFTP_DRAG_TYPE, sftpDrag, startCopy } from "./sftpCopy";
  import SftpViewModal from "./SftpViewModal.svelte";
  import SftpFileView from "./SftpFileView.svelte";
  import { sessionCwd } from "./sessionCwd.svelte";
  import { toast } from "./toast.svelte";
  import { focusSessionTerminal } from "./paneFocus";
  import { entryStyle } from "./sftpEntryStyle";
  import { sftpView } from "./sftpView.svelte";

  interface Props {
    sessionId: string;
    paneId: string;
  }
  let { sessionId, paneId }: Props = $props();

  // Stays when a split or a tab drop builds this component anew.
  // svelte-ignore state_referenced_locally
  const kept = sftpPaneState(paneId, sessionId);
  // SSH login name on the target, for the "owned by someone else" mark.
  let loginUser = $state("");
  let viewMenuOpen = $state(false);
  // The breadcrumb row scrolls rather than wraps; keep its END in view,
  // since the directory you are in matters more than the root.
  let crumbsEl: HTMLDivElement | undefined = $state();
  $effect(() => {
    void kept.cwd;
    const el = crumbsEl;
    if (el) queueMicrotask(() => { el.scrollLeft = el.scrollWidth; });
  });
  let entries = $state<SftpEntry[]>([]);
  let loading = $state(false);
  let error = $state<string | null>(null);
  let sortKey = $state<"name" | "size" | "mod_time">("name");
  let sortDir = $state<"asc" | "desc">("asc");
  let selected = $state<Set<string>>(new Set());

  // Wall clock for the speed readout. Ticks only while a transfer is
  // running, so a stalled one decays to 0 even though no progress event
  // arrives to trigger a re-render.
  const isRunning = (t: ActiveTransfer) => !t.finishedAt && !t.err && !t.cancelled;
  $effect(() => {
    if (!kept.transfers.some(isRunning)) return;
    const h = setInterval(() => { kept.now = Date.now(); }, 500);
    return () => clearInterval(h);
  });
  const eventUnsubs: Array<() => void> = [];

  // Sort + show directories first within each direction.
  const sorted = $derived.by(() => {
    const dirs = entries.filter((e) => e.is_dir);
    const files = entries.filter((e) => !e.is_dir);
    const cmp = (a: SftpEntry, b: SftpEntry) => {
      let r = 0;
      switch (sortKey) {
        case "name":     r = a.name.localeCompare(b.name); break;
        case "size":     r = a.size - b.size; break;
        case "mod_time": r = a.mod_time - b.mod_time; break;
      }
      return sortDir === "asc" ? r : -r;
    };
    dirs.sort(cmp);
    files.sort(cmp);
    return [...dirs, ...files];
  });

  let gone = false;
  onDestroy(() => { gone = true; });
  async function load(path: string) {
    loading = true;
    error = null;
    selected = new Set();
    anchor = null;
    try {
      const r = await api.sftpList(sessionId, path);
      if (gone) return; // the pane is another component by now, with this folder
      kept.cwd = r.path;
      loginUser = r.user ?? "";
      entries = r.entries ?? [];
    } catch (e: any) {
      error = errMsg(e);
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    void sftpView.load();
    load(kept.cwd); // "" = where the login lands
    const mine = (kept.refresh = () => void refresh());
    eventUnsubs.push(() => { if (kept.refresh === mine) kept.refresh = null; setTimeout(dropClosedPanes, 1000); }); // moved or closed: known later
    if (kept.transfers.length) scheduleSweep();
    // Native OS file-drop listener. Wails forwards drops on any element
    // tagged data-file-drop-target back into Go where we re-emit a
    // 'file_drop' event with the resolved fs paths. Every SftpPane
    // shares the same global event bus, so we filter by the target's
    // data-sftp-session attribute to make sure only the pane that was
    // dropped on starts the upload.
    const un = EventsOn("file_drop", (payload: any) => {
      const targetSession = payload?.attrs?.["data-sftp-session"];
      if (targetSession !== sessionId) return;
      const files: string[] = payload?.filenames ?? [];
      if (files.length === 0) return;
      void onNativeDrop(files);
    });
    eventUnsubs.push(un);
    // A copy from another server ended up in the directory shown here.
    eventUnsubs.push(EventsOn("sftp_changed", (p: { session_id: string; dir: string }) => {
      if (p?.session_id === sessionId && p.dir === kept.cwd) void refresh();
    }));
  });
  const refreshThis = () => kept.refresh?.();
  onDestroy(() => { eventUnsubs.forEach((fn) => fn()); });

  function setSort(k: "name" | "size" | "mod_time") {
    if (sortKey === k) sortDir = sortDir === "asc" ? "desc" : "asc";
    else { sortKey = k; sortDir = "asc"; }
  }

  // Explorer rules: click selects one, Ctrl toggles, Shift selects the
  // range from the anchor (the last plain or Ctrl click) in on-screen
  // order, Ctrl+Shift adds that range to what is already selected. The
  // anchor does not move on a Shift click, so repeated Shift clicks
  // resize the range around the same starting row.
  let anchor: string | null = null;
  function toggleSelect(p: string, e: MouseEvent) {
    const ctrl = e.ctrlKey || e.metaKey;
    const from = anchor ? sorted.findIndex((x) => x.path === anchor) : -1;
    if (e.shiftKey && from >= 0) {
      const to = sorted.findIndex((x) => x.path === p);
      const next = ctrl ? new Set(selected) : new Set<string>();
      for (const x of sorted.slice(Math.min(from, to), Math.max(from, to) + 1)) next.add(x.path);
      selected = next;
      return;
    }
    const next = new Set(selected);
    if (ctrl) {
      if (next.has(p)) next.delete(p); else next.add(p);
    } else {
      next.clear();
      next.add(p);
    }
    selected = next;
    anchor = p;
  }

  // SFTP v3 carries numeric ids only; the backend resolves them against the
  // host's /etc/passwd and /etc/group. Names are used when available and the
  // id is the fallback, so an LDAP account still renders as a number rather
  // than as blank. Servers that omit the attrs send -1, shown as a dash.
  function fmtOwner(e: SftpEntry): string {
    if (e.uid < 0 && e.gid < 0) return "-";
    const u = e.owner || (e.uid < 0 ? "?" : String(e.uid));
    const g = e.group || (e.gid < 0 ? "?" : String(e.gid));
    return `${u}:${g}`;
  }

  // The tooltip always shows the raw ids - the name can be ambiguous across
  // hosts, the number is what the filesystem actually stores.
  function ownerTitle(e: SftpEntry): string {
    if (e.uid < 0 && e.gid < 0) return "Owner not reported by the server";
    const u = e.uid < 0 ? "unknown" : String(e.uid);
    const g = e.gid < 0 ? "unknown" : String(e.gid);
    return `uid ${u}, gid ${g}`;
  }

  function openEntry(entry: SftpEntry) {
    if (entry.is_dir) {
      load(entry.path);
      return;
    }
    // Files open in the read-only quick view. A symlink to a directory
    // still lands here (we only know the target string, not its type),
    // in which case the preview reports the read error - acceptable, and
    // cheaper than a stat round-trip on every double click.
    openView(entry);
  }

  // Breadcrumbs from absolute cwd; click on a segment navigates there.
  const crumbs = $derived.by(() => {
    if (!kept.cwd) return [] as Array<{ name: string; path: string }>;
    const parts = kept.cwd.split("/").filter(Boolean);
    const out: Array<{ name: string; path: string }> = [{ name: "/", path: "/" }];
    let acc = "";
    for (const p of parts) {
      acc += "/" + p;
      out.push({ name: p, path: acc });
    }
    return out;
  });

  function parentDir(): string {
    if (!kept.cwd || kept.cwd === "/") return "/";
    const i = kept.cwd.lastIndexOf("/");
    if (i <= 0) return "/";
    return kept.cwd.slice(0, i);
  }

  // ---------- file ops ----------

  async function refresh() { load(kept.cwd); }

  // Follow the shell's directory. Opt-in per pane: a listing that jumps
  // around while you are working in it is worse than one that stays put.
  // The shell reports its directory via OSC 7 (see sessionCwd); shells that
  // do not emit it leave shellCwd empty and the toggle disabled.
  const shellCwd = $derived(sessionCwd.get(sessionId));
  const following = $derived(sessionCwd.isFollowing(sessionId));

  $effect(() => {
    if (!following) return;
    const target = shellCwd;
    // untrack the comparison: this effect must re-run when the shell moves,
    // not when our own load() writes cwd back.
    if (target && target !== untrack(() => kept.cwd)) load(target);
  });

  // Send the shell to the directory being browsed.
  //
  // Ctrl+U first: without it a second click appends to whatever the first
  // one typed, giving `cd '/x'cd '/x'`. Ctrl+U is the readline "kill line"
  // binding, so it clears the input the shell is holding - including a
  // half-typed command of the user's, which is the intended trade: the line
  // is visibly replaced rather than silently concatenated.
  //
  // No trailing newline on purpose: pressing Enter for the user could run
  // something they did not intend. They see `cd '...'` and confirm it.
  // Focus moves to the terminal so that Enter actually reaches the shell -
  // otherwise it lands in this pane and nothing happens.
  async function cdHere() {
    if (!kept.cwd) return;
    // Single-quote the path and escape any embedded quote the POSIX way -
    // a directory name can legally contain almost anything.
    const quoted = `\u0015cd '${kept.cwd.replace(/'/g, `'\\''`)}'`;
    try {
      const b64 = btoa(String.fromCharCode(...new TextEncoder().encode(quoted)));
      await api.sshWrite(sessionId, b64);
      if (!focusSessionTerminal(sessionId)) {
        toast.push("ok", "Typed into the terminal - press Enter to run it");
      }
    } catch (e) {
      toast.push("err", errMsg(e));
    }
  }

  function toggleFollow() {
    const next = !following;
    sessionCwd.setFollowing(sessionId, next);
    // Turning it on should act immediately rather than waiting for the next
    // prompt - the user just asked to be where the shell is.
    if (next && shellCwd && shellCwd !== kept.cwd) load(shellCwd);
  }

  // Quick view of a remote text file. Directories and symlinks are skipped
  // (a link's target may well be a directory), so only regular files open.
  //
  // The view docks inside this pane by default rather than opening a modal.
  // SFTP opens as a split beside the terminal, so a modal covered the very
  // shell the user was reading the file for; docked, a README or a config
  // stays on screen while they type next door. `expanded` sends the same
  // file to the modal for the cases where the split is simply too short.
  let docked = $state<ReturnType<typeof SftpFileView> | null>(null);
  let expanded = $state(false);

  // Height of the docked view, as a share of the pane. Kept in a ratio
  // rather than pixels so it survives a pane resize.
  const VIEW_MIN = 0.15;
  const VIEW_MAX = 0.85;
  let paneEl = $state<HTMLDivElement | null>(null);

  // Every View reads the file anew, the one already shown too: it may have
  // changed on the server since.
  async function openView(entry: SftpEntry) {
    if (entry.is_dir || (docked && !(await docked.mayLeave()))) return;
    kept.viewing = { path: entry.path, name: entry.name, at: (kept.viewing?.at ?? 0) + 1 };
    expanded = false;
  }

  // Drag the splitter between the listing and the docked view.
  //
  // Deliberately NOT setPointerCapture: capture retargets every subsequent
  // pointer event to the splitter itself, so a pointerup listener bound to
  // window never fires, the listeners are never removed, and the divider
  // follows the mouse for ever. Capture and window-level listeners are two
  // ways of doing the same job and must not be combined - window listeners
  // already survive the cursor leaving the splitter, which is the only
  // thing capture would have bought us.
  let resizing = $state(false);

  function startResize(e: PointerEvent) {
    if (!paneEl) return;
    e.preventDefault();
    const rect = paneEl.getBoundingClientRect();
    resizing = true;
    const onMove = (ev: PointerEvent) => {
      const frac = (rect.bottom - ev.clientY) / rect.height;
      kept.viewFrac = Math.min(VIEW_MAX, Math.max(VIEW_MIN, frac));
    };
    const stop = () => {
      resizing = false;
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", stop);
      window.removeEventListener("pointercancel", stop);
    };
    window.addEventListener("pointermove", onMove);
    // pointercancel too: the webview cancels the stream when the drag turns
    // into a browser gesture or the window loses the pointer, and without it
    // that path leaks the same stuck-divider bug pointerup used to.
    window.addEventListener("pointerup", stop);
    window.addEventListener("pointercancel", stop);
  }

  function viewSelected() {
    if (selected.size !== 1) return;
    const e = entries.find((x) => x.path === [...selected][0]);
    if (e) openView(e);
  }

  // Path bar: the crumbs double as an editable field so a path can be
  // pasted instead of clicked through. Clicking the empty strip (or the
  // pencil) swaps in an input seeded with cwd; Enter navigates, Escape
  // restores the crumbs. Kept as one control rather than a permanent
  // second row so the toolbar height doesn't change.
  let editingPath = $state(false);
  let pathDraft = $state("");
  let pathInput = $state<HTMLInputElement | null>(null);

  function startEditPath() {
    pathDraft = kept.cwd || "/";
    editingPath = true;
  }

  // Bind:this lands before the element is in the DOM on the same tick,
  // so focus/select waits for the effect that runs after it is attached.
  $effect(() => {
    if (editingPath && pathInput) {
      pathInput.focus();
      pathInput.select();
    }
  });

  function commitPath() {
    const next = pathDraft.trim();
    editingPath = false;
    if (!next || next === kept.cwd) return;
    // The backend expands ~ / ~/sub and the SFTP server resolves relative
    // paths against the login CWD; load() reports back whatever it landed
    // on, so cwd and the crumbs stay canonical.
    load(next);
  }

  function onPathKey(ev: KeyboardEvent) {
    if (ev.key === "Enter") {
      ev.preventDefault();
      commitPath();
    } else if (ev.key === "Escape") {
      ev.preventDefault();
      editingPath = false;
    }
  }

  async function mkdir() {
    const name = await showPrompt("New folder name?");
    if (!name?.trim()) return;
    try {
      await api.sftpMkdir(sessionId, joinPath(kept.cwd, name.trim()));
      await refresh();
    } catch (e: any) { error = errMsg(e); }
  }

  async function renameSelected() {
    const sel = [...selected];
    if (sel.length !== 1) return;
    const src = sel[0];
    const base = src.substring(src.lastIndexOf("/") + 1);
    const next = await showPrompt("Rename to?", base);
    if (!next || next === base) return;
    try {
      await api.sftpRename(sessionId, src, joinPath(kept.cwd, next));
      await refresh();
    } catch (e: any) { error = errMsg(e); }
  }

  async function deleteSelected() {
    const sel = [...selected];
    if (sel.length === 0) return;
    const server = sessions.tabs.find((t) => t.sessionId === sessionId)?.name;
    const dirs = new Set(entries.filter((e) => e.is_dir).map((e) => e.path));
    const ok = await showConfirm({
      ...deleteQuestion(sel.map((p) => ({ path: p, isDir: dirs.has(p) })), server),
      okLabel: "Delete",
      danger: true,
      focusCancel: true,
    });
    if (!ok) return;
    try {
      for (const p of sel) await api.sftpRemove(sessionId, p);
      await refresh();
    } catch (e: any) { error = errMsg(e); }
  }

  function joinPath(dir: string, name: string): string {
    if (dir === "/" || dir === "") return "/" + name;
    return dir + "/" + name;
  }

  // ---------- transfers ----------

  // At the end: a file's name can stand before it.
  const wasCancelled = (p: SftpTransferProgress) => !!p.err?.endsWith("transfer cancelled");

  function watchTransfer(transferId: string, direction: "up" | "down" | "copy", name: string) {
    const t: ActiveTransfer = {
      id: transferId, direction, name, bytes: 0, total: 0,
      samples: [], startedAt: Date.now(),
    };
    kept.transfers = [...kept.transfers, t];
    let over = false;
    const onProgress = (p: SftpTransferProgress) => {
      if (over) return;
      over = p.done;
      const at = Date.now();
      kept.now = at;
      kept.transfers = kept.transfers.map((x) =>
        x.id === transferId
          ? {
              ...x,
              ...(x.startBytes === undefined
                ? { samples: [{ t: at, bytes: p.bytes }], startBytes: p.bytes, startedAt: at }
                : { samples: pushSample(x.samples, { t: at, bytes: p.bytes }) }),
              finishedAt: p.done ? at : x.finishedAt,
              // The last event can come without the counts.
              bytes: p.done && !p.bytes ? (p.err ? x.bytes : x.total || x.bytes) : p.bytes,
              total: p.total || x.total,
              // The end of a cancelled one is no error; one that got through
              // before the cancel did, or failed otherwise, is not cancelled.
              err: x.cancelled && wasCancelled(p) ? undefined : p.err,
              cancelled: x.cancelled && (!p.done || wasCancelled(p)),
              filesDone: p.files_done,
              filesTotal: p.files_total,
              currentPath: p.current_path,
            }
          : x
      );
      if (p.done) {
        un();
        if (direction === "up") refreshThis();
        if (p.notes?.length) toast.push("info", `${name}: ${p.notes.join(". ")}`);
        scheduleSweep();
      }
    };
    const un = EventsOn(`sftp_progress:${transferId}`, onProgress);
    // One that failed at once was over before this listened.
    // It listens until the end, also when this component is gone by then.
    void api.sftpTransferResult(transferId).then((p) => { if (p) onProgress(p); }).catch(() => {});
  }

  async function uploadFile() {
    let localPath: string;
    try {
      localPath = await api.sftpPickUploadSource();
    } catch (e: any) { error = errMsg(e); return; }
    if (!localPath) return;
    const name = localPath.replace(/\\/g, "/").split("/").pop() ?? "upload";
    const remotePath = joinPath(kept.cwd, name);
    try {
      const id = await api.sftpStartUpload(sessionId, localPath, remotePath);
      watchTransfer(id, "up", name);
    } catch (e: any) { error = errMsg(e); }
  }

  // Handle native OS drag-and-drop. Wails delivers the resolved
  // filesystem paths (Windows: 'C:\\Users\\...\\file.txt', POSIX:
  // '/home/.../file.txt'). For each entry we ask the backend whether
  // it's a file or directory and route to the matching upload IPC.
  // Each item becomes its own transfer in the queue so progress is
  // visible per drop.
  async function onNativeDrop(paths: string[]) {
    for (const p of paths) {
      let isDir = false;
      try {
        isDir = await api.pathIsDir(p);
      } catch (e: any) {
        error = `${p}: ${e?.message ?? e}`;
        continue;
      }
      const name = p.replace(/\\/g, "/").replace(/\/$/, "").split("/").pop() ?? "drop";
      const remotePath = joinPath(kept.cwd, name);
      try {
        if (isDir) {
          const id = await api.sftpStartUploadDir(sessionId, p, remotePath);
          watchTransfer(id, "up", name + "/");
        } else {
          const id = await api.sftpStartUpload(sessionId, p, remotePath);
          watchTransfer(id, "up", name);
        }
      } catch (e: any) {
        error = `${p}: ${e?.message ?? e}`;
      }
    }
  }

  async function uploadFolder() {
    let localPath: string;
    try {
      localPath = await api.sftpPickUploadDirSource();
    } catch (e: any) { error = errMsg(e); return; }
    if (!localPath) return;
    const name = localPath.replace(/\\/g, "/").replace(/\/$/, "").split("/").pop() ?? "upload";
    const remotePath = joinPath(kept.cwd, name);
    try {
      const id = await api.sftpStartUploadDir(sessionId, localPath, remotePath);
      watchTransfer(id, "up", name + "/");
    } catch (e: any) { error = errMsg(e); }
  }

  async function downloadSelected() {
    const sel = [...selected];
    if (sel.length !== 1) return;
    const entry = entries.find((e) => e.path === sel[0]);
    if (!entry) return;
    if (entry.is_dir) {
      // Recursive directory download: ask for a parent dir locally,
      // mirror remote tree under <parent>/<entry name>.
      let parent: string;
      try { parent = await api.sftpPickDownloadDirDest(); }
      catch (e: any) { error = errMsg(e); return; }
      if (!parent) return;
      const localRoot = (parent.endsWith("/") || parent.endsWith("\\"))
        ? parent + entry.name
        : parent + (parent.includes("\\") ? "\\" : "/") + entry.name;
      try {
        const id = await api.sftpStartDownloadDir(sessionId, entry.path, localRoot);
        watchTransfer(id, "down", entry.name + "/");
      } catch (e: any) { error = errMsg(e); }
      return;
    }
    // Plain file path.
    let dest: string;
    try { dest = await api.sftpPickDownloadDest(entry.name); }
    catch (e: any) { error = errMsg(e); return; }
    if (!dest) return;
    try {
      const id = await api.sftpStartDownload(sessionId, entry.path, dest);
      watchTransfer(id, "down", entry.name);
    } catch (e: any) { error = errMsg(e); }
  }

  // ---------- copy to another server ----------

  let copying = $state<SftpEntry[] | null>(null);
  function copySelected() {
    const items = sorted.filter((e) => selected.has(e.path));
    if (items.length) copying = items;
  }

  function onRowDrag(ev: DragEvent, e: SftpEntry) {
    if (!ev.dataTransfer) return;
    // A row outside the selection goes alone, as in a file manager.
    const items = selected.has(e.path) ? sorted.filter((x) => selected.has(x.path)) : [e];
    const id = `${Date.now()}-${Math.random()}`;
    sftpDrag.cur = { id, sessionId, dir: kept.cwd, items };
    ev.dataTransfer.setData(SFTP_DRAG_TYPE, id);
    ev.dataTransfer.effectAllowed = "copy";
  }

  let dropOver = $state(false);
  // A drag from elsewhere (another app, text) can come while an old one of
  // ours was never reported as ended.
  const droppable = (ev: DragEvent) => {
    const d = sftpDrag.cur;
    return !!d && !!ev.dataTransfer?.types.includes(SFTP_DRAG_TYPE) && !!kept.cwd && !(d.sessionId === sessionId && d.dir === kept.cwd);
  };
  function onCopyOver(ev: DragEvent) {
    if (!droppable(ev)) return;
    ev.preventDefault();
    ev.stopPropagation();
    if (ev.dataTransfer) ev.dataTransfer.dropEffect = "copy";
    dropOver = true;
  }
  function onCopyLeave(ev: DragEvent) {
    if (!(ev.currentTarget as HTMLElement).contains(ev.relatedTarget as Node | null)) dropOver = false;
  }
  async function onCopyDrop(ev: DragEvent) {
    const d = sftpDrag.cur;
    dropOver = false;
    if (!d || !droppable(ev) || ev.dataTransfer?.getData(SFTP_DRAG_TYPE) !== d.id) return;
    const dir = kept.cwd; // the one the overlay named; following the shell can move on
    ev.preventDefault();
    ev.stopPropagation();
    sftpDrag.cur = null;
    error = null;
    try {
      const all = (await api.sshActiveSessions()) ?? [];
      const nameOf = (id: string) => all.find((s) => s.session_id === id)?.name ?? "";
      const to = all.find((s) => s.session_id === sessionId)?.connection_id ?? "";
      if (to.startsWith("dyn:") && !openTarget(to)) await tree.loadInventories();
      const id = await startCopy(d.sessionId, d.items, sessionId, dir, nameOf(sessionId) || "this server", folderOf(to));
      const from = nameOf(d.sessionId);
      if (id) watchTransfer(id, "copy", itemsLabel(d.items) + (from ? ` from ${from}` : ""));
    } catch (e: any) { error = errMsg(e); }
  }

  // Successful rows leave together, 4s after the LAST running transfer
  // ends (15s with a copy between servers: nothing else says it arrived). Removing each one 4s after its own finish took its bytes out of
  // the batch summary mid-batch and moved the percentage backwards.
  // Failed rows stay until the pane closes so the error can be read;
  // cancelled ones go with the rest (the user already knows why).
  function scheduleSweep() {
    if (kept.sweepTimer) clearTimeout(kept.sweepTimer);
    kept.sweepTimer = null;
    if (kept.transfers.some(isRunning)) return;
    kept.sweepTimer = setTimeout(() => {
      kept.sweepTimer = null;
      if (kept.transfers.some(isRunning)) return;
      kept.transfers = kept.transfers.filter((x) => x.err && !x.cancelled);
    }, kept.transfers.some((x) => x.direction === "copy") ? 15_000 : 4000);
  }

  const batch = $derived(summarizeBatch(
    kept.transfers.map((t) => ({
      bytes: t.bytes, total: t.total, samples: t.samples,
      running: isRunning(t), failed: !!t.err || !!t.cancelled,
    })),
    kept.now,
  ));

  function cancelAll() {
    for (const t of kept.transfers) if (isRunning(t)) cancelTransfer(t.id);
  }

  function cancelTransfer(id: string) {
    api.sftpCancelTransfer(id);
    kept.transfers = kept.transfers.map((x) => x.id === id ? { ...x, cancelled: true } : x);
  }

  // ---------- helpers ----------

  // Bytes, 1024-based, always with the B: a bare "95 M/s" read as
  // megabits as easily as megabytes.
  function fmtSize(n: number): string {
    if (n < 1024) return `${Math.round(n)} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
    if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`;
    return `${(n / 1024 / 1024 / 1024).toFixed(1)} GB`;
  }
  // Local time, the way `ls -l` on the server and the OS file manager
  // show it (toISOString would print UTC).
  function fmtDate(unix: number): string {
    const d = new Date(unix * 1000);
    const p = (n: number) => String(n).padStart(2, "0");
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
  }
  // Live: rate over the last few seconds plus ETA. Finished: the average
  // over the whole transfer, which is the number worth remembering.
  function speedText(t: ActiveTransfer): string {
    if (t.err || t.cancelled) return "";
    if (t.finishedAt) {
      const secs = (t.finishedAt - t.startedAt) / 1000;
      const moved = t.bytes - (t.startBytes ?? 0);
      return secs > 0 && moved > 0 ? ` · avg ${fmtSize(moved / secs)}/s` : "";
    }
    const bps = rateBps(t.samples, kept.now);
    if (bps === null) return "";
    const eta = etaSeconds(t.bytes, t.total, bps);
    return ` · ${fmtSize(bps)}/s` + (eta !== null ? ` · ${fmtEta(eta)} left` : "");
  }
  function pct(t: ActiveTransfer): number {
    if (!t.total) return 0;
    return Math.min(100, Math.floor((t.bytes / t.total) * 100));
  }
</script>

<!-- Any new drag forgets an old one: a row that was listed anew while it was
     dragged never reports its end. -->
<svelte:window ondragstartcapture={() => (sftpDrag.cur = null)} ondragend={() => (dropOver = false)} />

<div
  class="sftp"
  bind:this={paneEl}
  data-file-drop-target="sftp-{sessionId}"
  data-sftp-session={sessionId}
  data-cwd={kept.cwd || "/"}
  class:copy-over={dropOver}
  role="region"
  aria-label="Files"
  ondragover={onCopyOver}
  ondragleave={onCopyLeave}
  ondrop={onCopyDrop}
>
  <div class="toolbar">
    <button onclick={() => load(parentDir())} disabled={!kept.cwd || kept.cwd === "/"} title="Parent directory">↑</button>
    <button onclick={refresh} title="Refresh">↻</button>
    <button
      class:active={following}
      onclick={toggleFollow}
      disabled={!shellCwd && !following}
      title={shellCwd
        ? (following ? `Following the shell (${shellCwd}) - click to stop` : `Follow the shell's directory (${shellCwd})`)
        : "The shell hasn't reported its directory - its prompt has to emit OSC 7. See the user guide (Follow the shell) for the one-liner."}
      aria-pressed={following}
    >Follow shell</button>
    <button
      onclick={cdHere}
      disabled={!kept.cwd}
      title="Type 'cd <this directory>' into the terminal (you press Enter)"
    >cd here</button>
    {#if editingPath}
      <input
        class="path-input"
        bind:this={pathInput}
        bind:value={pathDraft}
        onkeydown={onPathKey}
        onblur={() => (editingPath = false)}
        spellcheck="false"
        autocomplete="off"
        placeholder="/path/to/dir"
      />
    {:else}
      <div class="crumbs" bind:this={crumbsEl}>
        {#each crumbs as c, i (c.path)}
          {#if i > 0}<span class="sep">/</span>{/if}
          <button class="crumb" onclick={() => load(c.path)}>{c.name}</button>
        {/each}
        <button
          class="path-edit"
          onclick={startEditPath}
          title="Edit path (paste a path and press Enter)"
          aria-label="Edit path"
        >✎</button>
        <button
          class="path-gap"
          onclick={startEditPath}
          tabindex="-1"
          aria-hidden="true"
        ></button>
      </div>
    {/if}
    <div class="actions">
      <button onclick={uploadFile} title="Upload file">⬆ Upload</button>
      <button onclick={uploadFolder} title="Upload folder (recursive)">⬆ Folder</button>
      <button onclick={viewSelected} disabled={selected.size !== 1} title="Quick view (Enter / double click)">View</button>
      <button onclick={downloadSelected} disabled={selected.size !== 1} title="Download selected (folder = recursive)">⬇ Download</button>
      <button onclick={copySelected} disabled={selected.size === 0} title="Copy the selected files and folders to another server you have open. Dragging them into its file browser does the same.">Copy to server…</button>
      <button onclick={mkdir} title="New folder">+ Folder</button>
      <button onclick={renameSelected} disabled={selected.size !== 1}>Rename</button>
      <button class="danger" onclick={deleteSelected} disabled={selected.size === 0}>Delete</button>
      <div class="view-menu">
        <button onclick={() => (viewMenuOpen = !viewMenuOpen)} aria-expanded={viewMenuOpen} title="Row colours">Colors ▾</button>
        {#if viewMenuOpen}
          <!-- Closes on any click outside; the backdrop is not a control. -->
          <div class="view-backdrop" role="presentation" onclick={() => (viewMenuOpen = false)}></div>
          <div class="view-pop">
            <label><input type="checkbox" checked={sftpView.prefs.dirs} onchange={(ev) => sftpView.set("dirs", ev.currentTarget.checked)} /> Folders in colour</label>
            <label><input type="checkbox" checked={sftpView.prefs.hidden} onchange={(ev) => sftpView.set("hidden", ev.currentTarget.checked)} /> Dim hidden files</label>
            <label><input type="checkbox" checked={sftpView.prefs.temp} onchange={(ev) => sftpView.set("temp", ev.currentTarget.checked)} /> Mark .part and temp files</label>
            <label><input type="checkbox" checked={sftpView.prefs.types} onchange={(ev) => sftpView.set("types", ev.currentTarget.checked)} /> Icon colour by file type</label>
            <label><input type="checkbox" checked={sftpView.prefs.owner} onchange={(ev) => sftpView.set("owner", ev.currentTarget.checked)} /> Mark other owners</label>
          </div>
        {/if}
      </div>
    </div>
  </div>

  {#if error}
    <div class="err">{error}</div>
  {/if}

  <div
    class="listing"
    class:v-dirs={sftpView.prefs.dirs}
    class:v-hidden={sftpView.prefs.hidden}
    class:v-temp={sftpView.prefs.temp}
    class:v-types={sftpView.prefs.types}
    class:v-owner={sftpView.prefs.owner}
  >
    <div class="head row">
      <button class="col name" onclick={() => setSort("name")}>Name {sortKey === "name" ? (sortDir === "asc" ? "▲" : "▼") : ""}</button>
      <button class="col size" onclick={() => setSort("size")}>Size {sortKey === "size" ? (sortDir === "asc" ? "▲" : "▼") : ""}</button>
      <button class="col date" onclick={() => setSort("mod_time")}>Modified {sortKey === "mod_time" ? (sortDir === "asc" ? "▲" : "▼") : ""}</button>
      <span class="col owner">Owner</span>
      <span class="col mode">Mode</span>
    </div>
    {#if loading && entries.length === 0}
      <div class="hint">Loading…</div>
    {:else if entries.length === 0}
      <div class="hint">Empty directory</div>
    {:else}
      {#each sorted as e (e.path)}
        {@const st = entryStyle(e, loginUser)}
        <div
          class="row entry {st.kind ? `k-${st.kind}` : ''}"
          class:selected={selected.has(e.path)}
          class:dir={e.is_dir}
          class:link={e.is_link}
          class:hidden-f={st.hidden}
          class:temp={st.temp}
          class:foreign={st.foreign}
          ondblclick={() => openEntry(e)}
          onclick={(ev) => toggleSelect(e.path, ev)}
          onmousedown={(ev) => { if (ev.shiftKey) ev.preventDefault(); /* no text selection on Shift click */ }}
          onkeydown={(ev) => {
            if (ev.key === "Enter") { ev.preventDefault(); openEntry(e); }
            if (ev.key === "Delete") {
              ev.preventDefault();
              // The focused row counts when nothing covers it, the way
              // Delete on a file you just tabbed to works in Explorer.
              if (!selected.has(e.path)) selected = new Set([e.path]);
              void deleteSelected();
            }
          }}
          role="button"
          tabindex="0"
          draggable="true"
          ondragstart={(ev) => onRowDrag(ev, e)}
          ondragend={() => (sftpDrag.cur = null)}
        >
          <span class="col name">
            <span class="ico">
              {#if e.is_dir}<IconFolder size={13} />{:else if e.is_link}<IconLink size={13} />{:else}<IconFile size={13} />{/if}
            </span>
            <span class="nm">{e.name}</span>
            {#if st.tempLabel}<span class="temp-badge">{st.tempLabel}</span>{/if}
            {#if e.is_link && e.target}<span class="link-tgt">→ {e.target}</span>{/if}
          </span>
          <span class="col size">{e.is_dir ? "" : fmtSize(e.size)}</span>
          <span class="col date">{fmtDate(e.mod_time)}</span>
          <span class="col owner" title={ownerTitle(e)}>{fmtOwner(e)}</span>
          <span class="col mode">{e.mode_str}</span>
        </div>
      {/each}
    {/if}
  </div>

  {#if kept.transfers.length > 0}
    <div class="transfers">
      {#if batch.running >= 2}
        <div class="transfer summary">
          <span class="dir">Σ</span>
          <span class="tname">{batch.running} transfers running</span>
          <div class="bar"><div class="fill" style="width: {batch.total ? Math.min(100, Math.floor((batch.bytes / batch.total) * 100)) : 0}%"></div></div>
          <span class="pct">
            {batch.total ? Math.min(100, Math.floor((batch.bytes / batch.total) * 100)) : 0}% ({fmtSize(batch.bytes)}/{fmtSize(batch.total)}){#if batch.bps !== null} · {fmtSize(batch.bps)}/s{/if}{#if batch.eta !== null} · {fmtEta(batch.eta)} left{/if}
          </span>
          <button class="x all" onclick={cancelAll} title="Cancel every running transfer">Cancel all</button>
        </div>
      {/if}
      {#each kept.transfers as t (t.id)}
        {@const isDir = (t.filesTotal ?? 0) > 0}
        <div class="transfer" class:err={t.err}>
          <span class="dir">{t.direction === "up" ? "⬆" : t.direction === "down" ? "⬇" : "→"}</span>
          <span class="tname">
            {t.name}
            {#if isDir && t.currentPath}
              <span class="cur">- {t.currentPath}</span>
            {/if}
          </span>
          <div class="bar"><div class="fill" style="width: {pct(t)}%"></div></div>
          <span class="pct">
            {#if t.err}
              <span class="bad">{t.err}</span>
            {:else if t.cancelled && !t.finishedAt}
              cancelling…
            {:else if t.cancelled}
              cancelled{#if t.direction !== "down" && t.bytes > 0}{isDir
                ? ", finished files stay there, an unfinished one is continued when you do it again"
                : ", what arrived stays there as a .part and is continued when you do it again"}{/if}
            {:else if isDir}
              {t.filesDone}/{t.filesTotal} files · {fmtSize(t.bytes)}/{fmtSize(t.total)}{speedText(t)}
            {:else}
              {pct(t)}% ({fmtSize(t.bytes)}/{fmtSize(t.total)}){speedText(t)}
            {/if}
          </span>
          {#if isRunning(t)}
            <button class="x" onclick={() => cancelTransfer(t.id)} title="Cancel">✕</button>
          {/if}
        </div>
      {/each}
    </div>
  {/if}

  {#if kept.viewing && !expanded}
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div
      class="vsplit"
      class:dragging={resizing}
      role="separator"
      aria-orientation="horizontal"
      aria-label="Resize file preview"
      onpointerdown={startResize}
      ondblclick={() => (kept.viewFrac = 0.5)}
      title="Drag to resize, double-click to reset"
    ></div>
    <div class="viewdock" style="height: {(kept.viewFrac * 100).toFixed(1)}%">
      <!-- Keyed on the opening: the view loads its file on mount, so another
           file, or this one again, has to build a new instance. -->
      {#key kept.viewing.at}
        <SftpFileView
          bind:this={docked}
          {sessionId}
          path={kept.viewing.path}
          name={kept.viewing.name}
          chrome="inline"
          keep={kept}
          at={kept.viewing.at}
          onClose={() => (kept.viewing = null)}
          onExpand={() => (expanded = true)}
        />
      {/key}
    </div>
  {/if}
</div>

{#if copying}
  <SftpCopyModal {sessionId} items={copying} onStarted={(id, label) => watchTransfer(id, "copy", label)} onClose={() => (copying = null)} />
{/if}

{#if kept.viewing && expanded}
  {#key kept.viewing.at}
    <SftpViewModal
      {sessionId}
      path={kept.viewing.path}
      name={kept.viewing.name}
      onClose={() => { kept.viewing = null; expanded = false; }}
      onDock={() => (expanded = false)}
    />
  {/key}
{/if}

<style>
  .sftp {
    /* Flex column instead of fixed grid template - the .err and
       .transfers rows are conditional, so a 4-row grid mis-aligns
       them when err is absent and transfers slides under the
       listing's overflow region (the original bug here). */
    display: flex;
    flex-direction: column;
    height: 100%;
    color: var(--text);
    background: var(--base);
    font-size: var(--fs-sm);
    min-height: 0;
    position: relative;
  }
  /* Wails toggles .file-drop-target-active on a data-file-drop-target
     element while a native OS drag hovers over it. We paint a visible
     drop overlay so the user knows they're about to upload here. */
  :global(.sftp.file-drop-target-active)::after {
    content: "Drop to upload to " attr(data-cwd);
  }
  .sftp.copy-over::after { content: "Drop to copy to " attr(data-cwd); }
  :global(.sftp.file-drop-target-active)::after, .sftp.copy-over::after {
    position: absolute; inset: 0;
    background: rgba(137, 180, 250, 0.12);
    border: 2px dashed var(--blue);
    color: var(--blue-text);
    display: flex;
    align-items: center;
    justify-content: center;
    font-weight: 600;
    font-size: var(--fs-md);
    pointer-events: none;
    z-index: 50;
  }
  .toolbar {
    display: flex;
    align-items: center;
    gap: 0.3rem;
    padding: 0.3rem 0.5rem;
    background: var(--crust);
    border-bottom: 1px solid var(--surface0);
    flex-wrap: wrap;
  }
  .toolbar button {
    white-space: nowrap;
    background: var(--surface0); color: var(--text); border: 0;
    border-radius: var(--r-sm); padding: 0.2rem 0.5rem; cursor: pointer; font: inherit;
  }
  .toolbar button:disabled { opacity: 0.4; cursor: not-allowed; }
  .toolbar button:hover:not(:disabled) { background: var(--surface1); }
  .toolbar button.danger:hover { background: var(--red); color: var(--on-accent); }
  /* A floor on the path's width: without one it shrank to a few
     characters under the action buttons instead of letting them wrap to
     a second row. Past the floor it scrolls (scrolled to the end, see
     crumbsEl), with the scrollbar hidden. */
  .crumbs {
    flex: 1 1 14rem; display: flex; align-items: center;
    overflow-x: auto; overflow-y: hidden; scrollbar-width: none;
    min-width: min(14rem, 100%); gap: 0.1rem;
    padding: 0 0.4rem;
  }
  .crumbs::-webkit-scrollbar { display: none; }
  .crumb {
    flex: 0 0 auto;
    background: transparent !important;
    color: var(--blue-text) !important;
    padding: 0.1rem 0.25rem !important;
  }
  .crumb:hover { background: var(--surface0) !important; }
  /* Pencil sits right after the last crumb; the gap button is the rest of
     the strip, so clicking the empty space also opens the path editor. */
  .path-edit {
    background: transparent !important;
    color: var(--overlay1) !important;
    padding: 0.1rem 0.25rem !important;
    margin-left: 0.15rem;
    flex: 0 0 auto;
  }
  .toolbar button.active {
    background: var(--surface1) !important;
    color: var(--tint-text, var(--blue-text)) !important;
  }
  .path-edit:hover {
    background: var(--surface0) !important;
    color: var(--text) !important;
  }
  .path-gap {
    flex: 1 1 auto;
    min-width: 1rem;
    align-self: stretch;
    background: transparent !important;
    border: none !important;
    padding: 0 !important;
    cursor: text;
  }
  .path-input {
    flex: 1; min-width: 0;
    margin: 0 0.4rem;
    padding: 0.15rem 0.4rem;
    background: var(--base);
    color: var(--text);
    border: 1px solid var(--blue);
    border-radius: var(--r-sm);
    font-family: inherit;
    font-size: inherit;
  }
  .path-input:focus { outline: none; }
  .sep { color: var(--overlay0); }
  .actions { display: flex; gap: 0.25rem; flex-wrap: wrap; }
  .err {
    background: var(--mantle); color: var(--red-text);
    border-left: 3px solid var(--red);
    padding: 0.3rem 0.6rem;
    font-size: var(--fs-sm);
  }
  .listing {
    overflow: auto;
    background: var(--base);
    /* flex:1 with min-height:0 so the docked preview below can claim its
       share instead of pushing the listing past the pane. */
    flex: 1;
    min-height: 0;
  }
  /* Docked file preview. Height is driven by the splitter; flex-shrink:0
     keeps it from collapsing when the listing is long. */
  .viewdock {
    flex: 0 0 auto;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }
  .vsplit {
    flex: 0 0 auto;
    height: 5px;
    cursor: row-resize;
    background: var(--surface0);
  }
  .vsplit:hover, .vsplit.dragging { background: var(--blue); }
  /* While dragging, the cursor must not flicker as it crosses the listing
     or the view, and neither may start a text selection. */
  :global(body:has(.vsplit.dragging)) { cursor: row-resize; user-select: none; }
  .row {
    display: grid;
    grid-template-columns: 1fr 80px 140px 90px 110px;
    align-items: center;
    padding: 0.15rem 0.5rem;
    border-bottom: 1px solid var(--crust);
  }
  .row.entry { cursor: pointer; }
  .row.entry:hover { background: var(--surface0); }
  .row.entry.selected { background: var(--surface1); }
  .head {
    background: var(--crust);
    border-bottom: 1px solid var(--surface0);
    position: sticky; top: 0; z-index: 1;
  }
  .head button.col {
    background: transparent !important;
    color: var(--subtext0) !important;
    text-align: left !important;
    padding: 0.2rem 0 !important;
    border: 0;
    cursor: pointer;
    font: inherit;
  }
  .col.size, .col.date, .col.owner, .col.mode { color: var(--subtext0); }
  .col.owner { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .name { display: flex; align-items: center; gap: 0.3rem; min-width: 0; overflow: hidden; }
  .nm { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .link-tgt { color: var(--overlay0); font-size: var(--fs-xs); }
  .ico { width: 1rem; text-align: center; }

  /* Row colouring, each rule behind its own view toggle (Colors menu). */
  .v-dirs .row.dir .ico { color: var(--blue); }
  .v-dirs .row.dir .nm { color: var(--blue-text); }
  .v-dirs .row.dir .nm { font-weight: 600; }
  .v-hidden .row.hidden-f .col { color: var(--overlay1); }
  .v-hidden .row.hidden-f .ico { opacity: 0.6; }
  .v-hidden.v-dirs .row.hidden-f.dir .nm { color: color-mix(in srgb, var(--blue) 55%, var(--overlay1)); }
  /* The tint yields to hover and selection, or a selected .part row looks
     exactly like an unselected one (same specificity, later rule wins). */
  .v-temp .row.temp:not(.selected):not(:hover) { background: color-mix(in srgb, var(--peach) 8%, transparent); }
  .v-temp .row.temp .ico { color: var(--peach); }
  .v-temp .row.temp .nm { color: var(--peach-text); }
  .v-temp .row.temp .nm { font-style: italic; }
  .temp-badge { display: none; flex: none; font-size: var(--fs-xs); line-height: 1.2; padding: 0 0.3rem; border: 1px solid var(--peach); border-radius: var(--r-sm); color: var(--peach-text); }
  .v-temp .temp-badge { display: inline-block; }
  .v-types .row.k-arch .ico { color: var(--mauve); }
  .v-types .row.k-code .ico { color: var(--green); }
  .v-types .row.k-cap .ico { color: var(--teal); }
  .v-types .row.k-cfg .ico { color: var(--yellow); }
  .v-types .row.link .ico { color: var(--sapphire); }
  .v-types .row.link .nm { color: var(--sapphire-text); }
  .v-owner .row.foreign .col.owner { color: var(--peach-text); }

  .view-menu { position: relative; }
  .view-backdrop { position: fixed; inset: 0; z-index: 20; }
  .view-pop {
    position: absolute; right: 0; top: calc(100% + 4px); z-index: 21;
    display: flex; flex-direction: column; gap: 0.3rem;
    padding: 0.5rem 0.7rem;
    background: var(--mantle); border: 1px solid var(--surface1); border-radius: var(--r-sm);
    box-shadow: 0 4px 14px rgba(0, 0, 0, 0.25);
    white-space: nowrap;
  }
  .view-pop label { display: flex; align-items: center; gap: 0.4rem; cursor: pointer; }
  .hint { padding: 0.8rem; color: var(--overlay0); }

  .transfers {
    background: var(--crust);
    border-top: 1px solid var(--surface0);
    padding: 0.3rem 0.5rem;
    max-height: 30%;
    overflow-y: auto;
  }
  .transfer {
    display: grid;
    grid-template-columns: 1.2rem 1fr 100px 1fr auto;
    align-items: center;
    gap: 0.5rem;
    padding: 0.2rem 0;
    font-size: var(--fs-sm);
  }
  .transfer.err { color: var(--red-text); }
  /* Stays in view while the rows under it scroll. */
  .summary {
    position: sticky;
    top: -0.3rem;
    background: var(--crust);
    border-bottom: 1px solid var(--surface0);
    padding-bottom: 0.3rem;
    margin-bottom: 0.2rem;
    font-weight: 600;
    z-index: 1;
  }
  .x.all { font-size: var(--fs-xs); white-space: nowrap; }
  .tname { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .cur { color: var(--overlay0); font-size: var(--fs-xs); margin-left: 0.3rem; }
  .bar {
    background: var(--surface0);
    height: 6px;
    border-radius: var(--r-sm);
    overflow: hidden;
  }
  .fill {
    background: var(--blue);
    height: 100%;
    transition: width 0.15s linear;
  }
  .transfer.err .fill { background: var(--red); }
  /* One line, fixed-width digits: the speed readout changes twice a
     second and would otherwise wrap in a narrow pane and jitter. */
  .pct {
    color: var(--subtext0);
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-variant-numeric: tabular-nums;
  }
  .bad { color: var(--red-text); }
  .x {
    background: transparent; border: 0; color: var(--red-text);
    cursor: pointer; padding: 0 0.3rem;
  }
</style>
