<script lang="ts">
	import { api, errMessage } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';

	let name = $state('');
	let email = $state('');
	let password = $state('');
	let error = $state('');
	let busy = $state(false);

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (password.length < 8) {
			error = 'Use at least 8 characters for your password.';
			return;
		}
		busy = true;
		try {
			const r = await api.register({ name: name.trim(), email: email.trim(), password });
			password = '';
			await app.signIn(r.user);
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<svelte:head><title>Sign up · Synus</title></svelte:head>

<header class="text-center">
	<h1 class="text-title font-semibold tracking-tight">Create your account</h1>
	<p class="mt-2 text-sm text-muted">Free. Add a model key next and start chatting.</p>
</header>

<form class="mt-8 space-y-4" onsubmit={submit}>
	<Input label="Name" name="name" autocomplete="name" bind:value={name} required />
	<Input label="Email" type="email" name="email" autocomplete="email" bind:value={email} required />
	<Input label="Password" type="password" name="password" autocomplete="new-password" bind:value={password} hint="At least 8 characters." required />
	{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	<Button type="submit" variant="primary" size="lg" class="!mt-6 w-full" loading={busy}>Sign up</Button>
	<p class="text-center text-xs text-subtle">
		By signing up you agree to the <a href="/terms" class="rounded-sm underline underline-offset-2 hover:text-fg">Terms</a> and
		<a href="/privacy" class="rounded-sm underline underline-offset-2 hover:text-fg">Privacy Policy</a>.
	</p>
</form>

<p class="mt-8 text-center text-sm text-muted">
	Already have an account? <a href="/login" class="rounded-sm text-fg underline-offset-4 hover:underline">Log in</a>
</p>
