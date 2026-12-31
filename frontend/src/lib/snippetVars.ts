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

/** The placeholder one ${...} is, or null for the shell's own form (${N:-5},
 *  ${f%.log}, ${1}). */
function placeholder(text: string): SnipVar | null {
  const [v] = snippetVars(text);
  if (!v || /[%#[\]!/^,@*?$+=]|^\d+$/.test(v.name) || /^[-=?+]|^\s+-\d+$/.test(v.def)) return null;
  return v;
}

/** The placeholders that get a field before a command is run: ${name} and
 *  ${name:default}, wherever one is. Whether ${i} is a loop's, or ${h:0:7} a
 *  part of h and not a default like 8080:80, cannot be told without reading
 *  the script as a shell does. So a name with an N:N has no default at all,
 *  and an empty field asks. */
export function valuesToAsk(body: string): SnipVar[] {
  const out = new Map<string, SnipVar>();
  const unsure = new Set<string>();
  for (const [all] of body.matchAll(/\$\{[^}]*\}/g)) {
    const v = placeholder(all);
    if (!v) continue;
    if (/^\s*-?\d+:-?\d+$/.test(v.def)) unsure.add(v.name);
    if (!out.has(v.name)) out.set(v.name, v);
  }
  return [...out.values()].map((v) => (unsure.has(v.name) ? { ...v, def: "" } : v));
}

/** Whether a value goes by a name that says it is a secret. */
export const secretName = (name: string) =>
  /pass|pwd|(pw|pin|otp|(git|hub|gh|lab)pat)([^a-z]|$)|(pin|otp)code|jwt|bearer|secret|token|key|cred|auth|psk|(^|[^a-z])(pw|pin|otp|pat)([^a-z]|$)/i.test(name.replace(/([a-z0-9])([A-Z])|([A-Z])([A-Z][a-z])/g, "$1$3_$2$4"));

/** body with the values put in: every placeholder of a name, or none of them.
 *  The shell's own forms, and a name that values does not have, stay. */
export function fillSnippet(body: string, values: Record<string, string>): string {
  return body.replace(/\$\{[^}]*\}/g, (all) => {
    const v = placeholder(all);
    return v && Object.hasOwn(values, v.name) ? values[v.name] : all;
  });
}
