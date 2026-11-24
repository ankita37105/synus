<script lang="ts">
	// Every file of one chat with download and delete: uploads and files the agent created, plus the
	// files its helpers wrote (helper files that reached the hub carry a file_id), grouped by helper.
	import { api, type FileInfo } from '$lib/api';
	import { live } from '$lib/state/live.svelte';
	import { agents } from '$lib/state/agents.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { ms } from '$lib/util/time';
	import Modal from './Modal.svelte';
	import FileCard from './FileCard.svelte';
	import ConfirmModal from './ConfirmModal.svelte';

	interface Props {
		open: boolean;
		threadId: string;
		/** files loaded from the hub (live files from the stream are merged in) */
		loaded: FileInfo[];
		onclose: () => void;
		ondeleted?: (id: string) => void;
		/** render the list in place (the right panel's Files tab) instead of a dialog */
		inline?: boolean;
	}
	let { open, threadId, loaded, onclose, ondeleted, inline = false }: Props = $props();

	interface Group {
		key: string;
		label: string;
		items: { file: FileInfo; path?: string }[];
	}

	// deleted here this session (helper rows in agent state keep their file_id until reloaded)
	let gone = $state(new Set<string>());
	const baseName = (p: string) => p.replace(/\\/g, '/').split('/').filter(Boolean).pop() || p;

	const groups = $derived.by((): Group[] => {
		const byId = new Map<string, FileInfo>();
		for (const f of [...loaded, ...live.filesOfThread(threadId)]) byId.set(f.id, f);

		// helper files with a file_id, by helper (newest task first, helpers in spawn order)
		const helper = new Map<string, Group>();
		const claimed = new Set<string>();
		for (const taskId of agents.tasksWithAgents(threadId)) {
			for (const a of agents.list(taskId)) {
				for (const af of a.files ?? []) {
					if (af.action !== 'written' || !af.file_id || claimed.has(af.file_id) || gone.has(af.file_id)) continue;
					claimed.add(af.file_id);
					const known = byId.get(af.file_id);
					const file: FileInfo = known ?? {
						id: af.file_id,
						name: baseName(af.path),
						mime: '',
						size: 0,
						created_at: a.ended_at ?? a.started_at ?? 0,
						task_id: taskId,
						thread_id: threadId
					};
					// same display name across tasks = one group ("Researcher")
					const name = a.name?.trim() || 'Helper';
					const g = helper.get(name) ?? { key: `agent:${name}`, label: name, items: [] };
					g.items.push({ file, path: af.path && af.path !== file.name ? af.path : undefined });
					helper.set(name, g);
				}
			}
		}

		const chat = [...byId.values()].filter((f) => !claimed.has(f.id)).sort((a, b) => ms(a.created_at) - ms(b.created_at));
		const out: Group[] = [];
		if (chat.length) out.push({ key: 'chat', label: 'This chat', items: chat.map((file) => ({ file })) });
		for (const g of helper.values()) out.push(g);
		return out;
	});
	const total = $derived(groups.reduce((n, g) => n + g.items.length, 0));
	const showHeadings = $derived(groups.length > 1 || groups.some((g) => g.key !== 'chat'));

	let deleting = $state<FileInfo | null>(null);

	async function remove() {
		const f = deleting;
		if (!f) return;
		try {
			await api.deleteFile(f.id);
			live.removeFile(f.id);
			gone = new Set([...gone, f.id]);
			ondeleted?.(f.id);
			toast.ok(`${f.name} deleted.`);
			deleting = null;
		} catch (e) {
			toast.err(e);
		}
	}
</script>

{#snippet body()}
	{#if total}
		<div class="space-y-5 pb-2" data-testid={inline ? 'files-list-inline' : 'files-list'}>
			{#each groups as g (g.key)}
				<section data-testid="files-group" data-group={g.key} aria-label={showHeadings ? g.label : undefined}>
					{#if showHeadings}
						<h3 class="mb-2 flex items-center gap-2 text-xs font-medium text-subtle">
							<span>{g.label}</span>
							<span class="tabular-nums" aria-label="{g.items.length} files">{g.items.length}</span>
						</h3>
					{/if}
					<ul class="space-y-2">
						{#each g.items as it (it.file.id)}
							<li>
								<FileCard file={it.file} meta={it.path} ondelete={() => (deleting = it.file)} onpreview={onclose} />
							</li>
						{/each}
					</ul>
				</section>
			{/each}
		</div>
	{:else}
		<p class="rounded-card border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">No files yet. Attach one with the + button, or ask Synus to make a Word, PDF or Excel file.</p>
	{/if}
{/snippet}

{#if inline}
	<div class="px-4 py-3">{@render body()}</div>
{:else}
	<Modal {open} title="Files in this chat" description="What you attached, what Synus created, and what its helpers wrote." {onclose} width="max-w-xl">
		{@render body()}
	</Modal>
{/if}

<ConfirmModal
	open={!!deleting}
	title="Delete {deleting?.name ?? 'this file'}?"
	body="It is removed from Synus. This can't be undone."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
