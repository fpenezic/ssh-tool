// The Become ("Switch user") form fields, shared by the folder and
// connection editors and by a session row under a connection.

import type { InheritableSettings } from "./api";

export interface BecomeForm {
  becomeUser: string;
  becomeMethod: string;
  becomeAuthRef: string;
}

// Inheritable settings leave an unset field out; a session row sends null.
type BecomeKeys = "become_user" | "become_method" | "become_auth_ref";
type BecomeStored = { [K in BecomeKeys]?: InheritableSettings[K] | null };

// The password list: "" inherits, BECOME_OWN is an explicit "" (the
// connection's own password for sudo, typed by hand for su), even under a
// folder that names a credential.
export const BECOME_OWN = "__own__";

// The Method list also carries "off", which saves an empty user to stop one
// inherited from above.
export function encodeBecomeMethod(s: BecomeStored | undefined | null): string {
  return s?.become_user === "" ? "off" : (s?.become_method ?? "");
}

export function encodeBecomeAuth(s: BecomeStored | undefined | null): string {
  return s?.become_auth_ref === "" ? BECOME_OWN : (s?.become_auth_ref ?? "");
}

export function saveBecome(out: Pick<InheritableSettings, BecomeKeys>, f: BecomeForm) {
  const off = f.becomeMethod === "off";
  out.become_user = off ? "" : (f.becomeUser.trim() || undefined);
  out.become_method = off ? undefined : (f.becomeMethod || undefined);
  out.become_auth_ref = off ? undefined : f.becomeAuthRef === BECOME_OWN ? "" : (f.becomeAuthRef || undefined);
}

export interface BecomeInherited {
  user?: string;
  method?: string;
  auth?: string;
  /** Who the user value comes from. */
  from?: string;
}

/** What the layers above pass down, field by field: the nearest value, an
 *  explicit "" included (a folder that turned Become off). Nearest first. */
export function becomeInheritedFrom(layers: { name: string; settings?: BecomeStored | null }[]): BecomeInherited {
  const out: BecomeInherited = {};
  for (const l of layers) {
    const s = l.settings ?? {};
    // Go sends an unset field as absent, but a null must not count either.
    if (out.user === undefined && s.become_user != null) { out.user = s.become_user; out.from = l.name; }
    if (out.method === undefined && s.become_method != null) out.method = s.become_method;
    if (out.auth === undefined && s.become_auth_ref != null) out.auth = s.become_auth_ref;
  }
  return out;
}
