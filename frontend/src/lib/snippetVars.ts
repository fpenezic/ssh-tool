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
 *  ${name:default}, wherever one is. The shell's own forms (${N:-5}, ${f%.log},
 *  ${1}) are left to it. Whether ${i} is a loop's cannot be told
 *  without reading the script as a shell does, so an empty field asks. */
export function valuesToAsk(body: string): SnipVar[] {
  const out = new Map<string, SnipVar>();
  for (const [all] of body.matchAll(/\$\{[^}]*\}/g)) {
    const [v] = snippetVars(all);
    if (!v || out.has(v.name)) continue;
    if (/[%#[\]!/^,@*?$+=]|^\d+$/.test(v.name) || /^[-=?+]|^\s+-\d+$/.test(v.def)) continue;
    // ${h:0:7} is a part of h, ${ports:8080:80} a default: cannot be told, so
    // nothing is filled in for it.
    out.set(v.name, /^\s*-?\d+:-?\d+$/.test(v.def) ? { ...v, def: "" } : v);
  }
  return [...out.values()];
}

/** body with the values put in. Only the placeholders valuesToAsk gives a field
 *  to: a shell form of the same name, and one that values does not name, stay. */
export function fillSnippet(body: string, values: Record<string, string>): string {
  return body.replace(/\$\{[^}]*\}/g, (all) => {
    const [v] = valuesToAsk(all);
    return v && Object.hasOwn(values, v.name) ? values[v.name] : all;
  });
}
