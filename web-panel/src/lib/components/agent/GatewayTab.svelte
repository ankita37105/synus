<script lang="ts">
	// Telegram / Discord: the agent's own chat apps (decision 4). Off unless the user sets one up here.
	// The bot token is sealed in the browser to this server's verified key; Synus only relays ciphertext.
	import { onMount } from 'svelte';
	import {
		agentApi,
		platformTokenEnvelope,
		type GatewayPlatform,
		type PlatformStatus
	} from '$lib/api';
	import { errMessage } from '$lib/api/client';
	import type { SynusNode } from '$lib/api/types';
	import { newSecretId, sealForNodes } from '$lib/crypto/seal';
	import { pins } from '$lib/state/pins.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import AgentNotice from './AgentNotice.svelte';
	import Switch from '$lib/components/Switch.svelte';
	import { Loader } from './load.svelte';

	let { node }: { node: SynusNode } = $props();

	const platforms = new Loader<PlatformStatus[]>(() => agentApi.platforms(node.id));
	onMount(() => void platforms.run());

	const INFO: Record<GatewayPlatform, { name: string; how: string; placeholder: string; re: RegExp }> = {
		telegram: {
			name: 'Telegram',
			how: 'Create a bot with @BotFather in Telegram, then paste the token it gives you.',
			placeholder: '123456789:AA…',
			re: /^\d{5,}:[A-Za-z0-9_-]{30,}$/
		},
		discord: {
			name: 'Discord',
			how: 'Create an application in the Discord Developer Portal, add a bot, and paste its token.',
			placeholder: 'Bot token',
			re: /^[A-Za-z0-9._-]{50,}$/
		}
	};

	let tokens = $state<Record<GatewayPlatform, string>>({ telegram: '', discord: '' });
	let tokenErrors = $state<Record<GatewayPlatform, string>>({ telegram: '', discord: '' });
	let busy = $state<string | null>(null);
	let replacing = $state<GatewayPlatform | null>(null);

	const pinOk = $derived(pins.stateOf(node) === 'pinned');

	async function saveToken(p: GatewayPlatform) {
		const value = tokens[p].trim();
		tokenErrors[p] = '';
		if (!value) return void (tokenErrors[p] = 'Paste the bot token.');
		if (!INFO[p].re.test(value)) return void (tokenErrors[p] = `That does not look like a ${INFO[p].name} bot token.`);
		const pinned = pins.map[node.id];
		if (!pinOk || !pinned) return void (tokenErrors[p] = 'Verify this server before sending it a token.');
		busy = `token-${p}`;
		try {
			const env = platformTokenEnvelope(newSecretId(), p, value);
			const envId = env.id;
			const sealed = (await sealForNodes(JSON.stringify(env), [{ id: node.id, pubkey: pinned }]))[node.id]!;
			env.value = '';
			tokens[p] = ''; // plaintext leaves memory as soon as it is sealed
			await agentApi.pushPlatformToken(node.id, p, sealed, envId);
			toast.ok(`${INFO[p].name} token saved on your server.`);
			replacing = null;
			await platforms.run();
		} catch (e) {
			tokenErrors[p] = errMessage(e);
		} finally {
			tokens[p] = '';
			busy = null;
		}
	}

	async function setEnabled(s: PlatformStatus, enabled: boolean) {
		busy = `enable-${s.platform}`;
		try {
			const r = await agentApi.putConfig(node.id, { platforms: { [s.platform]: { enabled } } });
			toast.ok(`${INFO[s.platform].name} ${enabled ? 'turned on' : 'turned off'}.${r.restartPending ? ' The agent restarts when its current work is done.' : ''}`);
			await platforms.run();
		} catch (e) {
			toast.err(e);
		} finally {
			busy = null;
		}
	}

	const STATE: Record<PlatformStatus['state'], { text: string; tone: 'neutral' | 'ok' | 'warn' | 'err' }> = {
		not_configured: { text: 'Not set up', tone: 'neutral' },
		disabled: { text: 'Off', tone: 'neutral' },
		starting: { text: 'Starting', tone: 'warn' },
		connected: { text: 'Connected', tone: 'ok' },
		error: { text: 'Error', tone: 'err' }
	};
</script>

<section class="space-y-6" aria-labelledby="gw-h">
	<div>
		<h2 id="gw-h" class="text-lg">Chat apps</h2>
		<p class="mt-1 text-sm text-muted">
			Talk to this server's agent from Telegram or Discord. They stay off unless you set them up here. Anyone you approve can
			ask the agent to work on this server, so only approve people you trust.
		</p>
	</div>

	{#if platforms.loading && !platforms.data}
		<div class="flex justify-center py-10 text-subtle"><Spinner size={18} /></div>
	{:else if platforms.error}
		<AgentNotice error={platforms.error} onretry={() => platforms.run()} />
	{:else}
		{#each platforms.data ?? [] as s (s.platform)}
			{@const info = INFO[s.platform]}
			{@const st = STATE[s.state] ?? STATE.error}
			<div class="space-y-4 rounded-lg border border-border px-4 py-4" data-testid="platform-{s.platform}">
				<div class="flex items-center gap-3">
					<h3 class="flex-1 text-base font-medium">{info?.name ?? s.platform}</h3>
					<span data-testid="platform-state"><Badge tone={st.tone}>{st.text}</Badge></span>
					{#if s.token_set}
						<Switch
							checked={s.enabled}
							label="{s.enabled ? 'Turn off' : 'Turn on'} {info?.name}"
							disabled={busy !== null}
							onchange={(v) => setEnabled(s, v)}
						/>
					{/if}
				</div>

				{#if s.state === 'error' && s.error}<p class="text-sm text-danger" role="alert">{s.error}</p>{/if}
				{#if s.bot_name && s.enabled}<p class="text-sm text-muted">Bot: <span class="font-mono" style="letter-spacing:0">{s.bot_name}</span></p>{/if}

				{#if !s.token_set || replacing === s.platform}
					<p class="text-sm text-muted">{info.how}</p>
					{#if !pinOk}
						<p class="text-sm text-waiting">Verify this server's key first (Settings → Servers) so the token can be locked to it.</p>
					{/if}
					<form class="flex items-start gap-2" onsubmit={(e) => (e.preventDefault(), saveToken(s.platform))}>
						<Input
							class="flex-1"
							label="{info.name} bot token"
							type="password"
							autocomplete="off"
							placeholder={info.placeholder}
							bind:value={tokens[s.platform]}
							error={tokenErrors[s.platform]}
							hint="Locked to this server in your browser. Synus never sees it."
							mono
						/>
						<Button type="submit" class="mt-[26px]" loading={busy === `token-${s.platform}`} disabled={!pinOk}>Save token</Button>
						{#if replacing === s.platform}<Button type="button" variant="ghost" class="mt-[26px]" onclick={() => (replacing = null)}>Cancel</Button>{/if}
					</form>
				{:else}
					{#if s.enabled}
						<div data-testid="pairing-help">
							<p class="label">Pairing</p>
							<p class="mt-1 text-sm text-muted">
								New people message the bot and get a pairing code. Tell the agent in chat to approve it
								(for example "approve Telegram pairing code K7Q2XM9P"); it may ask you to confirm first.
							</p>
						</div>
					{/if}
					<Button size="sm" variant="ghost" onclick={() => (replacing = s.platform)}>Replace token</Button>
				{/if}
			</div>
		{/each}
	{/if}
</section>
