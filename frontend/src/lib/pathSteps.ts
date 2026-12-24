// The steps table under a connection's Path: one row per step (network,
// each jump hop, the target) with the address it dials, what it signs in
// with and where each value comes from. Display only; mirrors what the
// backend resolver does at connect (resolver.ResolveWith for a bastion,
// the hop's own fields for a hand-typed hop) so "why does this not
// connect" can be answered without opening every hop's editor.

import type { InheritableSettings, JumpHostSpec } from "./api";
import { becomeInheritedFrom } from "./becomeForm";
import { isEmptyHop } from "./jumpChain";
import { parseMarker } from "./catalogMarks";

export type StepTone = "" | "warn" | "muted";

export interface StepValue {
  text: string;
  /** Where the value comes from: "on this connection", "from Prod", ... */
  from: string;
  tone: StepTone;
  /** A catalog placeholder: the value offers binding it. */
  marker?: string;
}

export interface PathStep {
  kind: "network" | "jump" | "target";
  name: string;
  address?: StepValue;
  signIn?: StepValue;
  /** Target only: TOTP and Become user. */
  extra: { label: string; value: StepValue }[];
  /** A short remark under the name (a bastion reached through its own chain). */
  note?: string;
  /** A catalog placeholder: the row offers binding it. */
  marker?: string;
}

/** A folder layer, nearest first. */
export interface Layer {
  name: string;
  settings?: InheritableSettings | null;
}

export interface PathEnv {
  // Whether a saved connection has a stored password of its own.
  hasPassword?: (id: string) => boolean;
  connection(id: string): { name: string; hostname: string; folder_id: string | null; overrides?: InheritableSettings | null } | null;
  /** Folder layers from folderId upwards, nearest first. */
  layers(folderId: string | null): Layer[];
  /** An inventory host a "dyn:" reference points at, when loaded, with
   *  the username / credential remembered for it ("" = none). */
  dynEntry(ref: string): { name: string; hostname: string; pref?: { username: string; credential_id: string } | null } | null;
  refLabel(ref: string): string;
  /** The saved connection an inventory host stands for now (pinned into
   *  it, or linked to it), or null: a hop naming the host is that
   *  connection (resolver.DynamicLinkedConn). */
  linkedConn?(ref: string): string | null;
  credential(id: string): { name: string; kind?: string; default_username: string | null } | null;
  /** Label of a catalog placeholder marker ("deploy key (not bound)"). */
  markerLabel(ref: string): string | null;
}

export interface TargetInput {
  name: string;
  hostname: string;
  folderId: string | null;
  /** The connection's own values, as they would be saved (undefined = inherit). */
  own: Pick<InheritableSettings, "username" | "port" | "auth_ref" | "otp_ref" | "become_user" | "become_method" | "become_auth_ref">;
  /** A password is stored on the connection itself. */
  hasPassword?: boolean;
  /** Ids a chain may name this connection by: a chain stops at its own
   *  owner (resolver.expandChain). */
  selfIds?: string[];
}

export interface NetworkInput {
  name: string;
  detail: string;
  /** "" when set on the connection itself. */
  from: string;
  tone: StepTone;
  marker?: string;
}

type Key = "username" | "port" | "auth_ref" | "otp_ref";

// The nearest value of key: own first, then the folders, as the resolver
// merges them (firstNonNil). For auth_ref / otp_ref an explicit "" is a
// value ("none", it stops inheritance), at any level; for the others ""
// is unset.
function pick(own: InheritableSettings | null | undefined, ownFrom: string, layers: Layer[], key: Key): { value: any; from: string } | undefined {
  const counts = (v: unknown) => v !== undefined && v !== null && (v !== "" || key === "auth_ref" || key === "otp_ref");
  const o = own?.[key];
  if (counts(o)) return { value: o, from: ownFrom };
  for (const l of layers) {
    const v = l.settings?.[key];
    if (counts(v)) return { value: v, from: `from ${l.name}` };
  }
  return undefined;
}

