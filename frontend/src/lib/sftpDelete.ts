export interface Doomed { path: string; isDir: boolean }

const base = (p: string) => p.replace(/\/+$/, "").split("/").pop() || p;

/** What is deleted, and where: a question that only counts is answered without a
 *  look. */
export function deleteQuestion(items: Doomed[], server?: string): { title: string; message: string } {
  const on = server ? ` on ${server}` : "";
  if (items.length === 1) {
    const [x] = items;
    const what = x.isDir ? "folder" : "file";
    return {
      title: `Delete ${what}${on}?`,
      message: `${x.path}\n\n${x.isDir ? "Only an empty folder can be deleted. " : ""}This cannot be undone.`,
    };
  }
  const dirs = items.filter((x) => x.isDir).length;
  const count = (n: number, w: string) => `${n} ${w}${n === 1 ? "" : "s"}`;
  const kinds = [dirs && count(dirs, "folder"), items.length - dirs && count(items.length - dirs, "file")].filter(Boolean).join(" and ");
  const names = items.slice(0, 8).map((x) => base(x.path) + (x.isDir ? "/" : ""));
  const more = items.length > names.length ? `\n... and ${items.length - names.length} more` : "";
  return {
    title: `Delete ${kinds}${on}?`,
    message: `${names.join("\n")}${more}\n\n${dirs ? "Only empty folders can be deleted. " : ""}This cannot be undone.`,
  };
}
