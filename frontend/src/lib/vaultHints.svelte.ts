// Team external-secret servers a catalog names (vault_servers, catalog
// protocol revision 30): a hint for setting a backend up. The app never
// contacts such a server on its own; "Add this server" only fills the
// add form, and the user signs in with their own account.
import { catalogs } from "./catalog.svelte";

export interface VaultHint {
  url: string;
  catalog: string; // the catalog that names it
}

const norm = (u: string) => u.trim().replace(/\/+$/, "").toLowerCase();

// vaultHints lists the backend's servers named by attached catalogs that
// are not among `registered` (server URLs already set up), one per URL.
export function vaultHints(backend: string, registered: string[]): VaultHint[] {
  const have = new Set(registered.map(norm));
  const out: VaultHint[] = [];
  for (const c of catalogs.list) {
    const url = c.vault_servers?.[backend.toLowerCase()];
    if (!url || have.has(norm(url))) continue;
    have.add(norm(url));
    out.push({ url, catalog: c.name });
  }
  return out;
}

// A server picked from a hint, for BitwardenSettings to open its add form
// with. Consumed (cleared) by the form.
export const bitwardenPrefill = $state<{ url: string; name: string }>({ url: "", name: "" });
