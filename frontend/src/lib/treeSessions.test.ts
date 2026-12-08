import { describe, it, expect, vi, beforeEach } from "vitest";

const h = vi.hoisted(() => ({
  tabs: [] as { sessionId: string; connectionId: string; kind?: string; status: string; terminalSessionId?: string; name: string; hostname: string }[],
  current: { kind: "connection", id: "c1" },
  connectOne: vi.fn(async () => true),
  connectSessionOnly: vi.fn(async () => "sid"),
  reveal: vi.fn(() => true),
  setTab: vi.fn(),
  status: vi.fn(),
  launchKey: vi.fn(async () => "tmux|root"),
}));

vi.mock("./api", () => ({ api: { terminalSessionsStatus: h.status, terminalSessionsList: vi.fn(async () => []), terminalSessionLaunchKey: h.launchKey } }));
vi.mock("./stores.svelte", () => ({
  sessions: { get tabs() { return h.tabs; } },
  selection: { get current() { return h.current; } },
  paneTabs: {
    revealSession: h.reveal,
    findTabForSession: (sid: string) => (h.tabs.some((t) => t.sessionId === sid) ? { tabId: "t1", hidden: false } : null),
    setHidden: vi.fn(),
  },
  view: { setTab: h.setTab },
  tree: { connectionById: () => undefined, dynamicFolders: {}, dynamicEntries: {} },
}));
vi.mock("./connectionActions.svelte", () => ({
  connectionActions: { connectOne: h.connectOne, connectSessionOnly: h.connectSessionOnly },
  isTransientConnectError: () => false,
}));
vi.mock("./treeState.svelte", () => ({ collapsedSessions: { load: vi.fn(), prune: vi.fn(), set: vi.fn() } }));
vi.mock("./toast.svelte.ts", () => ({ toast: { err: vi.fn(), info: vi.fn() } }));
vi.mock("./promptModal.svelte.ts", () => ({ showPrompt: vi.fn() }));
vi.mock("./confirmModal.svelte.ts", () => ({ showConfirm: vi.fn() }));
vi.mock("./connectErrors", () => ({ errMsg: String }));
vi.mock("./launcherModal.svelte.ts", () => ({ launcherModal: { create: vi.fn(), edit: vi.fn() } }));
vi.mock("./kafkaState.svelte", () => ({ kafkaTabs: { openTopics: {} } }));
vi.mock("./dbState.svelte", () => ({ dbTabs: { tabs: {}, get: () => undefined } }));

import { treeSessions } from "./treeSessions.svelte";
import { specForSession, connectSpec } from "./sessionSpec";

const row = { id: "r1", connection_id: "c1", name: "build", sort_order: 0, created_at: 0, updated_at: 0, persistent: true, start_dir: "", command: "" };

beforeEach(() => {
  h.tabs.length = 0;
  h.current = { kind: "connection", id: "c1" };
  treeSessions.byConn = new Map([["c1", [row]]]);
  treeSessions.status = new Map();
  treeSessions.selected = null;
  vi.clearAllMocks();
});

describe("treeSessions", () => {
  it("does not reuse the tab of a row edited since (another user)", async () => {
    h.tabs.push({ sessionId: "s1", connectionId: "c1", status: "connected", terminalSessionId: "r1", name: "web - build", hostname: "h",
      terminalSessionKey: "tmux|app" } as any);
    await treeSessions.open(row);
    expect(h.connectOne).toHaveBeenCalled();
    h.connectOne.mockClear();
    h.launchKey.mockResolvedValueOnce("tmux|app");
    await treeSessions.open(row);
    expect(h.connectOne).not.toHaveBeenCalled();
    // The matching tab is found behind an older one; a failed lookup reuses none.
    h.tabs.push({ sessionId: "s2", connectionId: "c1", status: "connected", terminalSessionId: "r1", name: "web - build", hostname: "h",
      terminalSessionKey: "tmux|root" } as any);
    await treeSessions.open(row);
    expect(h.connectOne).not.toHaveBeenCalled();
    h.launchKey.mockRejectedValueOnce(new Error("gone"));
    await treeSessions.open(row);
    expect(h.connectOne).toHaveBeenCalled();
  });

  it("opens a launcher in a new tab even when it is already open", async () => {
    h.tabs.push({ sessionId: "s1", connectionId: "c1", status: "connected", terminalSessionId: "r1", name: "web - logs", hostname: "h" });
    await treeSessions.open({ ...row, persistent: false });
    expect(h.connectOne).toHaveBeenCalledWith("c1", { terminalSessionId: "r1" });
    expect(h.reveal).not.toHaveBeenCalled();
  });

  it("is unknown until the server was asked, and when it cannot say", async () => {
    expect(treeSessions.stateOf(row).state).toBe("unknown");
    h.status.mockResolvedValueOnce(null);
    await treeSessions.refreshStatus("c1");
    expect(treeSessions.stateOf(row).state).toBe("unknown");
    h.status.mockResolvedValueOnce({ states: [{ id: "r1", state: "attached", activity: 5 }], extra: ["logs"] });
    await treeSessions.refreshStatus("c1");
    expect(treeSessions.stateOf(row)).toMatchObject({ state: "attached", activity: 5 });
    expect(treeSessions.extraOf("c1")).toEqual(["logs"]);
  });

  it("holds the selection only while its connection is selected", () => {
    treeSessions.selected = { id: "r1", connId: "c1" };
    expect(treeSessions.selectedRow("c1")?.id).toBe("r1");
    h.current = { kind: "connection", id: "c2" };
    expect(treeSessions.selectedUnder("c1")).toBe(false);
    expect(treeSessions.selectedRow("c1")).toBeNull();
  });

  it("goes to the row's open tab instead of connecting again", async () => {
    h.tabs.push({ sessionId: "s1", connectionId: "c1", status: "connected", terminalSessionId: "r1", name: "web - build", hostname: "h" });
    await treeSessions.open(row);
    expect(h.reveal).toHaveBeenCalledWith("s1");
    expect(h.setTab).toHaveBeenCalledWith("terminal");
    expect(h.connectOne).not.toHaveBeenCalled();
    h.tabs[0].status = "disconnected";
    await treeSessions.open(row);
    expect(h.connectOne).toHaveBeenCalledWith("c1", { terminalSessionId: "r1" });
  });
});

describe("a named session in a saved layout", () => {
  it("is saved with the tab and reopened as that session", async () => {
    h.tabs.push({ sessionId: "s1", connectionId: "c1", status: "connected", terminalSessionId: "r1", name: "web - build", hostname: "h" });
    h.tabs.push({ sessionId: "s2", connectionId: "c1", status: "connected", name: "web", hostname: "h" });
    const named = specForSession("s1");
    expect(named).toEqual({ kind: "ssh", connectionId: "c1", terminalSessionId: "r1" });
    expect(specForSession("s2")).toEqual({ kind: "ssh", connectionId: "c1" });
    await connectSpec(named!);
    expect(h.connectSessionOnly).toHaveBeenCalledWith("c1", "r1");
  });
});
