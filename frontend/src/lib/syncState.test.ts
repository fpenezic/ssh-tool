import { beforeEach, describe, expect, it, vi } from "vitest";

const h = vi.hoisted(() => ({
  on: {} as Record<string, (x: unknown) => void>,
  pull: vi.fn(),
  status: vi.fn(),
  section: vi.fn(),
}));
vi.mock("./wailsRuntime", () => ({ EventsOn: (n: string, f: (x: unknown) => void) => { h.on[n] = f; } }));
vi.mock("./api", () => ({ api: { syncPullLive: h.pull, syncStatus: h.status } }));
vi.mock("./toast.svelte", () => ({ toast: { ok: vi.fn(), info: vi.fn(), err: vi.fn() } }));
vi.mock("./stores.svelte", () => ({ view: { setTabSettingsSection: h.section } }));
vi.mock("./promptModal.svelte.ts", () => ({ showPrompt: vi.fn() }));
vi.mock("./confirmModal.svelte.ts", () => ({ showConfirm: vi.fn() }));

const pulled = { generation: 2, device: "desk", updated_at: "", vault_restart_needed: false, vault_waits: false, local_changes: false };
const settle = () => new Promise((r) => setTimeout(r, 0));

describe("a remote change that applies itself", () => {
  const announced = vi.fn();
  let sync: typeof import("./syncState.svelte.ts").syncState;
  // What the store looks at: the focused element, an open overlay, events.
  let focused: { tagName: string } | null;
  let page: EventTarget;

  beforeEach(async () => {
    vi.resetModules();
    vi.clearAllMocks();
    focused = null;
    page = new EventTarget();
    vi.stubGlobal("window", page);
    vi.stubGlobal("document", { get activeElement() { return focused; }, querySelector: () => null });
    sync = (await import("./syncState.svelte.ts")).syncState;
    sync.init(announced);
  });

  const arrive = () => h.on["sync_remote_ahead"]({ generation: 2, device: "desk", auto_apply: true });

  it("waits for an idle moment and asks for a clean profile", async () => {
    h.pull.mockResolvedValue(pulled);
    focused = { tagName: "INPUT" };
    arrive();
    await settle();
    expect(h.pull).not.toHaveBeenCalled();
    focused = null;
    page.dispatchEvent(new Event("keyup"));
    await settle();
    expect(h.pull).toHaveBeenCalledExactlyOnceWith(true, true);
    expect(sync.remoteAhead).toBeNull();
  });

  it("offers it instead when something was edited meanwhile", async () => {
    h.pull.mockResolvedValue({ ...pulled, local_changes: true });
    arrive();
    await settle();
    expect(sync.remoteAhead?.generation).toBe(2);
    expect(announced).toHaveBeenCalledOnce();
  });

  it("a click on it leads to Settings then", async () => {
    h.status.mockResolvedValue({ state: "remote_ahead", local_dirty: false });
    h.pull.mockResolvedValue({ ...pulled, local_changes: true });
    await sync.quickPull();
    expect(h.pull).toHaveBeenCalledWith(false, true);
    expect(h.section).toHaveBeenCalledWith("sync");
  });
});
