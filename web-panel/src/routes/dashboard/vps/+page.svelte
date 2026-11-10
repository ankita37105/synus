<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import Button from '$lib/components/Button.svelte';
  import Input from '$lib/components/Input.svelte';
  import Textarea from '$lib/components/Textarea.svelte';
  import Badge from '$lib/components/Badge.svelte';
  import Spinner from '$lib/components/Spinner.svelte';
  import Toast from '$lib/components/Toast.svelte';
  import {
    getNode,
    activateNode,
    isValidHost,
    isValidPort,
    stepState,
    VPS_STEPS,
    VpsError,
    type VpsNode
  } from './vps';

  // "24/7 Cloud Brain" — connect a cheap VPS the user already owns. We POST its
  // SSH details once; nx-hub's provisioner docker-runs the (non-obfuscated) node
  // image, and we reflect progress through a 3-step bar by polling GET /api/vps.

  // ---- Form state ----
  let ip = $state('');
  let port = $state('22');
  let authMethod = $state<'password' | 'key'>('password');
  let secret = $state('');

  let ipError = $state('');
  let portError = $state('');
  let secretError = $state('');

  // ---- Node / lifecycle state ----
  let node = $state<VpsNode | null>(null);
  let loading = $state(true); // initial GET
  let submitting = $state(false); // POST in flight
  let pollTimer: ReturnType<typeof setTimeout> | null = null;

  // ---- Toasts ----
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

  // A node is still being provisioned while it is not active and not errored.
  const provisioning = $derived(
    !!node && node.status !== 'active' && node.status !== 'error'
  );
  const steps = $derived(node ? stepState(node.status) : { active: -1, done: -1, failed: false });
  const portNum = $derived(Number(port));
  const secretLabel = $derived(authMethod === 'password' ? 'Root password' : 'SSH private key');

  function stopPolling() {
    if (pollTimer) {
      clearTimeout(pollTimer);
      pollTimer = null;
    }
  }

  // Poll while provisioning; back off gently to stay light on the 4 GB box.
  async function poll() {
    try {
      const next = await getNode();
      node = next;
      if (next && next.status === 'active') {
        toast('ok', 'Your 24/7 Cloud Brain is online.');
        return; // stop — done
      }
      if (next && next.status === 'error') {
        toast('err', next.detail || 'Provisioning failed. Please check your server and retry.');
        return; // stop — failed
      }
    } catch {
      // Transient read error — keep polling; the next tick may recover.
    }
    if (node && node.status !== 'active' && node.status !== 'error') {
      pollTimer = setTimeout(() => void poll(), 2500);
    }
  }

  function startPolling() {
    stopPolling();
    pollTimer = setTimeout(() => void poll(), 2000);
  }

  onMount(async () => {
    try {
      node = await getNode();
      if (node && node.status !== 'active' && node.status !== 'error') startPolling();
    } catch (e) {
      toast('err', e instanceof VpsError ? e.message : 'Could not load your cloud brain.');
    } finally {
      loading = false;
    }
  });

  onDestroy(stopPolling);

  function validate(): boolean {
    ipError = isValidHost(ip) ? '' : 'Enter a valid IP address or hostname.';
    portError = isValidPort(portNum) ? '' : 'Port must be between 1 and 65535.';
    secretError = secret.trim().length === 0 ? `${secretLabel} is required.` : '';
    return !ipError && !portError && !secretError;
  }

  async function activate() {
    if (submitting) return;
    if (!validate()) return;
    submitting = true;
    try {
      node = await activateNode(ip, portNum, secret);
      secret = ''; // never keep the credential around once it's sent
      toast('info', 'Setup started — connecting to your server.');
      if (node.status !== 'active' && node.status !== 'error') startPolling();
    } catch (e) {
      toast('err', e instanceof VpsError ? e.message : 'Could not start setup. Please try again.');
    } finally {
      submitting = false;
    }
  }

  function reconfigure() {
    stopPolling();
    node = null;
    secret = '';
  }

  function statusTone(): 'ok' | 'warn' | 'err' | 'accent' {
    if (!node) return 'accent';
    if (node.status === 'active') return 'ok';
    if (node.status === 'error') return 'err';
    return 'accent';
  }
  function statusLabel(): string {
    if (!node) return '';
    switch (node.status) {
      case 'active':
        return 'Online · 24/7';
      case 'error':
        return 'Setup failed';
      default:
        return 'Setting up…';
    }
  }
</script>

<svelte:head>
  <title>Cloud Brain · Nexus</title>
</svelte:head>

