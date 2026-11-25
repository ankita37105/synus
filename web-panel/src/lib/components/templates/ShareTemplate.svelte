<script lang="ts">
	// The card shown in chat or the panel after "Share as template". Draft: nothing is public yet, one
	// "Create link" action. Shared: the link, Copy link and Stop sharing. The summary says what goes into the
	// template and what never does.
	import type { BotLook } from '$lib/bots/types';
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Icon from '$lib/components/Icon.svelte';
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
>
	<div class="flex items-center gap-3">
		<BotAvatar {look} size="md" />
		<div class="min-w-0 flex-1">
			<h3 id="{uid}-t" class="truncate text-label">{name} template</h3>
			<p class="text-meta text-subtle">{shared ? 'Anyone with the link can add it' : 'Only you can see this'}</p>
		</div>
		{#if shared}
			<Badge tone="ok"><Icon name="link" size={12} />Shared</Badge>
		{:else}
			<Badge>Draft</Badge>
		{/if}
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

	<div class="flex flex-wrap items-center gap-2">
		<Button size="sm" variant="ghost" onclick={() => onview?.()}>View details</Button>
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
		{:else}
			<Button size="sm" variant="primary" loading={busy} onclick={() => oncreatelink?.()}>
				<Icon name="link" size={14} />Create link
			</Button>
		{/if}
	</div>
	<p class="sr-only" aria-live="polite">{copied ? 'Link copied' : ''}</p>
</section>
