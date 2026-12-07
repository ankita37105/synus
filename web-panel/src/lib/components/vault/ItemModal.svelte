<script lang="ts">
	// Add / edit a vault item: website login, API key (env) or secure note.
	import { errMessage } from '$lib/api/client';
	import { pvault } from '$lib/api/pvault';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { ms } from '$lib/util/time';
	import { originHash, parseHosts, siteHost, VaultError, type EnvPayload, type LoginPayload, type NotePayload } from '$lib/vault/crypto';
	import { originFromInput } from '$lib/vault/encoding';
	import { scopeOf, type VaultItem } from '$lib/vault/items';
	import { copyText, parseTotpSecret } from '$lib/vault/util';
	import { vault } from '$lib/vault/vault.svelte';
	import Button from '../Button.svelte';
	import Input from '../Input.svelte';
	import Modal from '../Modal.svelte';
	import Select from '../Select.svelte';
	import Textarea from '../Textarea.svelte';
	import PasswordField from './PasswordField.svelte';
	import ScopePicker from './ScopePicker.svelte';

	interface Props {
		type: 'login' | 'env' | 'note' | null;
		existing?: VaultItem | null;
		/** Opens a new item with these fields filled in (for "Add another account"). */
		prefill?: { url?: string };
		onclose: () => void;
	}
	let { type, existing: existingProp = null, prefill, onclose }: Props = $props();

	// "Add another account" inside a login's modal turns it into a new-login form for the same website.
	let forceNew = $state(false);
	const existing = $derived(forceNew ? null : existingProp);
	const prefillUrl = $derived(forceNew ? String(((existingProp?.payload ?? {}) as Record<string, unknown>).url ?? '') : (prefill?.url ?? ''));

	let label = $state('');
	let url = $state('');
	let username = $state('');
	let secret = $state('');
	let totp = $state('');
	let name = $state('');
	let hosts = $state('');
	let site = $state('');
	let notes = $state('');
	let body = $state('');
	let scope = $state<'all' | string[]>('all');
	let keepAlive = $state(true);
	let singleSession = $state(false);
	let ownerNode = $state('');
	let busy = $state(false);
	let error = $state('');

	$effect(() => {
		if (!type) {
			forceNew = false;
			return;
		}
		error = '';
		const p = (existing?.payload ?? {}) as Record<string, unknown>;
		label = String((type === 'note' ? p.title : p.label) ?? '');
		url = String(p.url ?? '') || (existing ? '' : prefillUrl);
		username = String(p.username ?? '');
		secret = String((type === 'login' ? p.password : p.value) ?? '');
		totp = String(p.totp_secret ?? '');
		name = String(p.name ?? '');
		hosts = ((p.allowed_hosts as string[] | undefined) ?? []).join(', ');
		site = String(p.site ?? '');
		notes = String(p.notes ?? '');
		body = String(p.body ?? '');
		scope = existing ? scopeOf(p) : 'all';
		keepAlive = p.keep_alive !== false;
		singleSession = p.single_session === true;
		ownerNode = typeof p.owner_node === 'string' ? p.owner_node : '';
	});
	const ownerOptions = $derived(app.nodes.map((n) => ({ value: n.id, label: n.name })));
	const effectiveOwner = $derived(ownerOptions.some((o) => o.value === ownerNode) ? ownerNode : (ownerOptions[0]?.value ?? ''));

	/** Tell the hub which sites allow only one signed-in device, and which server holds it. Never blocks the save. */
	async function syncSites(now: LoginPayload, before: Record<string, unknown>) {
		if (now.single_session !== true && before.single_session !== true) return;
		const origins = [...new Set([...(now.origins ?? []), ...(((before.origins as string[] | undefined) ?? []))])];
		try {
			for (const o of origins) {
				await pvault.putSite(originHash(o), { single_session: now.single_session === true, owner_node: now.single_session === true ? (now.owner_node ?? '') : '' });
			}
		} catch (e) {
			toast.warn(`Your login is saved, but we couldn't update the one-device setting for it: ${errMessage(e)} Open it and save again to retry.`);
		}
	}

	const P = $derived((existing?.payload ?? {}) as Record<string, unknown>);
	const isAgent = $derived(type === 'login' && P.source === 'agent');
	const serverName = $derived(app.nodes.find((n) => n.id === P.source_node)?.name ?? 'one of your servers');
	const createdOn = $derived(new Date(ms((P.created_at as number | string | undefined) ?? existing?.created_at)).toLocaleDateString());
	const previous = $derived(
		((Array.isArray(P.previous_passwords) ? P.previous_passwords : []) as { password?: string; replaced_at?: number }[]).filter((x) => x && x.password)
	);
	const safeUrl = $derived(/^https?:\/\//i.test(String(P.url ?? '')) ? String(P.url) : '');
	async function copyUser() {
		if (await copyText(username)) toast.ok('Username copied.');
	}
	async function copyOld(pw: string) {
		if (await copyText(pw)) toast.ok('Old password copied.');
	}

	const titles = { login: 'website login', env: 'API key', note: 'note' };

	async function save() {
		if (!type) return;
		error = '';
		busy = true;
		try {
			const base = { ...((existing?.payload ?? {}) as Record<string, unknown>), v: 1 as const };
			let payload: Record<string, unknown>;
			if (type === 'login') {
				if (!url.trim()) throw new VaultError('bad_url', 'Enter the website address.');
				if (!username.trim() && !secret) throw new VaultError('bad_value', 'Enter a username and password.');
				const origin = originFromInput(url);
				let allowed = parseHosts(hosts);
				if (!allowed.length) allowed = [new URL(origin).hostname];
				const t = totp.trim();
				if (t) {
					try {
						parseTotpSecret(t);
					} catch {
						throw new VaultError('bad_totp', 'That 2FA secret is not valid. Paste the base32 key or the otpauth:// link.');
					}
				}
				const lp: LoginPayload = {
					...(base as LoginPayload),
					label: label.trim() || new URL(origin).hostname,
					url: /^[a-z]+:\/\//i.test(url.trim()) ? url.trim() : `https://${url.trim()}`,
					origins: [origin, ...(((base as LoginPayload).origins ?? []).slice(1) as string[])],
					username: username.trim(),
					password: secret,
					allowed_hosts: allowed,
					notes: notes.trim(),
					scope
				};
				if (t) lp.totp_secret = t;
				else delete lp.totp_secret;
				lp.keep_alive = keepAlive;
				if (singleSession) {
					lp.single_session = true;
					lp.owner_node = effectiveOwner;
				} else {
					delete lp.single_session;
					delete lp.owner_node;
				}
				payload = lp;
			} else if (type === 'env') {
				const host = siteHost(site);
				let allowed = parseHosts(hosts);
				// No hosts given: the key works on its website and the site's subdomains (api., uploads., ...).
				if (!allowed.length && host) allowed = [host, `*.${host}`];
				const ep: EnvPayload = {
					...(base as EnvPayload),
					label: label.trim(),
					name: name.trim(),
					value: secret,
					allowed_hosts: allowed,
					notes: notes.trim(),
					scope
				};
				if (host) ep.site = host;
				else delete ep.site;
				payload = ep;
			} else {
				const np: NotePayload = { ...(base as NotePayload), title: label.trim(), body };
				payload = np;
			}
			await vault.save({ existing, type, payload });
			toast.ok(existing ? 'Saved.' : `Saved. Your ${titles[type]} is encrypted.`);
			if (type === 'login') await syncSites(payload as unknown as LoginPayload, (existing?.payload ?? {}) as Record<string, unknown>);
			secret = '';
			totp = '';
			body = '';
			onclose();
		} catch (e) {
			error = e instanceof VaultError ? e.message : errMessage(e);
		} finally {
			busy = false;
		}
	}
</script>

<Modal open={!!type} title="{existing ? 'Edit' : 'Add'} {type ? titles[type] : ''}" width="max-w-xl" {onclose}>
	{#if type}
		{#if type === 'login' && existing}
			<div class="mb-4 space-y-1.5 rounded-md border border-border px-3 py-2.5 text-sm" data-testid="login-details">
				{#if safeUrl}
					<p>Website <a class="ml-1 break-all text-accent underline" href={safeUrl} target="_blank" rel="noopener noreferrer">{safeUrl}</a></p>
				{/if}
				{#if username}
					<p class="flex items-center gap-1">Username <span class="ml-1 break-all font-mono" style="letter-spacing:0">{username}</span>
						<Button variant="ghost" size="sm" onclick={copyUser} label="Copy username">Copy</Button></p>
				{/if}
				{#if isAgent}
					<p class="text-subtle" data-testid="created-by"><span class="rounded-full border border-border px-2 py-px text-xs">Added by a bot</span> Created by {serverName} on {createdOn}</p>
					{#if P.notes}<p class="text-subtle" data-testid="agent-notes">{P.notes}</p>{/if}
				{/if}
				{#if previous.length}
					<details data-testid="previous-passwords">
						<summary class="cursor-pointer text-subtle">Previous passwords ({previous.length})</summary>
						<ul class="mt-1.5 space-y-1">
							{#each previous as old}
								<li class="flex items-center gap-2"><span class="break-all font-mono" style="letter-spacing:0">{old.password}</span>
									<Button variant="ghost" size="sm" onclick={() => copyOld(String(old.password))} label="Copy old password">Copy</Button></li>
							{/each}
						</ul>
					</details>
				{/if}
				<Button variant="ghost" size="sm" onclick={() => (forceNew = true)}>Add another account</Button>
			</div>
		{/if}
		<form class="space-y-4" onsubmit={(e) => { e.preventDefault(); void save(); }} autocomplete="off">
			{#if type === 'login'}
				<div class="grid gap-4 sm:grid-cols-2">
					<Input label="Website" bind:value={url} placeholder="https://github.com" />
					<Input label="Name" bind:value={label} placeholder="GitHub (personal)" hint="How your bots refer to it." />
				</div>
				<div class="grid gap-4 sm:grid-cols-2">
					<Input label="Username" bind:value={username} autocomplete="off" />
					<PasswordField label="Password" bind:value={secret} generate autocomplete="new-password" />
				</div>
				<PasswordField label="2FA secret (optional)" bind:value={totp} hint="The base32 key or otpauth:// link from the site. Synus computes the code for your bots." />
				<div class="space-y-2.5">
					<label class="flex cursor-pointer items-start gap-2.5 text-sm">
						<input type="checkbox" class="mt-0.5 h-4 w-4 accent-[var(--accent)]" bind:checked={keepAlive} />
						<span><span class="text-label font-normal">Keep me logged in</span><br /><span class="text-subtle">Synus can refresh this login in the background when it expires.</span></span>
					</label>
					<label class="flex cursor-pointer items-start gap-2.5 text-sm">
						<input type="checkbox" class="mt-0.5 h-4 w-4 accent-[var(--accent)]" bind:checked={singleSession} />
						<span><span class="text-label font-normal">This site logs out other devices</span><br /><span class="text-subtle">Signing in on one server signs you out on the others, so Synus keeps the login on just one.</span></span>
					</label>
					{#if singleSession}
						{#if ownerOptions.length}
							<div class="max-w-xs pl-6"><Select label="Use this server for it" value={effectiveOwner} options={ownerOptions} onchange={(v) => (ownerNode = v)} /></div>
						{:else}
							<p class="pl-6 text-sm text-subtle">Connect a server first, then choose which one should use this login.</p>
						{/if}
					{/if}
				</div>
				<Input label="Allowed hosts" bind:value={hosts} placeholder="github.com, *.github.com" hint="Your bots can only use this login on these hosts. Empty uses the website's host." />
			{:else if type === 'env'}
				<div class="grid gap-4 sm:grid-cols-2">
					<Input label="Name" bind:value={label} placeholder="OpenAI" hint="How your bots refer to it." />
					<Input label="Variable" bind:value={name} placeholder="OPENAI_API_KEY" mono />
				</div>
				<Input label="Website" bind:value={site} placeholder="higgsfield.ai" hint="The site this key is for. Your bots see it, so they know which key to use where." />
				<PasswordField label="Value" bind:value={secret} multiline />
				<Input label="Allowed hosts" bind:value={hosts} placeholder="api.openai.com" hint="Web requests that use this key are limited to these hosts. Empty uses the website and its subdomains; with no website, web requests are refused." />
			{:else}
				<Input label="Title" bind:value={label} placeholder="Wi-Fi at the office" />
				<Textarea label="Note" bind:value={body} rows={7} />
			{/if}
			{#if type !== 'note'}
				<Input label="Note for your bots (optional)" bind:value={notes} placeholder="Use only for publishing releases" />
				<ScopePicker bind:scope />
			{/if}
			<p class="text-sm text-muted">Encrypted in this browser. Synus stores it locked and cannot read it.</p>
			{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
			<button type="submit" class="hidden" aria-hidden="true" tabindex="-1">Save</button>
		</form>
	{/if}
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} onclick={save}>Save</Button>
	{/snippet}
</Modal>
