// "Alder key (from Alder) was refused for user root (set on web3)": what was
// tried before a password prompt, and where the two values come from.
import { tree } from "./stores.svelte";

interface PromptData {
  user?: string;
  connection_id?: string;
  refused_key?: string;
  refused_key_id?: string;
  refused_password?: boolean;
}

function origin(connId: string | undefined, field: "auth_ref" | "username", value: string | undefined): string {
  const c = connId ? tree.connectionById(connId) : null;
  if (!c || !value) return "";
  const own = c.overrides?.[field];
  // "" is a choice for a credential (none), and no user name.
  if (own !== undefined && own !== null && (own !== "" || field === "auth_ref")) return own === value ? ` (set on ${c.name})` : "";
  const inh = tree.inheritedFieldForConnection(c.id, field);
  // Another value than the tree gives: a login chosen for this connect only.
  return inh.from && inh.value === value ? ` (from ${inh.from.name})` : "";
}

export function refusedText(d: PromptData): string {
  const what: string[] = [];
  if (d.refused_key) what.push(`${d.refused_key}${origin(d.connection_id, "auth_ref", d.refused_key_id)}`);
  if (d.refused_password) what.push("the saved password");
  if (!what.length) return "";
  const text = `${what.join(" and ")} ${what.length > 1 ? "were" : "was"} refused${d.user ? ` for user ${d.user}${origin(d.connection_id, "username", d.user)}` : ""}.`;
  return text[0].toUpperCase() + text.slice(1);
}
