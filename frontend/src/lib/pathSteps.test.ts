import { describe, expect, it } from "vitest";
import { pathSteps, type PathEnv, type Layer } from "./pathSteps";

const folders: Record<string, { name: string; parent: string | null; settings: any }> = {
  root: { name: "Prod", parent: null, settings: { username: "ops", auth_ref: "k1" } },
  sub: { name: "Web", parent: "root", settings: { port: 2222 } },
  bast: { name: "Edge", parent: null, settings: { username: "jump", jump_host: { kind: "chain", chain: { hostname: "outer.example.com" } } } },
};
const conns: Record<string, any> = {
  b1: { name: "bastion", hostname: "bastion.example.com", folder_id: "bast", overrides: { port: 2200 } },
  b3: { name: "self-bastion", hostname: "b3.example.com", folder_id: "root", overrides: { jump_host: { kind: "chain", chain: { hostname: "", connection_id: "b3" } } } },
  b2: { name: "bastion-none", hostname: "b2.example.com", folder_id: "root", overrides: { auth_ref: "" } },
};
const creds: Record<string, any> = {
  k1: { name: "ops key", default_username: null },
  k2: { name: "deploy", default_username: "deployer" },
  pw: { name: "ops password", kind: "password", default_username: null },
};

const env: PathEnv = {
  connection: (id) => conns[id] ?? null,
  layers: (fid) => {
    const out: Layer[] = [];
    for (let f = fid; f; f = folders[f]?.parent ?? null) out.push({ name: folders[f].name, settings: folders[f].settings });
    return out;
  },
  dynEntry: (ref) =>
    ref === "dyn:sub/42" ? { name: "vm-42", hostname: "vm-42.example.com" }
    : ref === "dyn:sub/43" ? { name: "vm-43", hostname: "vm-43.example.com", pref: { username: "admin", credential_id: "k2" } }
    : ref === "dyn:sub/44" ? { name: "vm-44", hostname: "vm-44.example.com", pref: { username: "admin", credential_id: "deleted" } }
    : null,
  refLabel: (ref) => (ref.startsWith("cat-unbound:") ? "your bastion (not bound)" : ref),
  credential: (id) => creds[id] ?? null,
  markerLabel: (ref) => (ref.startsWith("cat-unbound:") ? "deploy key (not bound)" : null),
};

const target = (own: any = {}) => ({ name: "app", hostname: "app.example.com", folderId: "sub", own });

