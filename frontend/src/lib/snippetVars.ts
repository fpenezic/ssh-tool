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

/** The placeholders to ask for before a command is run as it is: all but the
 *  shell's own, which are those the command sets itself (`for i in ...; do echo
 *  ${i}`) and forms that are no name (`${f%.log}`, `${1}`). In doubt it asks. */
export function valuesToAsk(body: string): SnipVar[] {
  // What a placeholder says is no command, so it is out of the way here.
  const bare = body.replace(/\$\{([^}]*)\}/g, (_, t: string) => `\0${t.split(":", 1)[0]}\0`);
  const at = "(?:^|[;&|(\\n{]|\\b(?:do|then|else|while|until|export|local|declare|readonly)\\s)\\s*";
  return snippetVars(body).filter(({ name }) => {
    if (/[%#[\]!/^,@*?$]|^\d+$/.test(name)) return false;
    if (!/^[A-Za-z_]\w*$/.test(name)) return true; // the shell could not set it
    return ![
      `${at}for\\s+${name}\\b`,
      `${at}${name}=(?!["']?\\0${name}\\0)`, // not app=${app}
      `${at}(?:\\w+=\\S*\\s+)?read\\s(?:[^;|&\\n\\0]*\\s)?${name}(?![\\w=\\0])`,
    ].some((re) => new RegExp(re).test(bare));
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
