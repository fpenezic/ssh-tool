// Svelte action for a small menu: closes it on a press outside, on Escape and
// when the window loses the focus (a click on the window frame or in another
// program sends the page nothing else).
//
//   <div class="ctx-menu" use:dismiss={{ onDismiss: close }}>
//
// On the press, not the click: whatever is under it may keep the click, or
// end it somewhere else (a drag, a canvas). enabled: false keeps it inert,
// for a wrapper that is mounted while its menu is closed.
// blur: false for a menu holding a native select, whose popup takes the
// focus on some platforms.
type Opts = { onDismiss: () => void; enabled?: boolean; blur?: boolean };

export function dismiss(node: HTMLElement, opts: Opts) {
  const on = () => opts.enabled !== false;
  const press = (e: Event) => { if (on() && !node.contains(e.target as Node)) opts.onDismiss(); };
  const key = (e: KeyboardEvent) => {
    if (!on() || e.key !== "Escape") return;
    // A dialog opened over the menu by its shortcut has the focus: the menu
    // goes, and the key stays the dialog's.
    const dialog = document.activeElement?.closest('[aria-modal="true"]');
    if (dialog && !dialog.contains(node)) { opts.onDismiss(); return; }
    // The menu's own: not also the terminal's or the dialog's behind it.
    e.preventDefault();
    e.stopPropagation();
    opts.onDismiss();
  };
  const blur = () => { if (on() && opts.blur !== false) opts.onDismiss(); };
  window.addEventListener("pointerdown", press, true);
  window.addEventListener("keydown", key, true);
  window.addEventListener("blur", blur);
  return {
    update(next: Opts) { opts = next; },
    destroy() {
      window.removeEventListener("pointerdown", press, true);
      window.removeEventListener("keydown", key, true);
      window.removeEventListener("blur", blur);
    },
  };
}
