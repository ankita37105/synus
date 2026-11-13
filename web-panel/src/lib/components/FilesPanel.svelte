<script lang="ts">
	// Every file of one chat (uploads and files the agent created) with download and delete.
	import { api, type FileInfo } from '$lib/api';
	import { live } from '$lib/state/live.svelte';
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
	}
	let { open, threadId, loaded, onclose, ondeleted }: Props = $props();

	const files = $derived.by(() => {
		const byId = new Map<string, FileInfo>();
		for (const f of [...loaded, ...live.filesOfThread(threadId)]) byId.set(f.id, f);
		return [...byId.values()].sort((a, b) => ms(a.created_at) - ms(b.created_at));
	});
	let deleting = $state<FileInfo | null>(null);

	async function remove() {
		const f = deleting;
		if (!f) return;
		try {
			await api.deleteFile(f.id);
			live.removeFile(f.id);
			ondeleted?.(f.id);
			toast.ok(`${f.name} deleted.`);
			deleting = null;
		} catch (e) {
			toast.err(e);
		}
	}
</script>

<Modal {open} title="Files in this chat" description="What you attached and what Synus created." {onclose} width="max-w-xl">
	{#if files.length}
		<ul class="space-y-2 pb-2" data-testid="files-list">
			{#each files as f (f.id)}
				<li><FileCard file={f} ondelete={() => (deleting = f)} onpreview={onclose} /></li>
			{/each}
		</ul>
	{:else}
		<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">No files yet. Attach one with the + button, or ask Synus to create a Word, PDF or Excel file.</p>
	{/if}
</Modal>

<ConfirmModal
	open={!!deleting}
	title="Delete {deleting?.name ?? 'this file'}?"
	body="It is removed from Synus. This can't be undone."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
