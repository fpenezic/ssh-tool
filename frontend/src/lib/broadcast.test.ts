import { beforeEach, expect, test, vi } from "vitest";

const joined = vi.hoisted(() => [] as string[]);
vi.mock("./api", () => ({
  api: {
    broadcastAdd: async (s: string) => void joined.push(`:${s}`),
    broadcastAddTo: async (g: string, s: string) => void joined.push(`${g}:${s}`),
  },
}));
vi.mock("./wailsRuntime", () => ({ EventsOn: () => {} }));

import { broadcast } from "./broadcast.svelte";

beforeEach(() => {
  joined.length = 0;
  broadcast.groups = { "": new Set(["sandbox"]), prod: new Set(["p1", "p2"]), all: new Set(["p1"]) };
});

test("a session opened next to another joins that one's groups, not the default one", async () => {
  await broadcast.joinGroupsOf("p1", broadcast.groupsOf("p1"), "new");
  expect(joined).toEqual(["prod:new", "all:new"]);
});

test("the default group is a group like any other", async () => {
  await broadcast.joinGroupsOf("sandbox", broadcast.groupsOf("sandbox"), "new");
  expect(joined).toEqual([":new"]);
});

test("a group left while the new session was connecting is not joined", async () => {
  const groups = broadcast.groupsOf("p1");
  broadcast.groups = { ...broadcast.groups, prod: new Set(["p2"]) };
  await broadcast.joinGroupsOf("p1", groups, "new");
  expect(joined).toEqual(["all:new"]);
});

test("next to a session that broadcasts nowhere it stays alone", async () => {
  await broadcast.joinGroupsOf("lone", broadcast.groupsOf("lone"), "new");
  expect(joined).toEqual([]);
});
