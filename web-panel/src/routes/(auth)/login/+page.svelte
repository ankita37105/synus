<script lang="ts">
	import { api, errMessage } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';

	let email = $state('');
	let password = $state('');
	let error = $state('');
	let busy = $state(false);

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		busy = true;
		try {
			const r = await api.login({ email: email.trim(), password });
			password = '';
			await app.signIn(r.user);
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<svelte:head><title>Log in · Synus</title></svelte:head>

<header class="text-center">
	<h1 class="text-title font-semibold tracking-tight">Welcome back</h1>
	<p class="mt-2 text-sm text-muted">Log in to pick up where your agent left off.</p>
</header>

<form class="mt-8 space-y-4" onsubmit={submit}>
	<Input label="Email" type="email" name="email" autocomplete="email" bind:value={email} required />
	<Input label="Password" type="password" name="password" autocomplete="current-password" bind:value={password} required />
	{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	<Button type="submit" variant="primary" size="lg" class="!mt-6 w-full" loading={busy}>Log in</Button>
</form>

<p class="mt-8 text-center text-sm text-muted">
	New to Synus? <a href="/signup" class="rounded-sm text-fg underline-offset-4 hover:underline">Create an account</a>
</p>
