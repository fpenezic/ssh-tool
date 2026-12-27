// Which connections and inventory folders sign in with a credential. Open
// sessions are asked of the backend (credentialSessions): settings may have
// changed since, or a login was chosen for one connect.
import { api, type NewHostKey } from "./api";
import { checkSummary } from "./connectionCheck.svelte";
import { errMsg, explain } from "./connectErrors";
import { tree } from "./stores.svelte";

/** Its SSH login is this credential and nothing else: a check there says
 *  something about it. */
export function signsInWith(connId: string, credId: string): boolean {
  const c = tree.connectionById(connId);
  if (!c || (c.protocol || "ssh") !== "ssh" || c.password_vault_key) return false;
  return (c.overrides?.auth_ref ?? tree.inheritedFieldForConnection(connId, "auth_ref").value) === credId;
}

export function connectionsWith(credId: string) {
  return tree.everyConnection().filter((c) => signsInWith(c.id, credId));
}

/** What the credential of an inventory folder's hosts is. */
export function folderCredential(folderId: string): string | undefined {
  return (tree.folderById(folderId)?.settings?.auth_ref ?? tree.inheritedFieldForFolder(folderId, "auth_ref").value) as string | undefined;
}

/** Key files that the ssh configs name for hosts that use this credential
 *  here: ssh in a terminal still reads those. */
export async function keyFilesBeside(credId: string): Promise<string[]> {
  const out = new Set<string>();
  for (const [folderId, d] of Object.entries(tree.dynamicFolders)) {
    if (d.provider !== "ssh_config" || folderCredential(folderId) !== credId) continue;
    if (!tree.dynamicEntries[folderId]) await tree.loadDynamicEntries(folderId);
    for (const e of tree.dynamicEntries[folderId] ?? []) for (const f of (e.raw as any)?.ssh_config?.identity_files ?? []) out.add(f);
  }
  return [...out];
}

export interface LoginResult { id: string; name: string; tone: "ok" | "warn" | "err"; text: string; why?: string; /** only its screen's port was tried */ untried?: boolean; /** ended at this host key, before any login */ newKey?: NewHostKey }
/** Signs in on one connection with what is saved, without opening a shell. run
 *  is the id a cancel goes by. */
export async function checkLogin(c: { id: string; name: string }, run: string): Promise<LoginResult> {
  try {
    const { steps, new_key } = await api.connectionCheckOfMany(c.id, run);
    if (new_key) return { ...c, tone: "warn", text: `Not signed in yet: the host key of ${new_key.hostname} is new.`, newKey: new_key };
    const s = checkSummary(steps);
    const failed = steps.find((x) => x.state === "failed")?.error;
    const why = failed ? explain(failed) : null;
    return { ...c, untried: steps.at(-1)?.state === "open", tone: s?.tone ?? "warn", text: (s?.text ?? "No answer to go by.") + (why ? ` ${why.summary}.` : ""), why: why?.hint };
  } catch (e) {
    return { ...c, tone: "err", text: errMsg(e) };
  }
}
/** The results with r in: in the place of the one before, else at the end. */
export function withResult(all: LoginResult[], r: LoginResult): LoginResult[] {
  return all.some((x) => x.id === r.id) ? all.map((x) => (x.id === r.id ? r : x)) : [...all, r];
}
/** The last "Check all logins" of each credential, kept until the next one or
 *  a new secret: the page is left and opened again while one works through it. */
export const lastChecks = new Map<string, { at: string; total: number; results: LoginResult[] }>();
