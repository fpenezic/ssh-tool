import { expect, it } from "vitest";
import { idsInTabs } from "./openTogether";

it("finds the connections of saved tabs in every pane", () => {
  const tabs = [
    { title: "a", root: { kind: "split", a: { kind: "pane", spec: { kind: "ssh", connectionId: "c1" } }, b: { kind: "pane", spec: { kind: "dyn", entryId: "e1", folderId: "f" } } } },
    { title: "b", root: { kind: "pane", spec: { kind: "kafka", connectionId: "c1", topics: ["orders"] } } },
    { title: "c", root: { kind: "pane", spec: { kind: "local", shellKind: "bash" } } },
  ];
  expect(idsInTabs(tabs)).toEqual(["c1", "dyn:e1"]);
  expect(idsInTabs(null)).toEqual([]);
});
