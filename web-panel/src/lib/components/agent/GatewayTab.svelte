<script lang="ts">
	// Telegram / Discord / Slack: the agent's own chat apps (decision 4). Off unless the user sets one up here.
	// The bot token is sealed in the browser to this server's verified key; Synus only relays ciphertext.
	// "Answers as" picks which of the user's bots speaks there (default: the default bot, Phase 7).
	import { onMount } from 'svelte';
	import {
		agentApi,
		platformTokenEnvelope,
		type GatewayPlatform,
		type PlatformStatus,
		type TokenPlatform
	} from '$lib/api';
	import { botControlsApi } from '$lib/api/botControls';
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
	import Select from '$lib/components/Select.svelte';
	import { Loader } from './load.svelte';

	let { node }: { node: SynusNode } = $props();

	const platforms = new Loader<PlatformStatus[]>(() => agentApi.platforms(node.id));
	const gateway = new Loader(() => agentApi.gatewayBots(node.id));
	const botNames = new Loader(() => botControlsApi.botNames());
	onMount(() => {
		void platforms.run();
		void gateway.run();
		void botNames.run();
	});

	interface Info {
		name: string;
		how: string;
		placeholder: string;
		re: RegExp;
		/** Slack: the Socket Mode app token that goes with the bot token */
		app?: { label: string; placeholder: string; re: RegExp };
	}
	const INFO: Record<GatewayPlatform, Info> = {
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
		},
		slack: {
			name: 'Slack',
			how: 'Create a Slack app, turn on Socket Mode, install it to your workspace, and paste its bot token (xoxb-…) and its app-level token (xapp-…, scope connections:write).',
			placeholder: 'xoxb-…',
			re: /^xoxb-[A-Za-z0-9-]{20,}$/,
			app: { label: 'Slack app token', placeholder: 'xapp-…', re: /^xapp-[A-Za-z0-9-]{20,}$/ }
		}
	};

	let tokens = $state<Record<TokenPlatform, string>>({ telegram: '', discord: '', slack: '', slack_app: '' });
	let tokenErrors = $state<Record<GatewayPlatform, string>>({ telegram: '', discord: '', slack: '' });
	let busy = $state<string | null>(null);
	let replacing = $state<GatewayPlatform | null>(null);

	const pinOk = $derived(pins.stateOf(node) === 'pinned');

	/** Seal one token to this server and hand over the ciphertext; the plaintext is cleared at once. */
	async function sealAndPush(tp: TokenPlatform, value: string, pinned: string) {
		const env = platformTokenEnvelope(newSecretId(), tp, value);
		const envId = env.id;
		const sealed = (await sealForNodes(JSON.stringify(env), [{ id: node.id, pubkey: pinned }]))[node.id]!;
		env.value = '';
		tokens[tp] = ''; // plaintext leaves memory as soon as it is sealed
		await agentApi.pushPlatformToken(node.id, tp, sealed, envId);
	}

	async function saveToken(s: PlatformStatus) {
		const p = s.platform;
		const value = tokens[p].trim();
		const app = INFO[p].app;
		const appValue = app ? tokens.slack_app.trim() : '';
		tokenErrors[p] = '';
		// Slack needs both; a half-set up Slack (one token already saved) may add just the missing one.
		const have = s.tokens_set ?? {};
		if (!value && !(app && have.SLACK_BOT_TOKEN)) return void (tokenErrors[p] = 'Paste the bot token.');
		if (value && !INFO[p].re.test(value)) return void (tokenErrors[p] = `That does not look like a ${INFO[p].name} bot token.`);
		if (app) {
			if (!appValue && !have.SLACK_APP_TOKEN) return void (tokenErrors[p] = 'Paste the app token too: Slack needs both.');
			if (appValue && !app.re.test(appValue)) return void (tokenErrors[p] = 'That does not look like a Slack app token (it starts with xapp-).');
		}
		const pinned = pins.map[node.id];
		if (!pinOk || !pinned) return void (tokenErrors[p] = 'Verify this server before sending it a token.');
		busy = `token-${p}`;
		try {
			if (value) await sealAndPush(p, value, pinned);
			if (app && appValue) await sealAndPush('slack_app', appValue, pinned);
			toast.ok(`${INFO[p].name} ${app ? 'tokens' : 'token'} saved on your server.`);
			replacing = null;
			await platforms.run();
		} catch (e) {
			tokenErrors[p] = errMessage(e);
		} finally {
			tokens[p] = '';
			tokens.slack_app = '';
			busy = null;
		}
	}

	// ---- Answers as ----
	const DEFAULT_BOT = '';
	function botOptions(current: string) {
		const list = (botNames.data ?? []).map((b) => ({ value: b.id, label: b.name }));
		// a bot that is no longer listed still shows until the user picks another
		if (current && !list.some((o) => o.value === current)) list.push({ value: current, label: 'A removed bot' });
		return [{ value: DEFAULT_BOT, label: 'Default bot' }, ...list];
	}
	function answersAs(p: GatewayPlatform): string {
		const c = gateway.data?.platforms.find((x) => x.platform === p);
		return c?.chosen ? c.bot_id : DEFAULT_BOT;
	}
	async function chooseBot(p: GatewayPlatform, botId: string) {
		busy = `bot-${p}`;
		try {
			const r = await agentApi.setGatewayBot(node.id, p, botId || null);
			gateway.data = r.bots;
			const who = r.bots.platforms.find((x) => x.platform === p)?.bot_name || 'The default bot';
			if (r.push === 'pushed') toast.ok(`${who} answers on ${INFO[p].name} now.`);
			else if (r.push === 'offline') toast.ok(`Saved. ${who} starts answering on ${INFO[p].name} when this server is back online.`);
			else if (r.push === 'old_link')
				toast.err(new Error('Saved, but this server is too old to be told. Update the server so the chat app can answer as this bot.'));
			else toast.err(new Error('Saved, but this server could not be told. It is sent again the next time the server connects.'));
		} catch (e) {
			toast.err(e);
			await gateway.run(); // show what is really saved
		} finally {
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
			Talk to this server's agent from Telegram, Discord or Slack. They stay off unless you set them up here. Anyone you approve can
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

				<div data-testid="answers-as-{s.platform}">
					<Select
						label="Answers as"
						value={answersAs(s.platform)}
						options={botOptions(answersAs(s.platform))}
						onchange={(v) => chooseBot(s.platform, v)}
						hint={gateway.data && !gateway.data.supported
							? 'Update this server to choose which bot answers here. Until then the default agent answers.'
							: `Messages on ${info?.name ?? s.platform} get this bot's name, job and rules. Its private memory stays its own.`}
					/>
				</div>

				{#if !s.token_set || replacing === s.platform}
					<p class="text-sm text-muted">{info.how}</p>
					{#if !pinOk}
						<p class="text-sm text-waiting">Verify this server's key first (Settings → Servers) so the token can be locked to it.</p>
					{/if}
					{#if s.tokens_set && !s.token_set}
						<p class="text-sm text-waiting" data-testid="partial-tokens">
							{s.tokens_set.SLACK_BOT_TOKEN ? 'The bot token is saved.' : 'The app token is saved.'} Add the other one to finish.
						</p>
					{/if}
					<form class="flex items-start gap-2" onsubmit={(e) => (e.preventDefault(), saveToken(s))}>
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
						{#if info.app}
							<Input
								class="flex-1"
								label={info.app.label}
								type="password"
								autocomplete="off"
								placeholder={info.app.placeholder}
								bind:value={tokens.slack_app}
								hint="Also locked to this server."
								mono
							/>
						{/if}
						<Button type="submit" class="mt-[26px]" loading={busy === `token-${s.platform}`} disabled={!pinOk}>{info.app ? 'Save tokens' : 'Save token'}</Button>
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
