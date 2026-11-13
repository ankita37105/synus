<script lang="ts">
	// Shows a recovery code exactly once, with copy / download and an explicit "I saved it" confirmation.
	import { toast } from '$lib/state/toast.svelte';
	import { copyText, downloadText } from '$lib/vault/util';
	import Button from '../Button.svelte';
	import Icon from '../Icon.svelte';

	interface Props {
		code: string;
		onconfirm: () => void;
		confirmLabel?: string;
	}
	let { code, onconfirm, confirmLabel = 'I saved it' }: Props = $props();
	let saved = $state(false);

	async function copy() {
		toast.ok((await copyText(code)) ? 'Recovery code copied.' : 'Could not copy. Select the code and copy it.');
	}
	function download() {
		downloadText('synus-vault-recovery-code.txt', `Synus vault recovery code\n\n${code}\n\nKeep this somewhere safe and private. Anyone with this code and access to your account can open your vault.\n`);
	}
</script>

<div class="space-y-4" data-testid="recovery-box">
	<p class="rounded-md border border-border-strong px-4 py-4 text-center font-mono text-lg tracking-wide" style="letter-spacing:0.04em" data-testid="recovery-code">{code}</p>
	<div class="flex flex-wrap gap-2">
		<Button size="sm" onclick={copy}><Icon name="copy" size={14} /> Copy</Button>
		<Button size="sm" onclick={download}><Icon name="download" size={14} /> Download</Button>
	</div>
	<p class="text-sm text-muted">This is shown once. Synus only keeps a locked copy it cannot read. Write it down or save it in a password manager.</p>
	<label class="flex cursor-pointer items-center gap-2.5 text-sm">
		<input type="checkbox" class="h-4 w-4 accent-[var(--accent)]" bind:checked={saved} />
		I saved my recovery code somewhere safe
	</label>
	<Button variant="primary" disabled={!saved} onclick={onconfirm}>{confirmLabel}</Button>
</div>
