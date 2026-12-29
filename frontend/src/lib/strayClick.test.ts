import { expect, test, vi } from "vitest";
import { StrayClick } from "./strayClick";

function open() {
  const on = new Map<string, (e: any) => void>();
  const guard = new StrayClick();
  const end = guard.watch({
    addEventListener: (t: string, f: any) => void on.set(t, f),
    removeEventListener: (t: string) => void on.delete(t),
  } as any);
  return { guard, end, on, fire: (t: string, e: object = {}) => on.get(t)?.(e) };
}

test("a click counts after the pointer moved, and only the first", () => {
  const d = open();
  expect(d.guard.meant({ detail: 1 })).toBe(false);
  d.fire("pointermove", { clientX: 10, clientY: 10 });
  expect(d.guard.meant({ detail: 1 })).toBe(false);
  d.fire("pointermove", { clientX: 20, clientY: 10 });
  expect(d.guard.meant({ detail: 1 })).toBe(true);
  expect(d.guard.meant({ detail: 2 })).toBe(false);
});

test("the keyboard is never a stray click", () => {
  const d = open();
  expect(d.guard.meant({ detail: 0 })).toBe(true);
  d.fire("keydown");
  expect(d.guard.meant({ detail: 1 })).toBe(true);
});

test("a tap counts half a second after the dialog opened", () => {
  vi.useFakeTimers();
  const d = open();
  d.fire("pointerdown", { pointerType: "touch" });
  expect(d.guard.meant({ detail: 1 })).toBe(false);
  vi.advanceTimersByTime(600);
  d.fire("pointerdown", { pointerType: "touch" });
  expect(d.guard.meant({ detail: 1 })).toBe(true);
  vi.useRealTimers();
});

test("the next dialog starts over", () => {
  const d = open();
  d.fire("keydown");
  d.end();
  expect(d.on.size).toBe(0);
  d.guard.watch({ addEventListener: () => {}, removeEventListener: () => {} } as any);
  expect(d.guard.meant({ detail: 1 })).toBe(false);
});
