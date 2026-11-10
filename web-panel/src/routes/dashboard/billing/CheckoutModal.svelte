<script lang="ts">
  import Modal from '$lib/components/Modal.svelte';
  import Button from '$lib/components/Button.svelte';
  import { startCheckout, fetchGateways, BillingError, type Gateway } from './billing';
  import { GATEWAYS, formatUsd, formatGrant, type Product } from './catalog';

  // Pick a payment gateway and start checkout for a chosen product. Gateway
  // availability is fetched from the server each time the modal opens. On a
  // hosted gateway the server returns a checkout URL we send the buyer to; in
  // dev free-credits mode the credit is granted immediately.
  interface Props {
    product: Product | null;
    open?: boolean;
    onclose?: () => void;
    /** Bubble a toast up to the page. */
    onnotify?: (variant: 'info' | 'ok' | 'warn' | 'err', message: string) => void;
    /** Called when credit was granted immediately (dev mode) so the page can refresh. */
    onpaid?: () => void;
  }
  let { product, open = $bindable(false), onclose, onnotify, onpaid }: Props = $props();

  let selected = $state<Gateway>('razorpay');
  let working = $state(false);
  let formErr = $state('');
  let loadingGw = $state(false);
  // Fallback until the server answers: everything disabled.
  let enabled = $state<Record<Gateway, boolean>>({ razorpay: false, nowpayments: false });
  let devFree = $state(false);

  const isPass = $derived(product?.kind === 'pass');
  const anyEnabled = $derived(enabled.razorpay || enabled.nowpayments);
  const canPay = $derived(!loadingGw && (anyEnabled || devFree));

  // Reset and load gateway availability each time the modal opens.
  $effect(() => {
    if (open) {
      working = false;
      formErr = '';
      selected = 'razorpay';
      enabled = { razorpay: false, nowpayments: false };
      devFree = false;
      void loadGateways();
    }
  });

  async function loadGateways() {
    loadingGw = true;
    try {
      const list = await fetchGateways();
      const next: Record<Gateway, boolean> = { razorpay: false, nowpayments: false };
      for (const g of list.gateways) next[g.id] = g.enabled;
      enabled = next;
      devFree = list.devFreeCredits;
      if (!next.razorpay && next.nowpayments) selected = 'nowpayments';
    } catch {
      // Fallback: all disabled, no dev mode.
    } finally {
      loadingGw = false;
    }
  }

  function requestClose() {
    if (working) return;
    open = false;
    onclose?.();
  }

  async function pay() {
    if (working || !product) return;
    // In dev free-credits mode no gateway needs to be enabled; send razorpay.
    const gateway: Gateway = anyEnabled ? selected : 'razorpay';
    if (anyEnabled && !enabled[selected]) {
      formErr = 'That payment method isn’t available. Choose another to continue.';
      return;
    }
    if (!anyEnabled && !devFree) {
      formErr = 'Payments are not enabled yet.';
      return;
    }
    formErr = '';
    working = true;
    try {
      const checkout = await startCheckout(product.id, gateway);
      if (checkout.status === 'completed') {
        const granted =
          checkout.grantedMicroUSD !== undefined ? ` ${formatUsd(checkout.grantedMicroUSD)} added.` : '';
        onnotify?.('ok', `Credit granted (dev mode).${granted}`);
        onpaid?.();
        open = false;
        onclose?.();
        return;
      }
      if (checkout.checkoutUrl) {
        // Hand off to the gateway's hosted page.
        window.location.assign(checkout.checkoutUrl);
        return;
      }
      onnotify?.('ok', 'Order created. Follow the payment prompt to finish.');
      open = false;
      onclose?.();
    } catch (e) {
      formErr = e instanceof BillingError ? e.message : 'Could not start checkout. Please try again.';
      working = false;
    }
  }
</script>

