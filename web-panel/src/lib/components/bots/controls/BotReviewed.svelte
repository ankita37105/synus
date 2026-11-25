<script lang="ts">
	// "Reviewed": what the reviewer and the rules decided for this bot, newest first. Each row says
	// what was asked, the verdict, who decided (in plain words) and when. A block that happened while
	// the chat was in Bypass is marked, because Bypass cannot lift a block-list rule. Older rows load
	// with the `before` cursor.
	import { untrack } from 'svelte';
	import { api, errMessage, SOURCE_TEXT, VERDICT_TEXT, type BotReview } from '$lib/api';
	import { ago } from '$lib/util/time';
	import Badge from '$lib/components/Badge.svelte';
	import Button from '$lib/components/Button.svelte';
	import Spinner from '$lib/components/Spinner.svelte';

	interface Props {
		botId: string;
		/** rows per page (the hub caps it at 100) */
		pageSize?: number;
		load?: (botId: string, opts: { before?: number; limit: number }) => Promise<BotReview[]>;
		class?: string;
	}
	let { botId, pageSize = 20, load = (id, o) => api.botReviews(id, o), class: cls = '' }: Props = $props();

	const uid = $props.id();
	const TONE = { approve: 'ok', deny: 'err', escalate: 'warn' } as const;

	let rows = $state<BotReview[]>([]);
	let loaded = $state(false);
	let more = $state(false);
	let busy = $state(false);
	let error = $state('');
	let seq = 0;

	$effect(() => {
		const id = botId;
		untrack(() => {
			rows = [];
			loaded = false;
			more = false;
			void fetchPage(id, undefined);
		});
	});

	async function fetchPage(id: string, before: number | undefined) {
		const mine = ++seq;
		busy = true;
		error = '';
		try {
			const page = await load(id, { ...(before ? { before } : {}), limit: pageSize });
			if (mine !== seq) return;
			rows = before ? [...rows, ...page.filter((p) => !rows.some((r) => r.id === p.id))] : page;
			more = page.length >= pageSize;
			loaded = true;
		} catch (e) {
			if (mine !== seq) return;
			error = errMessage(e);
			loaded = true;
		} finally {
			if (mine === seq) busy = false;
		}
	}
	function loadMore() {
		const last = rows[rows.length - 1];
		if (last && !busy) void fetchPage(botId, last.created_at);
	}
	const by = (r: BotReview) => (r.source === 'reviewer' && r.model ? `the reviewer (${r.model})` : SOURCE_TEXT[r.source]);
</script>

<section class="flex flex-col gap-3 {cls}" aria-labelledby="{uid}-h" data-testid="bot-reviewed">
	<div class="flex flex-col gap-0.5">
		<h3 id="{uid}-h" class="text-label">Reviewed</h3>
		<p class="text-sm text-subtle">Risky actions this bot tried, and what was decided.</p>
	</div>

	{#if !loaded}
		<div class="flex justify-center py-4"><Spinner /></div>
	{:else if error && !rows.length}
		<p class="rounded-card bg-danger-soft px-3 py-2 text-sm text-danger" role="alert" data-testid="bot-reviewed-error">{error}</p>
	{:else if !rows.length}
		<p class="rounded-card border border-border px-3 py-3 text-sm text-muted" data-testid="bot-reviewed-empty">Nothing reviewed yet</p>
	{:else}
		<ul class="flex flex-col divide-y divide-border rounded-card border border-border" data-testid="bot-reviewed-list">
			{#each rows as r (r.id)}
				<li class="flex flex-col gap-1 px-3 py-2.5" data-testid="bot-review-row" data-verdict={r.verdict} data-source={r.source} data-bypass={r.bypass}>
					<div class="flex flex-wrap items-center gap-1.5">
						<Badge tone={TONE[r.verdict]}><span data-testid="bot-review-verdict">{VERDICT_TEXT[r.verdict]}</span></Badge>
						{#if r.bypass}
							<Badge tone="warn"><span data-testid="bot-review-bypass">Bypass</span></Badge>
						{/if}
						<span class="min-w-0 flex-1 truncate font-mono text-meta text-muted">{r.tool}</span>
						<time class="shrink-0 text-meta text-subtle" datetime={new Date(r.created_at).toISOString()}>{ago(r.created_at)}</time>
					</div>
					<p class="break-words text-sm text-fg">{r.summary}</p>
					<p class="text-sm text-muted" data-testid="bot-review-why">
						Decided by {by(r)}{r.reason ? `: ${r.reason}` : '.'}
						{#if r.bypass && r.verdict === 'deny'} Bypass does not lift this.{/if}
					</p>
				</li>
			{/each}
		</ul>
		{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
		{#if more}
			<div class="flex justify-center">
				<Button variant="secondary" size="sm" loading={busy} onclick={loadMore}><span data-testid="bot-reviewed-more">Load more</span></Button>
			</div>
		{/if}
	{/if}
</section>