<div class="page">
  <header class="page__head">
    <div>
      <h1 class="page__title">24/7 Cloud Brain</h1>
      <p class="page__sub">
        Connect a cheap VPS you already own and Nexus will run your agents on it around the
        clock. We open a secure SSH session, start the node image, and keep it in sync — nothing
        is installed on your machine.
      </p>
    </div>
    {#if node}
      <Badge variant="status" tone={statusTone()}>{statusLabel()}</Badge>
    {/if}
  </header>

  {#if loading}
    <div class="state" role="status" aria-live="polite">
      <Spinner size="md" />
      <span>Loading your cloud brain…</span>
    </div>
  {:else if node}
    <!-- Provisioning / active view -->
    <section class="card" aria-labelledby="status-title">
      <div class="card__head">
        <h2 class="card__title" id="status-title">
          {#if node.status === 'active'}
            Cloud brain is live
          {:else if node.status === 'error'}
            Setup didn’t finish
          {:else}
            Setting up your cloud brain
          {/if}
        </h2>
        <p class="card__sub">
          {node.ip}
        </p>
      </div>

      <ol class="steps" aria-label="Setup progress">
        {#each VPS_STEPS as step, i (step.key)}
          {@const isDone = i <= steps.done}
          {@const isActive = i === steps.active}
          {@const isFailed = steps.failed && i === steps.done + 1}
          <li
            class="step"
            class:step--done={isDone}
            class:step--active={isActive}
            class:step--failed={isFailed}
            aria-current={isActive ? 'step' : undefined}
          >
            <span class="step__marker" aria-hidden="true">
              {#if isDone}
                ✓
              {:else if isFailed}
                ✕
              {:else if isActive}
                <Spinner size="sm" />
              {:else}
                {i + 1}
              {/if}
            </span>
            <span class="step__text">
              <span class="step__label">{step.label}</span>
              <span class="step__hint">{step.hint}</span>
            </span>
          </li>
        {/each}
      </ol>

      {#if node.status === 'error'}
        <p class="card__err" role="alert">
          {node.detail || 'Something went wrong while provisioning. Check your server details.'}
        </p>
        <div class="card__actions">
          <Button variant="secondary" onclick={reconfigure}>Try different details</Button>
        </div>
      {:else if node.status === 'active'}
        <p class="card__ok">
          Your agents now run continuously on this server. You can close this tab — work keeps
          going and syncs back here.
        </p>
        <div class="card__actions">
          <Button variant="ghost" onclick={reconfigure}>Connect a different server</Button>
        </div>
      {:else}
        <p class="card__note" aria-live="polite">
          This usually takes under a minute. You can leave this page — setup continues on its own.
        </p>
      {/if}
    </section>
  {:else}
    <!-- Activation form -->
    <section class="card" aria-labelledby="form-title">
      <div class="card__head">
        <h2 class="card__title" id="form-title">Connect your server</h2>
        <p class="card__sub">
          Your credential is sent once over an encrypted connection, used to start the node, and
          never stored in plain text.
        </p>
      </div>

      <form
        class="form"
        onsubmit={(e) => {
          e.preventDefault();
          void activate();
        }}
      >
        <div class="form__row">
          <div class="form__ip">
            <Input
              label="Server IP or hostname"
              placeholder="203.0.113.10"
              bind:value={ip}
              error={ipError}
              required
              autocomplete="off"
              name="ip"
            />
          </div>
          <div class="form__port">
            <Input
              label="SSH port"
              type="number"
              placeholder="22"
              bind:value={port}
              error={portError}
              required
              autocomplete="off"
              name="ssh_port"
            />
          </div>
        </div>

        <div class="auth">
          <span class="auth__label">Authenticate with</span>
          <div class="auth__toggle" role="radiogroup" aria-label="Authentication method">
            <button
              type="button"
              class="auth__opt"
              class:auth__opt--on={authMethod === 'password'}
              role="radio"
              aria-checked={authMethod === 'password'}
              onclick={() => {
                authMethod = 'password';
                secretError = '';
              }}
            >
              Root password
            </button>
            <button
              type="button"
              class="auth__opt"
              class:auth__opt--on={authMethod === 'key'}
              role="radio"
              aria-checked={authMethod === 'key'}
              onclick={() => {
                authMethod = 'key';
                secretError = '';
              }}
            >
              SSH key
            </button>
          </div>
        </div>

        {#if authMethod === 'password'}
          <Input
            label={secretLabel}
            type="password"
            placeholder="••••••••••"
            bind:value={secret}
            error={secretError}
            required
            autocomplete="off"
            name="secret"
          />
        {:else}
          <Textarea
            label={secretLabel}
            placeholder={'-----BEGIN OPENSSH PRIVATE KEY-----\n…'}
            bind:value={secret}
            error={secretError}
            required
            rows={4}
            maxRows={10}
            name="secret"
          />
        {/if}

        <div class="form__actions">
          <Button type="submit" variant="primary" loading={submitting} block>
            Activate 24/7 Cloud Brain
          </Button>
        </div>
        <p class="form__fine">
          Need a server? Any 1 vCPU / 1 GB VPS works — the node image is intentionally light.
        </p>
      </form>
    </section>
  {/if}
</div>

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
    max-width: 680px;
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
    max-width: 58ch;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }

  .state {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: var(--sp-6);
    color: var(--text-dim);
    font-size: var(--fs-sm);
  }

  .card {
    display: flex;
    flex-direction: column;
    gap: var(--sp-5);
    background: var(--bg-elev);
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
    box-shadow: var(--sh-1);
    padding: var(--sp-5);
  }
  .card__head {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .card__title {
    margin: 0;
    font-size: var(--fs-lg);
    font-weight: 600;
    color: var(--text);
  }
  .card__sub {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    line-height: var(--lh);
  }
  .card__note {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
  }
  .card__ok {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--text);
  }
  .card__err {
    margin: 0;
    font-size: var(--fs-sm);
    color: var(--err);
  }
  .card__actions {
    display: flex;
    gap: var(--sp-3);
  }

  /* 3-step progress bar */
  .steps {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0;
  }
  .step {
    position: relative;
    display: flex;
    align-items: flex-start;
    gap: var(--sp-3);
    padding-bottom: var(--sp-4);
  }
  /* connector line between markers */
  .step:not(:last-child)::before {
    content: '';
    position: absolute;
    left: 13px;
    top: 28px;
    bottom: 0;
    width: 2px;
    background: var(--border);
  }
  .step--done:not(:last-child)::before {
    background: var(--ok);
  }
  .step:last-child {
    padding-bottom: 0;
  }
  .step__marker {
    position: relative;
    z-index: 1;
    flex: none;
    width: 28px;
    height: 28px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border-radius: var(--r-full);
    background: var(--bg-input);
    color: var(--text-dim);
    border: 1px solid var(--border);
    font-size: var(--fs-sm);
    font-weight: 600;
  }
  .step--active .step__marker {
    border-color: var(--accent);
    color: var(--accent);
    background: color-mix(in srgb, var(--accent) 14%, transparent);
  }
  .step--done .step__marker {
    background: var(--ok);
    border-color: var(--ok);
    color: #0e1621;
  }
  .step--failed .step__marker {
    background: var(--err);
    border-color: var(--err);
    color: #ffffff;
  }
  .step__text {
    display: flex;
    flex-direction: column;
    gap: 2px;
    padding-top: 3px;
  }
  .step__label {
    font-size: var(--fs-sm);
    font-weight: 600;
    color: var(--text);
  }
  .step__hint {
    font-size: var(--fs-xs);
    color: var(--text-dim);
  }
  .step--active .step__label {
    color: var(--accent);
  }

  /* form */
  .form {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
  }
  .form__row {
    display: flex;
    gap: var(--sp-3);
  }
  .form__ip {
    flex: 1 1 auto;
  }
  .form__port {
    flex: 0 0 120px;
  }
  .form__actions {
    margin-top: var(--sp-1);
  }
  .form__fine {
    margin: 0;
    font-size: var(--fs-xs);
    color: var(--text-dim);
  }

  .auth {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }
  .auth__label {
    font-size: var(--fs-sm);
    font-weight: 500;
    color: var(--text-dim);
  }
  .auth__toggle {
    display: inline-flex;
    gap: var(--sp-1);
    padding: 3px;
    background: var(--bg-input);
    border-radius: var(--r-md);
    width: fit-content;
  }
  .auth__opt {
    appearance: none;
    border: none;
    background: transparent;
    color: var(--text-dim);
    font-family: var(--font);
    font-size: var(--fs-sm);
    font-weight: 500;
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--r-sm);
    cursor: pointer;
    transition:
      background var(--d-fast) var(--ease),
      color var(--d-fast) var(--ease);
  }
  .auth__opt--on {
    background: var(--bg-elev);
    color: var(--text);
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
    .form__row {
      flex-direction: column;
    }
    .form__port {
      flex: 1 1 auto;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .auth__opt {
      transition: none;
    }
  }
</style>
