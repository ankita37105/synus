<script lang="ts">
	// The message composer: big rounded field with + attach, server picker, model
	// picker, Fast/Deep/Team chips and a round send (Stop while a task runs).
	import { untrack } from 'svelte';
	import type { Mode, ModelMeta, ModelSecret, SendPayload } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { prefs } from '$lib/state/prefs.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Icon, { type IconName } from './Icon.svelte';
	import Menu from './Menu.svelte';
	import Dot from './Dot.svelte';

	interface Props {
		/** return false to keep the text (send failed) */
		onsend: (p: SendPayload) => void | boolean | Promise<void | boolean>;
		onstop?: () => void;
		running?: boolean;
		/** lock the server (an existing thread is bound to one node) */
		lockedNodeId?: string;
		placeholder?: string;
		large?: boolean;
		initial?: string;
	}
	let { onsend, onstop, running = false, lockedNodeId, placeholder, large = false, initial = '' }: Props = $props();

	let text = $state(untrack(() => initial));
	let el = $state<HTMLTextAreaElement | null>(null);
	let fileInput = $state<HTMLInputElement | null>(null);
	let attachments = $state<{ name: string; text: string }[]>([]);
	let sending = $state(false);
	let nodeMenu = $state(false);
	let modelMenu = $state(false);

	export function focus() {
		el?.focus();
	}
	export function setText(t: string) {
		text = t;
		queueMicrotask(() => {
			resize();
			el?.focus();
		});
	}

	const onlineNodes = $derived(app.nodes.filter((n) => n.status === 'online'));
	const node = $derived(
		app.nodes.find((n) => n.id === (lockedNodeId ?? prefs.nodeId) && n.status === 'online') ??
			(lockedNodeId ? undefined : onlineNodes[0])
	);
	const lockedNode = $derived(lockedNodeId ? app.nodes.find((n) => n.id === lockedNodeId) : undefined);
	const models = $derived(
		app.secrets.filter((s): s is ModelSecret => s.kind === 'model' && !!node && s.nodes.includes(node.id))
	);
	const model = $derived(models.find((m) => m.id === prefs.secretId) ?? models[0]);
	const modelName = $derived((model?.meta as ModelMeta | undefined)?.default_model ?? '');

	const blocker = $derived(
		app.dataLoaded && !node
			? lockedNodeId
				? 'This chat’s server is offline.'
				: 'Connect a server first.'
			: app.dataLoaded && node && !model
				? `Add a model key to ${node.name}.`
				: ''
	);
	const canSend = $derived((text.trim().length > 0 || attachments.length > 0) && !!node && !!model && !running && !sending);

	function resize() {
		if (!el) return;
		el.style.height = 'auto';
		el.style.height = `${Math.min(el.scrollHeight, large ? 260 : 200)}px`;
	}

	async function submit() {
		if (!canSend || !node || !model) return;
		let content = text.trim();
		for (const a of attachments) content += `\n\n\`\`\`${a.name}\n${a.text}\n\`\`\``;
		sending = true;
		try {
			const ok = await onsend({ content, nodeId: node.id, secretId: model.id, model: modelName, mode: prefs.mode });
			if (ok !== false) {
				text = '';
				attachments = [];
				queueMicrotask(resize);
			}
		} finally {
			sending = false;
		}
	}

	function onkeydown(e: KeyboardEvent) {
		if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
			e.preventDefault();
			void submit();
		}
	}

	async function onfiles(e: Event) {
		const input = e.target as HTMLInputElement;
		for (const f of Array.from(input.files ?? [])) {
			if (f.size > 200_000) {
				toast.warn(`${f.name} is larger than 200 KB. Put big files on your server instead.`);
				continue;
			}
			const t = await f.text();
			if (t.includes('\u0000')) {
				toast.warn(`${f.name} doesn't look like a text file.`);
				continue;
			}
			attachments = [...attachments, { name: f.name, text: t }];
		}
		input.value = '';
	}

	const modes: { value: Mode; label: string; icon: IconName; hint: string }[] = [
		{ value: 'fast', label: 'Fast', icon: 'bolt', hint: 'Quick answers and small jobs' },
		{ value: 'deep', label: 'Deep', icon: 'layers', hint: 'Plans, checks and works through harder tasks' },
		{ value: 'team', label: 'Team', icon: 'users', hint: 'Splits the work across subagents' }
	];
