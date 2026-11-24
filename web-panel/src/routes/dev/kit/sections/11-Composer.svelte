<script lang="ts">
	// Kit: ComposerV2 and its parts (MicButton, MentionMenu, DropZone) in every state.
	import type { BotSummary } from '$lib/bots/types';
	import ComposerV2 from '$lib/components/composer/ComposerV2.svelte';
	import MicButton from '$lib/components/composer/MicButton.svelte';
	import MentionMenu from '$lib/components/composer/MentionMenu.svelte';
	import DropZone from '$lib/components/composer/DropZone.svelte';
	import type { MediaRecorderLike, RecorderEnv } from '$lib/components/composer/recorder';

	const bots: BotSummary[] = [
		{ id: 'b1', name: 'Gus', label: 'Chief of staff', look: { shape: 'orb', color: 1 }, status: 'idle' },
		{ id: 'b2', name: 'Analytics Agent', label: 'Growth', look: { shape: 'hex', color: 6 }, status: 'running' },
		{ id: 'b3', name: 'Rankem Engineer', label: 'Engineering', look: { shape: 'square', color: 9 }, status: 'idle' },
		{ id: 'b4', name: 'Annie', label: 'Support', look: { shape: 'petal', color: 8 }, status: 'waiting' },
		{ id: 'b5', name: 'Brand Writer', label: 'Marketing', look: { shape: 'blob', color: 4 }, status: 'idle' }
	];
	const sampleFiles =
		typeof File === 'undefined'
			? []
			: [
					new File([new Uint8Array(182_000)], 'q3-funnel.csv', { type: 'text/csv' }),
					new File([new Uint8Array(1_400_000)], 'onboarding-flow.pdf', { type: 'application/pdf' })
				];

	let log = $state('Nothing sent yet.');
	function onsend(text: string, files: File[]) {
		log = `Sent: “${text}”${files.length ? ` + ${files.map((f) => f.name).join(', ')}` : ''}`;
	}

	// a microphone that needs no permission: records a short silent blob, so the flow can be tried here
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
	const noMic: RecorderEnv = {};
	let micLog = $state('');
</script>

