import { expect, it } from "vitest";
import { ownLogin } from "./ownLogin";

const cred = (id: string) => ({ k: "ops key", p: "root password" })[id] ?? "a credential";

it("marks only what differs from the folder", () => {
  const folder = { username: "ops", auth_ref: "k", port: 2222 };
  expect(ownLogin({}, folder, false, cred)).toEqual([]);
  expect(ownLogin({ username: "ops", auth_ref: "k", port: 2222 }, folder, false, cred)).toEqual([]);
  expect(ownLogin({ username: "root", auth_ref: "p", port: 22 }, folder, false, cred)).toEqual([
    "User root, the folder says ops",
    "Signs in with root password, the folder says ops key",
    "Port 22, the folder says 2222",
  ]);
});

it("counts a password of its own before the credential", () => {
  expect(ownLogin({ auth_ref: "p" }, { auth_ref: "k" }, true, cred)).toEqual(["A password of its own, the folder says ops key"]);
});

it("says None as such", () => {
  expect(ownLogin({ auth_ref: "" }, { auth_ref: "k" }, false, cred)).toEqual(["No credential, the folder says ops key"]);
  expect(ownLogin({ auth_ref: "" }, {}, false, cred)).toEqual([]);
});

it("marks nothing where no folder says anything", () => {
  expect(ownLogin({ username: "root", auth_ref: "p", port: 22 }, {}, true, cred)).toEqual([]);
});
