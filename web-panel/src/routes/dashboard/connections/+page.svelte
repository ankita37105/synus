<script lang="ts">
  import { onMount } from 'svelte';
  import Button from '$lib/components/Button.svelte';
  import Spinner from '$lib/components/Spinner.svelte';
  import Toast from '$lib/components/Toast.svelte';
  import ProviderCard from './ProviderCard.svelte';
  import NexusKeySection from './NexusKeySection.svelte';
  import AddKeyModal from './AddKeyModal.svelte';
  import { PROVIDERS, type Provider, providerLabel } from './providers';
  import { listKeys, deleteKey, KeyError, type StoredKey } from './keys';

  // The key vault: a Nexus credit-key section plus a BYOK card per provider.
  // All state is held here; children are presentational and call back up.

  let keys = $state<StoredKey[]>([]);
  let loading = $state(true);
  let loadError = $state('');

  // Add-key modal state.
  let addOpen = $state(false);
  let addProvider = $state<Provider | null>(null);

  // Lightweight toast queue.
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

  const nexusKeys = $derived(keys.filter((k) => k.kind === 'nexus'));
  const byokKeys = $derived(keys.filter((k) => k.kind === 'byok'));
  function keysFor(providerId: string): StoredKey[] {
    return byokKeys.filter((k) => k.provider === providerId);
  }
  const byokCount = $derived(byokKeys.length);

  async function load() {
    loading = true;
    loadError = '';
    try {
      keys = await listKeys();
    } catch (e) {
      loadError = e instanceof KeyError ? e.message : 'Could not load your keys.';
    } finally {
      loading = false;
    }
  }

  onMount(load);

  function openAdd(provider: Provider) {
    addProvider = provider;
    addOpen = true;
  }

  function onKeySaved(key: StoredKey) {
    keys = [...keys, key];
    toast('ok', `${providerLabel(key.provider)} key saved.`);
  }

  function onNexusApplied(key: StoredKey) {
    keys = [...keys, key];
    toast('ok', 'Nexus credit key applied. You can now run metered models.');
  }

  async function removeKey(key: StoredKey) {
    const prev = keys;
    // Optimistic removal; restore on failure.
    keys = keys.filter((k) => k.id !== key.id);
    try {
      await deleteKey(key.id);
      toast('info', 'Key removed.');
    } catch (e) {
      keys = prev;
      toast('err', e instanceof KeyError ? e.message : 'Could not remove the key.');
    }
  }
</script>

<svelte:head>
  <title>Connections · Nexus</title>
</svelte:head>

<div class="page">
  <header class="page__head">
    <div>
      <h1 class="page__title">Connections</h1>
      <p class="page__sub">
        Bring your own provider keys, or apply a purchased Nexus credit key. Keys are stored
        encrypted and used only to run your requests.
      </p>
    </div>
    {#if !loading && !loadError}
      <span class="page__count">
        {byokCount} provider key{byokCount === 1 ? '' : 's'}
      </span>
    {/if}
  </header>

  {#if loading}
    <div class="state" role="status" aria-live="polite">
      <Spinner size="md" />
      <span>Loading your connections…</span>
    </div>
  {:else if loadError}
    <div class="state state--err" role="alert">
      <p class="state__msg">{loadError}</p>
      <Button variant="secondary" onclick={() => void load()}>Try again</Button>
    </div>
  {:else}
    <NexusKeySection keys={nexusKeys} onapplied={onNexusApplied} ondelete={removeKey} />

    <section class="byok" aria-labelledby="byok-title">
      <div class="byok__head">
        <h2 class="byok__title" id="byok-title">Your provider keys</h2>
        <p class="byok__sub">Add a key per provider to route requests straight to your account.</p>
      </div>
      <div class="byok__grid">
        {#each PROVIDERS as provider (provider.id)}
          <ProviderCard {provider} keys={keysFor(provider.id)} onadd={openAdd} ondelete={removeKey} />
        {/each}
      </div>
    </section>
  {/if}
</div>

<AddKeyModal bind:open={addOpen} provider={addProvider} onsaved={onKeySaved} />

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

  .page__head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: var(--sp-4);
  }
  .page__title {
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-xl);
    font-weight: 600;
    color: var(--text);
  }
  .page__sub {
    margin: 0;
    max-width: 60ch;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }
  .page__count {
    flex: none;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    white-space: nowrap;
  }

  .state {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-6);
    color: var(--text-dim);
    font-size: var(--fs-sm);
  }
  .state--err {
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-3);
    background: var(--bg-elev);
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
  }
  .state__msg {
    margin: 0;
    color: var(--err);
  }

  .byok {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
  }
  .byok__title {
    margin: 0;
    font-size: var(--fs-lg);
    font-weight: 600;
    color: var(--text);
  }
  .byok__sub {
    margin: 2px 0 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
  }
  .byok__grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
    gap: var(--sp-4);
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
    .page {
      padding: var(--sp-5) var(--sp-4);
    }
    .page__head {
      flex-direction: column;
    }
  }
</style>
