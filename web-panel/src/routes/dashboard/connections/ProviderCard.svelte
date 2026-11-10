<script lang="ts">
  import Button from '$lib/components/Button.svelte';
  import Badge from '$lib/components/Badge.svelte';
  import Spinner from '$lib/components/Spinner.svelte';
  import type { StoredKey } from './keys';
  import type { Provider } from './providers';

  // One BYOK provider: its connection status, the keys saved for it (masked),
  // and controls to add or remove a key. Deletion asks for inline confirmation
  // before firing, so a mis-click never drops a key.
  interface Props {
    provider: Provider;
    keys: StoredKey[];
    onadd: (provider: Provider) => void;
    ondelete: (key: StoredKey) => Promise<void> | void;
  }
  let { provider, keys, onadd, ondelete }: Props = $props();

  const connected = $derived(keys.length > 0);

  // Per-key UI state: which key is pending-confirm and which is deleting.
  let confirmingId = $state<string | null>(null);
  let deletingId = $state<string | null>(null);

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

<section class="card" aria-labelledby={`prov-${provider.id}`}>
  <header class="card__head">
    <span class="card__glyph" aria-hidden="true">{provider.glyph}</span>
    <div class="card__id">
      <h3 class="card__name" id={`prov-${provider.id}`}>{provider.label}</h3>
      <p class="card__blurb">{provider.blurb}</p>
    </div>
    {#if connected}
      <Badge variant="status" tone="ok">{keys.length} key{keys.length > 1 ? 's' : ''}</Badge>
    {:else}
      <Badge variant="status" tone="neutral">Not connected</Badge>
    {/if}
  </header>

  {#if connected}
    <ul class="keys" aria-label={`Saved ${provider.label} keys`}>
      {#each keys as key (key.id)}
        <li class="keys__row">
          <code class="keys__mask">••••&thinsp;{key.last4 || '····'}</code>
          <div class="keys__actions">
            {#if confirmingId === key.id}
              <span class="keys__confirm">Remove?</span>
              <Button
                variant="danger"
                loading={deletingId === key.id}
                onclick={() => void confirmDelete(key)}
                ariaLabel={`Confirm removing this ${provider.label} key`}
              >
                Remove
              </Button>
              <Button
                variant="ghost"
                disabled={deletingId === key.id}
                onclick={() => (confirmingId = null)}
              >
                Cancel
              </Button>
            {:else}
              <button
                class="keys__del"
                type="button"
                aria-label={`Remove ${provider.label} key ending ${key.last4}`}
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

  <footer class="card__foot">
    <Button variant={connected ? 'secondary' : 'primary'} onclick={() => onadd(provider)}>
      {connected ? 'Add another key' : 'Add key'}
    </Button>
  </footer>
</section>

<style>
  .card {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-4);
    background: var(--bg-elev);
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
  }
  .card__head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .card__glyph {
    flex: none;
    width: 40px;
    height: 40px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--r-md);
    background: var(--bg-input);
    color: var(--text-dim);
    font-size: var(--fs-sm);
    font-weight: 600;
    letter-spacing: 0.02em;
  }
  .card__id {
    flex: 1;
    min-width: 0;
  }
  .card__name {
    margin: 0;
    font-size: var(--fs-md);
    font-weight: 600;
    color: var(--text);
  }
  .card__blurb {
    margin: 2px 0 0;
    font-size: var(--fs-xs);
    color: var(--text-dim);
    line-height: var(--lh-tight);
  }

  .keys {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }
  .keys__row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-height: 40px;
    padding: var(--sp-1) var(--sp-3);
    background: var(--bg-input);
    border-radius: var(--r-md);
  }
  .keys__mask {
    flex: 1;
    min-width: 0;
    font-family: var(--font);
    font-size: var(--fs-sm);
    color: var(--text);
    letter-spacing: 0.08em;
  }
  .keys__actions {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .keys__confirm {
    font-size: var(--fs-xs);
    color: var(--text-dim);
  }
  .keys__del {
    background: none;
    border: none;
    padding: var(--sp-1) var(--sp-2);
    color: var(--text-dim);
    font-family: var(--font);
    font-size: var(--fs-sm);
    font-weight: 500;
    cursor: pointer;
    border-radius: var(--r-sm);
    transition: color var(--d-fast) var(--ease), background var(--d-fast) var(--ease);
  }
  .keys__del:hover {
    color: var(--err);
    background: color-mix(in srgb, var(--err) 12%, transparent);
  }

  .card__foot {
    display: flex;
  }

  @media (prefers-reduced-motion: reduce) {
    .keys__del {
      transition: none;
    }
  }
</style>
