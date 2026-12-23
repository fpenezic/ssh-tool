// Whether an element is what the user sees at the centre of its visible part: false while
// another dialog (a login prompt, say) lies over it. For key handlers on the
// window, which hear a key whichever dialog it was meant for.
export function isOnTop(el: Element | null | undefined): boolean {
  if (!el) return false;
  // The centre of the part inside the window; outside it nothing is hit.
  const r = el.getBoundingClientRect();
  const x = (Math.max(r.left, 0) + Math.min(r.right, window.innerWidth)) / 2;
  const y = (Math.max(r.top, 0) + Math.min(r.bottom, window.innerHeight)) / 2;
  const hit = document.elementFromPoint(x, y);
  return !!hit && el.contains(hit);
}

// Whether the focus is in a dialog that el is not part of: one opened over it
// by a shortcut (Ctrl+K), which may leave el's centre visible.
export function focusInOtherDialog(el: Element | null | undefined): boolean {
  const dialog = document.activeElement?.closest('[aria-modal="true"]');
  return !!dialog && !!el && !dialog.contains(el);
}
