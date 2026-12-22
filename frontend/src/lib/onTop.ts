// Whether an element is what the user sees at its own centre: false while
// another dialog (a login prompt, say) lies over it. For key handlers on the
// window, which hear a key whichever dialog it was meant for.
export function isOnTop(el: Element | null | undefined): boolean {
  if (!el) return false;
  const r = el.getBoundingClientRect();
  const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
  return !!hit && el.contains(hit);
}