type Picked = { value: any; from: string } | undefined;

function credValue(env: PathEnv, ref: string | undefined, from: string): StepValue {
  if (ref === undefined) return { text: "no saved credential", from: "password or asked at connect", tone: "muted" };
  if (ref === "") return { text: "no saved credential", from: from ? `${from}, password or asked at connect` : "password or asked at connect", tone: "muted" };
  const m = parseMarker(ref);
  if (m) return { text: env.markerLabel(ref) ?? (m.unbound ? "placeholder (not bound)" : "not available to you"), from, tone: "warn", marker: ref };
  const c = env.credential(ref);
  return c ? { text: c.name, from, tone: "" } : { text: "missing credential", from, tone: "warn" };
}

// What a hop without a login of its own takes, and how to name it.
type Fallback = { user: Picked; auth: Picked; as?: string };

// fallback: what a jump hop takes when it sets no user / credential of its
// own - the target's (internal/ssh buildChain).
// resolved: the step is a connection the resolver resolves (a saved or an
// inventory bastion), whose explicit "" credential stops its folders but
// then counts as unset (finalize), so the target's applies to it.
function addressValue(env: PathEnv, host: string, own: InheritableSettings | null | undefined, ownFrom: string, layers: Layer[], fallback?: Fallback, resolved = false): { address: StepValue; signIn: StepValue; user: Picked; auth: Picked } {
  // A saved bastion logs in as its credential's default user before it takes
  // the target's (resolver.CredentialUsername).
  const ownAuth = resolved ? pick(own, ownFrom, layers, "auth_ref")?.value : undefined;
  const ownDef = ownAuth ? env.credential(ownAuth)?.default_username : null;
  const u = pick(own, ownFrom, layers, "username") ?? (ownDef ? { value: ownDef, from: "from the credential" } : undefined) ?? (fallback?.user ? { value: fallback.user.value, from: fallback.as ?? "as the target" } : undefined);
  const p = pick(own, ownFrom, layers, "port");
  let a = pick(own, ownFrom, layers, "auth_ref");
  if (resolved && a?.value === "") a = undefined;
  a = a ?? (fallback?.auth ? { value: fallback.auth.value, from: fallback.as ?? "as the target" } : undefined);
  const signIn = credValue(env, a?.value, a?.from ?? "");
  let user: string = u?.value ?? "";
  // The user this step really logs in as: with none set, the credential's
  // default (the backend fills the target's in before building the chain,
  // so a hop without a user of its own gets that one too).
  let eff: Picked = u;
  // "user, port on this connection" rather than naming the source twice.
  const froms: { what: string; src: string }[] = [];
  if (u) froms.push({ what: "user", src: u.from });
  else {
    const def = a?.value ? env.credential(a.value)?.default_username : null;
    if (def) { user = def; eff = { value: def, from: "from the credential" }; froms.push({ what: "user", src: "from the credential" }); }
  }
  if (p) froms.push({ what: "port", src: p.from });
  const port = p?.value ?? 22;
  if (!host) return { address: { text: "no host", from: "", tone: "warn" }, signIn, user: eff, auth: a };
  const text = `${user ? user + "@" : ""}${host}:${port}`;
  const from = froms.length === 2 && froms[0].src === froms[1].src
    ? `user, port ${froms[0].src}`
    : froms.map((f) => `${f.what} ${f.src}`).join(", ");
  // No user anywhere: the connect asks for one.
  return { address: { text, from: user ? from : (from ? `${from}, user asked at connect` : "user asked at connect"), tone: "" }, signIn, user: eff, auth: a };
}

// A connection's stored password next to its credential, in the order they
// are tried. It is only used when the vault can read it at connect.
function withOwnPassword(env: PathEnv, was: StepValue, auth: Picked, what: string, on: string): StepValue {
  const c = auth?.value ? env.credential(auth.value) : null;
  const pw = `${what} (from the vault)`;
  if (!c) return { text: pw, from: `on ${on}`, tone: "" };
  if (c.kind === "password") return { ...was, text: `${pw}, then ${c.name}`, from: `password on ${on}, credential ${auth!.from}`, tone: "" };
  return { ...was, text: `${c.name}, then ${pw}`, from: `credential ${auth!.from}, password on ${on}`, tone: "" };
}