describe("pathSteps", () => {
  it("target values inherited from the folders, with their source", () => {
    const [t] = pathSteps(env, null, "", target(), null);
    expect(t.kind).toBe("target");
    expect(t.address?.text).toBe("ops@app.example.com:2222");
    expect(t.address?.from).toBe("user from Prod, port from Web");
    expect(t.signIn).toEqual({ text: "ops key", from: "from Prod", tone: "" });
  });

  it("own values win; an own empty credential is none", () => {
    const [t] = pathSteps(env, null, "", target({ username: "me", auth_ref: "" }), null);
    expect(t.address?.text).toBe("me@app.example.com:2222");
    expect(t.signIn?.text).toBe("no saved credential");
    expect(t.signIn?.tone).toBe("muted");
  });

  it("no user anywhere falls back to the credential's default user", () => {
    const e = { ...env, layers: () => [] };
    const [t] = pathSteps(e, null, "", target({ auth_ref: "k2" }), null);
    expect(t.address?.text).toBe("deployer@app.example.com:22");
    expect(t.address?.from).toBe("user from the credential");
  });

  it("a saved-connection hop shows the bastion's effective values", () => {
    const steps = pathSteps(env, { hostname: "", connection_id: "b1" }, "from Web", target(), null);
    // Its own chain comes first: that is the way to it.
    expect(steps.map((s) => s.name)).toEqual(["outer.example.com", "bastion", "app"]);
    const h = steps[1];
    expect(h.name).toBe("bastion");
    expect(h.address?.text).toBe("jump@bastion.example.com:2200");
    expect(h.address?.from).toBe("user from Edge, port on bastion");
    // The bastion sets no credential: the target's is used for it.
    expect(h.signIn).toMatchObject({ text: "ops key", from: "as the target" });
    expect(h.note).toContain("its own jump chain");
    // The outer hop signs in as the bastion does.
    expect(steps[0].address?.text).toBe("jump@outer.example.com:22");
    expect(steps[0].address?.from).toBe("user as bastion");
  });

  it("nested bastions are listed in dial order, a loop of chains stops", () => {
    const hop = (id: string) => ({ kind: "chain", chain: { hostname: "", connection_id: id } });
    const mk = (id: string, via?: string) => ({ name: id, hostname: `${id}.example.com`, folder_id: null, overrides: { username: `u-${id}`, ...(via ? { jump_host: hop(via) } : {}) } });
    const own: Record<string, any> = { x1: mk("x1"), x2: mk("x2", "x1"), x3: mk("x3", "x2"), l1: mk("l1", "l2"), l2: mk("l2", "l1") };
    const e: PathEnv = { ...env, connection: (id) => own[id] ?? null };
    const names = (id: string) => pathSteps(e, { hostname: "", connection_id: id }, "", target(), null).map((s) => s.address?.text);
    expect(names("x3")).toEqual(["u-x1@x1.example.com:22", "u-x2@x2.example.com:22", "u-x3@x3.example.com:22", "ops@app.example.com:2222"]);
    // The target itself is on the way too: its draft picks a bastion that
    // jumps through it.
    own.t = mk("t"); own.b = mk("b", "t");
    const viaSelf = pathSteps(e, { hostname: "", connection_id: "b" }, "", { ...target(), selfIds: ["t"] }, null);
    expect(viaSelf[0].address?.text).toBe("loops back here");
    expect(names("l1")).toEqual(["loops back here", "u-l2@l2.example.com:22", "u-l1@l1.example.com:22", "ops@app.example.com:2222"]);
  });

  it("a bastion's stored password is named, before or after its credential", () => {
    const own: PathEnv = { ...env, hasPassword: (id) => id === "b1" };
    const chain = { hostname: "", connection_id: "b1" };
    // A key (the target's, taken over) goes first, the password after it.
    expect(pathSteps(own, chain, "", target(), null)[1].signIn?.text).toBe("ops key, then this bastion's password (from the vault)");
    // Nothing else configured: it used to say "none".
    const bare: PathEnv = { ...own, layers: () => [] };
    expect(pathSteps(bare, chain, "", target(), null)[0].signIn).toMatchObject({ text: "this bastion's password (from the vault)", from: "on bastion" });
  });

  it("only the first hop is reached through its own chain", () => {
    const steps = pathSteps(env, { hostname: "first.example.com", via: { hostname: "", connection_id: "b1" } }, "", target(), null);
    expect(steps[1].note).toBe("saved connection");
  });

  it("a hand-typed hop uses its own fields only", () => {
    const [h] = pathSteps(env, { hostname: "hop.example.com", username: "u", port: 2022, auth_ref: "k1" }, "on this connection", target(), null);
    expect(h.address?.text).toBe("u@hop.example.com:2022");
    expect(h.signIn?.text).toBe("ops key");
    expect(h.address?.from).toBe("user, port on this connection");
  });

  it("inventory hops take their folder's settings", () => {
    const [h] = pathSteps(env, { hostname: "", connection_id: "dyn:sub/42" }, "", target(), null);
    expect(h.name).toBe("vm-42");
    expect(h.address?.text).toBe("ops@vm-42.example.com:2222");
  });

  it("placeholders and empty hops are flagged", () => {
    const steps = pathSteps(env, { hostname: "", connection_id: "cat-unbound:c1/u1", via: { hostname: "" } }, "", target({ auth_ref: "cat-unbound:c1/u2" }), null);
    expect(steps[0].marker).toBe("cat-unbound:c1/u1");
    expect(steps[0].address?.tone).toBe("warn");
    expect(steps[1].name).toBe("empty hop");
    expect(steps[2].signIn).toMatchObject({ text: "deploy key (not bound)", tone: "warn" });
  });

  it("network row and become", () => {
    const steps = pathSteps(env, null, "", target({ become_user: "root", become_method: "su" }), { name: "office", detail: "WireGuard", from: "Prod", tone: "" });
    expect(steps[0]).toMatchObject({ kind: "network", name: "office" });
    expect(steps[0].address?.from).toBe("from Prod");
    const t = steps[1];
    expect(t.extra[0].label).toBe("Become");
    expect(t.extra[0].value.text).toBe("root via su -, password: the login password");
  });

  it("a password stored on the connection shows with its order", () => {
    const own = (auth_ref?: string) => pathSteps(env, null, "", { ...target(auth_ref === undefined ? {} : { auth_ref }), hasPassword: true }, null)[0].signIn?.text;
    expect(own("")).toBe("this connection's password (from the vault)");
    expect(own("pw")).toBe("this connection's password (from the vault), then ops password");
    expect(own()).toBe("ops key, then this connection's password (from the vault)");
  });

  it("a placeholder credential carries its marker", () => {
    const [t] = pathSteps(env, null, "", target({ auth_ref: "cat-unbound:c1/u2" }), null);
    expect(t.signIn?.marker).toBe("cat-unbound:c1/u2");
  });

  it("a hop without user or credential takes the target's", () => {
    const [h] = pathSteps(env, { hostname: "hop.example.com" }, "on this connection", target({ username: "me" }), null);
    expect(h.address?.text).toBe("me@hop.example.com:22");
    expect(h.address?.from).toBe("user as the target");
    expect(h.signIn?.text).toBe("ops key");
  });

  it("an inventory hop uses what is remembered for that host", () => {
    const [h] = pathSteps(env, { hostname: "", connection_id: "dyn:sub/43" }, "", target(), null);
    expect(h.address?.text).toBe("admin@vm-43.example.com:2222");
    expect(h.signIn).toMatchObject({ text: "deploy", from: "remembered for this host" });
  });

  it("a chain stops at the connection itself", () => {
    const steps = pathSteps(env, { hostname: "first.example.com", via: { hostname: "", connection_id: "self", via: { hostname: "after.example.com" } } }, "", { ...target(), selfIds: ["self"] }, null);
    expect(steps.map((s) => s.name)).toEqual(["first.example.com", "app"]);
  });

  it("an inventory host linked to a connection is that connection", () => {
    const e: PathEnv = { ...env, linkedConn: (ref) => (ref === "dyn:sub/42" ? "b1" : null) };
    const chain = { hostname: "", connection_id: "dyn:sub/42" };
    // The linked connection itself meets itself and dials directly.
    const own = pathSteps(e, chain, "from Web", { ...target(), selfIds: ["b1"] }, null);
    expect(own.map((s) => s.kind)).toEqual(["target"]);
    // A neighbour goes through the connection, with its settings.
    const [, hop] = pathSteps(e, chain, "from Web", target(), null);
    expect(hop.name).toBe("bastion");
    expect(hop.address?.text).toBe("jump@bastion.example.com:2200");
    // Its own chain starts at the host it stands for: no own-chain remark.
    const e2: PathEnv = { ...e, connection: (id) => (id === "b1" ? { ...conns.b1, overrides: { port: 2200, jump_host: { kind: "chain", chain: { hostname: "", connection_id: "dyn:sub/42" } } } } : env.connection(id)) };
    const [hop2] = pathSteps(e2, chain, "from Web", target(), null);
    expect(hop2.note).toBe("saved connection");
  });

  it("a folder's empty credential stops inheritance", () => {
    const e = { ...env, layers: () => [{ name: "Web", settings: { auth_ref: "" } }, { name: "Prod", settings: { auth_ref: "k1" } }] };
    const [t] = pathSteps(e, null, "", target(), null);
    expect(t.signIn?.text).toBe("no saved credential");
  });

  it("a placeholder Become password links to its slot", () => {
    const [t] = pathSteps(env, null, "", target({ become_user: "root", become_auth_ref: "cat-unbound:c1/u3" }), null);
    expect(t.extra[0].value.marker).toBe("cat-unbound:c1/u3");
  });

  it("a hop takes the target's effective user, its credential's default included", () => {
    const e = { ...env, layers: () => [] };
    // Target: no user, credential k2 (default user "deployer"); the hop has
    // its own credential k1 (no default) but no user.
    const [h] = pathSteps(e, { hostname: "hop.example.com", auth_ref: "k1" }, "on this connection", target({ auth_ref: "k2" }), null);
    expect(h.address?.text).toBe("deployer@hop.example.com:22");
    expect(h.signIn?.text).toBe("ops key");
  });

  it("a saved bastion uses its credential's default user before the target's", () => {
    const e: PathEnv = { ...env, layers: () => [], connection: () => ({ name: "bastion", hostname: "b.example.com", folder_id: null, overrides: { auth_ref: "k2" } }) };
    const [h] = pathSteps(e, { hostname: "", connection_id: "bx" }, "", target({ username: "app", auth_ref: "k1" }), null);
    expect(h.address?.text).toBe("deployer@b.example.com:22");
    expect(h.address?.from).toContain("from the credential");
  });

  it("a bastion's explicit None stops its folders, then the target's credential applies", () => {
    const [h] = pathSteps(env, { hostname: "", connection_id: "b2" }, "", target({ auth_ref: "k2" }), null);
    expect(h.signIn).toMatchObject({ text: "deploy", from: "as the target" });
  });

  it("a remembered credential that no longer exists is not used", () => {
    const [h] = pathSteps(env, { hostname: "", connection_id: "dyn:sub/44" }, "", target(), null);
    expect(h.address?.text).toBe("admin@vm-44.example.com:2222");
    expect(h.signIn).toMatchObject({ text: "ops key", from: "from Prod" });
  });

  it("a bastion whose chain starts at itself has no own-chain remark", () => {
    const [h] = pathSteps(env, { hostname: "", connection_id: "b3" }, "", target(), null);
    expect(h.note).toBe("saved connection");
  });
});
