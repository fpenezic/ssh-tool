// Copying from one server's file browser to another's: the question before
// anything is replaced, and what a drag between two browsers carries.

import { api, type SftpEntry } from "./api";
import { showConfirm } from "./confirmModal.svelte.ts";

/** What is being dragged out of a file browser in this window. The browser
 *  hides a drag's data until the drop, so the target reads it here. */
export const sftpDrag: { cur: { id: string; sessionId: string; dir: string; items: SftpEntry[] } | null } = { cur: null };
export const SFTP_DRAG_TYPE = "application/x-ssh-tool-sftp";

export interface CopyClash {
  files: string[]; // replaced
  folders: string[]; // merged into
  links: string[]; // a link on either side: where it leads only the server knows
  blocked: string[]; // a file where a folder is, or the other way round
}

/** What the items meet in the target directory. */
export function copyClash(items: Pick<SftpEntry, "name" | "is_dir" | "is_link">[], there: SftpEntry[]): CopyClash {
  const out: CopyClash = { files: [], folders: [], links: [], blocked: [] };
  const have = new Map(there.map((e) => [e.name, e]));
  for (const it of items) {
    const t = have.get(it.name);
    if (!t) continue;
    if (it.is_link || t.is_link) out.links.push(it.name);
    else if (it.is_dir === t.is_dir) (it.is_dir ? out.folders : out.files).push(it.name);
    else out.blocked.push(it.name);
  }
  return out;
}

const listed = (names: string[]) => names.slice(0, 10).join("\n") + (names.length > 10 ? `\nand ${names.length - 10} more` : "");

/** The question before a copy replaces something; "" when nothing is met. */
export function clashQuestion(c: CopyClash): string {
  const parts: string[] = [];
  if (c.files.length) parts.push(`${c.files.length === 1 ? "This file is" : "These files are"} there already and will be replaced:\n\n${listed(c.files)}`);
  if (c.folders.length) parts.push(`${c.folders.length === 1 ? "This folder is" : "These folders are"} there already. Files with the same name in ${c.folders.length === 1 ? "it" : "them"} will be replaced, the others stay:\n\n${listed(c.folders)}`);
  if (c.links.length) parts.push(`${c.links.length === 1 ? "This name is" : "These names are"} there already, with a link on one side or both. A link to a folder is followed: files with the same name in the folder it leads to will be replaced. Anything else is replaced itself:\n\n${listed(c.links)}`);
  return parts.join("\n\n");
}

/** The listing, plus what a server that ignores case (macOS, Windows) has under
 *  an item's name in other letters: only the server can tell. */
async function underOtherCase(items: Pick<SftpEntry, "name">[], to: string, dir: string, there: SftpEntry[]): Promise<SftpEntry[]> {
  const exact = new Set(there.map((e) => e.name));
  const folded = new Map(there.map((e) => [e.name.toLowerCase(), e]));
  const more = items.flatMap(({ name }) => {
    const t = exact.has(name) ? undefined : folded.get(name.toLowerCase());
    return t ? [{ ...t, name }] : [];
  });
  if (!more.length) return there;
  // One directory, one rule: the first name answers for all.
  const same = await api.sftpStat(to, `${dir.replace(/\/$/, "")}/${more[0].name}`).then(() => true, () => false);
  if (!same) return there;
  const seen = new Map<string, string>();
  for (const { name } of items) {
    const other = seen.get(name.toLowerCase());
    if (other) throw new Error(`Nothing was copied. The server takes ${other} and ${name} for one name.`);
    seen.set(name.toLowerCase(), name);
  }
  return [...there, ...more];
}

/** Starts the copy and returns its transfer id; null when the user said no.
 *  Throws when it cannot start. toFolder: where that server is in the tree. */
export async function startCopy(from: string, items: SftpEntry[], to: string, toDir: string, toName: string, toFolder = ""): Promise<string | null> {
  const there = await api.sftpList(to, toDir);
  const c = copyClash(items, await underOtherCase(items, to, there.path, there.entries ?? []));
  if (c.blocked.length) {
    throw new Error(`Nothing was copied. In ${there.path} a file and a folder share a name: ${c.blocked.join(", ")}`);
  }
  const message = clashQuestion(c);
  if (message && !(await showConfirm({
    title: `Replace on ${toName}?`,
    message: `${toFolder ? `${toFolder} / ${toName}\n` : ""}${there.path}\n\n${message}`,
    okLabel: "Copy and replace",
    danger: true,
    focusCancel: true,
  }))) return null;
  return api.sftpStartCopy(from, items.map((i) => i.path), to, there.path, [...c.files, ...c.folders, ...c.links]);
}

/** "nginx.conf", "logs/" or "5 items". */
export function itemsLabel(items: Pick<SftpEntry, "name" | "is_dir">[]): string {
  return items.length === 1 ? items[0].name + (items[0].is_dir ? "/" : "") : `${items.length} items`;
}
