<script lang="ts">
  import { onMount } from 'svelte';
  import { goto } from '$app/navigation';
  import Toast from '$lib/components/Toast.svelte';
  import Badge from '$lib/components/Badge.svelte';
  import BalanceCard from './BalanceCard.svelte';
  import ProductCard from './ProductCard.svelte';
  import VirtualKeyCard from './VirtualKeyCard.svelte';
  import CheckoutModal from './CheckoutModal.svelte';
  import {
    getBalance,
    getVirtualKey,
    listOrders,
    getOrder,
    BillingError,
    type Balance,
    type VirtualKey,
    type Order,
    type OrderStatus
  } from './billing';
  import { CREDIT_PACKS, MONTHLY_PASSES, formatUsd, formatWhen, type Product } from './catalog';

  // Billing home: balance up top, the virtual gateway key, then prepaid credit
  // packs and passes, and recent orders. All state lives here; children are
  // presentational and bubble intents (top up, buy, generate) back up.

  const POLL_MS = 3000;
  const POLL_MAX_MS = 120_000;

  let orders = $state<Order[]>([]);
  let ordersLoading = $state(true);
  let ordersError = $state('');

  let balance = $state<Balance | null>(null);
  let balanceLoading = $state(true);
  let balanceError = $state('');

  let vkey = $state<VirtualKey | null>(null);
  let keyLoading = $state(true);
  let keyError = $state('');

  // Checkout modal.
  let checkoutOpen = $state(false);
  let checkoutProduct = $state<Product | null>(null);

  // Section to scroll to from the balance card's "Add credit".
  let topupEl = $state<HTMLElement | null>(null);

  // Lightweight toast queue (same pattern as the connections page).
  interface ToastItem {
    id: number;
    variant: 'info' | 'ok' | 'warn' | 'err';
    message: string;
  }
  let toasts = $state<ToastItem[]>([]);
  let toastSeq = 0;
  function toast(variant: ToastItem['variant'], message: string) {
    toasts = [...toasts, { id: ++toastSeq, variant, message }];
  }
  function dismissToast(id: number) {
    toasts = toasts.filter((t) => t.id !== id);
  }

  async function loadBalance() {
    balanceLoading = true;
    balanceError = '';
    try {
      balance = await getBalance();
    } catch (e) {
      balanceError = e instanceof BillingError ? e.message : 'Could not load your balance.';
    } finally {
      balanceLoading = false;
    }
  }

  async function loadKey() {
    keyLoading = true;
    keyError = '';
    try {
      vkey = await getVirtualKey();
    } catch (e) {
      keyError = e instanceof BillingError ? e.message : 'Could not load your key.';
    } finally {
      keyLoading = false;
    }
  }

  async function loadOrders() {
    ordersLoading = true;
    ordersError = '';
    try {
      orders = await listOrders();
    } catch (e) {
      ordersError = e instanceof BillingError ? e.message : 'Could not load your orders.';
    } finally {
      ordersLoading = false;
    }
  }

  function statusTone(s: OrderStatus): 'ok' | 'warn' | 'err' | 'neutral' {
    if (s === 'paid') return 'ok';
    if (s === 'pending') return 'warn';
    if (s === 'failed') return 'err';
    return 'neutral';
  }

  function formatPrice(o: Order): string {
    const major = (o.priceMinor / 100).toFixed(2);
    return o.currency ? `${major} ${o.currency}` : major;
  }

  // Buyer returning from the provider: ?order=<id>. Poll until it settles.
  let pollTimer: ReturnType<typeof setTimeout> | undefined;
  let destroyed = false;

  function clearOrderParam() {
    const url = new URL(window.location.href);
    if (!url.searchParams.has('order')) return;
    url.searchParams.delete('order');
    void goto(url.pathname + url.search + url.hash, { replaceState: true, noScroll: true, keepFocus: true });
  }

  function watchOrder(id: string) {
    const deadline = Date.now() + POLL_MAX_MS;
    toast('info', 'Confirming your payment…');
    const tick = async () => {
      if (destroyed) return;
      let order: Order | null = null;
      try {
        order = await getOrder(id);
      } catch (e) {
        if (e instanceof BillingError && e.status === 404) {
          toast('err', 'That order could not be found.');
          clearOrderParam();
          return;
        }
        // transient error: keep polling until the deadline
      }
      if (order && order.status !== 'pending') {
        if (order.status === 'paid') {
          toast('ok', `Payment received. ${formatUsd(order.creditMicroUSD)} credit added.`);
        } else if (order.status === 'failed') {
          toast('err', 'Payment failed. You have not been charged credit.');
        } else {
          toast('warn', 'This payment session expired. Please try again.');
        }
        void loadBalance();
        void loadOrders();
        clearOrderParam();
        return;
      }
      if (Date.now() >= deadline) {
        toast('info', 'Still waiting on the payment provider. Your credit will appear once it confirms.');
        void loadOrders();
        clearOrderParam();
        return;
      }
      pollTimer = setTimeout(() => void tick(), POLL_MS);
    };
    void tick();
  }

  onMount(() => {
    void loadBalance();
    void loadKey();
    void loadOrders();
    const orderId = new URL(window.location.href).searchParams.get('order');
    if (orderId) watchOrder(orderId);
    return () => {
      destroyed = true;
      if (pollTimer) clearTimeout(pollTimer);
    };
  });

  function scrollToTopup() {
    topupEl?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }

  function openCheckout(product: Product) {
    checkoutProduct = product;
    checkoutOpen = true;
  }

  function onKeyGenerated(next: VirtualKey) {
    vkey = next;
  }