</script>

<div class="w-full">
	{#if blocker}
		<p class="mb-2 px-2 text-sm text-muted">
			{blocker}
			<a href={lockedNodeId || !app.nodes.length || !node ? '/servers' : '/settings/models'} class="text-accent hover:underline">
				{!node ? 'Open Servers' : 'Open Models'}
			</a>
		</p>
	{/if}
	<div
		class="rounded-xl border border-border-strong bg-surface transition-colors focus-within:border-[var(--border-strong)] {large ? 'p-2' : 'p-1.5'}"
	>
		{#if attachments.length}
			<div class="flex flex-wrap gap-1.5 px-2.5 pt-2">
				{#each attachments as a, i (a.name + i)}
					<span class="inline-flex items-center gap-1.5 rounded-full border border-border bg-raised py-0.5 pl-2.5 pr-1 text-sm">
						<Icon name="file" size={13} class="text-subtle" />
						{a.name}
						<button type="button" class="pressable flex h-5 w-5 items-center justify-center rounded-full text-subtle hover:bg-hover hover:text-fg" aria-label="Remove {a.name}" onclick={() => (attachments = attachments.filter((_, j) => j !== i))}><Icon name="x" size={12} /></button>
					</span>
				{/each}
			</div>
		{/if}
		<textarea
			bind:this={el}
			bind:value={text}
			rows={large ? 2 : 1}
			placeholder={placeholder ?? 'Message Synus'}
			aria-label="Message"
			{onkeydown}
			oninput={resize}
			class="block w-full resize-none bg-transparent px-3.5 text-base text-fg placeholder:text-subtle focus:outline-none {large ? 'min-h-[68px] pt-3' : 'pt-2.5'}"
		></textarea>

		<div class="flex flex-wrap items-center gap-1.5 px-1 pb-1 pt-1">
			<input bind:this={fileInput} type="file" multiple class="hidden" onchange={onfiles} accept="text/*,.md,.json,.yml,.yaml,.toml,.csv,.log,.ts,.js,.py,.go,.rs,.html,.css,.sh" />
			<button
				type="button"
				class="pressable flex h-8 w-8 items-center justify-center rounded-full border border-border text-muted hover:bg-hover hover:text-fg"
				aria-label="Attach a text file"
				title="Attach a text file"
				onclick={() => fileInput?.click()}><Icon name="plus" size={16} /></button
			>

			<!-- server picker -->
			{#if lockedNodeId}
				<span class="inline-flex h-8 items-center gap-2 rounded-full px-2.5 text-sm text-muted" title="This chat runs on this server">
					<Dot state={lockedNode?.status === 'online' ? 'done' : 'idle'} size={7} />
					{lockedNode?.name ?? 'Server'}
				</span>
			{:else}
				<Menu bind:open={nodeMenu} direction="up" width="w-64">
					{#snippet trigger({ toggle })}
						<button type="button" class="pressable flex h-8 items-center gap-2 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg" aria-haspopup="menu" aria-expanded={nodeMenu} onclick={toggle}>
							<Icon name="server" size={15} />
							<span class="max-w-[9rem] truncate">{node?.name ?? 'No server'}</span>
							<Icon name="chevron-down" size={13} class="text-subtle" />
						</button>
					{/snippet}
					{#snippet children({ close })}
						<p class="eyebrow px-2.5 py-1.5">Run on</p>
						{#each app.nodes as n (n.id)}
							<button type="button" role="menuitemradio" aria-checked={node?.id === n.id} disabled={n.status !== 'online'} class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm hover:bg-hover disabled:opacity-40" onclick={() => { prefs.nodeId = n.id; prefs.save(); close(); }}>
								<Dot state={n.status === 'online' ? 'done' : 'idle'} size={7} />
								<span class="flex-1 truncate">{n.name}</span>
								{#if node?.id === n.id}<Icon name="check" size={14} class="text-accent" />{:else if n.status !== 'online'}<span class="text-xs text-subtle">{n.status === 'offline' ? 'Offline' : n.status.replace('_', ' ')}</span>{/if}
							</button>
						{:else}
							<p class="px-2.5 py-2 text-sm text-muted">No servers yet.</p>
						{/each}
						<a href="/servers" class="pressable mt-0.5 flex items-center gap-2 rounded-md border-t border-border px-2.5 py-2 text-sm text-muted hover:text-fg" onclick={close}><Icon name="plus" size={14} /> Add a server</a>
					{/snippet}
				</Menu>
			{/if}

			<!-- model picker -->
			<Menu bind:open={modelMenu} direction="up" width="w-72">
				{#snippet trigger({ toggle })}
					<button type="button" class="pressable flex h-8 items-center gap-2 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg" aria-haspopup="menu" aria-expanded={modelMenu} onclick={toggle}>
						<Icon name="cpu" size={15} />
						<span class="max-w-[10rem] truncate">{modelName || model?.label || 'No model'}</span>
						<Icon name="chevron-down" size={13} class="text-subtle" />
					</button>
				{/snippet}
				{#snippet children({ close })}
					<p class="eyebrow px-2.5 py-1.5">Model</p>
					{#each models as m (m.id)}
						<button type="button" role="menuitemradio" aria-checked={model?.id === m.id} class="pressable flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm hover:bg-hover" onclick={() => { prefs.secretId = m.id; prefs.save(); close(); }}>
							<span class="min-w-0 flex-1">
								<span class="block truncate">{m.label}</span>
								<span class="block truncate text-xs text-subtle">{m.meta.provider}{(m.meta as ModelMeta).default_model ? ` · ${(m.meta as ModelMeta).default_model}` : ''}</span>
							</span>
							{#if model?.id === m.id}<Icon name="check" size={14} class="text-accent" />{/if}
						</button>
					{:else}
						<p class="px-2.5 py-2 text-sm text-muted">No model key on this server yet.</p>
					{/each}
					<a href="/settings/models" class="pressable mt-0.5 flex items-center gap-2 rounded-md border-t border-border px-2.5 py-2 text-sm text-muted hover:text-fg" onclick={close}><Icon name="key" size={14} /> Manage model keys</a>
				{/snippet}
			</Menu>

			<!-- mode chips -->
			<div class="ml-0.5 flex items-center gap-0.5" role="radiogroup" aria-label="Mode">
				{#each modes as m (m.value)}
					<button
						type="button"
						role="radio"
						aria-checked={prefs.mode === m.value}
						title={m.hint}
						class="pressable flex h-8 items-center gap-1.5 rounded-full px-2.5 text-sm {prefs.mode === m.value ? 'bg-raised text-fg' : 'text-muted hover:bg-hover hover:text-fg'}"
						onclick={() => { prefs.mode = m.value; prefs.save(); }}
					>
						<Icon name={m.icon} size={14} />
						<span class="hidden sm:inline">{m.label}</span>
					</button>
				{/each}
			</div>

			<div class="ml-auto">
				{#if running}
					<button type="button" class="pressable flex h-9 w-9 items-center justify-center rounded-full bg-inverse text-on-inverse hover:opacity-85" aria-label="Stop" title="Stop" onclick={() => onstop?.()}>
						<Icon name="stop" size={16} />
					</button>
				{:else}
					<button type="button" class="pressable flex h-9 w-9 items-center justify-center rounded-full bg-inverse text-on-inverse hover:opacity-85 disabled:opacity-25" aria-label="Send" title="Send (Enter)" disabled={!canSend} onclick={submit}>
						<Icon name="arrow-up" size={17} />
					</button>
				{/if}
			</div>
		</div>
	</div>
</div>
