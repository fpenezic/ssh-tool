// The servers saved with a command (snippet), without the stores: what a
// selection is stored as, and what a stored one is now.

import type { SnippetTarget } from "./api";

export interface TargetLookup {
  /** Name of a saved connection, null when it is gone. */
  connection(id: string): string | null;
  folder(id: string): string | null;
  /** The loaded entries of an inventory folder. */
  entries(folderId: string): { id: string; external_id: string; name: string }[];
  /** Every server under a folder, subfolders included. */
  folderHosts(folderId: string): string[];
}

/** Run command ids ("<connection>" or "dyn:<entry>") as they are stored. An
 *  inventory entry gets a new id with every refresh, so it is kept by folder
 *  and external id. entry gives the folder of an entry, null for one that is
 *  not loaded. */
export function targetsOf(
  ids: string[],
  name: (id: string) => string,
  entry: (entryId: string) => { folderId: string; external_id: string } | null,
): SnippetTarget[] {
  const out: SnippetTarget[] = [];
  for (const id of new Set(ids)) {
    if (!id.startsWith("dyn:")) {
      out.push({ connection_id: id, name: name(id) });
      continue;
    }
    const e = entry(id.slice(4));
    if (e) out.push({ folder_id: e.folderId, external_id: e.external_id, name: name(id) });
  }
  return out;
}

/** The servers of a saved command as they are now, each once, and the names
 *  of those that are gone. */
export function resolveTargets(items: SnippetTarget[], look: TargetLookup): { ids: string[]; missing: string[] } {
  const ids = new Set<string>();
  const missing: string[] = [];
  for (const t of items) {
    if (t.connection_id) {
      if (look.connection(t.connection_id) !== null) ids.add(t.connection_id);
      else missing.push(t.name);
    } else if (t.folder_id && t.external_id) {
      const e = look.entries(t.folder_id).find((x) => x.external_id === t.external_id);
      if (e) ids.add("dyn:" + e.id);
      else missing.push(t.name);
    } else if (t.folder_id) {
      if (look.folder(t.folder_id) !== null) for (const id of look.folderHosts(t.folder_id)) ids.add(id);
      else missing.push(`folder ${t.name}`);
    }
  }
  return { ids: [...ids], missing };
}

/** "web1", "all in Shop", "web1, web2 and 5 more". folder gives the current
 *  name, null when it is gone. */
export function targetsText(items: SnippetTarget[], folder: (id: string) => string | null = () => null): string {
  const names = items.map((t) => (t.folder_id && !t.external_id ? `all in ${folder(t.folder_id) ?? t.name}` : t.name));
  return names.length <= 3 ? names.join(", ") : `${names.slice(0, 2).join(", ")} and ${names.length - 2} more`;
}
