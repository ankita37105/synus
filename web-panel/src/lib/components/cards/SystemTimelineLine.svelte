<script module lang="ts">
	import type { MessageMeta } from '$lib/api/channels';
	import type { SystemLineKind } from '$lib/bots/types';

	/** meta.line -> SystemLine kind (joined/left/lead/guard keep their names) */
	export function lineKind(meta: MessageMeta): SystemLineKind {
		return meta.line;
	}
	/** lines that open the exchange behind them */
	export function expandsExchange(meta: MessageMeta): boolean {
		return !!meta.link_id && (meta.line === 'exchange' || meta.line === 'messaged' || meta.line === 'message_from');
	}
</script>

<script lang="ts">
	// A system message with `meta.line` (docs/specs/PHASE3-BOT-MESSAGING.md section 2) drawn as a
	// quiet SystemLine: messaged / message_from / exchange (expandable: loads the exchange and lists
	// who said what), guard, joined / left / lead. Bot ids become names through the bot directory.
	import type { Message } from '$lib/api/types';
	import { channelsApi, systemLineOf, type BotLinkRow } from '$lib/api/channels';
	import { errMessage } from '$lib/api/client';
	import { botDirectory } from '$lib/state/channels.svelte';
	import { ms } from '$lib/util/time';
	import SystemLine from './SystemLine.svelte';
	import Spinner from '../Spinner.svelte';

	interface Props {
		message: Pick<Message, 'id' | 'role' | 'meta' | 'content' | 'created_at'>;
		class?: string;
	}
	let { message, class: cls = '' }: Props = $props();

	const meta = $derived(systemLineOf(message));
	$effect(() => {
		if (meta?.bots.length && !botDirectory.loaded) void botDirectory.load();
	});
	const bots = $derived.by(() => {
		const seen = new Set<string>();
		return (meta?.bots ?? []).filter((id) => !seen.has(id) && seen.add(id)).map((id) => botDirectory.chip(id));
	});
	const at = $derived.by(() => {
		const t = ms(message.created_at);
		return t ? new Date(t).toISOString() : undefined;
	});
	const text = $derived(meta?.line === 'guard' ? meta.text || message.content : meta?.text);
	const canExpand = $derived(!!meta && expandsExchange(meta));

	let open = $state(false);
	let links = $state<BotLinkRow[] | null>(null);
	let loading = $state(false);
	let error = $state('');
	$effect(() => {
		if (!open || links || loading || !meta?.link_id) return;
		const id = meta.link_id;
		loading = true;
		error = '';
		channelsApi
			.exchange(id)
			.then((l) => (links = l))
			.catch((e) => (error = errMessage(e)))
			.finally(() => (loading = false));
	});
	const name = (id: string) => botDirectory.chip(id).name;
	/** the read-only A ⇄ B conversation behind this exchange (the first link names both bots) */
	const pairHref = $derived.by(() => {
		const first = links?.[0];
		if (!first || !first.from_bot_id || !first.to_bot_id) return '';
		return `/b/${encodeURIComponent(first.from_bot_id)}/with/${encodeURIComponent(first.to_bot_id)}`;
	});
</script>

{#if meta}
	<div data-testid="timeline-system-line" data-line={meta.line} data-code={meta.code ?? undefined} class={cls}>
		{#if canExpand}
			<SystemLine kind={lineKind(meta)} {bots} {text} count={meta.count} {at} expandable bind:open>
				{#if loading}
					<div class="flex justify-center py-2 text-subtle"><Spinner size={14} /></div>
				{:else if error}
					<p class="text-sm text-danger" data-testid="exchange-error">{error}</p>
				{:else if links}
					{#if links.length}
						<ol class="space-y-2" data-testid="exchange-list" aria-label="Messages between the bots">
							{#each links as l (l.id)}
								<li class="min-w-0" data-testid="exchange-item" data-kind={l.kind} data-status={l.status}>
									<p class="text-micro text-subtle">
										<span class="font-medium text-muted">{name(l.from_bot_id)}</span>
										<span aria-hidden="true">→</span><span class="sr-only">to</span>
										<span class="font-medium text-muted">{name(l.to_bot_id)}</span>
										{#if l.status === 'blocked'}<span class="text-waiting"> · stopped</span>{/if}
									</p>
									<p class="whitespace-pre-wrap break-words text-sm text-fg-2">{l.text}</p>
								</li>
							{/each}
						</ol>
						{#if pairHref}
							<a href={pairHref} class="mt-2.5 inline-flex rounded-full border border-border px-3 py-1 text-micro font-medium text-muted hover:bg-hover hover:text-fg" data-testid="open-pair">
								Open conversation
							</a>
						{/if}
					{:else}
						<p class="text-sm text-subtle">No messages to show.</p>
					{/if}
				{/if}
			</SystemLine>
		{:else}
			<SystemLine kind={lineKind(meta)} {bots} {text} count={meta.count} {at} />
		{/if}
	</div>
{/if}
