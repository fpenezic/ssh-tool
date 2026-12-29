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
// value ("Direct", no credential, the credential's own user), as in the resolver.
function folderGives(folderId: string | null, k: OwnKey): unknown {
  let f = tree.folderById(folderId);
  for (let i = 0; f && i < 10000; i++) {
    const v = f.settings?.[k];
    if (set(v)) return v;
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
    const keys = ownOverFolder(conn.overrides, (k) => {
      const v = folderGives(conn.folder_id ?? null, k);
      return k === "username" && v === "" ? undefined : v; // no user is nothing to offer
    });
    return keys.length ? [{ conn, keys }] : [];
  });
}

const FIELDS = ["username", "port", "auth_ref", "jump_host", "network_profile_id"] as const;
type Field = (typeof FIELDS)[number];
export type Login = Partial<Record<Field, unknown>>;
interface Item { kind: "folder" | "connection"; id: string; parent: string | null; sort: number }
// What a login is worked out for: a connection, or an inventory folder for the
// hosts in it.
type Row = Pick<Connection, "id" | "name" | "overrides" | "folder_id"> & { protocol?: Connection["protocol"]; catalog_id?: Connection["catalog_id"] };
/** Connections as they would be, for a look at a change before it is made. */
type View = Map<string, Row>;
/** What a move takes along, and what the connections in it sign in with. */
export interface MovedFrom {
  items: Item[];
  logins: Map<string, Login>;
  /** The same for hosts of inventory folders that have their own way in. */
  ownWay: Map<string, Login>;
}

type Hop = { connection_id?: string | null; hostname?: string; via?: Hop | null };

// The hops as they are dialled, first one first. A bastion inside the folder
// that jumps through it is dialled directly: the chain ends at itself.
export function dialled(jump: unknown, selfId: string): unknown[] | undefined {
  const j = jump as { kind?: string; chain?: Hop } | undefined;
  const out: unknown[] = [];
  for (let h = j?.kind === "chain" ? j.chain : null; h && out.length < 32 && h.connection_id !== selfId; h = h.via) out.push({ ...h, via: undefined });
  return out.length ? out : undefined;
}

// A connection without a network of its own goes the way of its first jump host.
function networkOf(c: Row, view?: View, depth = 0): unknown {
  const v = c.overrides?.network_profile_id ?? folderGives(c.folder_id ?? null, "network_profile_id");
  // A web bookmark has no jump hosts, whatever its folder says.
  // "" is Direct, picked; on a catalog's connection it can also be the
  // publisher's "nothing set" (see ResolveWith), which goes on below.
  const direct = v === "" && !(c.catalog_id && c.overrides?.network_profile_id === "");
  if (v || direct || depth > 16 || c.protocol === "web") return v;
  const j = c.overrides?.jump_host ?? folderGives(c.folder_id ?? null, "jump_host");
  const ref = (dialled(j, c.id)?.[0] as Hop | undefined)?.connection_id;
  if (!ref) return undefined;
  const id = tree.canonicalHop(ref);
  const hop = view?.get(id) ?? tree.connectionById(id);
  if (hop) return networkOf(hop, view, depth + 1);
  const folder = /^dyn:([^/]+)\//.exec(ref)?.[1];
  return folder ? folderGives(folder, "network_profile_id") : undefined;
}

export function loginOf(c: Row, view?: View): Login {
  const out: Login = {};
  for (const k of FIELDS) {
    const own = c.overrides?.[k];
    let v: unknown = set(own) ? own : folderGives(c.folder_id ?? null, k);
    if (k === "jump_host") v = dialled(v, c.id);
    if (k === "network_profile_id") v = networkOf(c, view);
    if (k === "port") v = Number(v ?? 22) || 22;
    if (set(v) && v !== "") out[k] = v;
  }
  // No user set anywhere: a connect takes the credential's.
  const user = !out.username && out.auth_ref ? credentials.byId(String(out.auth_ref))?.default_username : "";
  if (user) out.username = user;
  return out;
}

