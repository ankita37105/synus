<script lang="ts">
	// Users table: search by email/name, suspend / unsuspend. Account metadata only.
	import { onMount } from 'svelte';
	import { api, errMessage, type AdminUser } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { ms } from '$lib/util/time';
	import Badge from '../Badge.svelte';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Input from '../Input.svelte';
	import Spinner from '../Spinner.svelte';

	let q = $state('');
	let users = $state<AdminUser[] | null>(null);
	let total = $state(0);
	let error = $state('');
	let target = $state<AdminUser | null>(null);
	let seq = 0;

	async function load() {
		const mine = ++seq;
		try {
			const r = await api.adminUsers(q.trim());
			if (mine !== seq) return; // a newer search is in flight
			users = r.users;
			total = r.total ?? r.users.length;
			error = '';
		} catch (e) {
			if (mine === seq) error = errMessage(e);
		}
	}

	let timer: ReturnType<typeof setTimeout> | null = null;
	function onsearch() {
		if (timer) clearTimeout(timer);
		timer = setTimeout(() => void load(), 250);
	}
	onMount(() => {
		void load();
		return () => timer && clearTimeout(timer);
	});

	async function setSuspended(u: AdminUser, suspend: boolean) {
		try {
			const updated = await api.adminSuspend(u.id, suspend);
			if (users) users = users.map((x) => (x.id === u.id ? { ...x, ...updated } : x));
			toast.ok(suspend ? `${u.email} suspended.` : `${u.email} unsuspended.`);
			target = null;
		} catch (e) {
			toast.err(e);
		}
	}
</script>

<div class="mb-4 max-w-sm">
	<Input label="Search users" bind:value={q} placeholder="Email or name" oninput={onsearch} autocomplete="off" />
</div>

{#if error}
	<p class="text-sm text-danger" role="alert">{error}</p>
{:else if !users}
	<div class="flex py-4 text-subtle"><Spinner size={16} /></div>
{:else if users.length === 0}
	<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">No users match.</p>
{:else}
	<div class="overflow-x-auto rounded-xl border border-border">
		<table class="w-full min-w-[560px] text-left text-sm" aria-label="Users">
			<thead class="border-b border-border text-xs text-subtle">
				<tr>
					<th class="px-4 py-2.5 font-medium">User</th>
					<th class="px-4 py-2.5 font-medium">Joined</th>
					<th class="px-4 py-2.5 font-medium">Servers</th>
					<th class="px-4 py-2.5 font-medium">Status</th>
					<th class="px-4 py-2.5"><span class="sr-only">Actions</span></th>
				</tr>
			</thead>
			<tbody class="divide-y divide-border">
				{#each users as u (u.id)}
					<tr data-testid="user-row">
						<td class="px-4 py-3">
							<p class="truncate text-label">{u.name}</p>
							<p class="truncate text-xs text-subtle">{u.email}</p>
						</td>
						<td class="px-4 py-3 text-muted">{new Date(ms(u.created_at)).toLocaleDateString()}</td>
						<td class="px-4 py-3 tabular-nums text-muted">{u.nodes}</td>
						<td class="px-4 py-3">
							<span class="flex gap-1.5">
								{#if u.is_admin}<Badge>Admin</Badge>{/if}
								{#if u.suspended}<Badge tone="warn">Suspended</Badge>{:else}<Badge tone="ok">Active</Badge>{/if}
							</span>
						</td>
						<td class="px-4 py-3 text-right">
							{#if u.suspended}
								<Button variant="ghost" size="sm" label="Unsuspend {u.email}" onclick={() => setSuspended(u, false)}>Unsuspend</Button>
							{:else if !u.is_admin && u.id !== app.user?.id}
								<Button variant="ghost" size="sm" label="Suspend {u.email}" onclick={() => (target = u)}>Suspend</Button>
							{/if}
						</td>
					</tr>
				{/each}
			</tbody>
		</table>
	</div>
	<p class="mt-2 text-xs text-subtle">{total} {total === 1 ? 'user' : 'users'}</p>
{/if}

<ConfirmModal
	open={!!target}
	title="Suspend {target?.email ?? 'this user'}?"
	body="They are signed out everywhere and can't log in or run tasks until you unsuspend them. Their data is kept."
	confirmLabel="Suspend"
	danger
	onconfirm={async () => {
		if (target) await setSuspended(target, true);
	}}
	onclose={() => (target = null)}
/>
