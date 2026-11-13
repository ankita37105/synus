<script lang="ts">
	import Icon from '../Icon.svelte';
	import { sectionGroups, type SectionId } from './registry';

	interface Props {
		active: SectionId;
		onselect: (id: SectionId) => void;
	}
	let { active, onselect }: Props = $props();
	const groups = sectionGroups();
</script>

<nav aria-label="Settings sections" class="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-3 pb-4 pt-1 md:pt-2">
	{#each groups as g (g.label)}
		<div>
			<h3 class="eyebrow px-3 pb-1.5">{g.label}</h3>
			<ul class="space-y-0.5">
				{#each g.items as s (s.id)}
					{@const on = active === s.id}
					<li>
						<button
							type="button"
							data-testid="settings-nav-{s.id}"
							aria-current={on ? 'page' : undefined}
							class="pressable flex h-10 w-full items-center gap-2.5 rounded-md px-3 text-left text-label font-normal md:h-9 {on
								? 'bg-hover text-fg'
								: 'text-muted hover:bg-surface hover:text-fg'}"
							onclick={() => onselect(s.id)}
						>
							<Icon name={s.icon} size={16} />
							<span class="flex-1">{s.label}</span>
							<Icon name="chevron-right" size={14} class="text-subtle md:hidden" />
						</button>
					</li>
				{/each}
			</ul>
		</div>
	{/each}
</nav>
