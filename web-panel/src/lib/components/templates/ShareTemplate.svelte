<script lang="ts">
	// The card shown in chat or the panel after "Share as template". Draft: nothing is public yet, one
	// "Create link" action. Shared: the link, Copy link and Stop sharing. The summary says what goes into the
	// template and what never does.
	import type { BotLook } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import { shareSummary } from './templates';

	interface Props {
		name: string;
		look: BotLook;
		status: 'draft' | 'shared';
		/** the public link once shared */
		link?: string;
		memories: number;
		connectors: number;
		/** create link / stop sharing in flight */
		busy?: boolean;
		/** accounts it is shared with (Team); empty = nobody */
		sharedWith?: { email: string }[];
		/** add one account email to the team list */
		onshareteam?: (email: string) => void | Promise<void>;
		onunshare?: (email: string) => void;
		/** why the last team share failed (unknown email ...) */
		teamError?: string;
		onview?: () => void;
		oncreatelink?: () => void;
		/** called after the link was copied */
		oncopy?: (link: string) => void;
		onstop?: () => void;
		class?: string;
	}
	let {
		name,
		look,
		status,
		link,
		memories,
		connectors,
		busy = false,
		sharedWith = [],
		onshareteam,
		onunshare,
		teamError = '',
		onview,
		oncreatelink,
		oncopy,
		onstop,
		class: cls = ''
	}: Props = $props();

	const uid = `st${Math.random().toString(36).slice(2, 9)}`;
	let copied = $state(false);
	let timer: ReturnType<typeof setTimeout> | undefined;
	const shared = $derived(status === 'shared' && !!link);
	// Audience for an unpublished template: a public link, or Team (an allow-list of account emails).
	let picked = $state<'link' | 'team' | null>(null);
	const audience = $derived(picked ?? (sharedWith.length ? 'team' : 'link'));
	const team = $derived(!shared && sharedWith.length > 0);
	let email = $state('');
	async function addTeam(e: Event) {
		e.preventDefault();
		const v = email.trim();
		if (!v || busy) return;
		await onshareteam?.(v);
		email = '';
	}

	async function copy() {
		if (!link) return;
		try {
			await navigator.clipboard.writeText(link);
			copied = true;
			clearTimeout(timer);
			timer = setTimeout(() => (copied = false), 2000);
			oncopy?.(link);
		} catch {
			// clipboard blocked: the link stays selectable in the field
			document.getElementById(`${uid}-link`)?.focus();
		}
	}
	$effect(() => () => clearTimeout(timer));
</script>

<section
	class="flex w-full max-w-md flex-col gap-3 rounded-card border border-border bg-surface p-4 {cls}"
	aria-labelledby="{uid}-t"
	data-testid="share-template"
	data-status={shared ? 'shared' : 'draft'}
	data-visibility={shared ? 'link' : team ? 'team' : 'private'}
>
	<div class="flex items-center gap-3">
		<BotAvatar {look} size="md" />
		<div class="min-w-0 flex-1">
			<h3 id="{uid}-t" class="truncate text-label">{name} template</h3>
			<p class="text-meta text-subtle">{shared
					? 'Public link: anyone with it can add this bot'
					: team
						? `Team: ${sharedWith.length} ${sharedWith.length === 1 ? 'person' : 'people'} can add this bot`
						: 'Only you can see this until you publish'}</p>
		</div>
		{#if shared}
			<Badge tone="ok"><Icon name="link" size={12} />Shared</Badge>
		{:else if team}
			<Badge tone="ok"><Icon name="users" size={12} />Team</Badge>
		{:else}
			<Badge><span class="h-1.5 w-1.5 rounded-full bg-subtle" aria-hidden="true"></span>Unpublished</Badge>
		{/if}
	</div>

	<div class="flex items-center justify-center rounded-ctl bg-raised py-6" aria-hidden="true">
		<BotAvatar {look} size="lg" />
	</div>

	<p class="text-sm text-fg-2" data-testid="share-template-summary">{shareSummary(memories, connectors)}</p>

	{#if shared && link}
		<div class="flex items-center gap-2">
			<label class="sr-only" for="{uid}-link">Template link</label>
			<input
				id="{uid}-link"
				readonly
				value={link}
				class="h-9 min-w-0 flex-1 rounded-ctl border border-[var(--input-border)] bg-transparent px-3 font-mono text-xs text-fg-2 focus:border-accent focus:outline-none"
				onfocus={(e) => e.currentTarget.select()}
				data-testid="share-template-link"
			/>
		</div>
	{/if}

	{#if !shared}
		<div class="flex flex-col gap-2" data-testid="share-audience">
			<Segmented
				label="Who can add this bot"
				size="sm"
				value={audience}
				options={[
					{ value: 'link', label: 'Public link' },
					{ value: 'team', label: 'Team' }
				]}
				onchange={(v) => (picked = v)}
			/>
			{#if audience === 'team'}
				<form class="flex items-center gap-2" onsubmit={addTeam}>
					<label class="sr-only" for="{uid}-email">Account email</label>
					<input
						id="{uid}-email"
						type="email"
						bind:value={email}
						placeholder="Email of a Synus account"
						autocomplete="off"
						class="h-9 min-w-0 flex-1 rounded-ctl border border-[var(--input-border)] bg-transparent px-3 text-[16px] text-fg placeholder:text-subtle focus:border-accent focus:outline-none md:text-sm"
						aria-invalid={teamError ? 'true' : undefined}
						data-testid="share-team-email"
					/>
					<Button type="submit" size="sm" variant="primary" loading={busy} disabled={!email.trim()}>Share</Button>
				</form>
				{#if teamError}<p class="text-sm text-danger" role="alert" data-testid="share-team-error">{teamError}</p>{/if}
				<p class="text-meta text-subtle">Shared by exact email: people need that email verified in Settings → Account to see team templates. You can remove them any time.</p>
				{#if sharedWith.length}
					<ul class="flex flex-col gap-1" aria-label="Shared with" data-testid="share-team-list">
						{#each sharedWith as p (p.email)}
							<li class="flex items-center gap-2 rounded-ctl bg-raised px-3 py-1.5 text-sm">
								<span class="min-w-0 flex-1 truncate">{p.email}</span>
								<Button size="sm" variant="ghost" onclick={() => onunshare?.(p.email)}>Remove</Button>
							</li>
						{/each}
					</ul>
				{/if}
			{/if}
		</div>
	{/if}

	<div class="flex flex-wrap items-center gap-2">
		<Button size="sm" variant="secondary" onclick={() => onview?.()}>View details</Button>
		{#if shared && link}
			<a
				href="{link}{link.includes('?') ? '&' : '?'}format=json"
				download
				class="pressable inline-flex h-8 items-center gap-1.5 rounded-ctl px-3 text-sm text-fg-2 hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
				data-testid="share-template-download"
			>
				<Icon name="download" size={14} />Download file
			</a>
		{/if}
		<span class="flex-1"></span>
		{#if shared}
			<Button size="sm" variant="danger" loading={busy} onclick={() => onstop?.()}>Stop sharing</Button>
			<Button size="sm" variant="primary" onclick={copy}>
				<Icon name={copied ? 'check' : 'copy'} size={14} />{copied ? 'Copied' : 'Copy link'}
			</Button>
		{:else if audience === 'link'}
			<Button size="sm" variant="primary" loading={busy} onclick={() => oncreatelink?.()}>
				<Icon name="link" size={14} />Publish
			</Button>
		{/if}
	</div>
	<p class="sr-only" aria-live="polite">{copied ? 'Link copied' : ''}</p>
</section>
