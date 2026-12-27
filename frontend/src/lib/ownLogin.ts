// How a connection signs in differently from what its folder says: the mark in
// the tree. Only where a folder says something - a connection with the only
// value there is would be marked for nothing.

export interface LoginValues {
  username?: string | null;
  auth_ref?: string | null;
  port?: number | null;
}

/** One line for each difference, "" of them = no mark. own_password: the
 *  connection has a password of its own, which goes before the credential. */
export function ownLogin(own: LoginValues, folder: LoginValues, own_password: boolean, credential: (id: string) => string): string[] {
  const out: string[] = [];
  if (own.username && folder.username && own.username !== folder.username) out.push(`User ${own.username}, the folder says ${folder.username}`);
  if (own_password && folder.auth_ref) out.push(`A password of its own, the folder says ${credential(folder.auth_ref)}`);
  else if (own.auth_ref === "" && folder.auth_ref) out.push(`No credential, the folder says ${credential(folder.auth_ref)}`); // set to None
  else if (own.auth_ref && folder.auth_ref && own.auth_ref !== folder.auth_ref) out.push(`Signs in with ${credential(own.auth_ref)}, the folder says ${credential(folder.auth_ref)}`);
  if (own.port && folder.port && own.port !== folder.port) out.push(`Port ${own.port}, the folder says ${folder.port}`);
  return out;
}
