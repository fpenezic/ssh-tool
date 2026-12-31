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

type Field = SnipVar & { unsure: boolean };

/** What one ${...} is: null = the shell's own form (${N:-5}, ${f%.log}, ${1}).
 *  unsure = ${h:0:7}, a part of h or a default such as 8080:80. */
function fieldOf(placeholder: string): Field | null {
  const [v] = snippetVars(placeholder);
  if (!v || /[%#[\]!/^,@*?$+=]|^\d+$/.test(v.name) || /^[-=?+]|^\s+-\d+$/.test(v.def)) return null;
  const unsure = /^\s*-?\d+:-?\d+$/.test(v.def);
  return { name: v.name, def: unsure ? "" : v.def, unsure };
}

function fields(body: string): Map<string, Field> {
  const out = new Map<string, Field>();
  for (const [all] of body.matchAll(/\$\{[^}]*\}/g)) {
    const f = fieldOf(all);
    // One that is surely a placeholder speaks for the name.
    if (f && (!out.has(f.name) || (out.get(f.name)!.unsure && !f.unsure))) out.set(f.name, f);
  }
  return out;
}

/** The placeholders that get a field before a command is run: ${name} and
 *  ${name:default}, wherever one is. Whether ${i} is a loop's cannot be told
 *  without reading the script as a shell does, so an empty field asks. */
export function valuesToAsk(body: string): SnipVar[] {
  return [...fields(body).values()].map(({ name, def }) => ({ name, def }));
}

/** body with the values put in. A shell form of the same name, and a
 *  placeholder that values does not name, stay. ${h:0:7} is filled only when
 *  h has no other placeholder: next to ${h} it is a part of it. */
export function fillSnippet(body: string, values: Record<string, string>): string {
  const known = fields(body);
  return body.replace(/\$\{[^}]*\}/g, (all) => {
    const f = fieldOf(all);
    if (!f || !Object.hasOwn(values, f.name) || (f.unsure && !known.get(f.name)!.unsure)) return all;
    return values[f.name];
  });
}
