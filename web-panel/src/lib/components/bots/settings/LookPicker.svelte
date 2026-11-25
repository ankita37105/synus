<script lang="ts">
	// Pick a bot's look: 8 shapes x 10 palette colours, as two radio groups with live avatar previews.
	// Arrow keys / Home / End move the selection inside a group (roving tabindex via radioKeys).
	import BotAvatar from '$lib/components/bots/BotAvatar.svelte';
	import { COLORS, SHAPES } from '$lib/bots/look';
	import type { BotColor, BotLook, BotShape } from '$lib/bots/types';
	import { radioKeys } from '$lib/util/a11y';

	interface Props {
		look: BotLook;
		onchange?: (look: BotLook) => void;
		/** hide the "Shape" / "Colour" headings (e.g. when a parent already labels the picker) */
		compact?: boolean;
		class?: string;
		id?: string;
	}
	let { look = $bindable(), onchange, compact = false, class: cls = '', id }: Props = $props();

	const uid = $props.id();
	const shapeLbl = `${uid}-shape`;
	const colorLbl = `${uid}-color`;

	function set(next: Partial<BotLook>) {
		look = { ...look, ...next };
		onchange?.(look);
	}
	const shapeIdx = $derived(Math.max(0, SHAPES.indexOf(look.shape)));
	const colorIdx = $derived(Math.max(0, COLORS.findIndex((c) => c.index === look.color)));
	const colorName = (n: BotColor) => COLORS.find((c) => c.index === n)?.name ?? `colour ${n}`;
</script>

<div class="flex flex-col gap-4 {cls}" {id} data-testid="look-picker">
	<div class="flex flex-col gap-2">
		<p id={shapeLbl} class={compact ? 'sr-only' : 'label'}>Shape</p>
		<!-- svelte-ignore a11y_interactive_supports_focus -->
		<div class="grid grid-cols-[repeat(auto-fill,minmax(44px,1fr))] gap-1.5" role="radiogroup" aria-labelledby={shapeLbl} onkeydown={radioKeys}>
			{#each SHAPES as s, i (s)}
				{@const on = look.shape === s}
				<button
					type="button"
					role="radio"
					aria-checked={on}
					aria-label={s}
					title={s}
					tabindex={i === shapeIdx ? 0 : -1}
					data-testid="look-shape"
					data-value={s}
					class="pressable flex h-12 items-center justify-center rounded-md border focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring {on
						? 'border-fg bg-surface'
						: 'border-border hover:border-border-strong hover:bg-hover'}"
					onclick={() => set({ shape: s as BotShape })}
				>
					<BotAvatar look={{ shape: s, color: look.color }} size={26} />
				</button>
			{/each}
		</div>
	</div>

	<div class="flex flex-col gap-2">
		<p id={colorLbl} class={compact ? 'sr-only' : 'label'}>
			Colour <span class="font-normal text-subtle">· {colorName(look.color)}</span>
		</p>
		<!-- svelte-ignore a11y_interactive_supports_focus -->
		<div class="grid grid-cols-[repeat(auto-fill,minmax(40px,1fr))] gap-1.5" role="radiogroup" aria-labelledby={colorLbl} onkeydown={radioKeys}>
			{#each COLORS as c, i (c.index)}
				{@const on = look.color === c.index}
				<button
					type="button"
					role="radio"
					aria-checked={on}
					aria-label={c.name}
					title={c.name}
					tabindex={i === colorIdx ? 0 : -1}
					data-testid="look-color"
					data-value={c.index}
					class="pressable flex h-10 w-10 coarse:h-11 coarse:w-11 items-center justify-center justify-self-center rounded-full border focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring {on
						? 'border-fg bg-surface'
						: 'border-transparent hover:bg-hover'}"
					onclick={() => set({ color: c.index })}
				>
					<BotAvatar look={{ shape: look.shape, color: c.index }} size={22} />
				</button>
			{/each}
		</div>
	</div>
</div>
