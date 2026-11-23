<script lang="ts">
	// Rows for one item type (login / env / note / session) with reveal, copy, edit and delete.
	import { errMessage } from '$lib/api/client';
	import { toast } from '$lib/state/toast.svelte';
	import { ago } from '$lib/util/time';
	import { scopeOf, type VaultItem } from '$lib/vault/items';
	import { acceptedPayload, isPendingReview, pendingOf, reviewDiff } from '$lib/vault/inbox';
	import { copyText } from '$lib/vault/util';
	import { vault } from '$lib/vault/vault.svelte';
	import { app } from '$lib/state/app.svelte';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Icon from '../Icon.svelte';
	import ItemModal from './ItemModal.svelte';
	import TotpCode from './TotpCode.svelte';

	interface Props {
		type: 'login' | 'env' | 'note' | 'session';
		empty: string;
		onedit?: (item: VaultItem) => void;
	}
	let { type, empty, onedit }: Props = $props();

	const list = $derived(
		vault.items
			.filter((i) => i.type === type && !isPendingReview(i))
			.sort((a, b) => a.label.localeCompare(b.label))
	);
	function hostOf(i: VaultItem): string {
		const o = (P(i).origins as string[] | undefined)?.[0] ?? String(P(i).url ?? '');
		try {
			return new URL(/^[a-z]+:\/\//i.test(o) ? o : `https://${o}`).host;
		} catch {
			return o || 'No website';
		}
	}
	// Logins sit under their website; a site with 2+ accounts gets a header row with an "Add another account" action.
	const groups = $derived.by(() => {
		const out: { host: string; items: VaultItem[] }[] = [];
		if (type !== 'login') return list.map((i) => ({ host: '', items: [i] }));
		const by = new Map<string, VaultItem[]>();
		for (const i of list) {
			const h = hostOf(i);
			by.set(h, [...(by.get(h) ?? []), i]);
		}
		for (const [host, items] of [...by].sort((a, b) => a[0].localeCompare(b[0]))) out.push({ host, items });
		return out;
	});
	let adding = $state<string | null>(null);
	const serverName = (i: VaultItem) => app.nodes.find((n) => n.id === P(i).source_node)?.name;
	// Changes a server proposed to an existing login/session: never applied until the user accepts them here.
	const reviews = $derived(
		vault.items
			.filter((i) => i.type === type && isPendingReview(i))
			.map((p) => ({ pending: p, target: vault.items.find((t) => t.id === pendingOf(p)?.replaces && t.type === type) ?? null }))
	);
	let busyReview = $state<string | null>(null);
	async function acceptReview(pending: VaultItem, target: VaultItem) {
		busyReview = pending.id;
		try {
			await vault.save({ existing: target, type, payload: acceptedPayload(target, pending) });
			await vault.remove(pending);
			toast.ok(`${target.label} updated. The previous password is kept in its history.`);
		} catch (e) {
			toast.err(errMessage(e));
		} finally {
			busyReview = null;
		}
	}
	async function discardReview(pending: VaultItem) {
		busyReview = pending.id;
		try {
			await vault.remove(pending);
		} catch (e) {
			toast.err(errMessage(e));
		} finally {
			busyReview = null;
		}
	}
	let revealed = $state<Record<string, boolean>>({});
	let deleting = $state<VaultItem | null>(null);

	const P = (i: VaultItem) => i.payload as Record<string, unknown>;
	function scopeText(i: VaultItem): string {
		const s = scopeOf(P(i));
		if (s === 'all') return 'All servers';
		if (!s.length) return 'No servers';
		const names = s.map((id) => app.nodes.find((n) => n.id === id)?.name ?? 'a server');
		return names.join(', ');
	}
	async function copy(text: string, what: string) {
		if (await copyText(text)) toast.ok(`${what} copied.`);
	}
	async function remove() {
		const i = deleting;
		if (!i) return;
		try {
			await vault.remove(i);
			toast.ok(type === 'session' ? 'Session forgotten.' : 'Deleted. Servers that had it are told to delete it too.');
			deleting = null;
		} catch (e) {
			toast.err(errMessage(e));
		}
	}
	const sessionCookies = (i: VaultItem) => ((P(i).storage_state as { cookies?: unknown[] } | undefined)?.cookies ?? []).length;
</script>

{#each reviews as r (r.pending.id)}
	<div class="mb-3 rounded-lg border border-border-strong px-4 py-3 text-sm" data-testid="vault-review-{r.pending.id}">
		<p class="text-label">A server wants to change {r.target?.label ?? 'a saved item'}</p>
		{#if r.target}
			{#each reviewDiff(r.target, r.pending) as d}
				<p class="mt-1 text-subtle">{d.field}: {d.from} becomes {d.to}.</p>
			{/each}
			<p class="mt-1 text-subtle">Only accept this if you or one of your servers just changed it. Your current value stays in the item's history.</p>
		{:else}
			<p class="mt-1 text-subtle">The item it would change no longer exists.</p>
		{/if}
		<div class="mt-2 flex gap-2">
			{#if r.target}<Button size="sm" disabled={busyReview === r.pending.id} onclick={() => acceptReview(r.pending, r.target!)}>Use the new one</Button>{/if}
			<Button variant="ghost" size="sm" disabled={busyReview === r.pending.id} onclick={() => discardReview(r.pending)}>Keep what I have</Button>
		</div>
	</div>
{/each}

{#if list.length}
	<ul class="divide-y divide-border border-y border-border" data-testid="vault-items-{type}">
		{#each groups as g (g.host || g.items[0]!.id)}
			{#if type === 'login' && g.items.length > 1}
				<li class="flex items-center gap-3 bg-hover/40 py-2" data-testid="vault-site-{g.host}">
					<p class="min-w-0 flex-1 truncate text-sm text-label">{g.host} <span class="font-normal text-subtle">· {g.items.length} accounts</span></p>
					<Button variant="ghost" size="sm" onclick={() => (adding = (P(g.items[0]!).origins as string[] | undefined)?.[0] || `https://${g.host}`)} label="Add another account on {g.host}">Add another account</Button>
				</li>
			{/if}
			{#each g.items as i (i.id)}
			<li class="py-3.5" class:pl-4={type === 'login' && g.items.length > 1}>
				<div class="flex items-start gap-3">
					<div class="min-w-0 flex-1">
						<p class="truncate text-label">{i.label}{#if P(i).source === 'agent'} <span class="ml-1.5 rounded-full border border-border px-2 py-px align-middle text-xs font-normal text-subtle" data-testid="agent-badge" title="Created by one of your servers. Review it, or delete it to revoke access.">Added by the agent</span>{/if}</p>
						{#if type === 'login'}
							<p class="truncate text-sm text-subtle">{P(i).username || 'No username'}{#if g.items.length < 2} · {hostOf(i)}{/if}</p>
							{#if P(i).source === 'agent'}<p class="truncate text-xs text-subtle">Created by {serverName(i) ?? 'one of your servers'}{#if P(i).notes} · {P(i).notes}{/if}</p>{/if}
						{:else if type === 'env'}
							<p class="truncate font-mono text-sm text-subtle" style="letter-spacing:0">{P(i).name}</p>
						{:else if type === 'session'}
							<p class="truncate text-sm text-subtle">{P(i).origin} · {sessionCookies(i)} cookies · saved {ago(Number(P(i).captured_at) || i.updated_at)}</p>
						{:else}
							<p class="truncate text-sm text-subtle">{String(P(i).body ?? '').slice(0, 60) || 'Empty note'}</p>
						{/if}
						{#if type !== 'note'}<p class="mt-0.5 truncate text-xs text-subtle">{type === 'session' ? 'Shared with' : 'Used by'}: {scopeText(i)}</p>{/if}
					</div>
					<div class="flex shrink-0 items-center gap-0.5">
						{#if type === 'login' || type === 'env'}
							<Button variant="ghost" size="sm" icon label="{revealed[i.id] ? 'Hide' : 'Show'} {i.label}" onclick={() => (revealed[i.id] = !revealed[i.id])}><Icon name="eye" size={15} /></Button>
							<Button variant="ghost" size="sm" icon label="Copy {type === 'login' ? 'password' : 'value'} of {i.label}" onclick={() => copy(String(type === 'login' ? P(i).password : P(i).value), type === 'login' ? 'Password' : 'Value')}><Icon name="copy" size={15} /></Button>
						{/if}
						{#if type !== 'session'}
							<Button variant="ghost" size="sm" onclick={() => onedit?.(i)} label="Edit {i.label}">Edit</Button>
						{/if}
						<Button variant="ghost" size="sm" onclick={() => (deleting = i)} label="{type === 'session' ? 'Forget session' : 'Delete'} {i.label}">{type === 'session' ? 'Forget session' : 'Delete'}</Button>
					</div>
				</div>
				{#if revealed[i.id] && (type === 'login' || type === 'env')}
					<div class="mt-2 space-y-1.5 rounded-md border border-border px-3 py-2.5 text-sm">
						{#if type === 'login'}
							<p>Username <span class="ml-1 font-mono" style="letter-spacing:0">{P(i).username}</span></p>
							<p>Password <span class="ml-1 break-all font-mono" style="letter-spacing:0">{P(i).password}</span></p>
							{#if P(i).totp_secret}<p>2FA code <span class="ml-1"><TotpCode secret={String(P(i).totp_secret)} /></span></p>{/if}
						{:else}
							<p class="break-all font-mono" style="letter-spacing:0">{P(i).value}</p>
						{/if}
						{#if (P(i).allowed_hosts as string[] | undefined)?.length}<p class="text-subtle">Hosts: {(P(i).allowed_hosts as string[]).join(', ')}</p>{:else}<p class="text-subtle">No allowed hosts: web requests are refused.</p>{/if}
					</div>
				{/if}
			</li>
			{/each}
		{/each}
	</ul>
{:else}
	<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">{empty}</p>
{/if}

<ItemModal type={adding ? 'login' : null} prefill={{ url: adding ?? '' }} onclose={() => (adding = null)} />

<ConfirmModal
	open={!!deleting}
	title="{type === 'session' ? 'Forget' : 'Delete'} {deleting?.label ?? 'this item'}?"
	body={type === 'session' ? 'Your servers stop using this saved login session. You will be asked to sign in again next time.' : "It is deleted from your vault and from every server that holds it. This can't be undone."}
	confirmLabel={type === 'session' ? 'Forget session' : 'Delete'}
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
