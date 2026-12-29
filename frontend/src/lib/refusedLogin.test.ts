import { beforeEach, describe, expect, it } from "vitest";
import { refusedText } from "./refusedLogin";
import { changedLogin, dialled, loginOf, loginsAfter, setOnAll } from "./folderSettings";
import { tabErr } from "./connectErrors";
import { credentials, tree } from "./stores.svelte";

const folder = (id: string, parent_id: string | null, name: string, settings: object) => ({ id, parent_id, name, settings, sort_order: 0 }) as any;
const conn = (id: string, folder_id: string, overrides: object) => ({ id, folder_id, name: id, hostname: id, overrides, sort_order: 0, tags: [] }) as any;

describe("refusedText", () => {
  beforeEach(() => {
    (tree as any).allFolders = [folder("a", null, "Alder", { username: "ihorvat", auth_ref: "k" }), folder("g", "a", "Group 1", {})];
    (tree as any).allConnections = [conn("web3", "g", { username: "root" }), conn("web1", "g", {})];
  });
  it("says where the key and the user come from", () => {
    expect(refusedText({ connection_id: "web3", user: "root", refused_key: "Alder key", refused_key_id: "k" }))
      .toBe("Alder key (from Alder) was refused for user root (set on web3).");
    expect(refusedText({ connection_id: "web1", user: "ihorvat", refused_key: "Alder key", refused_key_id: "k", refused_password: true }))
      .toBe("Alder key (from Alder) and the saved password were refused for user ihorvat (from Alder).");
  });
  it("claims no origin for a value chosen for this connect", () => {
    expect(refusedText({ connection_id: "web3", user: "me", refused_key: "Other", refused_key_id: "o" })).toBe("Other was refused for user me.");
    expect(refusedText({ user: "me", refused_password: true })).toBe("The saved password was refused for user me.");
  });
  it("takes no credential set on the connection for its own", () => {
    (tree as any).allConnections = [conn("x", "g", { auth_ref: "" })];
    expect(refusedText({ connection_id: "x", refused_key: "k-prod", refused_key_id: "k" })).toBe("k-prod was refused.");
  });
  it("is empty when nothing was tried", () => expect(refusedText({ user: "me", connection_id: "web1" })).toBe(""));
});

it("changedLogin names what a move changes", () => {
  expect(changedLogin({ username: "a", auth_ref: "k" }, { username: "b", auth_ref: "k" })).toEqual(["username"]);
  expect(changedLogin({ username: "a" }, { username: "a", network_profile_id: "v" })).toEqual(["network_profile_id"]);
});

it("dialled ends a chain at the connection itself, and none is none", () => {
  const chain = { kind: "chain", chain: { hostname: "a", via: { connection_id: "gate", hostname: "g", via: { hostname: "b" } } } };
  expect(dialled(chain, "gate")).toEqual([{ hostname: "a" }]);
  expect(dialled(chain, "web")).toHaveLength(3);
  expect(dialled({ kind: "none" }, "web")).toBeUndefined();
  expect(dialled({ kind: "chain", chain: { connection_id: "gate" } }, "gate")).toBeUndefined();
});

it("tabErr translates a silent VPN and nothing else", () => {
  const t = tabErr('target b: dial: VPN "office" did not answer (last answer 20:23): dial tcp: lookup b on dns.example.com: i/o timeout');
  expect(t).toContain("VPN office did not answer (last answer 20:23)");
  expect(t).not.toContain("dial tcp");
  expect(tabErr("permission denied for table orders")).toBe("permission denied for table orders");
});

it("loginOf takes the credential's user when none is set", () => {
  credentials.list = [{ id: "k", name: "K", default_username: "deploy" }] as any;
  (tree as any).allFolders = [folder("a", null, "A", { username: "ops", auth_ref: "k" }), folder("b", null, "B", { auth_ref: "k" })];
  (tree as any).allConnections = [];
  expect(loginOf(conn("x", "a", {}))).toEqual({ username: "ops", port: 22, auth_ref: "k" });
  expect(loginOf(conn("x", "b", {}))).toEqual({ username: "deploy", port: 22, auth_ref: "k" });
  expect(loginOf(conn("x", "b", { auth_ref: "" }))).toEqual({ port: 22 });
});

