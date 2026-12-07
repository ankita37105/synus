<script lang="ts">
	// The message composer: a calm single row (+ attach, options, the field, and mic when empty / Send
	// when there is text). Project, server, model, Fast/Deep, Keep working and Bypass live in the options
	// panel (the sliders button); whatever differs from the default shows as a small removable chip above
	// the field, so nothing is hidden silently. While a task runs Stop sits
	// next to Send: a new message is handed to the running task, which picks it up at its next turn.
	// Attachments are uploaded to /api/files by the page right before the message is sent.
	// Keep working sends keep_working (a mission on this chat, docs/autonomy-contract.md); Bypass is a
	// per-chat setting (PUT /api/threads/{id}/settings), so it only shows on an existing chat.
	import { onMount, tick, untrack } from 'svelte';
	import { afterNavigate } from '$app/navigation';
	import { page } from '$app/state';
	import { prefill } from '$lib/state/prefill';
	import type { HubModel, Mode, SendPayload } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { AUTO_MODEL, nodeReadiness, READINESS_LABEL, resolveRun } from '$lib/state/runtarget';
	import { uploadProblem } from '$lib/util/files';
	import { prefs } from '$lib/state/prefs.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { radioKeys } from '$lib/util/a11y';
	import { chipName, filterModels, groupByKey, loadRecent, modelId, modelRow, providerName, pushRecent, recentModels, type KeySection, type RecentRef } from '$lib/util/models';
	import { missions, threadSettings } from '$lib/state/missions.svelte';
	import Icon, { type IconName } from './Icon.svelte';
	import Menu from './Menu.svelte';
	import Dot from './Dot.svelte';
	import UploadChip from './UploadChip.svelte';
	import NoServerNotice from './NoServerNotice.svelte';
	import NotReadyNotice from './NotReadyNotice.svelte';
	import MentionMenu from './composer/MentionMenu.svelte';
	import MicButton from './composer/MicButton.svelte';
	import { voiceFile, type RecorderEnv } from './composer/recorder';
	import { formatMemoText } from './cards/voiceMemo';
	import { api } from '$lib/api';
	import { errMessage } from '$lib/api/client';
	import { activeMention, insertMention } from './composer/mentions';
	import type { BotSummary } from '$lib/bots/types';

	interface Props {
		/** return false to keep the text (send failed) */
		onsend: (p: SendPayload) => void | boolean | Promise<void | boolean>;
		onstop?: () => void;
		running?: boolean;
		/** an existing chat keeps its project: show it, don't offer a picker */
		projectLocked?: boolean;
		/** the project to start with (new chats) or the chat's project (when locked) */
		projectId?: string | null;
	/** the server this chat already runs on: an existing server chat stays on it (locked chip) */
		threadNodeId?: string | null;
		/** the chat this composer belongs to (enables Bypass and shows its mission); none on a new chat */
		threadId?: string | null;
		placeholder?: string;
		large?: boolean;
		initial?: string;
		/** channels: the bots "@" can mention (inserts "@handle "); no menu when empty */
		mentionBots?: (BotSummary & { handle: string })[];
		/** speech to text; default api.transcribe. 404/501 from the hub: the recording is attached as a file */
		transcribe?: (audio: Blob) => Promise<string>;
		/** browser APIs for the mic (tests); default: the real browser */
		micEnv?: RecorderEnv;
	}
	let { onsend, onstop, running = false, projectLocked = false, projectId = null, threadNodeId = null, threadId = null, placeholder, large = false, initial = '', mentionBots = [], transcribe = (b: Blob) => api.transcribe(b), micEnv }: Props = $props();

	// ---- Keep working (a mission) and Bypass (per chat) ----
	const BYPASS_OK_KEY = 'synus.bypassConfirmed';
	let keepWorking = $state(false);
	let bypassAsk = $state(false);
	// load this chat's mission and settings once (other views may have loaded them already)
	$effect(() => {
		const id = threadId;
		if (!id) return;
		untrack(() => {
			if (!(id in missions.byThread)) void missions.load(id);
			if (!(id in threadSettings.bypass)) void threadSettings.load(id);
		});
	});
	// a new chat starts with the toggles off
	$effect(() => {
		void threadId;
		untrack(() => {
			keepWorking = false;
			bypassAsk = false;
			bypassNew = false;
		});
	});
	const missionOn = $derived(!!threadId && missions.isOn(threadId));
	const keepOn = $derived(keepWorking || missionOn);
	// the chip shows a manual Keep working only: a running mission already shows in the mission bar
	const keepChip = $derived(keepWorking && !missionOn);
	/** new chat (no thread yet): Bypass is kept here and sent with the first message */
	let bypassNew = $state(false);
	const bypassOn = $derived(threadId ? threadSettings.isBypass(threadId) : bypassNew);
	const bypassBusy = $derived(!!threadId && !!threadSettings.busy[threadId]);

	function toggleKeep() {
		// a running mission is paused from here; otherwise the next message starts one
		if (missionOn && threadId) {
			keepWorking = false;
			void missions.pause(threadId);
			return;
		}
		keepWorking = !keepWorking;
	}
	function bypassConfirmed(): boolean {
		try {
			return globalThis.localStorage?.getItem(BYPASS_OK_KEY) === '1';
		} catch {
			return false;
		}
	}
	function setBypass(on: boolean) {
		if (threadId) void threadSettings.setBypass(threadId, on);
		else bypassNew = on;
	}
	function toggleBypass() {
		if (bypassBusy) return;
		if (bypassOn) {
			setBypass(false);
			return;
		}
		if (!bypassConfirmed()) {
			bypassAsk = true;
			// focus the confirm itself (not its "Turn on" button), so Escape and Tab work from there
			void tick().then(() => bypassDialog?.focus());
			return;
		}
		setBypass(true);
	}
	let bypassBtn = $state<HTMLButtonElement | null>(null);
	let bypassDialog = $state<HTMLDivElement | null>(null);
	/** close the Bypass confirm and give focus back to the toggle that opened it */
	function closeBypassAsk() {
		bypassAsk = false;
		void tick().then(() => bypassBtn?.focus());
	}
	function confirmBypass() {
		closeBypassAsk();
		try {
			globalThis.localStorage?.setItem(BYPASS_OK_KEY, '1');
		} catch {
			/* ignore */
		}
		setBypass(true);
	}

	let text = $state(untrack(() => initial));
	// the options panel (project / server / model / mode / Keep working / Bypass) is closed by default
	// per device: restored as open only if the user left it open (key synus.composer.options)
	const OPTIONS_KEY = 'synus.composer.options';
	let optionsOpen = $state(false);
	onMount(() => {
		try {
			if (globalThis.localStorage?.getItem(OPTIONS_KEY) === 'open') optionsOpen = true;
		} catch {
			/* ignore */
		}
	});
	function toggleOptions() {
		optionsOpen = !optionsOpen;
		try {
			if (optionsOpen) globalThis.localStorage?.setItem(OPTIONS_KEY, 'open');
			else globalThis.localStorage?.removeItem(OPTIONS_KEY);
		} catch {
			/* ignore */
		}
	}
	const optionsId = `composer-options-${Math.random().toString(36).slice(2, 8)}`;
	let optionsBtn = $state<HTMLButtonElement | null>(null);
	let sendBtn = $state<HTMLButtonElement | null>(null);
	/** A removable chip unmounts itself: keep keyboard focus on the options button instead of dropping it. */
	function afterChip() {
		void tick().then(() => optionsBtn?.focus());
	}
	let el = $state<HTMLTextAreaElement | null>(null);
	let fileInput = $state<HTMLInputElement | null>(null);
	let attachments = $state<File[]>([]);
	let sending = $state(false);
	let nodeMenu = $state(false);
	let projectMenu = $state(false);
	let projectSel = $state(untrack(() => projectId ?? ''));
	// follow the page when it changes the project (e.g. /chat?project=...)
	$effect(() => {
		if (!projectLocked) projectSel = projectId ?? '';
	});
	let modelMenu = $state(false);
	let modelQuery = $state('');
	let recent = $state<RecentRef[]>(loadRecent());
	// a fresh search each time the picker opens; the recents may have changed in another tab
	$effect(() => {
		if (modelMenu) recent = loadRecent();
		else modelQuery = '';
	});
	function pickModel(m: HubModel) {
		prefs.secretId = m.secret_id;
		prefs.model = m.model;
		prefs.save();
		recent = pushRecent(m);
	}
	function pickAuto() {
		prefs.secretId = '';
		prefs.model = AUTO_MODEL;
		prefs.save();
	}

	// ---- voice: the mic turns speech into editable text in the field (never sent by itself) ----
	let transcribing = $state(false);
	let micNote = $state<string | null>(null);
	let micErr = $state<string | null>(null);
	// "voice memo" mode (small toggle by the mic): a recording is sent as it is, with its transcript
	let memoMode = $state(false);
	async function sendMemo(blob: Blob) {
		transcribing = true;
		micNote = null;
		let said = '';
		try {
			said = (await transcribe(blob)).trim();
		} catch {
			/* no transcript (older hub, or it failed): the memo still goes out with its audio */
		}
		transcribing = false;
		sending = true;
		try {
			await onsend({
				content: formatMemoText(said),
				nodeId: target.nodeId,
				projectId: (projectLocked ? projectId : projectSel) || null,
				secretId: target.secretId,
				model: target.model,
				mode: prefs.mode,
				...(!threadId ? { bypass: bypassNew } : {}),
				files: [voiceFile(blob)]
			});
		} catch (err) {
			toast.warn(err instanceof Error && err.message ? err.message : 'Could not send the voice memo. Try again.');
		} finally {
			sending = false;
		}
	}
	async function onRecorded(blob: Blob) {
		if (memoMode) return sendMemo(blob);
		transcribing = true;
		micNote = null;
		try {
			const said = (await transcribe(blob)).trim();
			if (!said) {
				micNote = 'Could not hear anything in that recording. Try again.';
			} else {
				const at = Math.min(caret, text.length);
				const before = text.slice(0, at);
				const after = text.slice(at);
				const lead = before && !/\s$/.test(before) ? ' ' : '';
				const tail = after && !/^\s/.test(after) ? ' ' : '';
				text = `${before}${lead}${said}${tail}${after}`;
				caret = (before + lead + said).length;
			}
		} catch (e) {
			const status = (e as { status?: number })?.status;
			if (status === 404 || status === 501) {
				// an older hub cannot transcribe: keep the recording as an audio file
				attachments = [...attachments, voiceFile(blob)];
			} else {
				micNote = errMessage(e);
				toast.err(e);
			}
		} finally {
			transcribing = false;
		}
		await tick();
		resize();
		el?.focus();
		el?.setSelectionRange(caret, caret);
	}

	// ---- @mentions (channels only: the members) ----
	const mentionListId = `composer-mentions-${Math.random().toString(36).slice(2, 8)}`;
	let caret = $state(0);
	let focused = $state(false);
	let mentionMenu = $state<ReturnType<typeof MentionMenu> | null>(null);
	let mentionActive = $state<string | undefined>(undefined);
	/** the "@" the user closed the menu on (Escape), so it stays closed for that token */
	let mentionDismissed = $state<number | null>(null);
	const mention = $derived(mentionBots.length ? activeMention(text, caret) : null);
	const mentionOpen = $derived(!!mention && mention.start !== mentionDismissed && focused);
	$effect(() => {
		if (!mention) mentionDismissed = null;
	});
	function syncCaret() {
		if (el) caret = el.selectionStart ?? text.length;
	}
	async function pickMention(bot: BotSummary) {
		if (!mention) return;
		const handle = mentionBots.find((b) => b.id === bot.id)?.handle ?? bot.name;
		const r = insertMention(text, mention.start, caret, handle);
		text = r.text;
		caret = r.caret;
		await tick();
		el?.focus();
		el?.setSelectionRange(r.caret, r.caret);
		resize();
	}

	export function focus() {
		el?.focus();
	}
	/** Channels: answer one bot — "@handle " goes in front of the draft (replacing a leading mention). */
	export function replyTo(handle: string) {
		const rest = text.replace(/^(\s*@[A-Za-z0-9][A-Za-z0-9-]*\s*)+/, '');
		text = `@${handle} ${rest}`;
		queueMicrotask(() => {
			resize();
			el?.focus();
			el?.setSelectionRange(text.length, text.length);
		});
	}
	/** Quote a message: the quoted lines go in front of the draft, caret ends after them. */
	export function quote(q: string) {
		text = text.trim() ? q + String.fromCharCode(10) + text : q;
		queueMicrotask(() => {
			resize();
			el?.focus();
			el?.setSelectionRange(text.length, text.length);
		});
	}
	export function setText(t: string) {
		text = t;
		queueMicrotask(() => {
			resize();
			el?.focus();
		});
	}

	// A hand-off set just before goto('/chat') while already on /chat (the Settings window was open) does not
	// remount the new-chat page, so the page's own onMount never sees it: take it after the navigation.
	afterNavigate(() => {
		if (!large || page.url.pathname !== '/chat') return;
		const pre = prefill.take();
		if (pre) setText(pre);
	});

	const onlineNodes = $derived(app.nodes.filter((n) => n.status === 'online'));
	const project = $derived(
		app.projects.find((p) => p.id === (projectLocked ? projectId : projectSel))
	);
	// a pinned project, or a chat that already ran on a server, stays on that server; the picker only matters for "Auto" projects and new quick chats
	const projectNode = $derived(project?.node_id ? app.nodes.find((n) => n.id === project.node_id) : undefined);
	// which models can run where, and which node_id goes with the chosen one
	const target = $derived(
		resolveRun({
			models: app.models,
			secrets: app.secrets,
			nodes: app.nodes,
			pinnedNodeId: projectNode?.id ?? null,
			threadNodeId,
			serverPref: prefs.serverId,
			secretId: prefs.secretId,
			model: prefs.model
		})
	);
	const pinnedNode = $derived(target.pinnedNode);
	const chosenNode = $derived(target.chosenNode);
	const pinnedState = $derived(pinnedNode ? nodeReadiness(pinnedNode) : 'ready');
	const cloudPicked = $derived(prefs.serverId === 'cloud' && !pinnedNode);
	const models = $derived(target.usable);
	const model = $derived(target.selected);
	const auto = $derived(target.auto);
	// the accessible name keeps the raw id ("Model: apiclaw/qwen3.8-max-0902"); the chip shows the readable name
	const modelName = $derived(auto ? 'Auto model' : (model?.model ?? ''));
	const modelChip = $derived(auto ? 'Auto' : model ? chipName(model) : '');
	// Auto sits on top (its own row), then "Recent" (only without a search), then pools and one group per
	// key, titled with the key's real provider ("APIClaw", "OpenRouter", "Your server key · Fast VPS")
	const modelSections = $derived.by(() => {
		const hits = filterModels(models, modelQuery, app.secrets);
		const out: KeySection[] = [];
		if (!modelQuery.trim()) {
			const rec = recentModels(models, recent);
			if (rec.length) out.push({ id: 'recent', title: 'Recent', note: '', provider: '', models: rec });
		}
		for (const g of groupByKey(hits, app.secrets, app.nodes)) out.push(g);
		return out;
	});

	// Sending is only held back while the text is empty or the previous send is still in flight. The hub
	// decides the rest (409 no_server_available shows a notice) and hands a message sent during a run
	// to that run. A key stored on Synus is enough to start, so a missing server is only a hint when nothing can run.
	const hint = $derived(
		!app.dataLoaded || model || pinnedState !== 'ready'
			? { text: '', href: '', cta: '' }
			: cloudPicked
				? { text: 'No model key is stored on Synus yet.', href: '/settings/models', cta: 'Add a model key' }
				: onlineNodes.length === 0 && !app.hasCloudKey
					? { text: 'Add a model key to start. No server needed.', href: '/settings/models', cta: 'Add a model key' }
					: { text: 'No model key is ready for this choice.', href: '/settings/models', cta: 'Add a model key' }
	);
	const canSend = $derived((text.trim().length > 0 || attachments.length > 0) && !sending);
	// Send replaces the mic once there is something to send, and stays next to Stop during a run (a message mid-run joins it)
	const showSend = $derived(running || text.trim().length > 0 || attachments.length > 0 || sending);
	// non-default choices, shown as chips above the field (removable where that makes sense)
	const chipServer = $derived(!pinnedNode ? (chosenNode ? chosenNode.name : cloudPicked ? 'Synus cloud' : '') : '');
	const chipProject = $derived(!projectLocked && project ? project.name : '');

	function resize() {
		if (!el) return;
		el.style.height = 'auto';
		el.style.height = `${Math.min(el.scrollHeight, large ? 260 : 200)}px`;
	}

	// the message went out another way (Synus cloud this time): the draft is done
	function clearDraft() {
		text = '';
		attachments = [];
		queueMicrotask(resize);
	}

	async function submit() {
		if (!canSend) return;
		// the Send button is swapped for the mic once the field is empty: keep focus in the field
		const refocus = typeof document !== 'undefined' && !!sendBtn && document.activeElement === sendBtn;
		const content = text.trim();
		sending = true;
		try {
			const ok = await onsend({
				content,
				// "auto" lets the hub use the project's server, else the best server, else Synus cloud;
				// a key stored on Synus always runs on "cloud"
				nodeId: target.nodeId,
				projectId: (projectLocked ? projectId : projectSel) || null,
				secretId: target.secretId,
				model: target.model,
				mode: prefs.mode,
				// only to start one: a message to a running mission steers it and must not replace its goal
				...(keepWorking && !missionOn ? { keepWorking: true } : {}),
				// a new chat's Bypass rides on its first message, so that run already uses it
				...(!threadId ? { bypass: bypassNew } : {}),
				...(attachments.length ? { files: [...attachments] } : {})
			});
			if (ok !== false) {
				text = '';
				attachments = [];
				// the mission (if any) now shows its own state
				// a blocked mission goes back to work when you reply (the hub does it): refresh its state
				if (threadId && (keepWorking || missions.get(threadId)?.state === 'blocked')) {
					keepWorking = false;
					void missions.load(threadId);
				}
				queueMicrotask(resize);
			}
		} catch (err) {
			// keep the draft so nothing is lost, and don't leave an unhandled rejection behind
			toast.warn(err instanceof Error && err.message ? err.message : 'Could not send the message. Try again.');
		} finally {
			sending = false;
			if (refocus) void tick().then(() => el?.focus());
		}
	}

	function onkeydown(e: KeyboardEvent) {
		if (mentionOpen && mentionMenu?.handleKey(e)) return;
		if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
			e.preventDefault();
			void submit();
		}
	}

	function onfiles(e: Event) {
		const input = e.target as HTMLInputElement;
		for (const f of Array.from(input.files ?? [])) {
			const problem = uploadProblem(f);
			if (problem) {
				toast.warn(problem);
				continue;
			}
			attachments = [...attachments, f];
		}
		input.value = '';
	}

	const modes: { value: Mode; label: string; icon: IconName; hint: string }[] = [
		{ value: 'fast', label: 'Fast', icon: 'bolt', hint: 'Quick answers and small jobs' },
		{ value: 'deep', label: 'Deep', icon: 'layers', hint: 'Plans, checks and works through harder tasks' }
	];
