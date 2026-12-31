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

/** The placeholders to ask for before a command is run as it is: plain names that
 *  the command does not set itself. `for i in ...; do echo ${i}` and `${f%.log}`
 *  are the shell's. */
export function valuesToAsk(body: string): SnipVar[] {
  return snippetVars(body).filter(({ name }) => {
    if (!/^[A-Za-z_][\w.-]*$/.test(name)) return false;
    const n = name.replace(/[.-]/g, "\\$&");
    return !new RegExp(`\\bfor\\s+${n}\\b|(^|[\\s;&|(])${n}=|\\bread\\s[^;|&\\n]*\\b${n}\\b`).test(body);
  });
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
