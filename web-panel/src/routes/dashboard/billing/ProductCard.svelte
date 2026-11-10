<script lang="ts">
  import Badge from '$lib/components/Badge.svelte';
  import Button from '$lib/components/Button.svelte';
  import type { Product } from './catalog';
  import { formatUsd, formatGrant, bonusMicroUSD } from './catalog';

  // A single purchasable product — a prepaid credit pack or a monthly pass.
  // Presentational: the "buy" intent bubbles up so the page can open checkout.
  interface Props {
    product: Product;
    /** Disables the buy button (e.g. a checkout is already in flight). */
    busy?: boolean;
    onbuy?: (product: Product) => void;
  }
  let { product, busy = false, onbuy }: Props = $props();

  const bonus = $derived(bonusMicroUSD(product));
  const isPass = $derived(product.kind === 'pass');
  const cta = $derived(isPass ? 'Buy pass' : 'Buy credit');
</script>

<article class="pack" class:pack--featured={product.featured} aria-label={product.name}>
  <header class="pack__head">
    <h3 class="pack__name">{product.name}</h3>
    {#if product.tag}
      <Badge variant="credit">{product.tag}</Badge>
    {/if}
  </header>

  <div class="pack__price">
    <span class="pack__amount">{formatUsd(product.priceMicroUSD)}</span>
    {#if isPass}<span class="pack__period">one-time</span>{/if}
  </div>

  <p class="pack__grant">
    Adds <strong>{formatGrant(product)}</strong> credit
    {#if bonus > 0}
      <span class="pack__bonus">incl. {formatUsd(bonus)} bonus</span>
    {/if}
  </p>

  <p class="pack__blurb">{product.blurb}</p>

  <div class="pack__cta">
    <Button variant={product.featured ? 'primary' : 'secondary'} block disabled={busy} onclick={() => onbuy?.(product)}>
      {cta}
    </Button>
  </div>
</article>

<style>
  .pack {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-4);
    background: var(--bg-elev);
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
    transition: border-color var(--d-fast) var(--ease), transform var(--d-fast) var(--ease);
  }
  .pack:hover {
    border-color: color-mix(in srgb, var(--accent) 40%, var(--border));
  }
  .pack--featured {
    border-color: color-mix(in srgb, var(--accent) 60%, var(--border));
    box-shadow: 0 0 0 1px color-mix(in srgb, var(--accent) 40%, transparent) inset;
  }

  .pack__head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
  }
  .pack__name {
    margin: 0;
    font-size: var(--fs-md);
    font-weight: 600;
    color: var(--text);
  }

  .pack__price {
    display: flex;
    align-items: baseline;
    gap: var(--sp-1);
  }
  .pack__amount {
    font-size: var(--fs-xl);
    font-weight: 600;
    line-height: var(--lh-tight);
    color: var(--text);
  }
  .pack__period {
    font-size: var(--fs-sm);
    color: var(--text-dim);
  }

  .pack__grant {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }
  .pack__grant strong {
    color: var(--ok);
    font-weight: 600;
  }
  .pack__bonus {
    display: inline-block;
    margin-left: var(--sp-1);
    color: var(--ok);
  }

  .pack__blurb {
    margin: 0;
    flex: 1;
    font-size: var(--fs-xs);
    color: var(--text-dim);
    line-height: var(--lh);
  }

  .pack__cta {
    margin-top: var(--sp-1);
  }
</style>
