<script lang="ts">
	// Rows for one item type (login / env / note / session) with reveal, copy, edit and delete.
	import { errMessage } from '$lib/api/client';
	import { toast } from '$lib/state/toast.svelte';
	import { ago } from '$lib/util/time';
	import { scopeOf, type VaultItem } from '$lib/vault/items';
	import { copyText } from '$lib/vault/util';
	import { vault } from '$lib/vault/vault.svelte';
	import { app } from '$lib/state/app.svelte';
	import Button from '../Button.svelte';
	import ConfirmModal from '../ConfirmModal.svelte';
	import Icon from '../Icon.svelte';
	import TotpCode from './TotpCode.svelte';

	interface Props {
		type: 'login' | 'env' | 'note' | 'session';
		empty: string;
		onedit?: (item: VaultItem) => void;
	}
	let { type, empty, onedit }: Props = $props();

	const list = $derived(
		vault.items
			.filter((i) => i.type === type)
			.sort((a, b) => a.label.localeCompare(b.label))
	);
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

{#if list.length}
	<ul class="divide-y divide-border border-y border-border" data-testid="vault-items-{type}">
		{#each list as i (i.id)}
			<li class="py-3.5">
				<div class="flex items-start gap-3">
					<div class="min-w-0 flex-1">
						<p class="truncate text-label">{i.label}</p>
						{#if type === 'login'}
							<p class="truncate text-sm text-subtle">{P(i).username || 'No username'} · {(P(i).origins as string[] | undefined)?.[0]?.replace('https://', '')}</p>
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
	</ul>
{:else}
	<p class="rounded-lg border border-dashed border-border-strong px-4 py-6 text-center text-sm text-muted">{empty}</p>
{/if}

<ConfirmModal
	open={!!deleting}
	title="{type === 'session' ? 'Forget' : 'Delete'} {deleting?.label ?? 'this item'}?"
	body={type === 'session' ? 'Your servers stop using this saved login session. You will be asked to sign in again next time.' : "It is deleted from your vault and from every server that holds it. This can't be undone."}
	confirmLabel={type === 'session' ? 'Forget session' : 'Delete'}
	danger
	onconfirm={remove}
	onclose={() => (deleting = null)}
/>
