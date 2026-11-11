<script lang="ts">
	// Compact "finish setting up" card. Replaces the old forced onboarding: every step is
	// optional and links to where it can be done. Once everything is done it can be dismissed.
	import { app } from '$lib/state/app.svelte';
	import { prefs } from '$lib/state/prefs.svelte';
	import Icon from './Icon.svelte';

	// A model key is enough to start (it can run on Synus without a server), so the server is optional.
	const items = $derived([
		{ id: 'key', label: 'Add a model key', href: '/settings/models', done: app.setup.key, optional: false },
		{ id: 'server', label: 'Connect a server', href: '/settings/servers', done: app.setup.server, optional: true },
		{ id: 'agent', label: 'Name your agent', href: '/settings/account', done: app.setup.agent, optional: false }
	]);
	const doneCount = $derived(items.filter((i) => i.done).length);
	const complete = $derived(items.every((i) => i.done || i.optional));

	// Remember that the user actually saw an incomplete checklist, so people who set
	// everything up long ago never see a "all done" card.
	$effect(() => {
		if (app.dataLoaded && !complete && !prefs.setupSeenIncomplete) {
			prefs.setupSeenIncomplete = true;
			prefs.save();
		}
	});
	const visible = $derived(
		app.dataLoaded && !prefs.setupDismissed && (!complete || prefs.setupSeenIncomplete)
	);

	function dismiss() {
		prefs.setupDismissed = true;
		prefs.save();
	}
</script>

{#if visible}
	<section class="rounded-lg border border-border bg-surface p-4" aria-label="Setup checklist" data-testid="setup-checklist">
		<div class="mb-3 flex items-center justify-between gap-3">
			<p class="text-label">
				{complete ? 'You’re all set' : 'Finish setting up'}
				<span class="ml-1.5 text-xs font-normal text-subtle">{doneCount} of {items.length}</span>
			</p>
			{#if complete}
				<button type="button" class="pressable rounded-full px-2.5 py-1 text-sm text-muted hover:bg-hover hover:text-fg" onclick={dismiss}>Dismiss</button>
			{:else}
				<a href="/onboarding" class="text-sm text-muted hover:text-fg hover:underline">Guided setup</a>
			{/if}
		</div>
		<ul class="grid gap-1.5 sm:grid-cols-3">
			{#each items as i (i.id)}
				<li>
					<a
						href={i.href}
						data-done={i.done}
						class="pressable flex items-center gap-2.5 rounded-md border border-border px-3 py-2 text-sm hover:border-border-strong hover:bg-hover {i.done ? 'text-muted' : 'text-fg'}"
					>
						<span class="flex h-5 w-5 shrink-0 items-center justify-center rounded-full border {i.done ? 'border-transparent bg-done text-[var(--on-waiting)]' : 'border-border-strong'}">
							{#if i.done}<Icon name="check" size={12} />{/if}
						</span>
						<span class="min-w-0 flex-1 truncate {i.done ? 'line-through decoration-border-strong' : ''}">{i.label}{#if i.optional && !i.done}<span class="ml-1.5 text-xs text-subtle no-underline">(optional)</span>{/if}</span>
						<span class="sr-only">{i.done ? '(done)' : '(to do)'}</span>
					</a>
				</li>
			{/each}
		</ul>
	</section>
{/if}
