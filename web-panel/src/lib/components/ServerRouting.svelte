<script lang="ts">
	// How the agent finds this server when it works on many at once: tags ("web", "eu", "db") and a
	// role, plus whether other servers may hand it work. "Run on every web server" matches tags.
	import { api } from '$lib/api';
	import type { SynusNode } from '$lib/api/types';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import Switch from '$lib/components/Switch.svelte';
	import Button from './Button.svelte';

	interface Props {
		node: SynusNode;
	}
	let { node }: Props = $props();

	let tags = $state<string[]>([]);
	let role = $state('');
	let draft = $state('');
	let editing = $state(false);
	let saving = $state(false);
	let toggling = $state(false);
	let error = $state('');

	const accepts = $derived(!(node.install_opts as { no_delegations?: boolean } | undefined)?.no_delegations);
	const TAG = /^[a-z0-9][a-z0-9_.-]{0,31}$/;

	function open() {
		tags = [...(node.tags ?? [])];
		role = node.role ?? '';
		draft = '';
		error = '';
		editing = true;
	}
	/** the draft becomes a tag (comma, enter or leaving the field); false when it is not a valid tag */
	function commit(): boolean {
		const t = draft.trim().toLowerCase();
		if (!t) return true;
		if (!TAG.test(t)) {
			error = 'Tags are one short word: letters, digits, dot, dash or underscore.';
			return false;
		}
		if (tags.length >= 12) {
			error = 'At most 12 tags per server.';
			return false;
		}
		if (!tags.includes(t)) tags = [...tags, t];
		draft = '';
		error = '';
		return true;
	}
	function onkey(e: KeyboardEvent) {
		if (e.key === 'Enter' || e.key === ',') {
			e.preventDefault();
			commit();
		} else if (e.key === 'Backspace' && !draft && tags.length) {
			tags = tags.slice(0, -1);
		}
	}
	async function save() {
		if (!commit()) return;
		saving = true;
		try {
			app.upsertNode(await api.setNodeFleet(node.id, { tags, role: role.trim().toLowerCase() }));
			editing = false;
		} catch (e) {
			error = e instanceof Error ? e.message : 'Could not save.';
		} finally {
			saving = false;
		}
	}
	async function toggle(next: boolean) {
		toggling = true;
		try {
			app.upsertNode(await api.setAcceptDelegations(node.id, next));
		} catch (e) {
			toast.err(e);
		} finally {
			toggling = false;
		}
	}
</script>

<div class="mt-4 rounded-lg border border-border p-3.5" data-testid="server-routing">
	{#if editing}
		<form
			class="space-y-3"
			onsubmit={(e) => {
				e.preventDefault();
				void save();
			}}
		>
			<div>
				<label class="text-xs text-muted" for="tags-{node.id}">Tags</label>
				<div class="mt-1 flex flex-wrap items-center gap-1.5 rounded-md border border-border-strong px-2 py-1.5">
					{#each tags as t (t)}
						<span class="inline-flex items-center gap-1 rounded-full border border-border px-2 py-px text-xs">
							{t}
							<button type="button" class="text-subtle hover:text-fg" aria-label="Remove tag {t}" onclick={() => (tags = tags.filter((x) => x !== t))}>×</button>
						</span>
					{/each}
					<input
						id="tags-{node.id}"
						class="min-w-24 flex-1 bg-transparent text-[16px] outline-none md:text-sm"
						placeholder={tags.length ? '' : 'web, eu, db …'}
						bind:value={draft}
						onkeydown={onkey}
						onblur={commit}
						data-testid="tag-input"
					/>
				</div>
			</div>
			<div>
				<label class="text-xs text-muted" for="role-{node.id}">Role</label>
				<input
					id="role-{node.id}"
					class="mt-1 block w-full rounded-md border border-border-strong bg-transparent px-2.5 py-1.5 text-[16px] outline-none md:text-sm"
					placeholder="optional, one word: web, db, worker"
					bind:value={role}
					data-testid="role-input"
				/>
				<p class="mt-1 text-xs text-subtle">A server with the role or tag “db” is used by one task at a time.</p>
			</div>
			{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
			<div class="flex gap-2">
				<Button type="submit" variant="primary" size="sm" loading={saving}>Save</Button>
				<Button variant="ghost" size="sm" onclick={() => (editing = false)}>Cancel</Button>
			</div>
		</form>
	{:else}
		<div class="flex items-start justify-between gap-3">
			<div class="min-w-0">
				<p class="flex flex-wrap items-center gap-1.5 text-sm" data-testid="server-tags">
					{#if node.role}<span class="rounded-full border border-border-strong px-2 py-px text-xs">role: {node.role}</span>{/if}
					{#each node.tags ?? [] as t (t)}<span class="rounded-full border border-border px-2 py-px text-xs text-muted">{t}</span>{/each}
					{#if !node.role && !(node.tags ?? []).length}<span class="text-muted">No tags yet. Tags let the agent run something on “every web server”.</span>{/if}
				</p>
			</div>
			<Button variant="ghost" size="sm" label="Edit tags for {node.name}" onclick={open}>Edit tags</Button>
		</div>
	{/if}
	<div class="mt-3 flex items-center justify-between gap-3 border-t border-border pt-3">
		<p class="min-w-0 text-sm text-muted">Accept tasks from my other servers</p>
		<Switch checked={accepts} label="Accept tasks from my other servers on {node.name}" disabled={toggling} onchange={toggle} />
	</div>
</div>
