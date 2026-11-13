<script lang="ts">
	// Live 6 digit code for a stored TOTP secret. Computed in the browser only.
	import { onMount } from 'svelte';
	import { totpCode } from '$lib/vault/util';

	interface Props {
		secret: string;
	}
	let { secret }: Props = $props();
	let code = $state('------');
	let remaining = $state(30);
	let bad = $state(false);

	async function tick() {
		try {
			const r = await totpCode(secret);
			code = r.code;
			remaining = r.remaining;
			bad = false;
		} catch {
			bad = true;
		}
	}
	onMount(() => {
		void tick();
		const t = setInterval(() => void tick(), 1000);
		return () => clearInterval(t);
	});
</script>

{#if bad}
	<span class="text-sm text-danger">This 2FA secret is not valid.</span>
{:else}
	<span class="inline-flex items-center gap-2 font-mono text-sm" data-testid="totp-code" aria-label="One-time code {code}, {remaining} seconds left">
		{code.slice(0, 3)} {code.slice(3)}
		<span class="text-xs text-subtle" style="letter-spacing:0">{remaining}s</span>
	</span>
{/if}
