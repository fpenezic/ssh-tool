// A connection moved into a folder keeps its own login and route, which win over
// the folder's: right, but easy to miss. After a move this says so and offers
// to drop them for the folder's.

import { api, type Connection, type InheritableSettings } from "./api";
import { showConfirm } from "./confirmModal.svelte.ts";
import { errMsg } from "./connectErrors";
import { networkProfiles } from "./networkProfiles.svelte";
import { credentials, tree } from "./stores.svelte";
import { toast } from "./toast.svelte.ts";

const LABEL = {
  username: "user",
  port: "port",
  auth_ref: "credential",
  jump_host: "jump host",
  network_profile_id: "network",
} as const satisfies Partial<Record<keyof InheritableSettings, string>>;
export type OwnKey = keyof typeof LABEL;

const set = (v: unknown) => v !== undefined && v !== null;

// What the folders give, nearest first. An explicit "" on a reference is a
// value ("Direct", no credential); an empty user name is none.
function folderGives(folderId: string | null, k: OwnKey): unknown {
  let f = tree.folderById(folderId);
  for (let i = 0; f && i < 10000; i++) {
    const v = f.settings?.[k];
    if (set(v) && !(k === "username" && v === "")) return v;
    f = tree.folderById(f.parent_id ?? null);
  }
  return undefined;
}

/** The connection's own settings that differ from what its folders give. */
export function ownOverFolder(own: InheritableSettings | null | undefined, folder: (k: OwnKey) => unknown): OwnKey[] {
  return (Object.keys(LABEL) as OwnKey[]).filter((k) => {
    const f = folder(k);
    // "" on a reference is a choice too ("none"), so only absence is not.
    const o = own?.[k];
    return o !== undefined && o !== null && set(f) && JSON.stringify(o) !== JSON.stringify(f);
  });
}

const list = (keys: OwnKey[]) => {
  const l = keys.map((k) => LABEL[k]);
  return l.length > 1 ? `${l.slice(0, -1).join(", ")} and ${l.at(-1)}` : l[0];
};

function pending(ids: string[]): { conn: Connection; keys: OwnKey[] }[] {
  return ids.flatMap((id) => {
    const conn = tree.connectionById(id);
    if (!conn || conn.catalog_id || !conn.folder_id || (conn.protocol && conn.protocol !== "ssh")) return [];
    const keys = ownOverFolder(conn.overrides, (k) => folderGives(conn.folder_id ?? null, k));
    return keys.length ? [{ conn, keys }] : [];
  });
}

const FIELDS = ["username", "auth_ref", "jump_host", "network_profile_id"] as const;
type Field = (typeof FIELDS)[number];
export type Login = Partial<Record<Field, unknown>>;
export interface MovedFrom { id: string; folderId: string | null; sortOrder: number; login: Login }

function loginOf(c: Connection): Login {
  const out: Login = {};
  for (const k of FIELDS) {
    const own = c.overrides?.[k];
    const v = set(own) && !(k === "username" && own === "") ? own : folderGives(c.folder_id ?? null, k);
    if (set(v) && v !== "") out[k] = v;
  }
  return out;
}

/** What the connections sign in with now: call before a move. */
export function beforeMove(ids: string[]): MovedFrom[] {
  return ids.flatMap((id) => {
    const c = tree.connectionById(id);
    if (!c || c.catalog_id || (c.protocol && c.protocol !== "ssh")) return [];
    return [{ id, folderId: c.folder_id ?? null, sortOrder: c.sort_order, login: loginOf(c) }];
  });
}

/** The settings that are others after the move. */
export function changedLogin(was: Login, now: Login): Field[] {
  return FIELDS.filter((k) => JSON.stringify(was[k] ?? null) !== JSON.stringify(now[k] ?? null));
}

function said(k: Field, v: unknown): string {
  if (!set(v)) return "none";
  if (k === "username") return String(v);
  if (k === "auth_ref") return credentials.byId(String(v))?.name ?? "another one";
  if (k === "network_profile_id") return networkProfiles.list.find((n) => n.id === v)?.name ?? "another one";
  const j = v as { kind?: string; chain?: { connection_id?: string | null; hostname?: string } };
  if (j.kind !== "chain" || !j.chain) return "none";
  return j.chain.connection_id ? tree.jumpRefLabel(j.chain.connection_id) : (j.chain.hostname ?? "another one");
}

