import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const api = vi.hoisted(() => ({
  networkProfileTakeOver: vi.fn(),
  networkProfilePresence: vi.fn(),
}));
vi.mock("./api", () => ({ api }));

import { presenceTakeover as pt } from "./presenceTakeover.svelte.ts";

// The request to the sync server, answered when the test says so.
function slowRequest() {
  let answer!: (estimate: number) => void;
  api.networkProfileTakeOver.mockReturnValue(new Promise<number>((r) => (answer = r)));
  return (n: number) => answer(n);
}

describe("take over", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.clearAllMocks();
    api.networkProfilePresence.mockResolvedValue({ active: true });
  });
  afterEach(() => {
    pt.cancel();
    vi.useRealTimers();
  });

  it("shows the request is being sent before the server answers, once per click", async () => {
    const answer = slowRequest();
    void pt.ask("p1", "pc-1");
    const done = pt.takeOver();
    expect(pt.phase).toBe("sending");
    void pt.takeOver();
    expect(api.networkProfileTakeOver).toHaveBeenCalledTimes(1);
    answer(65);
    await done;
    expect(pt.phase).toBe("requesting");
    expect(pt.remaining).toBe(65);
  });

  it("a cancel while sending stays cancelled when the answer arrives", async () => {
    const answer = slowRequest();
    const decision = pt.ask("p1", "pc-1");
    const done = pt.takeOver();
    pt.cancel();
    answer(65);
    await done;
    expect(await decision).toBe("cancel");
    expect(pt.open).toBe(false);
    expect(pt.phase).toBe("idle");
    await vi.advanceTimersByTimeAsync(10_000);
    expect(api.networkProfilePresence).not.toHaveBeenCalled();
  });
});
