import { expect, it } from "vitest";
import { ownOverFolder, type OwnKey } from "./folderSettings";

const folder = (o: Partial<Record<OwnKey, unknown>>) => (k: OwnKey) => o[k];

it("lists only own settings the folder gives differently", () => {
  const f = folder({ username: "deploy", port: 22, auth_ref: "key" });
  expect(ownOverFolder({ username: "root", port: 22, network_profile_id: "vpn" }, f)).toEqual(["username"]);
  expect(ownOverFolder({ auth_ref: "" }, f)).toEqual(["auth_ref"]); // "none" is a choice
  const j = folder({ jump_host: { kind: "chain" } });
  expect(ownOverFolder({ jump_host: { kind: "none" } }, j)).toEqual(["jump_host"]);
  expect(ownOverFolder({ network_profile_id: "vpn" }, folder({ network_profile_id: "" }))).toEqual(["network_profile_id"]);
  expect(ownOverFolder(undefined, f)).toEqual([]);
  expect(ownOverFolder({ username: "root" }, folder({}))).toEqual([]);
});
