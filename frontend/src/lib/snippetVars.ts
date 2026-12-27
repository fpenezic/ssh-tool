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
