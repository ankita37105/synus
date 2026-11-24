<script lang="ts">
	// Settings window: a large centered dialog with a section list on the left and a scrollable pane on
	// the right. On phones it is a full-screen sheet: the list first, tapping a section drills in.
	import { fade, fly } from 'svelte/transition';
	import { dur, isTopModal, portal, registerModal, trapTab, unregisterModal } from '$lib/util/a11y';
	import { closeSettings, openSettings, settings } from '$lib/state/settings.svelte';
	import Icon from '../Icon.svelte';
	import Spinner from '../Spinner.svelte';
	import SettingsNav from './SettingsNav.svelte';
	import { sectionDef } from './registry';

	let root = $state<HTMLDivElement | null>(null);
	let panel = $state<HTMLDivElement | null>(null);
	let scroller = $state<HTMLDivElement | null>(null);

	const open = $derived(settings.open);
	const def = $derived(sectionDef(settings.section));
	const loading = $derived(def.load());

	$effect(() => {
		settings.remember();
	});

	// modal behaviour: everything behind goes inert, focus moves in and returns to the opener on close
	$effect(() => {
		if (open && root) {
			const layer = root;
			const previous = document.activeElement as HTMLElement | null;
			registerModal(layer);
			queueMicrotask(() => {
				const first = panel?.querySelector<HTMLElement>('[aria-current="page"]');
				(first && first.getClientRects().length ? first : panel)?.focus();
			});
			return () => {
				unregisterModal(layer);
				previous?.focus?.();
			};
		}
	});

	// each section starts at the top
	$effect(() => {
		void settings.section;
		if (scroller) scroller.scrollTop = 0;
	});

	function onkey(e: KeyboardEvent) {
		if (!open || !isTopModal(root)) return;
		if (e.key === 'Escape') {
			e.stopPropagation();
			closeSettings();
		}
		trapTab(e, panel);
	}
</script>

<svelte:window onkeydown={onkey} />

{#if open}
	<!-- Moved to <body> so everything behind it can be made inert while it is open. -->
	<div bind:this={root} use:portal class="fixed inset-0 z-modal flex items-stretch justify-center p-0 md:items-center md:p-6">
		<button
			type="button"
			tabindex="-1"
			aria-label="Close settings"
			class="absolute inset-0 cursor-default backdrop-blur-sm"
			style="background: var(--overlay)"
			onclick={closeSettings}
			transition:fade={{ duration: dur(150) }}
		></button>
		<div
			bind:this={panel}
			role="dialog"
			aria-modal="true"
			aria-label="Settings"
			data-testid="settings-overlay"
			tabindex="-1"
			class="relative flex h-full w-full flex-col overflow-hidden bg-bg outline-none md:h-[min(720px,100%)] md:max-w-[1000px] md:flex-row md:rounded-2xl md:border md:border-border md:shadow-pop"
			transition:fly={{ y: 12, duration: dur(180) }}
		>
			<!-- section list (always on md+, phones only until a section is picked) -->
			<aside
				class="min-h-0 w-full shrink-0 flex-col border-border bg-sidebar md:flex md:w-[232px] md:border-r {settings.listFirst
					? 'flex flex-1 md:flex-none'
					: 'hidden'}"
			>
				<div class="flex h-14 shrink-0 items-center justify-between px-4 md:h-16 md:px-6">
					<h2 class="text-title">Settings</h2>
					<button
						type="button"
						aria-label="Close settings"
						class="pressable -mr-2 flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg md:hidden"
						onclick={closeSettings}><Icon name="x" size={18} /></button
					>
				</div>
				<SettingsNav active={def.id} onselect={(id) => openSettings(id)} />
			</aside>

			<!-- section pane -->
			<section
				aria-labelledby="settings-title"
				class="min-h-0 min-w-0 flex-1 flex-col md:flex {settings.listFirst ? 'hidden' : 'flex'}"
			>
				<header class="flex h-14 shrink-0 items-center gap-1 border-b border-border px-3 md:h-16 md:px-8">
					<button
						type="button"
						aria-label="Back to settings list"
						class="pressable flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg md:hidden"
						onclick={() => (settings.listFirst = true)}
					>
						<Icon name="chevron-right" size={18} class="rotate-180" />
					</button>
					<div class="min-w-0 flex-1 px-1 md:px-0">
						<h2 id="settings-title" class="truncate text-title" data-testid="settings-title">{def.label}</h2>
					</div>
					<button
						type="button"
						aria-label="Close settings"
						data-testid="settings-close"
						class="pressable -mr-1 flex h-9 w-9 items-center justify-center rounded-full text-muted hover:bg-hover hover:text-fg md:-mr-2"
						onclick={closeSettings}><Icon name="x" size={18} /></button
					>
				</header>
				<div bind:this={scroller} class="min-h-0 flex-1 overflow-y-auto px-5 py-6 md:px-8 md:py-8">
					<div class="mx-auto max-w-2xl">
						<p class="mb-8 text-sm text-muted">{def.blurb}</p>
						<div class="settings-body">
						{#key def.id}
							{#await loading}
								<div class="flex justify-center py-16 text-subtle"><Spinner size={18} /></div>
							{:then mod}
								{@const Section = mod.default}
								<Section />
							{:catch}
								<p class="text-sm text-danger" role="alert">Could not load this section. Check your connection and try again.</p>
							{/await}
						{/key}
						</div>
					</div>
				</div>
			</section>
		</div>
	</div>
{/if}

<style>
	/* Every top-level block in a section pane is split from the one above by a hairline and
	   even spacing (this also evens out blocks from shared components that bring their own mt-12). */
	.settings-body > :global(section),
	.settings-body > :global(.settings-block) {
		margin-top: 2rem;
		padding-top: 2rem;
		border-top: 1px solid var(--border);
	}
	.settings-body > :global(section:first-child),
	.settings-body > :global(.settings-block:first-child),
	.settings-body > :global(:first-child:empty + section) {
		margin-top: 0;
		padding-top: 0;
		border-top: 0;
	}
</style>
