<script lang="ts">
	// List of short entries edited as chips: type and press Enter (or comma) to add, the x to remove,
	// Backspace in an empty box removes the last one. Duplicates and over-long entries are refused inline.
	import Icon from '$lib/components/Icon.svelte';

	interface Props {
		label: string;
		hint?: string;
		placeholder?: string;
		values: string[];
		/** max characters per entry */
		maxLength?: number;
		/** max number of entries */
		max?: number;
		tone?: 'neutral' | 'danger';
		onchange?: (values: string[]) => void;
		testid?: string;
	}
	let {
		label,
		hint,
		placeholder = 'Type and press Enter',
		values = $bindable([]),
		maxLength = 120,
		max = 50,
		tone = 'neutral',
		onchange,
		testid
	}: Props = $props();

	const uid = $props.id();
	const fid = `${uid}-in`;
	const hintId = `${uid}-hint`;
	const errId = `${uid}-err`;
	let text = $state('');
	let error = $state('');
	let input = $state<HTMLInputElement | null>(null);

	function commit(): boolean {
		const v = text.trim().replace(/,+$/, '').trim();
		if (!v) return false;
		if (v.length > maxLength) return void (error = `Keep each entry to ${maxLength} characters.`), false;
		if (values.some((x) => x.toLowerCase() === v.toLowerCase())) return void (error = `"${v}" is already on the list.`), false;
		if (values.length >= max) return void (error = `This list holds up to ${max} entries.`), false;
		values = [...values, v];
		onchange?.(values);
		text = '';
		error = '';
		return true;
	}
	function remove(i: number) {
		values = values.filter((_, j) => j !== i);
		onchange?.(values);
		input?.focus();
	}
	function onkeydown(e: KeyboardEvent) {
		if (e.key === 'Enter' || e.key === ',') {
			if (e.isComposing) return;
			e.preventDefault();
			commit();
		} else if (e.key === 'Backspace' && !text && values.length) {
			e.preventDefault();
			remove(values.length - 1);
		}
	}
	const describedBy = $derived([error ? errId : '', hint ? hintId : ''].filter(Boolean).join(' ') || undefined);
</script>

<div class="flex flex-col gap-1.5" data-testid={testid}>
	<label for={fid} class="label">{label}</label>
	<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
	<div
		class="pressable flex min-h-10 coarse:min-h-11 w-full flex-wrap items-center gap-1.5 rounded-ctl border bg-transparent px-2 py-1.5 hover:border-[var(--input-border-hover)] focus-within:border-accent focus-within:ring-[3px] focus-within:ring-accent-soft {error
			? 'border-danger'
			: 'border-[var(--input-border)]'}"
		onclick={(e) => e.target === e.currentTarget && input?.focus()}
	>
		{#if values.length}
			<ul class="contents" aria-label={label}>
				{#each values as v, i (i + ":" + v)}
					<li
						class="inline-flex h-7 max-w-full items-center gap-1 rounded-full pl-2.5 pr-1 text-sm {tone === 'danger'
							? 'bg-danger-soft text-fg'
							: 'bg-raised text-fg'}"
						data-testid="chip"
					>
						<span class="truncate">{v}</span>
						<button
							type="button"
							class="pressable relative flex h-5 w-5 shrink-0 items-center justify-center rounded-full text-muted coarse:before:absolute coarse:before:-inset-3 coarse:before:content-['']  hover:bg-hover hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
							aria-label="Remove {v}"
							data-testid="chip-remove"
							onclick={() => remove(i)}
						>
							<Icon name="x" size={12} />
						</button>
					</li>
				{/each}
			</ul>
		{/if}
		<input
			bind:this={input}
			id={fid}
			type="text"
			bind:value={text}
			{onkeydown}
			oninput={() => (error = '')}
			onblur={() => text.trim() && commit()}
			placeholder={values.length ? '' : placeholder}
			autocomplete="off"
			spellcheck="false"
			aria-invalid={error ? 'true' : undefined}
			aria-describedby={describedBy}
			class="h-7 coarse:h-11 min-w-[8rem] flex-1 bg-transparent px-1 text-[16px] text-fg placeholder:text-subtle focus:outline-none md:text-sm"
			data-testid="chip-input"
		/>
	</div>
	{#if error}<p class="text-sm text-danger" id={errId}>{error}</p>{/if}
	{#if hint}<p class="text-sm text-subtle" id={hintId}>{hint}</p>{/if}
</div>
