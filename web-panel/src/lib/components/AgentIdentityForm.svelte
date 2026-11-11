<script lang="ts">
	// Name your agent and pick its avatar (shape + colour).
	import { api, errMessage, type AvatarShape } from '$lib/api';
	import { app } from '$lib/state/app.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import { radioKeys } from '$lib/util/a11y';
	import AgentAvatar from './AgentAvatar.svelte';
	import Button from './Button.svelte';
	import Input from './Input.svelte';

	interface Props {
		submitLabel?: string;
		onsaved?: () => void;
	}
	let { submitLabel = 'Save', onsaved }: Props = $props();

	const shapes: AvatarShape[] = ['orb', 'square', 'blob', 'spark'];
	const colors = ['#2f7bff', '#8b5cf6', '#ec4899', '#f97316', '#eab308', '#22c55e', '#14b8a6', '#a1a1a1'];

	let name = $state(app.agent.name);
	let shape = $state<AvatarShape>(app.agent.avatar.shape);
	let color = $state(app.agent.avatar.color);
	let busy = $state(false);
	let error = $state('');

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		if (!name.trim()) return void (error = 'Give your agent a name.');
		busy = true;
		try {
			app.agent = await api.putAgent({ name: name.trim(), avatar: { shape, color } });
			await app.refreshMe();
			toast.ok(`Saved. Say hi to ${app.agent.name}.`);
			onsaved?.();
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<form class="space-y-6" onsubmit={submit}>
	<div class="flex items-center gap-5">
		<AgentAvatar avatar={{ shape, color }} size={64} />
		<Input class="flex-1" label="Agent name" bind:value={name} placeholder="Nova, Atlas, Pixel…" autocomplete="off" />
	</div>

	<div>
		<p class="label mb-2">Shape</p>
		<!-- svelte-ignore a11y_interactive_supports_focus -->
		<div class="flex gap-2" role="radiogroup" aria-label="Avatar shape" onkeydown={radioKeys}>
			{#each shapes as s, i (s)}
				<button
					type="button"
					role="radio"
					aria-checked={shape === s}
					aria-label={s}
					tabindex={shape === s || (!shapes.includes(shape) && i === 0) ? 0 : -1}
					class="pressable flex h-12 w-12 items-center justify-center rounded-lg border {shape === s ? 'border-fg bg-surface' : 'border-border hover:border-border-strong'}"
					onclick={() => (shape = s)}
				>
					<AgentAvatar avatar={{ shape: s, color }} size={26} />
				</button>
			{/each}
		</div>
	</div>

	<div>
		<p class="label mb-2">Colour</p>
		<!-- svelte-ignore a11y_interactive_supports_focus -->
		<div class="flex flex-wrap gap-2.5" role="radiogroup" aria-label="Avatar colour" onkeydown={radioKeys}>
			{#each colors as c, i (c)}
				<button
					type="button"
					role="radio"
					aria-checked={color === c}
					aria-label={c}
					tabindex={color === c || (!colors.includes(color) && i === 0) ? 0 : -1}
					class="pressable h-8 w-8 rounded-full border-2 {color === c ? 'border-fg' : 'border-transparent'}"
					style="background:{c};box-shadow: inset 0 0 0 2px var(--bg)"
					onclick={() => (color = c)}
				></button>
			{/each}
		</div>
	</div>

	{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	<Button type="submit" variant="primary" loading={busy}>{submitLabel}</Button>
</form>
