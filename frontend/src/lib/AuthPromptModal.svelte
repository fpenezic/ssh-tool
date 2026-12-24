<script lang="ts">
  import { IconInfo, IconKeyRound } from "./iconMap";
  import type { AuthPromptQuestion } from "./stores.svelte";
  import { claimKeyboard } from "./paneFocus";

  interface Props {
    promptId: string;
    kind: "username" | "auth";
    label: string;
    host: string;
    port: number;
    user?: string;
    name?: string;
    instruction?: string;
    questions: AuthPromptQuestion[];
    // username kind: a dynamic host's name; shows "Remember for <name>".
    rememberFor?: string;
    // auth kind, one password question: the connection or host whose
    // password can be saved ("Save password for <name>").
    saveFor?: string;
    // saveFor is set but the vault is locked, so nothing can be saved.
    saveLocked?: boolean;
    // username kind: the Remember box starts unticked (a saved connection
    // may be left without a user on purpose).
    rememberOff?: boolean;
    // auth kind, one password question: the user can be edited too.
    canSwitchUser?: boolean;
    // What was offered before and refused.
    refused?: string;
    // A jump host's place in the chain; step 0 = the connection's own host.
    jumpName?: string;
    jumpStep?: number;
    jumpSteps?: number;
    // onRespond(answers) submits; onRespond(null) cancels.
    onRespond: (answers: string[] | null) => void;
    queueLength?: number;
  }
  let { kind, label, host, port, user, name, instruction, questions, rememberFor, saveFor, saveLocked = false, rememberOff = false, canSwitchUser = false, refused = "", jumpName = "", jumpStep = 0, jumpSteps = 0, onRespond, queueLength = 0 }: Props = $props();

  // On by default: a dynamic host asks again on every connect otherwise.
  // svelte-ignore state_referenced_locally
  let remember = $state(!rememberOff);
  // Off by default: keeping a password is a choice, not a side effect.
  let savePass = $state(false);

  // "user@host:port" when the account is known, so a prompt that arrives
  // mid-connect says whose password it wants - several hosts can be
  // dialled at once, and they do not all use the same account.
  const target = $derived(user ? `${user}@${host}:${port}` : `${host}:${port}`);

  // One answer per question, initially blank. questions is fixed for the
  // lifetime of this modal instance (a new prompt mounts a fresh component),
  // so capturing its length once is intentional.
  // svelte-ignore state_referenced_locally
  let answers = $state<string[]>(new Array(questions.length).fill(""));

  // svelte-ignore state_referenced_locally
  let account = $state(user ?? "");
  const switched = $derived(canSwitchUser && !!account.trim() && account.trim() !== (user ?? ""));

  // Which of several servers asks: a bastion's login is often not the
  // target's.
  const jump = $derived(jumpStep > 0
    ? (jumpSteps > 1 ? `Jump host ${jumpStep} of ${jumpSteps}` : "Jump host") + (jumpName ? `: ${jumpName}` : "")
    : "");
  const title = $derived(jump || (kind === "username" ? "Username required" : "Authentication required"));

  // A fresh component is mounted per prompt, so mounting is exactly the
  // window this modal owns the keyboard for. Matters more here than
  // elsewhere: this modal appears DURING a connect, which is precisely
  // when a terminal is polling to take focus.
  $effect(() => claimKeyboard());

  // Focus the first field on mount. HTML autofocus is unreliable for a
  // dynamically mounted modal (and doesn't re-fire), so grab the first input
  // via an action and focus it. A microtask defer lets the overlay settle so
  // the focus sticks.
  function setFirst(node: HTMLInputElement, index: number) {
    if (index === 0) {
      queueMicrotask(() => node.focus());
    }
  }

  function submit() {
    // The backend reads a second answer "remember" for a username prompt
    // (stored once the connect succeeds).
    if (kind === "username" && rememberFor && remember) {
      onRespond([answers[0] ?? "", "remember"]);
      return;
    }
    // ... and "save" after the password (stored once the login worked).
    // A third answer is the account, when it can be changed.
    if (kind === "auth" && questions.length === 1 && (canSwitchUser || (saveFor && savePass))) {
      const save = saveFor && !saveLocked && savePass ? "save" : "";
      onRespond([answers[0] ?? "", save, ...(canSwitchUser ? [account.trim()] : [])]);
      return;
    }
    onRespond([...answers]);
  }
  function cancel() {
    onRespond(null);
  }
  function onKey(e: KeyboardEvent) {
    if (e.key === "Enter") {
      e.preventDefault();
      submit();
    } else if (e.key === "Escape") {
      e.preventDefault();
      cancel();
    }
  }
</script>

