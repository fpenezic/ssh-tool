// What "Inherit" of "Use in the local shell" amounts to: the nearest folder
// that says, else on, except where the nearer word is Sensitive. The same rule
// as resolver.ShellSSH in the backend, which has the last word.
import type { Folder, InheritableSettings } from "./api";

type Layer = Pick<InheritableSettings, "shell_ssh" | "sensitive">;

/** own is the record's own Sensitive as the editor shows it (undefined = not
 *  set); folders start with the nearest. */
export function shellReachInherited(own: boolean | undefined, folders: Pick<Folder, "name" | "settings">[]): { value: boolean; from?: string } {
  if (own === true) return { value: false, from: "Sensitive" };
  let settled = own === false;
  for (const f of folders) {
    const s: Layer = f.settings ?? {};
    if (s.shell_ssh != null) return { value: s.shell_ssh, from: f.name };
    if (!settled && s.sensitive != null) {
      if (s.sensitive) return { value: false, from: `${f.name}, which is Sensitive` };
      settled = true;
    }
  }
  return { value: true };
}

/** The name as it is typed after ssh, for telling whether two are one there
 *  (slug in internal/shellssh/names.go): letters, digits, dots and
 *  underscores stay, the rest is one dash. */
export function shellNameOf(name: string): string {
  return name.replace(/[^\p{L}\p{Nd}._]+/gu, "-").replace(/^[-.]+|[-.]+$/g, "").toLowerCase();
}
