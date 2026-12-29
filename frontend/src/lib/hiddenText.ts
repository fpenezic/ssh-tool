// Text that comes from an LLM or a server, for a question the user answers by
// reading it: characters that show nothing or turn the reading direction around
// are written out, so that what is read is what is there.
const HIDDEN =
  // An emoji's variation selector stays: it only chooses the drawing.
  /(?<!\p{Extended_Pictographic})\uFE0F(?!\u20E3)|(?!\uFE0F)[\p{Cf}\p{Default_Ignorable_Code_Point}\p{Zl}\p{Zp}\u2800]|[\u0000-\u0008\u000B-\u001F\u007F-\u009F]|(?! )\p{Zs}/gu;

export function showHidden(s: string): string {
  return s.replace(HIDDEN, (c) => `[U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}]`);
}

/** The same for every text in a value from the backend. */
export function showHiddenIn<T>(v: T): T {
  if (typeof v === "string") return showHidden(v) as T;
  if (Array.isArray(v)) return v.map(showHiddenIn) as T;
  if (v && typeof v === "object") return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, showHiddenIn(x)])) as T;
  return v;
}
