import { expect, test } from "vitest";
import { addressOf, filterHosts, usersByHost, usersOf } from "./knownHosts";

const key = (hostname: string, port = 22, fingerprint = "SHA256:aaa") => ({ hostname, port, key_type: "ssh-ed25519", fingerprint });

const users = usersByHost(
  [
    { id: "1", name: "web", hostname: "Web.example.com" },
    { id: "2", name: "web alt", hostname: "web.example.com", overrides: { port: 2222 } },
    { id: "3", name: "empty", hostname: "" },
  ],
  { inv: [{ id: "7", name: "vm-7", hostname: "192.0.2.7" }] },
);

const names = (h: ReturnType<typeof key>) => usersOf(users, h).map((u) => u.name);

test("a port other than 22 is part of the address", () => {
  expect(addressOf(key("web.example.com"))).toBe("web.example.com");
  expect(addressOf(key("web.example.com", 2222))).toBe("web.example.com:2222");
  expect(addressOf(key("2001:db8::1", 2222))).toBe("[2001:db8::1]:2222");
});

test("a connection with a port of its own is not listed for another port", () => {
  expect(names( key("web.example.com"))).toEqual(["web"]);
  expect(names( key("web.example.com", 2222))).toEqual(["web", "web alt"]);
  expect(names( key("192.0.2.7"))).toEqual(["vm-7"]);
  expect(names( key(""))).toEqual([]);
});

test("the filter finds an address, a connection's name and a fingerprint", () => {
  const all = [key("web.example.com"), key("192.0.2.7", 22, "SHA256:Bbb")];
  expect(filterHosts(all, users, "  ")).toHaveLength(2);
  expect(filterHosts(all, users, "VM-7")).toEqual([all[1]]);
  expect(filterHosts(all, users, "sha256:bbb")).toEqual([all[1]]);
  expect(filterHosts(all, users, "nothing")).toEqual([]);
});

test("a jump host typed as an address is used by what goes through it", () => {
  const u = usersByHost(
    [{ id: "1", name: "app", hostname: "app.example.com", overrides: { jump_host: { chain: { hostname: "edge.example.com", port: 2222, via: { hostname: "inner.example.com" } } } } }],
    {},
    [{ id: "f", name: "Customer", settings: { jump_host: { chain: { connection_id: "9", hostname: "saved.example.com", via: { hostname: "edge.example.com" } } } } }],
  );
  const at = (host: string, port = 22) => usersOf(u, key(host, port)).map((x) => x.name);
  expect(at("edge.example.com", 2222)).toEqual(["app (jump host)"]);
  expect(at("edge.example.com")).toEqual(["Customer (jump host)"]); // no port typed: 22
  expect(at("inner.example.com")).toEqual(["app (jump host)"]);
  expect(at("saved.example.com")).toEqual([]);
});

test("an IPv6 address typed in brackets is the same host", () => {
  const u = usersByHost([{ id: "1", name: "six", hostname: "[2001:DB8::1]" }], {});
  expect(usersOf(u, key("2001:db8::1")).map((x) => x.name)).toEqual(["six"]);
});
