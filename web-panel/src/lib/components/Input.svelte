<script lang="ts">
  // Input — variants: default, error. States: default, focus, disabled, error.
  // `value` is bindable. Associates label + error via aria-describedby.
  interface Props {
    value?: string;
    type?: 'text' | 'email' | 'password' | 'search' | 'url' | 'tel' | 'number';
    label?: string;
    placeholder?: string;
    error?: string;
    disabled?: boolean;
    required?: boolean;
    name?: string;
    id?: string;
    autocomplete?: import("svelte/elements").FullAutoFill | null;
    oninput?: (e: Event) => void;
    onenter?: () => void;
  }
  let {
    value = $bindable(''),
    type = 'text',
    label,
    placeholder,
    error,
    disabled = false,
    required = false,
    name,
    id = `in-${Math.random().toString(36).slice(2, 9)}`,
    autocomplete,
    oninput,
    onenter
  }: Props = $props();

  const errId = $derived(`${id}-err`);

  function handleKey(e: KeyboardEvent) {
    if (e.key === 'Enter') onenter?.();
  }
</script>

<div class="field" class:field--error={!!error}>
  {#if label}
    <label class="field__label" for={id}>
      {label}{#if required}<span class="field__req" aria-hidden="true"> *</span>{/if}
    </label>
  {/if}
  <input
    class="field__input"
    {id}
    {name}
    {type}
    {placeholder}
    {disabled}
    {required}
    {autocomplete}
    bind:value
    aria-invalid={!!error}
    aria-describedby={error ? errId : undefined}
    oninput={oninput}
    onkeydown={handleKey}
  />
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
  .field__input {
    width: 100%;
    min-height: 40px;
    padding: 0 var(--sp-3);
    background: var(--bg-input);
    color: var(--text);
    border: 1px solid transparent;
    border-radius: var(--r-md);
    font-family: var(--font);
    font-size: var(--fs-md);
    transition:
      border-color var(--d-fast) var(--ease),
      background var(--d-fast) var(--ease);
  }
  .field__input::placeholder {
    color: var(--text-dim);
  }
  .field__input:hover:not(:disabled) {
    background: var(--bg-elev);
  }
  .field__input:focus {
    outline: none;
    border-color: var(--accent);
    background: var(--bg-elev);
  }
  .field__input:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }
  .field--error .field__input {
    border-color: var(--err);
  }
  .field--error .field__input:focus {
    outline: 2px solid var(--err);
    outline-offset: 2px;
  }
  .field__error {
    font-size: var(--fs-xs);
    color: var(--err);
  }
  @media (prefers-reduced-motion: reduce) {
    .field__input {
      transition: none;
    }
  }
</style>
