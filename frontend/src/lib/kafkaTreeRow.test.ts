import { afterEach, describe, expect, it } from "vitest";
import type { Connection, Folder } from "./api";
import { kafkaTreeRow } from "./dbState.svelte";
import { tree } from "./stores.svelte";

const conn = (overrides: object, folder_id: string | null = null) => ({ id: "c", name: "c", folder_id, overrides }) as unknown as Connection;
const folder = (settings: object) => ({ id: "f", name: "f", parent_id: null, settings }) as unknown as Folder;

const store = tree as unknown as { allFolders: Folder[] };

describe("kafkaTreeRow", () => {
  const before = store.allFolders;
  afterEach(() => { store.allFolders = before; });

  it("shows only where Kafka is on", () => {
    expect(kafkaTreeRow(conn({}))).toBeNull();
    expect(kafkaTreeRow(conn({ kafka_enabled: true, kafka_bootstrap: "a:9092, b:9092,c:9092", kafka_read_only: true }))).toEqual({ detail: "a:9092 +2 · read-only" });
  });
  it("takes a folder's settings, and the connection's own over them", () => {
    store.allFolders = [folder({ kafka_enabled: true, kafka_bootstrap: "k:9092", kafka_in_tree: false })];
    expect(kafkaTreeRow(conn({}, "f"))).toBeNull();
    expect(kafkaTreeRow(conn({ kafka_in_tree: true }, "f"))).toEqual({ detail: "k:9092" });
    expect(kafkaTreeRow(conn({ kafka_in_tree: true, kafka_enabled: false }, "f"))).toBeNull();
  });
});
