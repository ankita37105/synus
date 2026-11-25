<script lang="ts" module>
	import { COLORS, SHAPES } from '$lib/bots/look';
	import type { BotLook } from '$lib/bots/types';

	export const NEW_NAME_MAX = 40;
	export const NEW_LABEL_MAX = 24;
	export const NEW_INSTRUCTIONS_MAX = 8000;

	/** the first problem with the form, as a sentence, or null when it can be saved */
	export function validateNewBot(name: string, label: string, instructions: string): string | null {
		const n = name.trim();
		if (!n) return 'Give this bot a name.';
		if (n.length > NEW_NAME_MAX) return `Keep the name to ${NEW_NAME_MAX} characters or fewer.`;
		if (label.trim().length > NEW_LABEL_MAX) return `Keep the label to ${NEW_LABEL_MAX} characters or fewer.`;
		if (instructions.length > NEW_INSTRUCTIONS_MAX)
			return `Instructions can be up to ${NEW_INSTRUCTIONS_MAX.toLocaleString('en-US')} characters.`;
		return null;
	}

	/** a random look; `rand` is injectable for tests */
	export function randomLook(rand: () => number = Math.random): BotLook {
		const shape = SHAPES[Math.floor(rand() * SHAPES.length)] ?? 'orb';
		const color = COLORS[Math.floor(rand() * COLORS.length)]?.index ?? 6;
		return { shape, color };
	}

	/** the wire body for bots.create from the form values */
	export function newBotBody(
		v: { name: string; label: string; instructions: string; look: BotLook },
		folderId?: string | null
	) {
		return {
			name: v.name.trim(),
			label: v.label.trim(),
			instructions: v.instructions.trim(),
			avatar: { shape: v.look.shape, color: v.look.color },
			folder_id: folderId ?? null
		};
	}
</script>

<script lang="ts">
	import { goto } from '$app/navigation';
	import { errMessage } from '$lib/api/client';
	import { bots, botHref } from '$lib/state/bots.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import Textarea from '$lib/components/Textarea.svelte';
	import LookPicker from './settings/LookPicker.svelte';

	interface Props {
		open?: boolean;
		folderId?: string | null;
		onclose?: () => void;
	}
	let { open = $bindable(false), folderId = null, onclose }: Props = $props();

	let name = $state('');
	let label = $state('');
	let instructions = $state('');
	let look = $state<BotLook>(randomLook());
	let saving = $state(false);
	let error = $state('');
	let attempted = $state(false);

	// each time the dialog opens it starts blank with a fresh random look
	let wasOpen = false;
	$effect(() => {
		if (open && !wasOpen) {
			name = '';
			label = '';
			instructions = '';
			look = randomLook();
			error = '';
			attempted = false;
			saving = false;
		}
		wasOpen = open;
	});

	const problem = $derived(validateNewBot(name, label, instructions));
	const nameErr = $derived(attempted && !name.trim() ? problem ?? undefined : undefined);

	function close() {
		open = false;
		onclose?.();
	}

	async function submit(e?: Event) {
		e?.preventDefault();
		if (saving) return;
		attempted = true;
		error = problem ?? '';
		if (problem) return;
		saving = true;
		try {
			const bot = await bots.create(newBotBody({ name, label, instructions, look }, folderId));
			close();
			await goto(botHref(bot));
		} catch (err) {
			error = errMessage(err);
		} finally {
			saving = false;
		}
	}
</script>

<Modal {open} title="New bot" width="max-w-lg" onclose={close}>
	<form class="flex flex-col gap-4" data-testid="new-bot-dialog" onsubmit={submit} novalidate>
		<Input label="Name" bind:value={name} required autocomplete="off" placeholder="Atlas" error={nameErr} />
		<Input
			label="Label"
			bind:value={label}
			autocomplete="off"
			placeholder="Research"
			hint="Optional. A short role, e.g. Research."
		/>
		<fieldset class="flex flex-col gap-2">
			<legend class="label">Look</legend>
			<LookPicker bind:look compact />
		</fieldset>
		<Textarea
			label="Instructions"
			bind:value={instructions}
			rows={5}
			spellcheck
			placeholder="What is this bot for? Describe its job, tone and anything it should always or never do."
			hint="Optional. You can change this any time."
		/>
		{#if error}<p class="text-sm text-danger" role="alert" data-testid="new-bot-error">{error}</p>{/if}
		<button type="submit" class="sr-only" tabindex="-1" aria-hidden="true">Create bot</button>
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={close}>Cancel</Button>
		<Button variant="primary" loading={saving} onclick={() => submit()}>Create bot</Button>
	{/snippet}
</Modal>
