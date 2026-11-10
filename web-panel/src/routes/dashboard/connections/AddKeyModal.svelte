<script lang="ts">
  import Modal from '$lib/components/Modal.svelte';
  import Input from '$lib/components/Input.svelte';
  import Button from '$lib/components/Button.svelte';
  import { addProviderKey, KeyError, type StoredKey } from './keys';
  import { looksValidForProvider, type Provider } from './providers';

  // Add a BYOK key for a single, preset provider. Opened from a ProviderCard,
  // so the provider is fixed — no provider picker needed. The secret is
  // write-only: once saved, the server returns only a masked key.
  interface Props {
    provider: Provider | null;
    open?: boolean;
    onsaved?: (key: StoredKey) => void;
    onclose?: () => void;
  }
  let { provider, open = $bindable(false), onsaved, onclose }: Props = $props();

  let secret = $state('');
  let fieldErr = $state('');
  let formErr = $state('');
  let saving = $state(false);

  // Soft, non-blocking hint when the pasted key does not match the expected
  // prefix for this provider.
  const prefixWarning = $derived(
    provider && secret.trim() && !looksValidForProvider(provider.id, secret)
      ? `This does not look like a ${provider.label} key (expected ${provider.hintPrefix}…). You can still save it.`
      : ''
  );

  // Reset transient state each time the modal opens.
  $effect(() => {
    if (open) {
      secret = '';
      fieldErr = '';
      formErr = '';
      saving = false;
    }
  });

  function requestClose() {
    if (saving) return;
    open = false;
    onclose?.();
  }

  async function save() {
    if (saving || !provider) return;
    formErr = '';
    fieldErr = '';
    if (!secret.trim()) {
      fieldErr = 'Paste your API key to continue.';
      return;
    }
    saving = true;
    try {
      const key = await addProviderKey(provider.id, secret);
      onsaved?.(key);
      open = false;
    } catch (e) {
      formErr = e instanceof KeyError ? e.message : 'Could not save the key. Please try again.';
      saving = false;
    }
  }
</script>

<Modal bind:open title={provider ? `Add ${provider.label} key` : 'Add key'} onclose={requestClose}>
  {#if provider}
    <form class="add-key" onsubmit={(e) => { e.preventDefault(); void save(); }} novalidate>
      <p class="add-key__blurb">
        Paste a key you own with {provider.label}. Nexus stores it encrypted and uses it only to
        proxy your own requests — it is never shared.
        <a class="add-key__link" href={provider.consoleUrl} target="_blank" rel="noopener noreferrer">
          Get a key ↗
        </a>
      </p>

      <Input
        label={`${provider.label} API key`}
        type="password"
        placeholder={provider.placeholder}
        autocomplete="off"
        required
        bind:value={secret}
        error={fieldErr}
        oninput={() => (fieldErr = '')}
        onenter={() => void save()}
      />

      {#if prefixWarning}
        <p class="add-key__warn" role="status">{prefixWarning}</p>
      {/if}
      {#if formErr}
        <p class="add-key__err" role="alert">{formErr}</p>
      {/if}
    </form>
  {/if}

  {#snippet footer()}
    <Button variant="secondary" onclick={requestClose} disabled={saving}>Cancel</Button>
    <Button variant="primary" loading={saving} onclick={() => void save()}>Save key</Button>
  {/snippet}
</Modal>

<style>
  .add-key {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
  }
  .add-key__blurb {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }
  .add-key__link {
    color: var(--accent);
    font-weight: 500;
    text-decoration: none;
    white-space: nowrap;
  }
  .add-key__link:hover {
    color: var(--accent-hover);
    text-decoration: underline;
  }
  .add-key__warn {
    margin: 0;
    padding: var(--sp-2) var(--sp-3);
    background: color-mix(in srgb, var(--warn) 14%, transparent);
    border: 1px solid color-mix(in srgb, var(--warn) 45%, transparent);
    border-radius: var(--r-md);
    color: var(--warn);
    font-size: var(--fs-xs);
    line-height: var(--lh);
  }
  .add-key__err {
    margin: 0;
    padding: var(--sp-2) var(--sp-3);
    background: color-mix(in srgb, var(--err) 14%, transparent);
    border: 1px solid color-mix(in srgb, var(--err) 45%, transparent);
    border-radius: var(--r-md);
    color: var(--err);
    font-size: var(--fs-sm);
  }
</style>
