// Which connections, inventory hosts and open sessions sign in with a
// credential, on the host itself or on a jump host before it.
import { tree, sessions, type SessionTab } from "./stores.svelte";

/** Its SSH login is this credential and nothing else: a check there says
 *  something about it. */
export function signsInWith(connId: string, credId: string): boolean {
  const c = tree.connectionById(connId);
  if (!c || (c.protocol || "ssh") !== "ssh" || c.password_vault_key) return false;
  return (c.overrides?.auth_ref ?? tree.inheritedFieldForConnection(connId, "auth_ref").value) === credId;
}

export function connectionsWith(credId: string) {
  return tree.connections.filter((c) => signsInWith(c.id, credId));
}

/** What the credential of an inventory folder's hosts is. */
export function folderCredential(folderId: string): string | undefined {
  return (tree.folderById(folderId)?.settings?.auth_ref ?? tree.inheritedFieldForFolder(folderId, "auth_ref").value) as string | undefined;
}

/** The ids a session's way goes through, its own first. */
function onTheWay(id: string): string[] {
  if (id.startsWith("dyn:")) return [id];
  return [id, ...tree.resolveJumpChainForConnection(id)];
}

/** Open sessions that signed in with it, before now. */
export function sessionsWith(credId: string): SessionTab[] {
  return sessions.tabs.filter((t) => t.status === "connected" && !!t.connectionId && onTheWay(t.connectionId).some((id) => {
    if (!id.startsWith("dyn:")) return signsInWith(id, credId);
    const entry = id.slice(4);
    const folder = Object.entries(tree.dynamicEntries).find(([, l]) => l.some((e) => e.id === entry))?.[0];
    return !!folder && folderCredential(folder) === credId;
  }));
}

/** Key files that the ssh configs name for hosts that use this credential
 *  here: ssh in a terminal still reads those. */
export function keyFilesBeside(credId: string): string[] {
  const out = new Set<string>();
  for (const [folderId, d] of Object.entries(tree.dynamicFolders)) {
    if (d.provider !== "ssh_config" || folderCredential(folderId) !== credId) continue;
    for (const e of tree.dynamicEntries[folderId] ?? []) for (const f of (e.raw as any)?.ssh_config?.identity_files ?? []) out.add(f);
  }
  return [...out];
}