{#snippet frame(title: string, note: string, wide: boolean)}
	<div class="text-meta text-subtle">
		<span class="font-medium text-fg-2">{title}</span>{note ? ` · ${note}` : ''}{wide ? '' : ' · 375px'}
	</div>
{/snippet}

<div class="flex flex-col gap-10">
	<p class="max-w-col text-sm text-muted">
		The v2 composer: one rounded island, attach on the left, the mic on the right turning into Send when there is something to
		send, and Stop while the bot works. Type <span class="font-mono">@</span> to mention a bot, paste or drop files to attach.
		The first one is live (with a fake microphone). {log}
	</p>

	<div class="grid gap-8 lg:grid-cols-2">
		<div class="flex flex-col gap-2">
			{@render frame('Idle, live', 'try @, paste, drop, the mic', true)}
			<div class="pt-48"><ComposerV2 botName="Gus" {bots} {onsend} micEnv={fakeMic} /></div>
		</div>
		<div class="flex flex-col gap-2">
			{@render frame('Mention menu open', 'static', true)}
			<div class="pt-48">
				<ComposerV2 botName="Gus" {bots} {onsend} initialText="Can you ask @an" previewMention micEnv={fakeMic} />
			</div>
		</div>
		<div class="flex flex-col gap-2">
			{@render frame('With text', 'mic becomes Send', true)}
			<ComposerV2 botName="Gus" {bots} {onsend} initialText="Draft the Friday update from this week's PRs" micEnv={fakeMic} />
		</div>
		<div class="flex flex-col gap-2">
			{@render frame('Files attached', '', true)}
			<ComposerV2 botName="Analytics Agent" {bots} {onsend} initialFiles={sampleFiles} micEnv={fakeMic} />
		</div>
		<div class="flex flex-col gap-2">
			{@render frame('Recording', 'static, 0:12', true)}
			<ComposerV2 botName="Gus" {bots} {onsend} micPreview={{ state: 'recording', elapsedMs: 12_000 }} />
		</div>
		<div class="flex flex-col gap-2">
			{@render frame('Running', 'Send slot is Stop', true)}
			<ComposerV2 botName="Rankem Engineer" {bots} {onsend} running onstop={() => (log = 'Stopped.')} />
		</div>
		<div class="flex flex-col gap-2">
			{@render frame('Running with text', 'Stop + Send (steer)', true)}
			<ComposerV2 botName="Rankem Engineer" {bots} {onsend} running initialText="Also bump the version" onstop={() => (log = 'Stopped.')} />
		</div>
		<div class="flex flex-col gap-2">
			{@render frame('Mic unsupported', 'no MediaRecorder', true)}
			<ComposerV2 botName="Gus" {bots} {onsend} micEnv={noMic} />
		</div>
		<div class="flex flex-col gap-2">
			{@render frame('Mic blocked', 'permission denied', true)}
			<ComposerV2 botName="Gus" {bots} {onsend} micPreview={{ state: 'error', elapsedMs: 0, error: 'denied' }} />
		</div>
		<div class="flex flex-col gap-2">
			{@render frame('Drop overlay', 'static', true)}
			<DropZone onfiles={() => {}} active>
				<ComposerV2 botName="Gus" {bots} {onsend} micEnv={fakeMic} />
			</DropZone>
		</div>
	</div>

	<div class="flex flex-col gap-2">
		<h3 class="text-label">Phone width</h3>
		<div class="flex flex-wrap gap-6">
			<div class="flex w-[375px] max-w-full flex-col gap-2">
				{@render frame('Idle', '', false)}
				<ComposerV2 botName="Gus" {bots} {onsend} micEnv={fakeMic} />
			</div>
			<div class="flex w-[375px] max-w-full flex-col gap-2">
				{@render frame('Mention open', '', false)}
				<div class="pt-48"><ComposerV2 botName="Gus" {bots} {onsend} initialText="@r" previewMention micEnv={fakeMic} /></div>
			</div>
			<div class="flex w-[375px] max-w-full flex-col gap-2">
				{@render frame('Files + text', '', false)}
				<ComposerV2 botName="Analytics Agent" {bots} {onsend} initialFiles={sampleFiles} initialText="Here are the numbers" micEnv={fakeMic} />
			</div>
			<div class="flex w-[375px] max-w-full flex-col gap-2">
				{@render frame('Recording', '', false)}
				<ComposerV2 botName="Gus" {bots} {onsend} micPreview={{ state: 'recording', elapsedMs: 47_000 }} />
			</div>
			<div class="flex w-[375px] max-w-full flex-col gap-2">
				{@render frame('Running', '', false)}
				<ComposerV2 botName="Rankem Engineer" {bots} {onsend} running />
			</div>
			<div class="flex w-[375px] max-w-full flex-col gap-2">
				{@render frame('Mic unsupported', '', false)}
				<ComposerV2 botName="Gus" {bots} {onsend} micEnv={noMic} />
			</div>
		</div>
	</div>

	<div class="flex flex-col gap-3">
		<h3 class="text-label">Parts</h3>
		<div class="flex flex-wrap items-center gap-6 text-meta text-subtle">
			<span class="flex items-center gap-2"><MicButton env={fakeMic} onrecorded={(b, ms) => (micLog = `${b.size} B, ${ms} ms`)} /> live {micLog}</span>
			<span class="flex items-center gap-2"><MicButton preview={{ state: 'requesting', elapsedMs: 0 }} /> requesting</span>
			<span class="flex items-center gap-2"><MicButton preview={{ state: 'recording', elapsedMs: 83_000 }} /> recording</span>
			<span class="flex items-center gap-2"><MicButton env={noMic} /></span>
			<span class="flex items-center gap-2"><MicButton preview={{ state: 'error', elapsedMs: 0, error: 'no-device' }} /></span>
		</div>
		<div class="flex flex-wrap gap-6">
			<div class="w-72"><MentionMenu id="kit-mm-1" query="" {bots} onselect={() => {}} /></div>
			<div class="w-72"><MentionMenu id="kit-mm-2" query="eng" {bots} onselect={() => {}} /></div>
			<div class="w-72"><MentionMenu id="kit-mm-3" query="zzz" {bots} onselect={() => {}} /></div>
		</div>
	</div>
</div>
