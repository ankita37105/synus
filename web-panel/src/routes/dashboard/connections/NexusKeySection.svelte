<script lang="ts">
  import Input from '$lib/components/Input.svelte';
  import Button from '$lib/components/Button.svelte';
  import Badge from '$lib/components/Badge.svelte';
  import Spinner from '$lib/components/Spinner.svelte';
  import { applyNexusKey, KeyError, type StoredKey } from './keys';
  import { NEXUS_KEY_PREFIX } from './providers';

  // Apply a purchased Nexus wholesale key (sk-nexus-…). Unlike BYOK, this key
  // bills against the user's Nexus credit balance and routes to our metered
  // wholesale upstream — no account of the user's is involved.
  interface Props {
    keys: StoredKey[];
    onapplied?: (key: StoredKey) => void;
    ondelete: (key: StoredKey) => Promise<void> | void;
  }
  let { keys, onapplied, ondelete }: Props = $props();

  let secret = $state('');
  let fieldErr = $state('');
  let formErr = $state('');
  let applying = $state(false);
  let confirmingId = $state<string | null>(null);
  let deletingId = $state<string | null>(null);

  async function apply() {
    if (applying) return;
    formErr = '';
    const value = secret.trim();
    if (!value) {
      fieldErr = 'Paste the key you purchased.';
      return;
    }
    if (!value.startsWith(NEXUS_KEY_PREFIX)) {
      fieldErr = `A Nexus key starts with ${NEXUS_KEY_PREFIX}`;
      return;
    }
    applying = true;
    try {
      const key = await applyNexusKey(value);
      onapplied?.(key);
      secret = '';
    } catch (e) {
      formErr = e instanceof KeyError ? e.message : 'Could not apply the key. Please try again.';
    } finally {
      applying = false;
    }
  }

  async function confirmDelete(key: StoredKey) {
    deletingId = key.id;
    try {
      await ondelete(key);
    } finally {
      deletingId = null;
      confirmingId = null;
    }
  }
</script>

<section class="nexus" aria-labelledby="nexus-key-title">
  <div class="nexus__head">
    <h2 class="nexus__title" id="nexus-key-title">Nexus credit key</h2>
    <Badge variant="credit">Metered</Badge>
  </div>
  <p class="nexus__sub">
    Bought credits? Apply your <code>{NEXUS_KEY_PREFIX}…</code> key to run any supported model
    without bringing your own provider key. Usage draws down your credit balance.
  </p>

  {#if keys.length > 0}
    <ul class="applied" aria-label="Applied Nexus keys">
      {#each keys as key (key.id)}
        <li class="applied__row">
          <span class="applied__dot" aria-hidden="true"></span>
          <code class="applied__mask">{NEXUS_KEY_PREFIX}••••&thinsp;{key.last4 || '····'}</code>
          <div class="applied__actions">
            {#if confirmingId === key.id}
              <span class="applied__confirm">Remove?</span>
              <Button variant="danger" loading={deletingId === key.id} onclick={() => void confirmDelete(key)}>
                Remove
              </Button>
              <Button variant="ghost" disabled={deletingId === key.id} onclick={() => (confirmingId = null)}>
                Cancel
              </Button>
            {:else}
              <button
                class="applied__del"
                type="button"
                aria-label={`Remove Nexus key ending ${key.last4}`}
                onclick={() => (confirmingId = key.id)}
              >
                {#if deletingId === key.id}<Spinner size="sm" />{:else}Remove{/if}
              </button>
            {/if}
          </div>
        </li>
      {/each}
    </ul>
  {/if}

  <form class="nexus__form" onsubmit={(e) => { e.preventDefault(); void apply(); }} novalidate>
    <div class="nexus__field">
      <Input
        label="Purchased key"
        type="password"
        placeholder={`${NEXUS_KEY_PREFIX}…`}
        autocomplete="off"
        bind:value={secret}
        error={fieldErr}
        oninput={() => (fieldErr = '')}
        onenter={() => void apply()}
      />
    </div>
    <div class="nexus__apply">
      <Button type="submit" variant="primary" loading={applying}>Apply key</Button>
    </div>
  </form>

  {#if formErr}
    <p class="nexus__err" role="alert">{formErr}</p>
  {/if}
</section>

<style>
  .nexus {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-5);
    background: var(--bg-elev);
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
  }
  .nexus__head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .nexus__title {
    margin: 0;
    font-size: var(--fs-lg);
    font-weight: 600;
    color: var(--text);
  }
  .nexus__sub {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }
  .nexus__sub code,
  .applied__mask {
    font-family: var(--font);
    background: var(--bg-input);
    padding: 1px 6px;
    border-radius: var(--r-sm);
    color: var(--text);
  }

  .applied {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .applied__row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-height: 44px;
    padding: var(--sp-1) var(--sp-3);
    background: var(--bg-input);
    border-radius: var(--r-md);
  }
  .applied__dot {
    flex: none;
    width: 8px;
    height: 8px;
    border-radius: var(--r-full);
    background: var(--ok);
    box-shadow: 0 0 0 4px color-mix(in srgb, var(--ok) 22%, transparent);
  }
  .applied__mask {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-sm);
    letter-spacing: 0.06em;
    background: transparent;
    padding: 0;
  }
  .applied__actions {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .applied__confirm {
    font-size: var(--fs-xs);
    color: var(--text-dim);
  }
  .applied__del {
    background: none;
    border: none;
    padding: var(--sp-1) var(--sp-2);
    color: var(--text-dim);
    font-family: var(--font);
    font-size: var(--fs-sm);
    font-weight: 500;
    cursor: pointer;
    border-radius: var(--r-sm);
  }
  .applied__del:hover {
    color: var(--err);
    background: color-mix(in srgb, var(--err) 12%, transparent);
  }

  .nexus__form {
    display: flex;
    align-items: flex-end;
    gap: var(--sp-3);
  }
  .nexus__field {
    flex: 1;
    min-width: 0;
  }
  .nexus__err {
    margin: 0;
    padding: var(--sp-2) var(--sp-3);
    background: color-mix(in srgb, var(--err) 14%, transparent);
    border: 1px solid color-mix(in srgb, var(--err) 45%, transparent);
    border-radius: var(--r-md);
    color: var(--err);
    font-size: var(--fs-sm);
  }

  @media (max-width: 520px) {
    .nexus__form {
      flex-direction: column;
      align-items: stretch;
    }
  }
</style>
