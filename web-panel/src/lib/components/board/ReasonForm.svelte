<script lang="ts">
	// Inline "why is it blocked" form: moving a card to Blocked needs a reason.
	interface Props {
		title: string;
		busy?: boolean;
		error?: string;
		onsubmit: (reason: string) => void;
		oncancel: () => void;
	}
	let { title, busy = false, error = '', onsubmit, oncancel }: Props = $props();
	const uid = $props.id();
	let reason = $state('');
	let local = $state('');
	const shown = $derived(local || error);

	function submit(e: SubmitEvent) {
		e.preventDefault();
		if (!reason.trim()) {
			local = 'Say what is blocking it.';
			return;
		}
		local = '';
		onsubmit(reason.trim());
	}
	function focus(el: HTMLInputElement) {
		el.focus();
	}
</script>

<form class="rise rounded-card border border-waiting/40 bg-waiting-soft p-2.5" onsubmit={submit} data-testid="board-reason-form" aria-label="Block {title}">
	<label class="mb-1 block text-meta text-waiting" for="reason-{uid}">What is blocking "{title}"?</label>
	<input
		id="reason-{uid}"
		use:focus
		class="h-8 coarse:h-11 w-full rounded-ctl border border-input-border bg-bg px-2.5 text-sm coarse:text-[16px] text-fg placeholder:text-subtle"
		placeholder="e.g. Waiting for the API key"
		maxlength="300"
		bind:value={reason}
		data-testid="board-reason-input"
		aria-invalid={shown ? 'true' : undefined}
		onkeydown={(e) => e.key === 'Escape' && (e.stopPropagation(), oncancel())}
	/>
	{#if shown}<p class="mt-1 text-meta text-danger" role="alert" data-testid="board-reason-error">{shown}</p>{/if}
	<div class="mt-2 flex justify-end gap-1.5">
		<button type="button" class="pressable h-7 coarse:h-11 rounded-full px-3 text-sm text-muted hover:bg-hover hover:text-fg" onclick={oncancel} data-testid="board-reason-cancel">Cancel</button>
		<button type="submit" class="pressable h-7 coarse:h-11 rounded-full bg-inverse px-3 text-sm font-medium text-on-inverse disabled:opacity-50" disabled={busy} data-testid="board-reason-save">Block</button>
	</div>
</form>
