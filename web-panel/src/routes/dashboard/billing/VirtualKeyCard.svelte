<script lang="ts">
  import Badge from '$lib/components/Badge.svelte';
  import Button from '$lib/components/Button.svelte';
  import Spinner from '$lib/components/Spinner.svelte';
  import { generateVirtualKey, BillingError, type VirtualKey } from './billing';
  import { formatWhen } from './catalog';
  import { NEXUS_KEY_PREFIX } from '../connections/providers';

  // The account's virtual gateway key (sk-nexus-…). Point any OpenAI-compatible
  // client at the Nexus gateway with this key; requests are metered against the
  // credit balance above. The full secret is shown exactly once, right after it
  // is generated or rotated — afterwards only the last 4 characters are kept.
  interface Props {
    vkey: VirtualKey | null;
    loading?: boolean;
    error?: string;
    onretry?: () => void;
    /** Bubble a toast up to the page. */
    onnotify?: (variant: 'info' | 'ok' | 'warn' | 'err', message: string) => void;
    /** Share the newly generated key back so the page can update its state. */
    ongenerated?: (vkey: VirtualKey) => void;
  }
  let { vkey, loading = false, error = '', onretry, onnotify, ongenerated }: Props = $props();

  // Full secret held only in-memory, only until the user dismisses it.
  let revealed = $state('');
  let working = $state(false);
  let confirmingRotate = $state(false);
  let copied = $state(false);
  let copyTimer: ReturnType<typeof setTimeout> | undefined;

  const hasKey = $derived(!!vkey?.exists);
  const created = $derived(vkey?.createdAt ? formatWhen(vkey.createdAt) : '');
  const masked = $derived(`${NEXUS_KEY_PREFIX}•••• ${vkey?.last4 || '····'}`);

  async function generate(isRotate: boolean) {
    if (working) return;
    working = true;
    confirmingRotate = false;
    try {
      const next = await generateVirtualKey();
      revealed = next.secret ?? '';
      ongenerated?.(next);
      onnotify?.('ok', isRotate ? 'Key rotated. Copy the new one now.' : 'Key generated. Copy it now — it won’t be shown again.');
    } catch (e) {
      onnotify?.('err', e instanceof BillingError ? e.message : 'Could not generate a key. Please try again.');
    } finally {
      working = false;
    }
  }

  async function copy(value: string) {
    try {
      await navigator.clipboard.writeText(value);
      copied = true;
      clearTimeout(copyTimer);
      copyTimer = setTimeout(() => (copied = false), 1600);
    } catch {
      onnotify?.('warn', 'Couldn’t copy automatically — select the key and copy it manually.');
    }
  }

  function dismissReveal() {
    revealed = '';
  }

  $effect(() => () => clearTimeout(copyTimer));
</script>