// The hops of a jump chain, first dialled first. self: the connection whose
// chain this is (a chain that reaches it ends there); path: the bastions
// being expanded, so a loop of saved chains stops.
function hopSteps(env: PathEnv, chain: JumpHostSpec | null | undefined, chainFrom: string, self: Set<string>, fb: Fallback, path: Set<string> = new Set()): PathStep[] {
  const out: PathStep[] = [];
  let depth = 0;
  for (let cur = chain ?? null; cur && depth < 100; cur = cur.via ?? null, depth++) {
    // An inventory host that a saved connection stands for is that
    // connection, before the owner check (resolver.canonicalHop).
    const hopId = cur.connection_id?.startsWith("dyn:") ? (env.linkedConn?.(cur.connection_id) ?? cur.connection_id) : cur.connection_id;
    // A chain that reaches this connection itself ends there: what it
    // needs are the hops before it (a bastion in the folder it serves).
    if (hopId && self.has(hopId)) break;
    if (isEmptyHop(cur)) {
      out.push({ kind: "jump", name: "empty hop", address: { text: "no host", from: chainFrom, tone: "warn" }, extra: [] });
      continue;
    }
    const ref = hopId;
    if (ref && parseMarker(ref)) {
      out.push({
        kind: "jump",
        name: env.refLabel(ref),
        address: { text: "not bound", from: "a catalog placeholder for a jump host of your own", tone: "warn" },
        extra: [],
        marker: ref,
      });
      continue;
    }
    if (ref && ref.startsWith("dyn:")) {
      const rest = ref.slice(4);
      const folderId = rest.slice(0, rest.indexOf("/"));
      const e = env.dynEntry(ref);
      if (!e) {
        out.push({ kind: "jump", name: env.refLabel(ref), address: { text: "not loaded", from: "expand its inventory folder to see it", tone: "muted" }, extra: [] });
        continue;
      }
      // A remembered credential counts only while it exists
      // (applyDynamicEntryPref); the remembered user counts on its own.
      const prefCred = e.pref?.credential_id && env.credential(e.pref.credential_id) ? e.pref.credential_id : undefined;
      const pref = e.pref ? { username: e.pref.username || undefined, auth_ref: prefCred } : null;
      const v = addressValue(env, e.hostname, pref, "remembered for this host", env.layers(folderId), fb, true);
      // The provider's own host settings (Ansible host vars) are applied by
      // the backend only.
      out.push({ kind: "jump", name: e.name, address: v.address, signIn: v.signIn, extra: [],
        // Its own route counts only when it is dialled first.
        note: `inventory host; its provider's host settings${out.length === 0 ? " and its folder's bastion" : ""} apply at connect` });
      continue;
    }
    if (ref) {
      const c = env.connection(ref);
      if (!c) {
        out.push({ kind: "jump", name: "(deleted connection)", address: { text: "missing", from: chainFrom, tone: "warn" }, extra: [] });
        continue;
      }
      // Not a route: the resolver refuses a chain that comes back to itself.
      if (path.has(ref)) {
        out.push({ kind: "jump", name: c.name, address: { text: "loops back here", from: "the connect refuses this chain", tone: "warn" }, extra: [] });
        continue;
      }
      const before = out.length;
      const layers = env.layers(c.folder_id);
      const v = addressValue(env, c.hostname, c.overrides, `on ${c.name}`, layers, fb, true);
      if (env.hasPassword?.(ref) && !v.signIn.marker) v.signIn = withOwnPassword(env, v.signIn, v.auth, "this bastion's password", c.name);
      // The bastion's own route counts only when it is the first hop
      // (resolver.expandChain); later hops are reached through this chain.
      // Its hops take its login where they have none.
      if (out.length === 0) {
        const own = c.overrides?.jump_host;
        const jl = own != null ? null : layers.find((l) => l.settings?.jump_host != null);
        const jh = own ?? jl?.settings?.jump_host;
        if (jh?.kind === "chain" && jh.chain) {
          out.push(...hopSteps(env, jh.chain, jl ? `from ${jl.name}` : `on ${c.name}`, new Set([ref]),
            { user: v.user, auth: v.auth, as: `as ${c.name}` }, new Set([...path, ref])));
        }
      }
      const note = out.length > before && before === 0 ? "saved connection, through the steps above (its own jump chain)" : "saved connection";
      out.push({ kind: "jump", name: c.name, address: v.address, signIn: v.signIn, extra: [], note });
      continue;
    }
    // A hand-typed hop: its own fields only, nothing inherited.
    const v = addressValue(env, cur.hostname, { username: cur.username, port: cur.port, auth_ref: cur.auth_ref ?? undefined }, chainFrom, [], fb);
    out.push({ kind: "jump", name: cur.hostname, address: v.address, signIn: v.signIn, extra: [] });
  }
  return out;
}

