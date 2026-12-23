// A connection moved into a folder keeps its own login and route, which win over
// the folder's: right, but easy to miss. After a move this says so and offers
// to drop them for the folder's.

import { api, type Connection, type InheritableSettings } from "./api";
import { showConfirm } from "./confirmModal.svelte.ts";
import { errMsg } from "./connectErrors";
import { tree } from "./stores.svelte";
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

/** Call after the tree was loaded with the connections in their new folder. */
export function offerFolderSettings(ids: string[]) {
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
