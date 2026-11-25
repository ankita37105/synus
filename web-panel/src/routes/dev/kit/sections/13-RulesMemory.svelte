<script lang="ts">
	// Kit: Phase 4 parts wired to the hub (the mock hub in `npm run dev:mock`; sign in first).
	//  - BotSettingsPanel: BotSettings with its rules/reviewer stored through /api/bots/{id}/rules,
	//    then connector access and the Reviewed list. This is what the shell drops into the right
	//    panel's Settings tab: <BotSettingsPanel bot={detail} {models} {servers} onsave={patchBot} ... />
	//  - ComposerV2 with `transcribe`: mic -> POST /api/transcribe -> editable text in the field.
	import { api } from '$lib/api';
	import type { BotDetail, BotSummary } from '$lib/bots/types';
	import BotSettingsPanel from '$lib/components/bots/controls/BotSettingsPanel.svelte';
	import BotConnectorAccess from '$lib/components/bots/controls/BotConnectorAccess.svelte';
	import BotReviewed from '$lib/components/bots/controls/BotReviewed.svelte';
	import ComposerV2 from '$lib/components/composer/ComposerV2.svelte';
	import type { MediaRecorderLike, RecorderEnv } from '$lib/components/composer/recorder';

	const bot: BotDetail = {
		id: 'bot-gus',
		name: 'Gus',
		label: 'Chief of staff',
		look: { shape: 'orb', color: 1 },
		status: 'idle',
		instructions: 'Keep the team on track.',
		notify: true,
		memoryPolicy: 'shared+private',
		reviewer: 'off',
		spendCents: 0
	};
	let saved = $state('');
	let last = $state('Nothing sent yet.');
	const bots: BotSummary[] = [bot];

	// a microphone that needs no permission: records a short silent blob
	class FakeMR implements MediaRecorderLike {
		state: 'inactive' | 'recording' | 'paused' = 'inactive';
		mimeType = 'audio/webm';
		ondataavailable: ((e: { data: Blob }) => void) | null = null;
		onstop: (() => void) | null = null;
		onerror: ((e: unknown) => void) | null = null;
		constructor(_s: MediaStream) {}
		start() {
			this.state = 'recording';
		}
		stop() {
			this.state = 'inactive';
			this.ondataavailable?.({ data: new Blob([new Uint8Array(4096)], { type: 'audio/webm' }) });
			this.onstop?.();
		}
	}
	const fakeMic: RecorderEnv = {
		getUserMedia: async () => ({ getTracks: () => [] }) as unknown as MediaStream,
		MediaRecorder: FakeMR
	};
</script>

<div class="flex flex-col gap-10">
	<p class="text-sm text-muted" aria-live="polite" data-testid="kit-p4-saved">Last save: {saved || 'none'}</p>
	<div class="flex flex-wrap items-start gap-8">
		<div>
			<h3 class="meta mb-2">Bot settings tab · rules, connectors, Reviewed (needs the hub or mock)</h3>
			<div class="h-[720px] w-panel overflow-y-auto rounded-card border border-border bg-bg" data-testid="kit-p4-panel">
				<BotSettingsPanel {bot} onsave={(b) => { saved = `bot ${b.name}`; }} />
			</div>
		</div>
		<div class="flex w-panel flex-col gap-8">
			<div>
				<h3 class="meta mb-2">BotConnectorAccess alone</h3>
				<BotConnectorAccess botId="bot-ana" />
			</div>
			<div>
				<h3 class="meta mb-2">BotReviewed alone</h3>
				<BotReviewed botId="bot-ana" pageSize={5} />
			</div>
		</div>
	</div>

	<div class="max-w-[640px]">
		<h3 class="meta mb-2">Composer with voice to text (type, or tap the mic and tap again)</h3>
		<div data-testid="kit-p4-composer">
			<ComposerV2
				botName="Gus"
				{bots}
				micEnv={fakeMic}
				transcribe={(blob) => api.transcribe(blob)}
				onsend={(t) => { last = `Sent: “${t}”`; }}
			/>
		</div>
		<p class="meta mt-2" data-testid="kit-p4-sent">{last}</p>
	</div>
</div>