</script>

<div class="w-full">
	<NoServerNotice />
	<NotReadyNotice oncloud={clearDraft} />
	{#if hint.text}
		<p class="mb-2 px-2 text-sm text-muted">
			{hint.text}
			<a href={hint.href} class="text-accent hover:underline">{hint.cta}</a>
		</p>
	{/if}
	<div
		class="composer-island island relative z-panel transition-[border-color,box-shadow] duration-150 focus-within:border-border-strong {bypassOn ? 'is-bypass' : ''} rounded-[28px] {large ? 'p-2' : 'p-1.5'}"
		data-testid="composer"
	>
		{#if bypassAsk}
			<!-- anchored to the composer island so it never clips off a small screen -->
			<div
				role="dialog"
				aria-label="Turn on Bypass"
				tabindex="-1"
				bind:this={bypassDialog}
				data-testid="bypass-confirm"
				class="absolute inset-x-2 bottom-full z-popover mb-2 rounded-card border border-border-strong bg-raised p-3 text-sm shadow-pop sm:left-auto sm:right-2 sm:w-72"
				onkeydown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); closeBypassAsk(); } }}
			>
				<p class="text-fg">Run every command without asking? Dangerous commands are still blocked.</p>
				<div class="mt-3 flex justify-end gap-1.5">
					<button type="button" class="pressable h-8 coarse:h-11 rounded-full px-3 text-muted hover:bg-hover hover:text-fg" onclick={closeBypassAsk}>Cancel</button>
					<button type="button" data-testid="bypass-confirm-yes" class="pressable h-8 coarse:h-11 rounded-full bg-waiting px-3 font-medium hover:opacity-90" style="color: var(--on-waiting)" onclick={confirmBypass}>Turn on</button>
				</div>
			</div>
		{/if}
		{#if attachments.length}
			<div class="flex flex-wrap gap-1.5 px-2.5 pt-2">
				{#each attachments as a, i (a.name + i)}
					<UploadChip file={a} status={sending ? 'uploading' : 'ready'} progress={null} onremove={() => (attachments = attachments.filter((_, j) => j !== i))} />
				{/each}
			</div>
		{/if}
		{#if mentionOpen && mention}
			<div class="absolute bottom-full left-2 z-popover mb-2 w-[min(320px,calc(100%-16px))]">
				<MentionMenu bind:this={mentionMenu} bind:activeId={mentionActive} id={mentionListId} query={mention.query} bots={mentionBots} onselect={pickMention} onclose={() => (mentionDismissed = mention?.start ?? null)} />
			</div>
		{/if}
		{#if pinnedNode || (projectLocked && project) || (!optionsOpen && (prefs.mode !== 'fast' || bypassOn || keepChip || !auto || chipServer || chipProject))}
			<div class="flex flex-wrap gap-1.5 px-2.5 pt-1.5" data-testid="composer-chips" aria-label="Options in use" role="group">
				{#if projectLocked && project}
					<span class="inline-flex h-7 coarse:h-11 items-center gap-1.5 rounded-full px-2.5 text-xs text-muted" title="This chat belongs to this project" data-testid="project-chip">
						<Icon name="folder" size={13} />
						<span class="max-w-[9rem] truncate">{project.name}</span>
					</span>
				{/if}
				{#if pinnedNode}
					<span class="inline-flex h-7 coarse:h-11 items-center gap-1.5 rounded-full px-2.5 text-xs text-muted" title={projectNode ? "This project is pinned to this server" : "This chat runs on this server"} data-testid="server-picker" data-locked="true">
						<Dot state={pinnedState === 'ready' ? 'done' : 'idle'} size={7} label={pinnedState === 'ready' ? 'Online:' : 'Not ready:'} />
						{pinnedNode.name}
						{#if pinnedState !== 'ready'}<span class="rounded-full border border-border px-1.5 text-xs text-subtle" data-testid="server-badge">{READINESS_LABEL[pinnedState]}</span>{/if}
					</span>
				{/if}
				{#if !optionsOpen}
				{#if bypassOn}
					<button type="button" data-testid="chip-bypass" aria-label="Bypass on, turn off" title="Runs every command without asking. Click to turn off." disabled={bypassBusy} class="pressable inline-flex h-7 coarse:h-11 items-center gap-1.5 rounded-full border border-waiting bg-waiting-soft px-2.5 text-xs text-fg" onclick={() => { toggleBypass(); afterChip(); }}>
						<Icon name="shield" size={13} class="text-waiting" /> Bypass on <Icon name="x" size={12} class="text-muted" />
					</button>
				{/if}
				{#if keepChip}
					<button type="button" data-testid="chip-keep" aria-label="Keep working, on. Turn off" title="Keeps going on its own until done or paused. Click to turn off." class="pressable inline-flex h-7 coarse:h-11 items-center gap-1.5 rounded-full border border-waiting bg-waiting-soft px-2.5 text-xs text-fg" onclick={() => { toggleKeep(); afterChip(); }}>
						<Icon name="retry" size={13} class="text-waiting" /> Keep working <Icon name="x" size={12} class="text-muted" />
					</button>
				{/if}
				{#if prefs.mode !== 'fast'}
					<button type="button" data-testid="chip-mode" aria-label="Deep, back to Fast" title="Click to go back to Fast" class="pressable inline-flex h-7 coarse:h-11 items-center gap-1.5 rounded-full border border-border bg-raised px-2.5 text-xs text-fg hover:bg-hover" onclick={() => { prefs.mode = 'fast'; prefs.save(); afterChip(); }}>
						<Icon name="layers" size={13} class="text-muted" /> Deep <Icon name="x" size={12} class="text-muted" />
					</button>
				{/if}
				{#if !auto}
					<button type="button" data-testid="chip-model" aria-label="{modelChip || model?.label || 'Model'}, back to Auto" title="Click to go back to Auto" class="pressable inline-flex h-7 coarse:h-11 items-center gap-1.5 rounded-full border border-border bg-raised px-2.5 text-xs text-fg hover:bg-hover" onclick={() => { pickAuto(); afterChip(); }}>
						<Icon name="cpu" size={13} class="text-muted" /> <span class="max-w-[10rem] truncate">{modelChip || model?.label || 'Model'}</span> <Icon name="x" size={12} class="text-muted" />
					</button>
				{/if}
				{#if chipServer}
					<button type="button" data-testid="chip-server" aria-label="{chipServer}, back to Auto" title="Click to go back to Auto" class="pressable inline-flex h-7 coarse:h-11 items-center gap-1.5 rounded-full border border-border bg-raised px-2.5 text-xs text-fg hover:bg-hover" onclick={() => { prefs.serverId = 'auto'; prefs.save(); afterChip(); }}>
						<Icon name={cloudPicked ? 'globe' : 'server'} size={13} class="text-muted" /> <span class="max-w-[10rem] truncate">{chipServer}</span> <Icon name="x" size={12} class="text-muted" />
					</button>
				{/if}
				{#if chipProject}
					<button type="button" data-testid="chip-project" aria-label="{chipProject}, remove" title="Click for a quick chat with no project" class="pressable inline-flex h-7 coarse:h-11 items-center gap-1.5 rounded-full border border-border bg-raised px-2.5 text-xs text-fg hover:bg-hover" onclick={() => { projectSel = ''; afterChip(); }}>
						<Icon name="folder" size={13} class="text-muted" /> <span class="max-w-[10rem] truncate">{chipProject}</span> <Icon name="x" size={12} class="text-muted" />
					</button>
				{/if}
				{/if}
			</div>
		{/if}
		<div class="flex items-end gap-1.5">
			<input bind:this={fileInput} type="file" multiple class="hidden" onchange={onfiles} data-testid="attach-input" />
			<button
				type="button"
				class="pressable flex h-9 w-9 coarse:h-11 coarse:w-11 shrink-0 items-center justify-center rounded-full bg-raised text-muted hover:bg-hover hover:text-fg"
				aria-label="Attach a file"
				title="Attach a file"
				onclick={() => fileInput?.click()}><Icon name="plus" size={18} /></button
			>
			<button
				type="button"
				class="pressable flex h-9 w-9 coarse:h-11 coarse:w-11 shrink-0 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg {optionsOpen ? 'bg-hover !text-fg' : ''}"
				aria-label="Options: project, server, model, mode"
				aria-expanded={optionsOpen}
				aria-controls={optionsOpen ? optionsId : undefined}
				bind:this={optionsBtn}
				title="Project, server, model, Fast or Deep, Keep working, Bypass"
				data-testid="composer-options"
				onclick={toggleOptions}><Icon name="sliders" size={17} /></button
			>
			<textarea
				bind:this={el}
				bind:value={text}
				rows={large ? 2 : 1}
				placeholder={placeholder ?? 'Message Synus'}
				aria-label="Message"
				role={mentionBots.length ? 'combobox' : undefined}
				aria-autocomplete={mentionBots.length ? 'list' : undefined}
				aria-expanded={mentionBots.length ? mentionOpen : undefined}
				aria-controls={mentionOpen ? mentionListId : undefined}
				aria-activedescendant={mentionOpen ? mentionActive : undefined}
				{onkeydown}
				oninput={() => {
					resize();
					syncCaret();
				}}
				onkeyup={syncCaret}
				onclick={syncCaret}
				onfocus={() => {
					focused = true;
					syncCaret();
				}}
				onblur={() => setTimeout(() => (focused = false), 150)}
				class="block min-w-0 flex-1 resize-none self-stretch bg-transparent px-1 text-[16px] text-fg md:text-base placeholder:text-subtle focus:outline-none {large ? 'min-h-[68px] pt-2' : 'py-2 coarse:min-h-11'}"
			></textarea>
			<div class="flex shrink-0 items-center gap-1">
				{#if running}
					<button type="button" class="pressable flex h-9 w-9 coarse:h-11 coarse:w-11 items-center justify-center rounded-full border border-border-strong text-fg hover:bg-hover" aria-label="Stop" title="Stop" onclick={() => onstop?.()}>
						<Icon name="stop" size={15} />
					</button>
				{/if}
				<button type="button" class="pressable flex h-8 w-8 coarse:h-11 coarse:w-11 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-fg {memoMode ? 'bg-hover !text-fg' : ''}" aria-pressed={memoMode} aria-label="Voice memo mode" title={memoMode ? 'Voice memo: the mic sends your recording (click to go back to dictation)' : 'Send as voice memo instead of dictating'} data-testid="mic-memo-toggle" onclick={() => (memoMode = !memoMode)}>
					<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" aria-hidden="true"><path d="M4 10v4M8 7v10M12 4v16M16 8v8M20 11v2" /></svg>
				</button>
				{#if showSend}
					<button type="button" bind:this={sendBtn} class="pressable flex h-9 w-9 coarse:h-11 coarse:w-11 items-center justify-center rounded-full bg-inverse text-on-inverse hover:opacity-85 disabled:opacity-25" aria-label="Send" title={running ? 'Send (Enter): the running task picks it up' : 'Send (Enter)'} disabled={!canSend} onclick={submit}>
						<Icon name="arrow-up" size={17} />
					</button>
				{:else}
					<MicButton env={micEnv} inlineMessage={false} idleLabel={memoMode ? 'Record a voice memo to send' : 'Dictate with your voice'} unavailableLabel="Voice input unavailable" disabled={transcribing} onrecorded={onRecorded} onerror={(m) => (micErr = m)} />
				{/if}
			</div>
		</div>

		{#if optionsOpen}
		<div id={optionsId} role="group" aria-label="Chat options" data-testid="composer-options-panel" class="mt-1 flex flex-wrap items-center gap-1 border-t border-border px-2 pb-1 pt-1.5">


			<!-- project picker -->
			{#if !projectLocked}
				<Menu bind:open={projectMenu} direction="up" width="w-64">
					{#snippet trigger({ toggle, controls })}
						<button type="button" class="pressable flex h-8 coarse:h-11 items-center gap-2 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg" aria-haspopup="menu" aria-expanded={projectMenu} aria-controls={projectMenu ? controls : undefined} aria-label="Project: {project?.name ?? 'Quick chat'}" data-testid="project-picker" onclick={toggle}>
							<Icon name="folder" size={15} />
							<span class="max-w-[9rem] truncate">{project?.name ?? 'Quick chat'}</span>
							<Icon name="chevron-down" size={13} class="text-subtle" />
						</button>
					{/snippet}
					{#snippet children({ close })}
						<p class="eyebrow px-2.5 py-1.5">Project</p>
						<button type="button" role="menuitemradio" aria-checked={!project} class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 coarse:min-h-11 text-left text-sm hover:bg-hover" onclick={() => { projectSel = ''; close(); }}>
							<span class="min-w-0 flex-1">
								<span class="block truncate">None</span>
								<span class="block truncate text-xs text-muted">Quick chat, no project files</span>
							</span>
							{#if !project}<Icon name="check" size={14} class="text-accent" />{/if}
						</button>
						{#each app.activeProjects as p (p.id)}
							<button type="button" role="menuitemradio" aria-checked={project?.id === p.id} class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 coarse:min-h-11 text-left text-sm hover:bg-hover" onclick={() => { projectSel = p.id; close(); }}>
								<span class="min-w-0 flex-1">
									<span class="block truncate">{p.name}</span>
									<span class="block truncate text-xs text-muted">{app.nodes.find((n) => n.id === p.node_id)?.name ?? 'Auto server'}</span>
								</span>
								{#if project?.id === p.id}<Icon name="check" size={14} class="text-accent" />{/if}
							</button>
						{/each}
					{/snippet}
					{#snippet footer({ close })}
						<a href="/projects" class="pressable flex items-center gap-2 rounded-md px-2.5 py-2 coarse:min-h-11 text-sm text-muted hover:text-fg" onclick={close}><Icon name="plus" size={14} /> Manage projects</a>
					{/snippet}
				</Menu>
			{/if}

			<!-- server picker -->
			{#if !pinnedNode}
				<Menu bind:open={nodeMenu} direction="up" width="w-64">
					{#snippet trigger({ toggle, controls })}
						<button type="button" class="pressable flex h-8 coarse:h-11 items-center gap-2 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg" aria-haspopup="menu" aria-expanded={nodeMenu} aria-controls={nodeMenu ? controls : undefined} aria-label="Server: {chosenNode?.name ?? (cloudPicked ? 'Synus cloud' : 'Auto (best available)')}" data-testid="server-picker" onclick={toggle}>
							<Icon name={cloudPicked ? 'globe' : 'server'} size={15} />
							<span class="max-w-[9rem] truncate">{chosenNode?.name ?? (cloudPicked ? 'Synus cloud' : 'Auto')}</span>
							<Icon name="chevron-down" size={13} class="text-subtle" />
						</button>
					{/snippet}
					{#snippet children({ close })}
						<p class="eyebrow px-2.5 py-1.5">Run on</p>
						<button type="button" role="menuitemradio" aria-checked={!chosenNode && !cloudPicked} class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 coarse:min-h-11 text-left text-sm hover:bg-hover" onclick={() => { prefs.serverId = 'auto'; prefs.save(); close(); }}>
							<Icon name="bolt" size={14} class="text-subtle" />
							<span class="flex-1 truncate">Auto (best available)</span>
							{#if !chosenNode && !cloudPicked}<Icon name="check" size={14} class="text-accent" />{/if}
						</button>
						<button type="button" role="menuitemradio" aria-checked={cloudPicked} data-testid="server-option-cloud" class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 coarse:min-h-11 text-left text-sm hover:bg-hover" onclick={() => { prefs.serverId = 'cloud'; prefs.save(); close(); }}>
							<Icon name="globe" size={14} class="text-subtle" />
							<span class="min-w-0 flex-1">
								<span class="block truncate">Synus cloud</span>
								<span class="block truncate text-xs text-muted">{app.hasCloudKey ? 'No server needed' : 'Needs a key stored on Synus'}</span>
							</span>
							{#if cloudPicked}<Icon name="check" size={14} class="text-accent" />{/if}
						</button>
						{#each app.nodes as n (n.id)}
							{@const rd = nodeReadiness(n, app.secrets)}
							<button type="button" role="menuitemradio" aria-checked={chosenNode?.id === n.id} data-testid="server-option" data-node={n.name} data-ready={rd} disabled={n.status !== 'online'} class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 coarse:min-h-11 text-left text-sm hover:bg-hover disabled:opacity-40" onclick={() => { prefs.serverId = n.id; prefs.save(); close(); }}>
								<Dot state={n.status === 'online' ? 'done' : 'idle'} size={7} label={n.status === 'online' ? 'Online:' : ''} />
								<span class="flex-1 truncate">{n.name}</span>
								{#if rd !== 'ready'}<span class="rounded-full border border-border px-1.5 text-xs text-subtle" data-testid="server-badge">{READINESS_LABEL[rd]}</span>{/if}
								{#if chosenNode?.id === n.id}<Icon name="check" size={14} class="text-accent" />{/if}
							</button>
						{:else}
							<p class="px-2.5 py-2 text-sm text-muted">No servers yet. That is fine: Synus cloud runs without one.</p>
						{/each}
					{/snippet}
					{#snippet footer({ close })}
						<a href="/settings/servers" class="pressable flex items-center gap-2 rounded-md px-2.5 py-2 coarse:min-h-11 text-sm text-muted hover:text-fg" onclick={close}><Icon name="plus" size={14} /> Add a server</a>
					{/snippet}
				</Menu>
			{/if}

			<!-- model picker -->
			<Menu bind:open={modelMenu} direction="up" width="w-80">
				{#snippet trigger({ toggle, controls })}
					<button type="button" class="pressable flex h-8 coarse:h-11 items-center gap-2 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg" aria-haspopup="menu" aria-expanded={modelMenu} aria-controls={modelMenu ? controls : undefined} aria-label="Model: {modelName || model?.label || 'none'}" onclick={toggle}>
						<Icon name="cpu" size={15} />
						<span class="max-w-[10rem] truncate" title={auto ? undefined : model?.model}>{modelChip || model?.label || 'No model'}</span>
						<Icon name="chevron-down" size={13} class="text-subtle" />
					</button>
				{/snippet}
				{#snippet header()}
					<div class="relative">
						<Icon name="search" size={14} class="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-subtle" />
						<input type="search" data-menu-search data-testid="model-search" bind:value={modelQuery} placeholder="Search models" aria-label="Search models" autocomplete="off" autocapitalize="off" spellcheck="false" class="h-8 w-full rounded-md border border-border bg-surface pl-8 pr-2 text-[16px] text-fg md:text-sm placeholder:text-subtle focus:outline-none focus-visible:outline focus-visible:outline-2 focus-visible:outline-accent" />
					</div>
				{/snippet}
				{#snippet children({ close })}
					{#snippet row(m: HubModel, sec: KeySection)}
						{@const picked = !auto && model?.secret_id === m.secret_id && model?.model === m.model}
						{@const r = modelRow(m, sec.provider)}
						{@const where = sec.id === 'recent' ? providerName(m, app.secrets) : ''}
						<button type="button" role="menuitemradio" aria-checked={picked} data-testid="model-option" data-model={m.model} title={m.model || m.label} class="group pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-left text-sm hover:bg-hover {picked ? 'bg-active' : ''}" onclick={() => { pickModel(m); close(); }}>
							<span class="min-w-0 flex-1">
								<span class="flex items-center gap-1.5">
									<span class="truncate text-fg">{r.name}</span>
									{#if r.vendor}<span data-testid="vendor-tag" class="shrink-0 rounded-full bg-surface px-1.5 text-[10px] font-medium leading-4 text-muted">{r.vendor}</span>{/if}
									{#if m.pool}<span data-testid="pool-badge" class="shrink-0 rounded-full border border-border px-1.5 text-[10px] font-medium uppercase tracking-wide text-muted">pool</span>{/if}
								</span>
								{#if m.pool}
									<span class="block truncate text-xs text-muted">Spreads requests over several keys</span>
								{:else if where || r.id}
									<span class="block truncate text-xs text-muted">{where}{#if where && r.id}<span aria-hidden="true"> · </span>{/if}{#if r.id}<span class="font-mono text-micro opacity-70 group-hover:opacity-100 group-focus-visible:opacity-100">{r.id}</span>{/if}</span>
								{/if}
							</span>
							{#if picked}<Icon name="check" size={14} class="shrink-0 text-accent" />{/if}
						</button>
					{/snippet}
					{#if target.autoAvailable && !modelQuery.trim()}
						<button type="button" role="menuitemradio" aria-checked={auto} data-testid="model-option-auto" data-model="auto" class="pressable mb-1 flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 coarse:min-h-11 text-left text-sm hover:bg-hover {auto ? 'bg-active' : ''}" onclick={() => { pickAuto(); close(); }}>
							<span class="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-accent-soft text-accent"><Icon name="bolt" size={14} /></span>
							<span class="min-w-0 flex-1">
								<span class="block truncate text-fg">Auto</span>
								<span class="block truncate text-xs text-muted">{pinnedNode || chosenNode ? 'Picks the best model for each agent, on this server' : 'Picks the best model for each agent'}</span>
							</span>
							{#if auto}<Icon name="check" size={14} class="shrink-0 text-accent" />{/if}
						</button>
					{/if}
					{#each modelSections as sec (sec.id)}
						<div role="group" aria-labelledby="mg-{sec.id}">
							<p id="mg-{sec.id}" class="meta sticky top-0 z-sticky -mx-1.5 flex items-baseline gap-1.5 bg-raised px-4 pb-1 pt-2"><span class="shrink-0 font-medium text-muted">{sec.title}</span>{#if sec.note}<span class="truncate">{sec.note}</span>{/if}</p>
							{#each sec.models as m (sec.id + '::' + modelId(m))}
								{@render row(m, sec)}
							{/each}
						</div>
					{:else}
						<p class="px-2.5 py-2 text-sm text-muted">{models.length ? 'No models match your search.' : 'No model key for this choice yet.'}</p>
					{/each}
				{/snippet}
				{#snippet footer({ close })}
					<a href="/settings/models" class="pressable flex items-center gap-2 rounded-md px-2.5 py-2 coarse:min-h-11 text-sm text-muted hover:text-fg" onclick={close}><Icon name="key" size={14} /> Manage model keys</a>
				{/snippet}
			</Menu>

			<!-- mode chips -->
			<!-- svelte-ignore a11y_interactive_supports_focus -->
			<div class="ml-0.5 flex h-8 coarse:h-auto items-center gap-0.5 rounded-full border border-border p-0.5" role="radiogroup" aria-label="Mode" onkeydown={radioKeys}>
				{#each modes as m (m.value)}
					<button
						type="button"
						role="radio"
						aria-checked={prefs.mode === m.value}
						aria-label={m.label}
						tabindex={prefs.mode === m.value ? 0 : -1}
						title={m.hint}
						class="pressable flex h-full coarse:h-11 coarse:min-w-11 items-center justify-center gap-1.5 rounded-full px-2.5 text-sm {prefs.mode === m.value ? 'bg-raised text-fg' : 'text-muted hover:text-fg'}"
						onclick={() => { prefs.mode = m.value; prefs.save(); }}
					>
						<Icon name={m.icon} size={14} />
						<span class="hidden sm:inline">{m.label}</span>
					</button>
				{/each}
			</div>

			<!-- Keep working: the agent goes on in cycles until the goal is done or paused -->
			<button
				type="button"
				aria-pressed={keepOn}
				aria-label="Keep working"
				title="Keeps going on its own until done or paused"
				data-testid="keep-working"
				class="pressable flex h-8 coarse:h-11 coarse:min-w-11 items-center justify-center gap-1.5 rounded-full border px-2.5 text-sm {keepOn ? 'border-border-strong bg-raised text-fg' : 'border-transparent text-muted hover:bg-hover hover:text-fg'}"
				onclick={toggleKeep}
			>
				<Icon name="retry" size={14} class={keepOn ? 'text-accent' : ''} />
				<span class="hidden sm:inline">Keep working</span>
			</button>

			<!-- Bypass: this chat runs commands without asking (dangerous ones stay blocked) -->
			<div class="relative">
					<button
						type="button"
						aria-pressed={bypassOn}
						aria-label="Bypass permissions"
						title={bypassOn ? 'Runs every command without asking. Dangerous commands are still blocked.' : 'Run commands without asking in this chat'}
						data-testid="bypass-toggle"
						disabled={bypassBusy}
						bind:this={bypassBtn}
						class="pressable flex h-8 coarse:h-11 coarse:min-w-11 items-center justify-center gap-1.5 rounded-full border px-2.5 text-sm disabled:opacity-60 {bypassOn ? 'border-waiting bg-waiting-soft text-fg' : 'border-transparent text-muted hover:bg-hover hover:text-fg'}"
						onclick={toggleBypass}
					>
						<Icon name="shield" size={14} class={bypassOn ? 'text-waiting' : ''} />
						<span class={bypassOn ? 'inline' : 'hidden sm:inline'}>Bypass</span>
					</button>
				</div>

		</div>
		{/if}
		{#if transcribing}
			<p class="px-3.5 pb-1 text-micro text-muted" role="status" data-testid="composer-transcribing">Transcribing…</p>
		{:else if micNote || micErr}
			<p class="px-3.5 pb-1 text-micro text-muted" role="status" data-testid="composer-mic-note">{micNote ?? micErr}</p>
		{/if}
	</div>
</div>

<style>
	/* Floating island: the surface with a faint top highlight over it (layered), a soft lift and a
	   gentle accent glow while typing. Bypass on: a thin amber edge so it is never missed. */
	.composer-island {
		background:
			linear-gradient(to bottom, color-mix(in srgb, var(--text) 3%, transparent), transparent 42%),
			var(--surface);
	}
	.composer-island:focus-within {
		box-shadow:
			var(--island-shadow),
			0 0 0 1px var(--ring),
			0 0 0 4px var(--accent-soft);
	}
	.composer-island.is-bypass {
		border-color: color-mix(in srgb, var(--st-waiting) 55%, transparent);
	}
	.composer-island.is-bypass:focus-within {
		box-shadow:
			var(--island-shadow),
			0 0 0 3px var(--st-waiting-soft);
	}
</style>
