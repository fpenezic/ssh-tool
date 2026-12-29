// A dialog often opens, or replaces another one, under a pointer that is just
// clicking: the second click of a double-click would land on whatever button is
// there now. That click carries detail 2, but a WebView may restart the count
// when the element changes. So a click counts only as a first one, and only
// once the pointer has really moved since the dialog opened or a key was
// pressed. Touch and pen do not move before a tap: there half a second decides.
// A button used from the keyboard (detail 0) is never a stray click.
export class StrayClick {
  private armed = false;
  private origin: { x: number; y: number } | null = null;
  private shownAt = 0;

  private move = (e: PointerEvent) => {
    if (this.armed) return;
    if (!this.origin) { this.origin = { x: e.clientX, y: e.clientY }; return; }
    if (Math.abs(e.clientX - this.origin.x) + Math.abs(e.clientY - this.origin.y) > 4) this.armed = true;
  };
  private down = (e: PointerEvent) => {
    if (e.pointerType !== "mouse" && Date.now() - this.shownAt >= 500) this.armed = true;
  };
  private key = () => { this.armed = true; };

  /** Starts over for a dialog that opens now; returns what ends the watch. */
  watch(target: Pick<Window, "addEventListener" | "removeEventListener"> = window): () => void {
    this.armed = false;
    this.origin = null;
    this.shownAt = Date.now();
    target.addEventListener("pointermove", this.move, true);
    target.addEventListener("pointerdown", this.down, true);
    target.addEventListener("keydown", this.key, true);
    return () => {
      target.removeEventListener("pointermove", this.move, true);
      target.removeEventListener("pointerdown", this.down, true);
      target.removeEventListener("keydown", this.key, true);
    };
  }

  /** Whether a click on a button that approves something is meant. */
  meant(e: Pick<MouseEvent, "detail">): boolean {
    return e.detail === 0 || (e.detail === 1 && this.armed);
  }
}
