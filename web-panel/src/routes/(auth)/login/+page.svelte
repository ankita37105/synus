<script lang="ts">
  import { goto } from '$app/navigation';
  import Button from '$lib/components/Button.svelte';
  import Input from '$lib/components/Input.svelte';
  import { login, isValidEmail, AuthError } from '../session';

  let email = $state('');
  let password = $state('');
  let emailErr = $state('');
  let pwErr = $state('');
  let formErr = $state('');
  let loading = $state(false);

  function validate(): boolean {
    emailErr = !email.trim() ? 'Email is required.' : !isValidEmail(email) ? 'Enter a valid email.' : '';
    pwErr = !password ? 'Password is required.' : '';
    return !emailErr && !pwErr;
  }

  async function submit() {
    if (loading) return;
    formErr = '';
    if (!validate()) return;

    loading = true;
    try {
      await login(email.trim(), password);
      await goto('/dashboard/chat', { replaceState: true });
    } catch (e) {
      formErr = e instanceof AuthError ? e.message : 'Could not sign in. Please try again.';
      loading = false;
    }
  }
</script>

<svelte:head>
  <title>Sign in · Nexus</title>
</svelte:head>

<h1 class="auth-title">Sign in</h1>
<p class="auth-sub">Welcome back. Pick up where your agents left off.</p>

<form class="auth-form" onsubmit={(e) => { e.preventDefault(); void submit(); }} novalidate>
  <Input
    label="Email"
    type="email"
    name="email"
    placeholder="you@example.com"
    autocomplete="email"
    required
    bind:value={email}
    error={emailErr}
    oninput={() => (emailErr = '')}
  />
  <Input
    label="Password"
    type="password"
    name="password"
    placeholder="Your password"
    autocomplete="current-password"
    required
    bind:value={password}
    error={pwErr}
    oninput={() => (pwErr = '')}
    onenter={() => void submit()}
  />

  {#if formErr}
    <p class="auth-form__err" role="alert">{formErr}</p>
  {/if}

  <Button type="submit" variant="primary" block {loading}>Sign in</Button>
</form>

<p class="auth-switch">
  New to Nexus? <a href="/register">Create an account</a>
</p>

<style>
  .auth-title {
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-xl);
    font-weight: 600;
    color: var(--text);
    text-align: center;
  }
  .auth-sub {
    margin: 0 0 var(--sp-5);
    font-size: var(--fs-sm);
    color: var(--text-dim);
    text-align: center;
  }
  .auth-form {
    display: flex;
    flex-direction: column;
    gap: var(--sp-4);
  }
  .auth-form__err {
    margin: 0;
    padding: var(--sp-2) var(--sp-3);
    background: color-mix(in srgb, var(--err) 14%, transparent);
    border: 1px solid color-mix(in srgb, var(--err) 45%, transparent);
    border-radius: var(--r-md);
    color: var(--err);
    font-size: var(--fs-sm);
  }
  .auth-switch {
    margin: var(--sp-5) 0 0;
    font-size: var(--fs-sm);
    color: var(--text-dim);
    text-align: center;
  }
  .auth-switch a {
    color: var(--accent);
    font-weight: 500;
    text-decoration: none;
  }
  .auth-switch a:hover {
    color: var(--accent-hover);
    text-decoration: underline;
  }
</style>
