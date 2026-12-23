interface PromptState {
  message: string;
  defaultValue: string;
  password: boolean;
  // An empty answer comes back as "" instead of null (Cancel stays null).
  allowEmpty: boolean;
  resolve: (value: string | null) => void;
}

class PromptModalStore {
  pending = $state<PromptState | null>(null);
  // Asked while another prompt is open: shown after it, or that one would
  // vanish and its caller wait forever.
  private waiting: PromptState[] = [];

  show(message: string, opts?: { defaultValue?: string; password?: boolean; allowEmpty?: boolean }): Promise<string | null> {
    return new Promise((resolve) => {
      const next: PromptState = {
        message,
        defaultValue: opts?.defaultValue ?? "",
        password: opts?.password ?? false,
        allowEmpty: opts?.allowEmpty ?? false,
        resolve,
      };
      if (this.pending) this.waiting.push(next);
      else this.pending = next;
    });
  }

  confirm(value: string) {
    const p = this.pending;
    this.pending = this.waiting.shift() ?? null;
    // A password is taken as typed: spaces at its ends belong to it.
    const v = p?.password ? value : value.trim();
    p?.resolve(v || (p.allowEmpty ? "" : null));
  }

  cancel() {
    const p = this.pending;
    this.pending = this.waiting.shift() ?? null;
    p?.resolve(null);
  }
}

export const promptModal = new PromptModalStore();
export const showPrompt = (
  message: string,
  defaultValueOrOpts?: string | { defaultValue?: string; password?: boolean; allowEmpty?: boolean },
): Promise<string | null> => {
  if (typeof defaultValueOrOpts === "string" || defaultValueOrOpts === undefined) {
    return promptModal.show(message, { defaultValue: defaultValueOrOpts ?? "" });
  }
  return promptModal.show(message, defaultValueOrOpts);
};
