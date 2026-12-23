// "Ask before opening" (confirm_open): a question before anything opens a
// session to a connection or folder that has it on. Asked where the user
// opens something, once per gesture: a selection or a workspace gets one
// question for all. Not asked when a session that is already open comes back
// or gets a second shell (reconnect, duplicate, split), nor for what starts
// by itself.

import { tree } from "./stores.svelte";
import { showConfirm } from "./confirmModal.svelte.ts";
import type { SessionSpec, TabSpec } from "./paneSpec";

export interface OpenTarget {
  name: string;
  folderId: string | null;
  own?: boolean | null; // the connection's own setting; hosts of an inventory have none
}

/** The target behind a connection id, saved or "dyn:<entry>"; null when it
 *  is not in this window's tree. */
export function openTarget(id: string): OpenTarget | null {
  if (id.startsWith("dyn:")) {
    const entry = id.slice(4);
    for (const [folderId, list] of Object.entries(tree.dynamicEntries)) {
      const e = list?.find((x) => x.id === entry);
      if (e) return { name: e.name, folderId };
    }
    return null;
  }
  const c = tree.connectionById(id);
  return c ? { name: c.name, folderId: c.folder_id ?? null, own: c.overrides?.confirm_open } : null;
}

function asks(t: OpenTarget): boolean {
  if (t.own != null) return t.own;
  let cur = tree.folderById(t.folderId);
  for (let guard = 0; cur && guard < 10000; guard++) {
    const v = cur.settings?.confirm_open;
    if (v != null) return v;
    cur = tree.folderById(cur.parent_id ?? null);
  }
  return false;
}

function path(folderId: string | null): string {
  const parts: string[] = [];
  let cur = tree.folderById(folderId);
  for (let guard = 0; cur && guard < 10000; guard++) {
    parts.unshift(cur.name);
    cur = tree.folderById(cur.parent_id ?? null);
  }
  return parts.join(" / ");
}

const listed = (names: string[]) => names.slice(0, 12).join("\n") + (names.length > 12 ? `\nand ${names.length - 12} more` : "");
const label = (t: OpenTarget) => (path(t.folderId) ? `${path(t.folderId)} / ${t.name}` : t.name);

/** The ids that ask first, each once. */
export function askingIds(ids: string[]): string[] {
  return [...new Set(ids)].filter((id) => {
    const t = openTarget(id);
    return !!t && asks(t);
  });
}

// Answered for a whole set already (askOpenSet), while it is being opened.
const agreed = new Map<string, number>();

/** askOpen for a set that is opened one by one through the usual openers: they
 *  do not ask again until the returned function is called. Null: open nothing. */
export async function askOpenSet(ids: string[]): Promise<(() => void) | null> {
  if (!(await askOpen(ids))) return null;
  const mine = [...new Set(ids)];
  for (const id of mine) agreed.set(id, (agreed.get(id) ?? 0) + 1);
  return () => {
    for (const id of mine) {
      const n = (agreed.get(id) ?? 1) - 1;
      if (n > 0) agreed.set(id, n);
      else agreed.delete(id);
    }
  };
}

/** Asks when any of the connections wants it. False: open nothing. */
export async function askOpen(ids: string[]): Promise<boolean> {
  ids = ids.filter((id) => !agreed.has(id));
  const all = askingIds(ids).map((id) => openTarget(id)!);
  if (all.length === 0) return true;
  if (all.length === 1 && new Set(ids).size === 1) {
    return showConfirm({ title: `Open ${all[0].name}?`, message: `${label(all[0])}\n\nThis connection asks before it is opened.`, okLabel: "Open", focusCancel: true });
  }
  const total = new Set(ids).size;
  return showConfirm({
    title: `Open ${total} connections?`,
    message: `${all.length === total ? "They ask" : `${all.length} of them ask${all.length === 1 ? "s" : ""}`} before being opened:\n\n${listed(all.map(label))}`,
    okLabel: `Open ${total}`,
    focusCancel: true,
  });
}

/** For a workspace or the last session: asks once about the connections in it
 *  that want it, and gives the tabs back without them on a no. The rest opens
 *  either way. Several lists (one per window) get one question. */
export async function askRestore(lists: TabSpec[][], what: string): Promise<TabSpec[][]> {
  const target = (s: SessionSpec): OpenTarget | null =>
    s.kind === "dyn" ? { name: s.entryName || "host", folderId: s.folderId ?? null }
      : s.connectionId ? openTarget(s.connectionId) : null;
  const wants = (s: SessionSpec) => { const t = target(s); return !!t && asks(t); };
  const names = [...new Set(lists.flat().flatMap((t) => t.sessions ?? []).filter(wants).map((s) => label(target(s)!)))];
  if (names.length === 0) return lists;
  const ok = await showConfirm({
    title: "Open these too?",
    message: `${what} holds connections that ask before being opened:\n\n${listed(names)}`,
    okLabel: "Open them",
    cancelLabel: "Leave them out",
    focusCancel: true,
  });
  if (ok) return lists;
  // A session without a connection restores to nothing and its pane closes up.
  return lists.map((tabs) => tabs
    .filter((t) => !t.sessions?.length || !t.sessions.every(wants))
    .map((t) => ({ ...t, sessions: t.sessions?.map((s) => (wants(s) ? { kind: "ssh" as const } : s)) })));
}