// Dropping a server into another folder can change who it signs in as, at
// once and out of sight.
function tellChanged(moved: MovedFrom[]) {
  const hit = moved.flatMap((m) => {
    const c = tree.connectionById(m.id);
    if (!c || (c.folder_id ?? null) === m.folderId) return [];
    const now = loginOf(c), keys = changedLogin(m.login, now);
    return keys.length ? [{ m, c, now, keys }] : [];
  });
  if (!hit.length) return;
  const one = hit[0];
  const text = hit.length === 1
    ? `${one.c.name} now has another ${one.keys.map((k) => `${LABEL[k]}: ${said(k, one.now[k])} (was ${said(k, one.m.login[k])})`).join(", ")}.`
    : `${hit.length} connections now have another ${list([...new Set(hit.flatMap((h) => h.keys))])}.`;
  toast.info(`${text} Click to move ${hit.length === 1 && moved.length === 1 ? "it" : "the connections"} back.`, 15000, () => void undoMove(moved, new Map(hit.map((h) => [h.c.id, h.c.folder_id ?? null]))));
}

async function undoMove(moved: MovedFrom[], to: Map<string, string | null>) {
  const failed: string[] = [];
  for (const m of moved) {
    const c = tree.connectionById(m.id);
    // Moved on since, or its old folder is gone: left where it is.
    const at = to.has(m.id) ? to.get(m.id) : [...to.values()][0];
    if (!c || (c.folder_id ?? null) !== at || (m.folderId && !tree.folderById(m.folderId))) { failed.push(c?.name ?? "a deleted one"); continue; }
    try {
      await api.connectionsUpdate({ id: m.id, folderId: m.folderId ?? undefined, clearFolder: m.folderId === null, sortOrder: m.sortOrder });
    } catch (e) { failed.push(`${c.name}: ${errMsg(e)}`); }
  }
  await tree.load();
  if (failed.length) toast.err(`Not moved back: ${failed.join("; ")}`, 8000);
  else toast.ok("Moved back");
}

/** Call after the tree was loaded with the connections in their new folder. */
export function afterMove(moved: MovedFrom[]) {
  tellChanged(moved);
  offerFolderSettings(moved.map((m) => m.id));
}

function offerFolderSettings(ids: string[]) {
  const p = pending(ids);
  if (!p.length) return;
  const folder = tree.folderById(p[0].conn.folder_id ?? null)?.name ?? "the folder";
  toast.info(
    p.length === 1
      ? `${p[0].conn.name} keeps its own ${list(p[0].keys)} instead of what ${folder} gives. Click to use the folder's.`
      : `${p.length} connections keep settings of their own instead of what ${folder} gives. Click to see them.`,
    12000,
    () => void ask(ids),
  );
}

async function ask(ids: string[]) {
  const p = pending(ids); // as it is now
  if (!p.length) return;
  const ok = await showConfirm({
    title: "Use the folder's settings?",
    message: `These are removed from the connection${p.length === 1 ? "" : "s"}, and the folder's apply:\n\n${p.slice(0, 15).map((x) => `${x.conn.name}: ${list(x.keys)}`).join("\n")}${p.length > 15 ? `\nand ${p.length - 15} more` : ""}\n\nA password saved on a connection stays.`,
    okLabel: "Use the folder's",
    cancelLabel: "Keep",
  });
  if (!ok) return;
  const failed: string[] = [];
  const skipped: string[] = [];
  for (const { conn, keys } of p) {
    // The dialog may have stood for a while: only what it named, and only
    // where the connection still has that very value over this folder's.
    const now = pending([conn.id])[0];
    if (!now || now.conn.folder_id !== conn.folder_id) continue;
    const overrides: InheritableSettings = { ...now.conn.overrides };
    const drop = keys.filter((k) => now.keys.includes(k) && JSON.stringify(overrides[k]) === JSON.stringify(conn.overrides?.[k]));
    if (!drop.length) {
      skipped.push(conn.name);
      continue;
    }
    for (const k of drop) delete overrides[k];
    try {
      await api.connectionsUpdate({ id: conn.id, overrides });
    } catch (e) {
      failed.push(`${conn.name}: ${errMsg(e)}`);
    }
  }
  await tree.load();
  if (failed.length) toast.err(`Not changed: ${failed.join("; ")}`, 8000);
  else if (skipped.length) toast.info(`Changed elsewhere meanwhile, left as they are: ${skipped.join(", ")}`, 8000);
  else toast.ok("The folder's settings apply now");
}