it("loginOf knows the port, and the network a jump host brings along", () => {
  (tree as any).allFolders = [folder("n", null, "N", { network_profile_id: "v", port: 2222 }), folder("m", null, "M", {})];
  (tree as any).allConnections = [conn("gate", "n", {})];
  const via = { jump_host: { kind: "chain", chain: { connection_id: "gate", hostname: "g" } } };
  expect(loginOf(conn("x", "n", via))).toMatchObject({ port: 2222, network_profile_id: "v" });
  expect(changedLogin(loginOf(conn("x", "n", via)), loginOf(conn("x", "m", via)))).toEqual(["port"]);
  expect(changedLogin(loginOf(conn("x", "n", { port: 22 })), loginOf(conn("x", "m", {})))).toEqual(["network_profile_id"]);
});

it("loginOf takes no jump host's network for Direct", () => {
  (tree as any).allFolders = [folder("n", null, "N", { network_profile_id: "v" }), folder("d", null, "D", { network_profile_id: "" }), folder("m", null, "M", {})];
  const via = { jump_host: { kind: "chain", chain: { connection_id: "gate", hostname: "g" } } };
  (tree as any).allConnections = [conn("gate", "n", {}), { ...conn("copy", "m", { ...via, network_profile_id: "" }), catalog_id: "c" }];
  expect(loginOf(conn("x", "m", { ...via, network_profile_id: "" }))).not.toHaveProperty("network_profile_id");
  expect(loginOf(conn("x", "d", via))).not.toHaveProperty("network_profile_id");
  expect(loginOf(conn("x", "m", via))).toHaveProperty("network_profile_id", "v");
  // A catalog's "" may be a bastion that had nothing set.
  expect(loginOf(conn("x", "m", { jump_host: { kind: "chain", chain: { connection_id: "copy" } } }))).toHaveProperty("network_profile_id", "v");
});

it("setOnAll is what no folder above has a say in", () => {
  const own = (...hosts: object[]) => {
    (tree as any).dynamicEntries = { i: hosts.map((ssh_config, n) => ({ id: String(n), name: String(n), raw: { ssh_config } })) };
    return setOnAll("i");
  };
  expect(own({ user: "a", port: 22 }, { user: "b" })).toEqual(["username"]);
  expect(own({ user: "a", jumps: [{ alias: "g" }] }, { user: "b", direct: true })).toEqual(["username", "jump_host"]);
  expect(own({ user: "a", jumps: [{ host: "g" }] })).toEqual(["jump_host"]);
  expect(own({ user: "a" }, {})).toEqual([]);
  expect(own()).toEqual([]);
});

it("loginsAfter says what a batch edit makes of the logins", () => {
  const after = (c: any, patch: object, clear: string[]) => loginsAfter([c], patch, clear)[0].changes;
  (tree as any).allFolders = [folder("p", null, "P", { username: "ops" }), folder("j", null, "J", { jump_host: { kind: "chain", chain: { connection_id: "gate", hostname: "g" } } })];
  (tree as any).allConnections = [conn("gate", "p", { network_profile_id: "v" })];
  const own = conn("app1", "p", { username: "root", port: 2222 });
  expect(after(own, {}, ["username"])).toEqual([{ what: "user", was: "root", now: "ops" }]);
  expect(after(own, { port: 22 }, [])).toEqual([{ what: "port", was: "2222", now: "22" }]);
  expect(after(conn("app2", "p", {}), {}, ["username", "port"])).toEqual([]);
  // Blank is not "inherit": the folder's user is out, the credential's in.
  (credentials as any).list = [{ id: "k", name: "K", default_username: "deploy" }];
  expect(after(conn("app3", "p", { auth_ref: "k" }), { username: "" }, [])).toEqual([{ what: "user", was: "ops", now: "deploy" }]);
  const hop = (port: number) => ({ jump_host: { kind: "chain", chain: { hostname: "gw", port, username: "hop" } } });
  expect(after(conn("app4", "p", hop(22)), hop(2222), [])).toEqual([{ what: "jump host", was: "hop@gw:22", now: "hop@gw:2222" }]);
  // The jump host is among them, and brings the network along.
  const behind = conn("web", "j", {});
  expect(loginsAfter([behind, tree.connectionById("gate")!], {}, ["network_profile_id"]).map((r) => r.changes.map((c) => c.what))).toEqual([["network"], ["network"]]);
  // A bookmark has a network, but no jump host to take one from.
  expect(after({ ...conn("wiki", "j", { network_profile_id: "v" }), protocol: "web" }, { network_profile_id: "" }, []).map((c) => c.what)).toEqual(["network"]);
});