// The hosts of an inventory folder as one row: they take what it gives.
function hostsOf(folderId: string): Row | null {
  const f = tree.dynamicFolders[folderId] && tree.folderById(folderId);
  return f ? { id: `hosts:${folderId}`, name: `Hosts of ${f.name}`, overrides: {}, folder_id: folderId } : null;
}

const withOwnWay = (c: Row): Row => ({ ...c, overrides: { ...c.overrides, jump_host: { kind: "none" } as InheritableSettings["jump_host"] } });

/** What an ssh config sets on every host of the folder, so that the folder
 *  above has no say in it. */
export function setOnAll(folderId: string): Field[] {
  const hosts = (tree.dynamicEntries[folderId] ?? []).map((e) => (e.raw as any)?.ssh_config);
  const all = (has: (h: any) => unknown) => hosts.length > 0 && hosts.every((h) => h && has(h));
  const out: Field[] = [];
  // A jump host written out without a user signs in as the folder's.
  if (all((h) => h.user && (h.jumps ?? []).every((j: any) => j.alias || j.user))) out.push("username");
  if (all((h) => h.port)) out.push("port");
  if (all((h) => h.direct || h.jumps?.length)) out.push("jump_host");
  return out;
}

const isSsh = (c: Connection) => !c.catalog_id && (!c.protocol || c.protocol === "ssh");

function under(folderId: string): Row[] {
  return [hostsOf(folderId) ?? [], tree.connectionsIn(folderId).filter(isSsh), tree.childrenOf(folderId).flatMap((f) => under(f.id))].flat();
}

// How often an item was moved: undo is about the last move only.
const moves = new Map<string, number>();

/** Loads the hosts of inventory folders that were never opened, which a move
 *  asks about (setOnAll). Before anything else is read off the tree. */
export async function readHosts(folderIds: string[]) {
  const closed = folderIds.flatMap(under).flatMap((r) => (r.id.startsWith("hosts:") && !tree.dynamicEntries[r.id.slice(6)] ? [r.id.slice(6)] : []));
  await Promise.all(closed.map((id) => tree.loadDynamicEntries(id)));
}

/** Call before a move, with what is about to go. */
export function beforeMove(connIds: string[], folderIds: string[] = []): MovedFrom {
  const conns = connIds.flatMap((id) => tree.connectionById(id) ?? []);
  const folders = folderIds.flatMap((id) => tree.folderById(id) ?? []);
  const ssh: Row[] = [...conns.filter(isSsh), ...folders.flatMap((f) => under(f.id))];
  return {
    items: [
      ...folders.map((f): Item => ({ kind: "folder", id: f.id, parent: f.parent_id ?? null, sort: f.sort_order })),
      ...conns.map((c): Item => ({ kind: "connection", id: c.id, parent: c.folder_id ?? null, sort: c.sort_order })),
    ],
    logins: new Map(ssh.map((c) => [c.id, loginOf(c)])),
    ownWay: new Map(ssh.filter((c) => c.id.startsWith("hosts:")).map((c) => [c.id, loginOf(withOwnWay(c))])),
  };
}

/** The settings that are others after the move. */
export function changedLogin(was: Login, now: Login): Field[] {
  return FIELDS.filter((k) => JSON.stringify(was[k] ?? null) !== JSON.stringify(now[k] ?? null));
}

/** What a change of their own settings makes of the logins of connections, one
 *  text for each field that becomes another. They change together: one may be
 *  the jump host of another. */
export function loginsAfter(conns: Connection[], patch: InheritableSettings, clear: string[]): { c: Connection; changes: { what: string; was: string; now: string }[] }[] {
  const view: View = new Map(conns.map((c) => {
    const overrides: Record<string, unknown> = { ...c.overrides, ...patch };
    for (const k of clear) delete overrides[k];
    return [c.id, { ...c, overrides: overrides as InheritableSettings }];
  }));
  return conns.map((c) => {
    const was = loginOf(c), now = loginOf(view.get(c.id)!, view);
    return { c, changes: changedLogin(was, now).map((k) => ({ what: LABEL[k], was: said(k, was[k]), now: said(k, now[k]) })) };
  });
}

