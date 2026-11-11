<script lang="ts">
	import Modal from './Modal.svelte';
	import ServerConnect from './ServerConnect.svelte';
	import { toast } from '$lib/state/toast.svelte';

	interface Props {
		open: boolean;
		onclose: () => void;
	}
	let { open, onclose }: Props = $props();
</script>

<Modal
	{open}
	title="Add a server"
	description="Synus installs its agent on a Linux VPS you control (Ubuntu or Debian recommended)."
	{onclose}
>
	{#key open}
		<div class="pb-3">
			<ServerConnect
				oncancel={onclose}
				oncomplete={(n) => {
					toast.ok(`${n.name} is online.`);
					onclose();
				}}
			/>
		</div>
	{/key}
</Modal>
