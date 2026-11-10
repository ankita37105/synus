<script lang="ts">
  import { goto } from '$app/navigation';
  import Button from '$lib/components/Button.svelte';
  import Input from '$lib/components/Input.svelte';
  import { register, isValidEmail, AuthError } from '../session';

  const MIN_PW = 8;

  let email = $state('');
  let password = $state('');
  let confirm = $state('');
  let emailErr = $state('');
  let pwErr = $state('');
  let confirmErr = $state('');
  let formErr = $state('');
  let loading = $state(false);

  function validate(): boolean {
    emailErr = !email.trim() ? 'Email is required.' : !isValidEmail(email) ? 'Enter a valid email.' : '';
    pwErr = !password
      ? 'Password is required.'
      : password.length < MIN_PW
        ? `Use at least ${MIN_PW} characters.`
        : '';
    confirmErr = confirm !== password ? 'Passwords do not match.' : '';
    return !emailErr && !pwErr && !confirmErr;
  }

  async function submit() {
    if (loading) return;
    formErr = '';
    if (!validate()) return;

    loading = true;
    try {
      await register(email.trim(), password);
      await goto('/dashboard/chat', { replaceState: true });
    } catch (e) {
      formErr = e instanceof AuthError ? e.message : 'Could not create your account. Please try again.';
      loading = false;
    }
  }
</script>

<svelte:head>
  <title>Create account · Nexus</title>
</svelte:head>

<h1 class="auth-title">Create your account</h1>
<p class="auth-sub">Spin up AI agents that run around the clock.</p>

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
    placeholder="At least {MIN_PW} characters"
    autocomplete="new-password"
    required
    bind:value={password}
    error={pwErr}
    oninput={() => (pwErr = '')}
  />
  <Input
    label="Confirm password"
    type="password"
    name="confirm"
    placeholder="Re-enter your password"
    autocomplete="new-password"
    required
    bind:value={confirm}
    error={confirmErr}
    oninput={() => (confirmErr = '')}
    onenter={() => void submit()}
  />

  {#if formErr}
    <p class="auth-form__err" role="alert">{formErr}</p>
  {/if}

  <Button type="submit" variant="primary" block {loading}>Create account</Button>
</form>

<p class="auth-switch">
  Already have an account? <a href="/login">Sign in</a>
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