// A hop typed in by hand, with what else it sets: that may be all that changed.
function typed(h: Hop & { username?: string | null; port?: number | null; auth_ref?: string | null }): string {
  const cred = h.auth_ref ? ` (${credentials.byId(h.auth_ref)?.name ?? "another credential"})` : "";
  return `${h.username ? `${h.username}@` : ""}${h.hostname ?? "another one"}${h.port ? `:${h.port}` : ""}${cred}`;
}

function said(k: Field, v: unknown): string {
  if (!set(v)) return "none";
  if (k === "username" || k === "port") return String(v);
  if (k === "auth_ref") return credentials.byId(String(v))?.name ?? "another one";
  if (k === "network_profile_id") return networkProfiles.list.find((n) => n.id === v)?.name ?? "another one";
  return (v as Hop[]).map((h) => (h.connection_id ? tree.jumpRefLabel(h.connection_id) : typed(h))).join(" -> ");
}

const parentOf = (i: Item) => (i.kind === "folder" ? tree.folderById(i.id)?.parent_id : tree.connectionById(i.id)?.folder_id) ?? null;

// Dropping a server into another folder can change who it signs in as, at
// once and out of sight.
function tellChanged(from: MovedFrom) {
  const moved = from.items.map((i) => ({ ...i, to: parentOf(i), nth: 0 })).filter((i) => i.to !== i.parent);
  for (const m of moved) moves.set(m.id, (m.nth = (moves.get(m.id) ?? 0) + 1));
  const hit = [...from.logins].flatMap(([id, before]) => {
    const c = id.startsWith("hosts:") ? hostsOf(id.slice(6)) : tree.connectionById(id);
    if (!c) return [];
    const own = c.id.startsWith("hosts:") ? setOnAll(c.id.slice(6)) : [];
    const ownWay = own.includes("jump_host");
    const was = ownWay ? (from.ownWay.get(id) ?? before) : before, now = loginOf(ownWay ? withOwnWay(c) : c);
    const keys = changedLogin(was, now).filter((k) => !own.includes(k));
    return keys.length ? [{ c, was, now, keys }] : [];
  });
  if (!hit.length || !moved.length) return;
  const one = hit[0];
  const text = hit.length === 1
    ? `${one.c.name} now ${one.c.id.startsWith("hosts:") ? "get" : "has"} another ${one.keys.map((k) => `${LABEL[k]}: ${said(k, one.now[k])} (was ${said(k, one.was[k])})`).join(", ")}${one.c.id.startsWith("hosts:") ? ", unless they have their own" : ""}.`
    : `${hit.length} ${hit.some((h) => h.c.id.startsWith("hosts:")) ? "connections and inventory folders" : "connections"} now have another ${list([...new Set(hit.flatMap((h) => h.keys))])}.`;
  toast.info(`${text} Click to undo the move.`, 15000, () => void undoMove(moved));
}

async function undoMove(moved: (Item & { to: string | null; nth: number })[]) {
  const failed: string[] = [];
  for (const m of moved) {
    const row = m.kind === "folder" ? tree.folderById(m.id) : tree.connectionById(m.id);
    const name = row?.name ?? "a deleted one";
    // Moved on since, or its old folder is gone: left where it is.
    if (!row || moves.get(m.id) !== m.nth || parentOf(m) !== m.to || (m.parent && !tree.folderById(m.parent))) { failed.push(name); continue; }
    moves.set(m.id, m.nth + 1);
    try {
      if (m.kind === "folder") await api.foldersUpdate({ id: m.id, parentId: m.parent ?? undefined, clearParent: m.parent === null, sortOrder: m.sort });
      else await api.connectionsUpdate({ id: m.id, folderId: m.parent ?? undefined, clearFolder: m.parent === null, sortOrder: m.sort });
    } catch (e) { failed.push(`${name}: ${errMsg(e)}`); }
  }
  await tree.load();
  if (failed.length) toast.err(`Not moved back: ${failed.join("; ")}`, 8000);
  else toast.ok("Moved back");
}

/** Call after the tree was loaded with the connections in their new folder. */
export function afterMove(from: MovedFrom) {
  tellChanged(from);
  offerFolderSettings(from.items.filter((i) => i.kind === "connection" && i.parent !== parentOf(i)).map((i) => i.id));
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