<Modal bind:open title={product ? `Buy ${product.name}` : 'Checkout'} onclose={requestClose}>
  {#if product}
    <div class="checkout">
      <div class="checkout__summary">
        <div class="checkout__line">
          <span class="checkout__label">{product.name}{isPass ? ' · billed once' : ''}</span>
          <span class="checkout__price">{formatUsd(product.priceMicroUSD)}</span>
        </div>
        <div class="checkout__line checkout__line--muted">
          <span>Credit added</span>
          <span>{formatGrant(product)}</span>
        </div>
      </div>

      <fieldset class="checkout__methods">
        <legend class="checkout__legend">Pay with</legend>
        {#each GATEWAYS as gw (gw.id)}
          {@const on = enabled[gw.id]}
          <label class="method" class:method--active={selected === gw.id && on} class:method--disabled={!on}>
            <input
              class="method__radio"
              type="radio"
              name="gateway"
              value={gw.id}
              checked={selected === gw.id}
              disabled={!on}
              onchange={() => (selected = gw.id)}
            />
            <span class="method__glyph" aria-hidden="true">{gw.glyph}</span>
            <span class="method__text">
              <span class="method__label">{gw.label}</span>
              <span class="method__methods">{gw.methods}</span>
            </span>
            {#if !on && !loadingGw}<span class="method__soon">Off</span>{/if}
          </label>
        {/each}
      </fieldset>

      {#if devFree}
        <p class="checkout__note">Dev mode: no payment taken. Credit is granted immediately.</p>
      {:else if !loadingGw && !anyEnabled}
        <p class="checkout__note">Payments are not enabled yet.</p>
      {/if}

      {#if formErr}
        <p class="checkout__err" role="alert">{formErr}</p>
      {/if}
    </div>
  {/if}

  {#snippet footer()}
    <Button variant="secondary" onclick={requestClose} disabled={working}>Cancel</Button>
    <Button variant="primary" loading={working} disabled={!canPay} onclick={() => void pay()}>
      {devFree && !anyEnabled ? 'Get credit' : 'Pay now'}
    </Button>
  {/snippet}
</Modal>

<style>
  .checkout {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
  }

  .checkout__summary {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3);
    background: var(--bg-input);
    border-radius: var(--r-md);
  }
  .checkout__line {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--sp-3);
    font-size: var(--fs-sm);
    color: var(--text);
  }
  .checkout__line--muted {
    font-size: var(--fs-xs);
    color: var(--text-dim);
  }
  .checkout__label {
    font-weight: 500;
  }
  .checkout__price {
    font-weight: 600;
  }

  .checkout__methods {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    margin: 0;
    padding: 0;
    border: none;
  }
  .checkout__legend {
    padding: 0 0 var(--sp-1);
    font-size: var(--fs-xs);
    color: var(--text-dim);
  }

  .method {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-height: 44px;
    padding: var(--sp-2) var(--sp-3);
    background: var(--bg-input);
    border: 1px solid transparent;
    border-radius: var(--r-md);
    cursor: pointer;
  }
  .method--active {
    border-color: var(--accent);
  }
  .method--disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }
  .method__radio {
    flex: none;
    width: 16px;
    height: 16px;
    accent-color: var(--accent);
  }
  .method__glyph {
    flex: none;
    width: 28px;
    height: 28px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--r-sm);
    background: var(--bg-elev);
    color: var(--text-dim);
    font-size: var(--fs-xs);
    font-weight: 600;
  }
  .method__text {
    display: flex;
    flex-direction: column;
    gap: 1px;
    flex: 1;
    min-width: 0;
  }
  .method__label {
    font-size: var(--fs-sm);
    font-weight: 500;
    color: var(--text);
  }
  .method__methods {
    font-size: var(--fs-xs);
    color: var(--text-dim);
  }
  .method__soon {
    flex: none;
    padding: 1px var(--sp-2);
    border-radius: var(--r-full);
    background: var(--bg-elev);
    color: var(--text-dim);
    font-size: var(--fs-xs);
    font-weight: 600;
  }

  .checkout__note {
    margin: 0;
    padding: var(--sp-2) var(--sp-3);
    background: var(--bg-input);
    border-radius: var(--r-md);
    color: var(--text-dim);
    font-size: var(--fs-xs);
  }

  .checkout__err {
    margin: 0;
    padding: var(--sp-2) var(--sp-3);
    background: color-mix(in srgb, var(--err) 14%, transparent);
    border: 1px solid color-mix(in srgb, var(--err) 45%, transparent);
    border-radius: var(--r-md);
    color: var(--err);
    font-size: var(--fs-sm);
  }
</style>
