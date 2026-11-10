<script lang="ts">
  import Badge from '$lib/components/Badge.svelte';
  import Button from '$lib/components/Button.svelte';
  import Spinner from '$lib/components/Spinner.svelte';
  import type { Balance } from './billing';
  import { formatUsd, formatWhen } from './catalog';

  // The headline credit balance. Metered gateway requests draw this down; a low
  // balance is called out so the user knows to top up before it hits zero.
  interface Props {
    balance: Balance | null;
    loading?: boolean;
    error?: string;
    /** Scrolls to / focuses the top-up section. */
    ontopup?: () => void;
    onretry?: () => void;
  }
  let { balance, loading = false, error = '', ontopup, onretry }: Props = $props();

  // Soft threshold (≈ $1) below which we nudge the user to top up.
  const LOW_MICRO = 1_000_000;
  const isLow = $derived(!!balance && balance.microUSD < LOW_MICRO);
  const isEmpty = $derived(!!balance && balance.microUSD <= 0);
  const updated = $derived(balance ? formatWhen(balance.updatedAt) : '');
</script>

<section class="bal" aria-labelledby="bal-title" class:bal--low={isLow}>
  <div class="bal__top">
    <div class="bal__heading">
      <h2 class="bal__title" id="bal-title">Credit balance</h2>
      {#if balance && !loading && !error}
        {#if isEmpty}
          <Badge variant="status" tone="err">Empty</Badge>
        {:else if isLow}
          <Badge variant="status" tone="warn">Low</Badge>
        {:else}
          <Badge variant="credit">Prepaid</Badge>
        {/if}
      {/if}
    </div>
    {#if updated}
      <span class="bal__updated">Updated {updated}</span>
    {/if}
  </div>

  {#if loading}
    <div class="bal__state" role="status" aria-live="polite">
      <Spinner size="md" />
      <span>Loading your balance…</span>
    </div>
  {:else if error}
    <div class="bal__state bal__state--err" role="alert">
      <p class="bal__err">{error}</p>
      <Button variant="secondary" onclick={() => onretry?.()}>Try again</Button>
    </div>
  {:else if balance}
    <div class="bal__amount" aria-live="polite">
      <span class="bal__value">{formatUsd(balance.microUSD)}</span>
      <span class="bal__unit">credit</span>
    </div>
    <p class="bal__hint">
      {#if isEmpty}
        You're out of credit. Top up to keep using metered models.
      {:else if isLow}
        Running low — add a pack so your agents don't stall mid-task.
      {:else}
        Metered requests draw down this balance. Bring-your-own-key requests don't.
      {/if}
    </p>
    <div class="bal__actions">
      <Button variant="primary" onclick={() => ontopup?.()}>Add credit</Button>
    </div>
  {/if}
</section>

<style>
  .bal {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-5);
    background: var(--bg-elev);
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
  }
  .bal--low {
    border-color: color-mix(in srgb, var(--warn) 55%, var(--border));
  }

  .bal__top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-3);
  }
  .bal__heading {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .bal__title {
    margin: 0;
    font-size: var(--fs-md);
    font-weight: 600;
    color: var(--text-dim);
  }
  .bal__updated {
    font-size: var(--fs-xs);
    color: var(--text-dim);
    white-space: nowrap;
  }

  .bal__amount {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
  }
  .bal__value {
    font-size: var(--fs-2xl);
    font-weight: 600;
    line-height: var(--lh-tight);
    color: var(--text);
    letter-spacing: -0.01em;
  }
  .bal__unit {
    font-size: var(--fs-sm);
    color: var(--text-dim);
  }

  .bal__hint {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
    max-width: 52ch;
  }

  .bal__actions {
    margin-top: var(--sp-1);
  }

  .bal__state {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-height: 56px;
    color: var(--text-dim);
    font-size: var(--fs-sm);
  }
  .bal__state--err {
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-3);
  }
  .bal__err {
    margin: 0;
    color: var(--err);
  }
</style>