<div class="overlay" role="dialog" aria-modal="true" tabindex="-1" onkeydown={onKey}>
  <div class="modal">
    <header>
      <span class="icon"><IconKeyRound size={18} /></span>
      <h1>{title}</h1>
    </header>

    {#if kind === "username"}
      <p>
        <strong>{host}:{port}</strong>{jump ? " is on the way to the host you are opening and" : ` (${label})`} has no username configured.
        Enter {jump ? "yours for this jump host" : "one to connect"}.
      </p>
    {:else}
      <p>
        <strong>{target}</strong>{jump ? " is on the way to the host you are opening and" : ` (${label})`} is asking for authentication.
        {#if name}<span class="srv">{name}</span>{/if}
      </p>
      {#if refused}<p class="refused">{refused}</p>{/if}
      {#if instruction}<p class="instr">{instruction}</p>{/if}
    {/if}

    <div class="fields">
      {#if canSwitchUser}
        <label>
          <span class="q">Username</span>
          <input type="text" bind:value={account} autocomplete="off" spellcheck="false" />
        </label>
      {/if}
      {#each questions as q, i (i)}
        <label>
          <span class="q">{kind === "username" ? "Username" : q.text}</span>
          {#if q.echo || kind === "username"}
            <input type="text" bind:value={answers[i]} autocomplete="off"
              use:setFirst={i} />
          {:else}
            <input type="password" bind:value={answers[i]} autocomplete="off"
              use:setFirst={i} />
          {/if}
        </label>
      {/each}
    </div>

    {#if kind === "username" && rememberFor}
      <label class="remember">
        <input type="checkbox" bind:checked={remember} />
        <span>Remember for {rememberFor}</span>
      </label>
    {/if}

    {#if kind === "auth" && saveFor}
      <label class="remember" class:off={saveLocked}
        title={saveLocked ? "Unlock the vault to save passwords" : "Kept in the vault once the login works; forget it in the connection's or host's details"}>
        <input type="checkbox" bind:checked={savePass} disabled={saveLocked} />
        <span>Save {switched ? "this login" : "password"} for {saveFor}{#if saveLocked} (vault locked){/if}</span>
      </label>
    {/if}

    {#if queueLength > 0}
      <p class="queue-hint">
        <IconInfo size={13} /> <strong>{queueLength}</strong> more prompt{queueLength === 1 ? "" : "s"} waiting after this one.
      </p>
    {/if}

    <div class="row">
      <button onclick={cancel}>Cancel</button>
      <button class="primary" onclick={submit}>Continue</button>
    </div>
  </div>
</div>

<style>
  .refused { color: var(--yellow-text); }
  .overlay {
    position: fixed; inset: 0;
    background: rgba(0,0,0,0.6);
    display: flex; align-items: center; justify-content: center;
    /* Raised mid-connection, often from a fleet run or a tool modal
       (9000-9001); it must sit above them or the run just stalls. */
    z-index: 9550;
  }
  .modal {
    background: var(--base); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-md);
    width: min(460px, 92vw); padding: 1.25rem;
    box-shadow: 0 10px 40px rgba(0,0,0,0.6);
  }
  header {
    display: flex; align-items: center; gap: 0.5rem;
    margin-bottom: 0.75rem;
  }
  .icon { font-size: var(--fs-xl); }
  h1 { margin: 0; font-size: var(--fs-md); font-weight: 600; }
  p { margin: 0.5rem 0; font-size: var(--fs-sm); line-height: 1.5; }
  .srv { color: var(--overlay0); }
  .instr { color: var(--overlay0); font-size: var(--fs-sm); white-space: pre-wrap; }
  .fields { display: flex; flex-direction: column; gap: 0.6rem; margin: 0.75rem 0; }
  .fields label { display: flex; flex-direction: column; gap: 0.25rem; }
  .fields .q { font-size: var(--fs-sm); color: var(--overlay0); }
  .remember { display: flex; align-items: center; gap: 0.45rem; margin: 0 0 0.75rem; font-size: var(--fs-sm); color: var(--subtext0); cursor: pointer; }
  .remember.off { opacity: 0.6; cursor: default; }
  .fields input {
    background: var(--crust); color: var(--text);
    border: 1px solid var(--surface0); border-radius: var(--r-sm);
    padding: 0.4rem 0.55rem; font: inherit; width: 100%; box-sizing: border-box;
  }
  .queue-hint :global(svg) {
    vertical-align: -2px;
  }
  .queue-hint {
    background: var(--crust);
    border-left: 3px solid var(--blue);
    color: var(--blue-text);
    font-size: var(--fs-sm);
    padding: 0.4rem 0.6rem;
    margin-top: 0.8rem;
    border-radius: var(--r-sm);
  }
  .row { display: flex; justify-content: flex-end; gap: 0.5rem; margin-top: 1rem; }
  button {
    background: var(--surface0); color: var(--text); border: 0;
    padding: 0.4rem 0.85rem; border-radius: var(--r-sm);
    cursor: pointer; font: inherit;
  }
  button:hover { background: var(--surface1); }
  button.primary { background: var(--primary); color: var(--on-accent); font-weight: 600; }
  button.primary:hover { background: var(--primary-hover); }
</style>
