export type SnipVar = { name: string; def: string };

/** The ${name} / ${name:default} placeholders of a snippet, each name once. */
export function snippetVars(body: string): SnipVar[] {
  const out: SnipVar[] = [];
  const seen = new Set<string>();
  const re = /\$\{([^}]*)\}/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(body)) !== null) {
    const token = m[1];
    const colon = token.indexOf(":");
    const name = colon >= 0 ? token.slice(0, colon) : token;
    const def = colon >= 0 ? token.slice(colon + 1) : "";
    if (!name || seen.has(name)) continue;
    seen.add(name);
    out.push({ name, def });
  }
  return out;
}

/** The placeholders that get a field before a command is run: ${name} and
 *  ${name:default}. The shell's own forms (${N:-5}, ${f%.log}, ${1}) are left to
 *  it. Whether ${i} is a loop's cannot be told here without reading the script as
 *  a shell does, so a field left empty means that (LeftToShell). */
export function valuesToAsk(body: string): SnipVar[] {
  return snippetVars(body).filter(({ name, def }) => !/[%#[\]!/^,@*?$+=]|^\d+$/.test(name) && !/^[-=?+]/.test(def));
}

// Kept instead of the command, which may have a password in it.
function digest(s: string): string {
  let a = 0xdeadbeef, b = 0x41c6ce57;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    a = Math.imul(a ^ c, 2654435761);
    b = Math.imul(b ^ c, 1597334677);
  }
  return (a >>> 0).toString(36) + (b >>> 0).toString(36);
}

const KEY = "run_left_to_shell";
const KEPT = 200;

/** Which placeholders of which commands the user has left to the shell: asked
 *  once for each command. */
export class LeftToShell {
  private known: string[] = [];
  constructor(private store: Pick<Storage, "getItem" | "setItem"> | null = typeof localStorage === "undefined" ? null : localStorage) {
    try {
      const v = JSON.parse(this.store?.getItem(KEY) ?? "[]");
      if (Array.isArray(v)) this.known = v.filter((x) => typeof x === "string");
    } catch { /* asked again */ }
  }
  has(body: string, name: string): boolean {
    return this.known.includes(`${name}\n${digest(body)}`);
  }
  add(body: string, names: string[]) {
    const now = names.map((n) => `${n}\n${digest(body)}`);
    this.known = [...this.known.filter((x) => !now.includes(x)), ...now].slice(-KEPT);
    try { this.store?.setItem(KEY, JSON.stringify(this.known)); } catch { /* asked again */ }
  }
}

/** body with the values put in, as the backend does it (snippet_vars.go). A
 *  placeholder that values does not name stays as it is, default included: in a
 *  command typed by hand it is the shell's. */
export function fillSnippet(body: string, values: Record<string, string>): string {
  return body.replace(/\$\{([^}]*)\}/g, (all, token: string) => {
    const name = token.split(":", 1)[0];
    return Object.hasOwn(values, name) ? values[name] : all;
  });
}