export function pathSteps(env: PathEnv, chain: JumpHostSpec | null | undefined, chainFrom: string, target: TargetInput, net: NetworkInput | null): PathStep[] {
  const out: PathStep[] = [];
  if (net) {
    out.push({
      kind: "network",
      name: net.name,
      address: { text: net.detail, from: net.from ? `from ${net.from}` : "on this connection", tone: net.tone },
      extra: [],
      marker: net.marker,
    });
  }
  // The target first: a hop that sets no user / credential uses its.
  const tLayers = env.layers(target.folderId);
  const tv = addressValue(env, target.hostname, target.own, "on this connection", tLayers);
  const fb = { user: tv.user, auth: tv.auth };
  const self = new Set(target.selfIds ?? []);
  out.push(...hopSteps(env, chain, chainFrom, self, fb, self));
  // resolver.maxJumpHops, checked only for a chain with a saved bastion.
  let refs = false;
  for (let c = chain ?? null, n = 0; c && n < 100; c = c.via ?? null, n++) refs ||= !!c.connection_id;
  const hops = out.filter((s) => s.kind === "jump").length;
  if (refs && hops > 16) out.push({ kind: "jump", name: "too many hops", address: { text: `${hops} hops`, from: "the connect refuses more than 16", tone: "warn" }, extra: [] });

  const layers = tLayers;
  const own = target.own;
  const v = tv;
  // The connection's own password: tried first with a password credential
  // (or none), and after a key / agent / certificate credential fails.
  if (target.hasPassword && !v.signIn.marker) {
    v.signIn = withOwnPassword(env, v.signIn, pick(own, "on this connection", layers, "auth_ref"), "this connection's password", "this connection");
  }
  const extra: PathStep["extra"] = [];
  const otp = pick(own, "on this connection", layers, "otp_ref");
  if (otp && otp.value) extra.push({ label: "TOTP", value: credValue(env, otp.value, otp.from) });
  const inh = becomeInheritedFrom(layers);
  const user = own.become_user !== undefined ? own.become_user : inh.user;
  if (user) {
    const userFrom = own.become_user !== undefined ? "on this connection" : `from ${inh.from}`;
    const method = own.become_method ?? inh.method ?? "sudo";
    const authRef = own.become_auth_ref !== undefined ? own.become_auth_ref : inh.auth;
    const pw = authRef ? (env.credential(authRef)?.name ?? env.markerLabel(authRef) ?? "missing credential") : "the login password";
    const marker = authRef && parseMarker(authRef) ? authRef : undefined;
    extra.push({ label: "Become", value: { text: `${user} via ${method === "su" ? "su -" : "sudo -iu"}, password: ${pw}`, from: userFrom, tone: authRef && !env.credential(authRef) ? "warn" : "", marker } });
  }
  out.push({ kind: "target", name: target.name, address: v.address, signIn: v.signIn, extra });
  return out;
}
