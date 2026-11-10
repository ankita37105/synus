<script lang="ts">
  import { onMount } from 'svelte';
  import { goto } from '$app/navigation';
  import { getSession } from './session';

  // Auth-group layout: a single centered card on the app background. Distinct
  // from the main two-pane shell — sign-in has no sidebar. If the visitor is
  // already authenticated, skip straight to the chat view.
  let { children } = $props();

  let ready = $state(false);

  onMount(() => {
    if (getSession()) {
      void goto('/dashboard/chat', { replaceState: true });
      return;
    }
    ready = true;
  });
</script>

<div class="auth">
  <div class="auth__card" role="main">
    <header class="auth__brand">
      <span class="auth__dot" aria-hidden="true"></span>
      <span class="auth__name">Nexus</span>
    </header>

    {#if ready}
      {@render children()}
    {/if}
  </div>
  <p class="auth__foot">Bring your own keys, or go metered. Your agents, 24/7.</p>
</div>

<style>
  .auth {
    display: flex;
    flex: 1 1 auto;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: var(--sp-5);
    min-height: 100%;
    padding: var(--sp-5);
    background: var(--bg);
  }

  .auth__card {
    width: 100%;
    max-width: 380px;
    padding: var(--sp-6);
    background: var(--bg-elev);
    border: 1px solid var(--border);
    border-radius: var(--r-lg);
    box-shadow: var(--sh-2);
  }

  .auth__brand {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: var(--sp-2);
    margin-bottom: var(--sp-5);
  }
  .auth__dot {
    width: 12px;
    height: 12px;
    border-radius: var(--r-full);
    background: var(--accent);
    box-shadow: 0 0 0 5px color-mix(in srgb, var(--accent) 22%, transparent);
  }
  .auth__name {
    font-size: var(--fs-xl);
    font-weight: 600;
    color: var(--text);
  }

  .auth__foot {
    margin: 0;
    color: var(--text-dim);
    font-size: var(--fs-xs);
    text-align: center;
  }
</style>
