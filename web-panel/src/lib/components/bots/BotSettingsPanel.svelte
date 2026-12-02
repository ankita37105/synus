<script lang="ts" module>
	import type { Bot, BotPatch } from '$lib/api/types';
	import type { BotDetail } from '$lib/bots/types';
	import { botLook } from '$lib/state/bots.svelte';

	export interface NodeRef {
		id: string;
		name: string;
	}

	/** wire node_id -> the placement text BotSettings shows */
	export function placementOf(nodeId: string, nodes: NodeRef[]): string {
		if (!nodeId) return 'Auto';
		if (nodeId === 'cloud') return 'Cloud';
		return nodes.find((n) => n.id === nodeId)?.name ?? nodeId;
	}
	/** placement text -> wire node_id */
	export function nodeIdOf(placement: string, nodes: NodeRef[]): string {
		if (!placement || placement === 'Auto') return '';
		if (placement === 'Cloud') return 'cloud';
		return nodes.find((n) => n.name === placement || n.id === placement)?.id ?? placement;
	}

	export function toDetail(b: Bot, nodes: NodeRef[]): BotDetail {
		return {
			id: b.id,
			name: b.name,
			label: b.label || undefined,
			look: botLook(b),
			status: 'idle',
			pinned: b.pinned,
			folderId: b.folder_id ?? undefined,
			model: b.model || undefined,
			placement: placementOf(b.node_id, nodes),
			instructions: b.instructions,
			notify: b.notify,
			memoryPolicy: b.memory_policy === 'private' ? 'private' : 'shared+private',
			reviewer: 'off',
			updatedAt: b.updated_at ? new Date(b.updated_at * 1000).toISOString() : undefined
		};
	}

	/** only the fields that differ from the stored bot, in wire shape. Rules, reviewer and budget are not sent (Phase 4). */
	export function patchFrom(b: Bot, next: BotDetail, nodes: NodeRef[]): BotPatch {
		const p: BotPatch = {};
		if (next.name !== b.name) p.name = next.name;
		if ((next.label ?? '') !== (b.label ?? '')) p.label = next.label ?? '';
		if (next.instructions !== b.instructions) p.instructions = next.instructions;
		const cur = botLook(b);
		if (next.look.shape !== cur.shape || next.look.color !== cur.color) p.avatar = { shape: next.look.shape, color: next.look.color };
		const model = next.model ?? '';
		if (model !== (b.model ?? '')) p.model = model;
		const node = nodeIdOf(next.placement ?? 'Auto', nodes);
		if (node !== (b.node_id ?? '')) p.node_id = node;
		if (next.notify !== b.notify) p.notify = next.notify;
		if (next.memoryPolicy !== b.memory_policy) p.memory_policy = next.memoryPolicy;
		return p;
	}
</script>

<script lang="ts">
	import { goto } from '$app/navigation';
	import { ApiError, errMessage } from '$lib/api/client';
	import { app } from '$lib/state/app.svelte';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '$lib/components/Button.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import Switch from '$lib/components/Switch.svelte';
	import type { ModelOption, ServerOption } from './settings/BotSettings.svelte';
	import ControlsPanel from './controls/BotSettingsPanel.svelte';

	interface Props {
		bot: Bot;
	}
	let { bot }: Props = $props();

	const nodes = $derived<NodeRef[]>(app.nodes.map((n) => ({ id: n.id, name: n.name })));
	const detail = $derived(toDetail(bot, nodes));
	const models = $derived<ModelOption[]>(
		app.models.map((m) => ({ id: m.model, label: m.label || m.model, hint: String(m.provider ?? '') || undefined }))
	);
	const servers = $derived<ServerOption[]>(app.nodes.map((n) => ({ id: n.id, name: n.name, online: n.status === 'online' })));

	let saving = $state(false);
	let error = $state('');
	let confirmArchive = $state(false);

	async function save(next: BotDetail) {
		const p = patchFrom(bot, next, nodes);
		if (!Object.keys(p).length) return;
		saving = true;
		error = '';
		try {
			await bots.patch(bot.id, p);
			toast.ok('Saved');
		} catch (e) {
			error = errMessage(e);
		} finally {
			saving = false;
		}
	}

	async function flag(p: BotPatch) {
		try {
			await bots.patch(bot.id, p);
			toast.ok('Saved');
		} catch (e) {
			toast.err(e);
		}
	}

	async function archive() {
		try {
			await bots.archive(bot.id);
			confirmArchive = false;
			const next = bots.default;
			await goto(next ? botHref(next) : '/chat');
		} catch (e) {
			confirmArchive = false;
			if (e instanceof ApiError && e.code === 'last_bot') toast.err(e.message);
			else toast.err(e);
		}
	}
</script>

<div data-testid="bot-settings-panel" class="flex flex-col">
	<!-- identity, model, memory, rules + reviewer (Phase 4), connector access and the Reviewed list -->
	<ControlsPanel bot={detail} {models} {servers} onsave={save} {saving} {error} onshare={() => goto(`/templates/share/${bot.id}`)} />

	<section class="flex flex-col gap-3 border-t border-border px-4 py-4" aria-label="Placement in the list">
		<div class="flex items-center justify-between gap-3">
			<span class="text-base text-fg">Pin to top</span>
			<Switch checked={bot.pinned} label="Pin to top" onchange={(v) => flag({ pinned: v })} />
		</div>
		<div class="flex items-center justify-between gap-3">
			<span class="text-base text-fg">Hide from the list</span>
			<Switch checked={bot.hidden} label="Hide from the list" onchange={(v) => flag({ hidden: v })} />
		</div>
	</section>

	<section class="flex flex-col items-start gap-2 border-t border-border px-4 py-4" aria-label="Archive">
		{#if bot.is_default}
			<p class="text-sm text-muted">The default bot can't be archived.</p>
		{:else}
			<Button variant="danger" size="sm" onclick={() => (confirmArchive = true)}>
				<span data-testid="archive-bot">Archive bot</span>
			</Button>
		{/if}
	</section>
</div>

<ConfirmModal
	open={confirmArchive}
	title="Archive {bot.name}?"
	body="It leaves your list and stops working on its own. Its chats are kept."
	confirmLabel="Archive bot"
	danger
	onconfirm={archive}
	onclose={() => (confirmArchive = false)}
/>
