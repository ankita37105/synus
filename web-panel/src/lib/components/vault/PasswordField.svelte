<script lang="ts">
	// Secret input with reveal, copy and (optionally) a strong-password generator.
	import { toast } from '$lib/state/toast.svelte';
	import { copyText, generatePassword } from '$lib/vault/util';
	import Icon from '../Icon.svelte';

	interface Props {
		label: string;
		value: string;
		generate?: boolean;
		hint?: string;
		autocomplete?: 'off' | 'new-password' | 'current-password';
		multiline?: boolean;
	}
	let { label, value = $bindable(''), generate = false, hint, autocomplete = 'off', multiline = false }: Props = $props();
	let show = $state(false);
	const uid = `pf${Math.random().toString(36).slice(2, 9)}`;

	function gen() {
		value = generatePassword({ length: 20 });
		show = true;
	}
	async function copy() {
		if (await copyText(value)) toast.ok('Copied. It will stay on your clipboard until you copy something else.');
	}
	const btn = 'pressable inline-flex h-8 w-8 items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg disabled:opacity-40';
</script>

<div class="flex flex-col gap-1.5">
	<div class="flex items-center justify-between">
		<label for={uid} class="label">{label}</label>
		<span class="flex items-center">
			{#if generate}<button type="button" class="pressable rounded-md px-2 py-1 text-sm text-muted hover:bg-hover hover:text-fg" onclick={gen}>Generate</button>{/if}
			<button type="button" class={btn} aria-label={show ? 'Hide {label}' : 'Show {label}'} aria-pressed={show} onclick={() => (show = !show)}><Icon name="eye" size={15} /></button>
			<button type="button" class={btn} aria-label="Copy {label}" disabled={!value} onclick={copy}><Icon name="copy" size={15} /></button>
		</span>
	</div>
	{#if multiline && show}
		<textarea id={uid} rows="3" bind:value class="rounded-md border border-[var(--input-border)] bg-transparent px-3 py-2 font-mono text-[16px] text-fg md:text-sm focus:border-accent focus:outline-none focus-visible:ring-2 focus-visible:ring-accent" {autocomplete}></textarea>
	{:else}
		<input
			id={uid}
			type={show ? 'text' : 'password'}
			bind:value
			{autocomplete}
			spellcheck="false"
			autocapitalize="off"
			class="pressable h-10 w-full rounded-md border border-[var(--input-border)] bg-transparent px-3 font-mono text-sm text-fg placeholder:text-subtle hover:border-fg focus:border-accent focus:outline-none focus-visible:ring-2 focus-visible:ring-accent"
		/>
	{/if}
	{#if hint}<p class="text-sm text-subtle">{hint}</p>{/if}
</div>
