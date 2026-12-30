// Puts a terminal's live output back in the order the backend sent it, after a
// snapshot of what came before.
//
// `cum` is the only order there is: the backend's count of bytes through the end
// of a chunk. Chunks are held by their range [cum - length, cum) and taken as the
// run without a gap from where the terminal is. All of it on raw bytes; what is
// filtered out of the stream (DecrqmStripper) is filtered by the caller from the
// result, in order.
export class LiveOrder {
  private pending: { start: number; end: number; data: Uint8Array }[] = [];
  // Position written so far; null until start(), and after start(null) until the
  // first chunk.
  private at: number | null = null;
  private started = false;

  /** Output up to `cum` is on the screen. null: not known (the snapshot failed),
   *  so go on from the first chunk there is. */
  start(cum: number | null) {
    this.started = true;
    this.at = cum;
  }

  /** cum 0 is a line of our own from before the session, it goes first. */
  push(data: Uint8Array, cum: number) {
    this.pending.push(cum === 0 ? { start: -1, end: -1, data } : { start: cum - data.length, end: cum, data });
  }

  get waiting(): number {
    return this.pending.length;
  }

  /** Bytes missing in front of what is held. */
  get gap(): number {
    let first = Infinity;
    for (const p of this.pending) if (p.start >= 0) first = Math.min(first, p.start);
    return this.at === null || first === Infinity ? 0 : Math.max(0, first - this.at);
  }

  /** What can be written now. force: also what is behind a gap. */
  take(force = false): Uint8Array[] {
    if (!this.started) return [];
    this.pending.sort((a, b) => a.start - b.start);
    const ready: Uint8Array[] = [];
    const held: typeof this.pending = [];
    for (const p of this.pending) {
      if (p.start < 0) {
        ready.push(p.data);
        continue;
      }
      if (this.at === null) this.at = p.start;
      if (p.end <= this.at) continue; // in the snapshot, or delivered twice
      if (p.start > this.at && !force) {
        held.push(p);
        continue;
      }
      ready.push(p.data.subarray(Math.max(0, this.at - p.start)));
      this.at = p.end;
    }
    this.pending = held;
    return ready;
  }

  clear() {
    this.pending = [];
  }
}