</script>

<svelte:head>
  <title>Billing · Nexus</title>
</svelte:head>

<div class="page">
  <header class="page__head">
    <h1 class="page__title">Billing</h1>
    <p class="page__sub">
      Prepay for credit and run any supported model through your virtual key. Credits are drawn down
      only by metered gateway requests — bring-your-own-key traffic is always free.
    </p>
  </header>

  <BalanceCard
    {balance}
    loading={balanceLoading}
    error={balanceError}
    ontopup={scrollToTopup}
    onretry={() => void loadBalance()}
  />

  <VirtualKeyCard
    {vkey}
    loading={keyLoading}
    error={keyError}
    onretry={() => void loadKey()}
    onnotify={toast}
    ongenerated={onKeyGenerated}
  />

  <section class="shop" aria-labelledby="packs-title" bind:this={topupEl}>
    <div class="shop__head">
      <h2 class="shop__title" id="packs-title">Credit packs</h2>
      <p class="shop__sub">One-time top-ups. Pay once — credit never expires.</p>
    </div>
    <div class="shop__grid">
      {#each CREDIT_PACKS as product (product.id)}
        <ProductCard {product} onbuy={openCheckout} />
      {/each}
    </div>
  </section>

  <section class="shop" aria-labelledby="passes-title">
    <div class="shop__head">
      <h2 class="shop__title" id="passes-title">Passes</h2>
      <p class="shop__sub">A bigger bonus at a better rate. Billed once per purchase.</p>
    </div>
    <div class="shop__grid">
      {#each MONTHLY_PASSES as product (product.id)}
        <ProductCard {product} onbuy={openCheckout} />
      {/each}
    </div>
  </section>

  <section class="shop" aria-labelledby="orders-title">
    <div class="shop__head">
      <h2 class="shop__title" id="orders-title">Recent orders</h2>
    </div>
    {#if ordersLoading && orders.length === 0}
      <p class="shop__sub">Loading orders…</p>
    {:else if ordersError}
      <p class="orders__err" role="alert">{ordersError}</p>
    {:else if orders.length === 0}
      <p class="shop__sub">No orders yet.</p>
    {:else}
      <ul class="orders">
        {#each orders.slice(0, 10) as o (o.id)}
          <li class="order">
            <Badge variant="status" tone={statusTone(o.status)}>{o.status}</Badge>
            <span class="order__credit">{formatUsd(o.creditMicroUSD)} credit</span>
            <span class="order__price">{formatPrice(o)}</span>
            <span class="order__when">{formatWhen(o.createdAt)}</span>
          </li>
        {/each}
      </ul>
    {/if}
  </section>
</div>

<CheckoutModal
  bind:open={checkoutOpen}
  product={checkoutProduct}
  onnotify={toast}
  onpaid={() => {
    void loadBalance();
    void loadOrders();
  }}
/>

{#if toasts.length > 0}
  <div class="toasts" aria-live="polite">
    {#each toasts as t (t.id)}
      <Toast variant={t.variant} onclose={() => dismissToast(t.id)}>{t.message}</Toast>
    {/each}
  </div>
{/if}

<style>
  .page {
    display: flex;
    flex-direction: column;
    gap: var(--sp-5);
    width: 100%;
    max-width: 920px;
    margin: 0 auto;
    padding: var(--sp-6) var(--sp-5);
    overflow-y: auto;
  }

  .page__title {
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-xl);
    font-weight: 600;
    color: var(--text);
  }
  .page__sub {
    margin: 0;
    max-width: 62ch;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }

  .shop {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
    scroll-margin-top: var(--sp-5);
  }
  .shop__title {
    margin: 0;
    font-size: var(--fs-lg);
    font-weight: 600;
    color: var(--text);
  }
  .shop__sub {
    margin: 2px 0 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
  }
  .shop__grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
    gap: var(--sp-4);
    align-items: stretch;
  }

  .orders {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .order {
    display: grid;
    grid-template-columns: 110px 1fr auto auto;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-2) var(--sp-3);
    background: var(--bg-input);
    border-radius: var(--r-md);
    font-size: var(--fs-sm);
    color: var(--text);
  }
  .order__credit {
    font-weight: 500;
  }
  .order__price,
  .order__when {
    font-size: var(--fs-xs);
    color: var(--text-dim);
    white-space: nowrap;
  }
  .orders__err {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--err);
  }

  .toasts {
    position: fixed;
    right: var(--sp-4);
    bottom: var(--sp-4);
    z-index: 1100;
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
  }

  @media (max-width: 520px) {
    .order {
      grid-template-columns: auto 1fr;
    }
    .page {
      padding: var(--sp-5) var(--sp-4);
    }
  }
</style>
