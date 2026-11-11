<script lang="ts">
	// User messages: right-aligned subtle surface pill. Assistant replies: plain
	// markdown text with a quiet action row (copy, retry).
	import type { Message } from '$lib/api/types';
	import { toast } from '$lib/state/toast.svelte';
	import Markdown from './Markdown.svelte';
	import Icon from './Icon.svelte';

	interface Props {
		message: Message;
		onretry?: () => void;
		canRetry?: boolean;
	}
	let { message, onretry, canRetry = false }: Props = $props();
	let copied = $state(false);

	async function copy() {
		try {
			await navigator.clipboard.writeText(message.content);
			copied = true;
			setTimeout(() => (copied = false), 1400);
		} catch {
			toast.err('Could not copy to the clipboard.');
		}
	}
</script>

{#if message.role === 'user'}
	<div class="rise flex justify-end">
		<div
			class="max-w-[85%] whitespace-pre-wrap break-words rounded-xl bg-surface px-4 py-2.5 text-base"
		>
			{message.content}
		</div>
	</div>
{:else if message.role === 'system'}
	<p class="text-center text-sm text-subtle">{message.content}</p>
{:else}
	<div class="group rise">
		<Markdown source={message.content} />
		{#if message.streaming}
			<span class="ml-0.5 inline-block h-4 w-[2px] translate-y-[3px] bg-accent" style="animation: pulse-dot 1s ease-in-out infinite" aria-hidden="true"></span>
		{:else}
			<div class="-ml-2 mt-2 flex gap-0.5 opacity-60 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100">
				<button
					type="button"
					class="pressable flex h-8 items-center gap-1.5 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg"
					onclick={copy}
					aria-label="Copy reply"
				>
					<Icon name={copied ? 'check' : 'copy'} size={15} />
					{copied ? 'Copied' : 'Copy'}
				</button>
				{#if canRetry && onretry}
					<button
						type="button"
						class="pressable flex h-8 items-center gap-1.5 rounded-full px-2.5 text-sm text-muted hover:bg-hover hover:text-fg"
						onclick={onretry}
						aria-label="Retry"
					>
						<Icon name="retry" size={15} /> Retry
					</button>
				{/if}
			</div>
		{/if}
	</div>
{/if}