<section class="vkey" aria-labelledby="vkey-title">
  <div class="vkey__head">
    <h2 class="vkey__title" id="vkey-title">Your virtual key</h2>
    <Badge variant="model">{NEXUS_KEY_PREFIX}…</Badge>
  </div>
  <p class="vkey__sub">
    Use this key with any OpenAI-compatible client to call the Nexus gateway. Requests are metered
    against your credit balance — no provider key of your own required.
  </p>

  {#if loading}
    <div class="vkey__state" role="status" aria-live="polite">
      <Spinner size="sm" />
      <span>Loading your key…</span>
    </div>
  {:else if error}
    <div class="vkey__state vkey__state--err" role="alert">
      <p class="vkey__err">{error}</p>
      <Button variant="secondary" onclick={() => onretry?.()}>Try again</Button>
    </div>
  {:else if revealed}
    <!-- One-time full reveal right after generate/rotate. -->
    <div class="vkey__reveal" role="status" aria-live="polite">
      <code class="vkey__secret">{revealed}</code>
      <div class="vkey__reveal-actions">
        <Button variant="primary" onclick={() => void copy(revealed)}>
          {copied ? 'Copied' : 'Copy key'}
        </Button>
        <Button variant="ghost" onclick={dismissReveal}>Done</Button>
      </div>
    </div>
    <p class="vkey__warn" role="alert">
      Store this somewhere safe. For your security, it won't be shown again.
    </p>
  {:else if hasKey}
    <div class="vkey__row">
      <span class="vkey__dot" aria-hidden="true"></span>
      <code class="vkey__mask">{masked}</code>
      {#if created}<span class="vkey__created">Created {created}</span>{/if}
    </div>

    {#if confirmingRotate}
      <div class="vkey__confirm" role="group" aria-label="Confirm rotate">
        <p class="vkey__confirm-text">
          Rotating replaces this key immediately. Anything using the old key will stop working.
        </p>
        <div class="vkey__confirm-actions">
          <Button variant="danger" loading={working} onclick={() => void generate(true)}>Rotate key</Button>
          <Button variant="ghost" disabled={working} onclick={() => (confirmingRotate = false)}>Cancel</Button>
        </div>
      </div>
    {:else}
      <div class="vkey__actions">
        <Button variant="secondary" onclick={() => (confirmingRotate = true)}>Rotate key</Button>
      </div>
    {/if}
  {:else}
    <div class="vkey__empty">
      <p class="vkey__empty-text">You don't have a virtual key yet. Generate one to start calling the gateway.</p>
      <Button variant="primary" loading={working} onclick={() => void generate(false)}>Generate key</Button>
    </div>
  {/if}
</section>

<style>
  .vkey {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-5);
    background: var(--bg-elev);
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
  }
  .vkey__head {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
  }
  .vkey__title {
    margin: 0;
    font-size: var(--fs-lg);
    font-weight: 600;
    color: var(--text);
  }
  .vkey__sub {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
    max-width: 60ch;
  }

  .vkey__row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    min-height: 44px;
    padding: var(--sp-1) var(--sp-3);
    background: var(--bg-input);
    border-radius: var(--r-md);
  }
  .vkey__dot {
    flex: none;
    width: 8px;
    height: 8px;
    border-radius: var(--r-full);
    background: var(--ok);
    box-shadow: 0 0 0 4px color-mix(in srgb, var(--ok) 22%, transparent);
  }
  .vkey__mask {
    flex: 1;
    min-width: 0;
    font-family: var(--font);
    font-size: var(--fs-sm);
    letter-spacing: 0.06em;
    color: var(--text);
  }
  .vkey__created {
    flex: none;
    font-size: var(--fs-xs);
    color: var(--text-dim);
    white-space: nowrap;
  }

  .vkey__actions,
  .vkey__confirm-actions,
  .vkey__reveal-actions {
    display: flex;
    gap: var(--sp-2);
  }

  .vkey__reveal {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-3);
    background: var(--bg-input);
    border: 1px solid color-mix(in srgb, var(--accent) 45%, transparent);
    border-radius: var(--r-md);
  }
  .vkey__secret {
    flex: 1;
    min-width: 0;
    overflow-x: auto;
    white-space: nowrap;
    font-family: var(--font);
    font-size: var(--fs-sm);
    color: var(--text);
    user-select: all;
  }
  .vkey__reveal-actions {
    flex: none;
  }

  .vkey__warn {
    margin: 0;
    padding: var(--sp-2) var(--sp-3);
    background: color-mix(in srgb, var(--warn) 14%, transparent);
    border: 1px solid color-mix(in srgb, var(--warn) 45%, transparent);
    border-radius: var(--r-md);
    color: var(--warn);
    font-size: var(--fs-xs);
    line-height: var(--lh);
  }

  .vkey__confirm {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3);
    background: var(--bg-input);
    border-radius: var(--r-md);
  }
  .vkey__confirm-text {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }

  .vkey__empty {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-3);
    flex-wrap: wrap;
  }
  .vkey__empty-text {
    margin: 0;
    flex: 1;
    min-width: 220px;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }

  .vkey__state {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    color: var(--text-dim);
    font-size: var(--fs-sm);
  }
  .vkey__state--err {
    flex-direction: column;
    align-items: flex-start;
  }
  .vkey__err {
    margin: 0;
    color: var(--err);
  }

  @media (max-width: 520px) {
    .vkey__reveal {
      flex-direction: column;
      align-items: stretch;
    }
    .vkey__reveal-actions {
      justify-content: flex-end;
    }
  }
</style>
