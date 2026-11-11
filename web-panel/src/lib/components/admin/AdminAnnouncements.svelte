<script lang="ts">
	// Announcements editor: create, edit, activate/deactivate, delete. Body is plain text.
	import { onMount } from 'svelte';
	import { api, errMessage, type Announcement, type AnnouncementLevel } from '$lib/api';
	import { announcements } from '$lib/state/announcements.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Input from '../Input.svelte';
	import Segmented from '../Segmented.svelte';
	import Spinner from '../Spinner.svelte';
	import Textarea from '../Textarea.svelte';

	let list = $state<Announcement[] | null>(null);
	let loadError = $state('');

	let editing = $state<string | null>(null);
	let title = $state('');
	let body = $state('');
	let level = $state<AnnouncementLevel>('info');
	let active = $state(true);
	let busy = $state(false);
	let error = $state('');
	let deleting = $state<Announcement | null>(null);

	async function load() {
		try {
			list = await api.adminAnnouncements();
			loadError = '';
		} catch (e) {
			loadError = errMessage(e);
		}
	}
	onMount(() => void load());

	function reset() {
		editing = null;
		title = '';
		body = '';
		level = 'info';
		active = true;
		error = '';
	}
	function edit(a: Announcement) {
		editing = a.id;
		title = a.title;
		body = a.body;
		level = a.level;
		active = a.active;
		error = '';
	}
	async function after() {
		await load();
		void announcements.load(); // refresh this admin's own banner
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (!title.trim()) return void (error = 'Give the announcement a title.');
		busy = true;
		try {
			const input = { title: title.trim(), body, level, active };
			if (editing) await api.adminUpdateAnnouncement(editing, input);
			else await api.adminCreateAnnouncement(input);
			toast.ok(editing ? 'Announcement updated.' : 'Announcement published.');
			reset();
			await after();
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}

	async function toggle(a: Announcement) {
		try {
			await api.adminUpdateAnnouncement(a.id, { active: !a.active });
			await after();
		} catch (e) {
			toast.err(e);
		}
	}
	async function remove() {
		const a = deleting;
		if (!a) return;
		try {
			await api.adminDeleteAnnouncement(a.id);
			if (editing === a.id) reset();
			deleting = null;
			toast.ok('Announcement deleted.');
			await after();
		} catch (e) {
			toast.err(e);
		}
	}
</script>

<form class="max-w-xl space-y-4" onsubmit={save} aria-label={editing ? 'Edit announcement' : 'New announcement'}>
	<Input label="Title" bind:value={title} placeholder="Scheduled maintenance on Friday" />
	<Textarea label="Message (optional, plain text)" bind:value={body} rows={3} />
	<div class="flex flex-wrap items-center gap-x-6 gap-y-3">
		<Segmented
			label="Level"
			size="sm"
			value={level}
			onchange={(v) => (level = v)}
			options={[
				{ value: 'info', label: 'Info' },
				{ value: 'warn', label: 'Warning' }
			]}
		/>
		<label class="flex cursor-pointer items-center gap-2 text-label font-normal">
			<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" bind:checked={active} />
			Show to everyone now
		</label>
	</div>
	{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	<div class="flex gap-2">
		<Button type="submit" variant="primary" loading={busy}>{editing ? 'Save changes' : 'Publish'}</Button>
		{#if editing}<Button variant="ghost" onclick={reset}>Cancel</Button>{/if}
	</div>
</form>

<div class="mt-8">
	{#if loadError}
		<p class="text-sm text-danger" role="alert">{loadError}</p>
	{:else if !list}
		<div class="flex py-4 text-subtle"><Spinner size={16} /></div>
	{:else if list.length === 0}
		<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">No announcements yet.</p>
	{:else}
		<ul class="divide-y divide-border border-y border-border" aria-label="Announcements">
			{#each list as a (a.id)}
				<li class="flex items-start gap-3 py-3.5" data-testid="announcement-row">
					<div class="min-w-0 flex-1">
						<p class="flex flex-wrap items-center gap-2 text-label">
							<span class="min-w-0 truncate">{a.title}</span>
							<Badge tone={a.level === 'warn' ? 'warn' : 'neutral'}>{a.level === 'warn' ? 'Warning' : 'Info'}</Badge>
							<Badge tone={a.active ? 'ok' : 'neutral'}>{a.active ? 'Active' : 'Inactive'}</Badge>
						</p>
						{#if a.body}<p class="mt-0.5 line-clamp-2 whitespace-pre-line text-sm text-muted">{a.body}</p>{/if}
					</div>
					<div class="flex shrink-0 items-center gap-1">
						<Button variant="ghost" size="sm" label="{a.active ? 'Deactivate' : 'Activate'} {a.title}" onclick={() => toggle(a)}>{a.active ? 'Deactivate' : 'Activate'}</Button>
						<Button variant="ghost" size="sm" label="Edit {a.title}" onclick={() => edit(a)}>Edit</Button>
						<Button variant="ghost" size="sm" label="Delete {a.title}" onclick={() => (deleting = a)}>Delete</Button>
					</div>
				</li>
			{/each}
		</ul>
	{/if}
</div>

<ConfirmModal
	open={!!deleting}
	title="Delete this announcement?"
	body="It disappears for everyone straight away."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
