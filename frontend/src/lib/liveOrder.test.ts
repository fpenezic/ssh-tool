import { describe, it, expect } from "vitest";
import { LiveOrder } from "./liveOrder";
import { DecrqmStripper } from "./decrqm";

const enc = (s: string) => new TextEncoder().encode(s);
const dec = (l: Uint8Array[]) => l.map((b) => new TextDecoder().decode(b)).join("");

describe("LiveOrder", () => {
  it("holds everything until the snapshot is there, then writes it in order", () => {
    const o = new LiveOrder();
    o.push(enc("klmno"), 115);
    o.push(enc("fghij"), 110);
    o.push(enc("vwxyzabcde"), 105);
    expect(o.take()).toEqual([]);
    o.start(100);
    expect(dec(o.take())).toBe("abcdefghijklmno");
    o.push(enc("p"), 116);
    expect(dec(o.take())).toBe("p");
    expect(o.waiting).toBe(0);
  });

  it("waits for a missing chunk, and writes past it when told to", () => {
    const o = new LiveOrder();
    o.start(0);
    o.push(enc("cd"), 4);
    expect(o.take()).toEqual([]);
    expect(o.gap).toBe(2);
    o.push(enc("ab"), 2);
    expect(dec(o.take())).toBe("abcd");
    o.push(enc("gh"), 8);
    expect(o.take()).toEqual([]);
    expect(dec(o.take(true))).toBe("gh");
    o.push(enc("ef"), 6); // too late, it would land on the wrong row
    expect(o.take()).toEqual([]);
    expect(o.waiting).toBe(0);
  });

  it("drops what the snapshot has or comes twice", () => {
    const o = new LiveOrder();
    o.start(3);
    o.push(enc("abc"), 3);
    o.push(enc("cde"), 5);
    o.push(enc("cde"), 5);
    expect(dec(o.take())).toBe("de");
  });

  it("goes on from the first chunk when there is no snapshot", () => {
    const o = new LiveOrder();
    o.push(enc("cd"), 504);
    o.push(enc("ab"), 502);
    o.start(null);
    expect(dec(o.take())).toBe("abcd");
    expect(o.gap).toBe(0);
  });

  it("puts the lines from before the session first", () => {
    const o = new LiveOrder();
    o.push(enc("out"), 3);
    o.push(enc("banner "), 0);
    o.start(0);
    expect(dec(o.take())).toBe("banner out");
  });

  it("lets a sequence split over two chunks be filtered whatever way they come", () => {
    const o = new LiveOrder();
    const strip = new DecrqmStripper();
    o.start(0);
    o.push(enc("26$pB"), 11);
    o.push(enc("A\x1b[?20"), 6);
    expect(dec(o.take().map((d) => strip.push(d)))).toBe("AB");
  });
});
