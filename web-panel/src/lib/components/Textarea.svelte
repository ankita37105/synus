<script lang="ts">
  // Textarea — variants: default, error. States: default, focus, disabled, error.
  // Auto-grows up to `maxRows`. Enter submits when `submitOnEnter` (Shift+Enter = newline).
  interface Props {
    value?: string;
    label?: string;
    placeholder?: string;
    error?: string;
    disabled?: boolean;
    required?: boolean;
    rows?: number;
    maxRows?: number;
    name?: string;
    id?: string;
    submitOnEnter?: boolean;
    oninput?: (e: Event) => void;
    onsubmit?: () => void;
  }
  let {
    value = $bindable(''),
    label,
    placeholder,
    error,
    disabled = false,
    required = false,
    rows = 2,
    maxRows = 10,
    name,
    id = `ta-${Math.random().toString(36).slice(2, 9)}`,
    submitOnEnter = false,
    oninput,
    onsubmit
  }: Props = $props();

  const errId = $derived(`${id}-err`);
  let el = $state<HTMLTextAreaElement | null>(null);

  function autosize() {
    if (!el) return;
    el.style.height = 'auto';
    const lineH = parseFloat(getComputedStyle(el).lineHeight || '20');
    const max = lineH * maxRows;
    el.style.height = `${Math.min(el.scrollHeight, max)}px`;
    el.style.overflowY = el.scrollHeight > max ? 'auto' : 'hidden';
  }

  // Re-run autosize whenever the value changes (programmatic or typed).
  $effect(() => {
    void value;
    autosize();
  });

  function handleInput(e: Event) {
    autosize();
    oninput?.(e);
  }

  function handleKey(e: KeyboardEvent) {
    if (submitOnEnter && e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      onsubmit?.();
    }
  }
</script>

<div class="field" class:field--error={!!error}>
  {#if label}
    <label class="field__label" for={id}>
      {label}{#if required}<span class="field__req" aria-hidden="true"> *</span>{/if}
    </label>
  {/if}
  <textarea
    bind:this={el}
    class="field__area"
    {id}
    {name}
    {placeholder}
    {disabled}
    {required}
    {rows}
    bind:value
    aria-invalid={!!error}
    aria-describedby={error ? errId : undefined}
    oninput={handleInput}
    onkeydown={handleKey}
  ></textarea>
  {#if error}
    <span class="field__error" id={errId} role="alert">{error}</span>
  {/if}
</div>

<style>
  .field {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .field__label {
    font-size: var(--fs-sm);
    font-weight: 500;
    color: var(--text-dim);
  }
  .field__req {
    color: var(--err);
  }
  .field__area {
    width: 100%;
    padding: var(--sp-3);
    background: var(--bg-input);
    color: var(--text);
    border: 1px solid transparent;
    border-radius: var(--r-md);
    font-family: var(--font);
    font-size: var(--fs-md);
    line-height: var(--lh);
    resize: none;
    transition:
      border-color var(--d-fast) var(--ease),
      background var(--d-fast) var(--ease);
  }
  .field__area::placeholder {
    color: var(--text-dim);
  }
  .field__area:hover:not(:disabled) {
    background: var(--bg-elev);
  }
  .field__area:focus {
    outline: none;
    border-color: var(--accent);
    background: var(--bg-elev);
  }
  .field__area:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }
  .field--error .field__area {
    border-color: var(--err);
  }
  .field--error .field__area:focus {
    outline: 2px solid var(--err);
    outline-offset: 2px;
  }
  .field__error {
    font-size: var(--fs-xs);
    color: var(--err);
  }
  @media (prefers-reduced-motion: reduce) {
    .field__area {
      transition: none;
    }
  }
</style>
