<script lang="ts">
	import Modal from './Modal.svelte';
	import ServerConnect from './ServerConnect.svelte';
	import { toast } from '$lib/state/toast.svelte';
	import type { SynusNode } from '$lib/api';

	interface Props {
		open: boolean;
		onclose: () => void;
		/** re-run the install on this server instead of adding a new one */
		target?: { node: SynusNode; kind: 'retry' | 'repair' } | null;
	}
	let { open, onclose, target = null }: Props = $props();

	const title = $derived(target ? (target.kind === 'repair' ? `Repair ${target.node.name}` : `Retry install on ${target.node.name}`) : 'Add a server');
</script>

<Modal
	{open}
	{title}
	description={target ? undefined : 'Synus installs its agent on a Linux VPS you control (Debian or Ubuntu).'}
	{onclose}
>
	{#key open}
		<div class="pb-3">
			<ServerConnect
				{target}
				oncancel={onclose}
				oncomplete={(n) => {
					toast.ok(`${n.name} is online.`);
					onclose();
				}}
			/>
		</div>
	{/key}
</Modal>
