<script lang="ts">
	// Legacy agent avatar ({shape, color: '#hex'}): a thin wrapper over the v2 BotAvatar.
	// The hex colour is mapped to the nearest --av-N palette token so it follows the theme.
	import type { Avatar } from '$lib/api/types';
	import { lookFromAvatar } from '$lib/bots/look';
	import BotAvatar from './bots/BotAvatar.svelte';

	interface Props {
		avatar: Avatar;
		size?: number;
		class?: string;
	}
	let { avatar, size = 28, class: cls = '' }: Props = $props();
	const look = $derived(lookFromAvatar(avatar));
</script>

<BotAvatar {look} {size} class={cls} />
