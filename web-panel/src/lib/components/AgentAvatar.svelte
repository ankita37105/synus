<script lang="ts">
	import type { Avatar } from '$lib/api/types';

	interface Props {
		avatar: Avatar;
		size?: number;
		class?: string;
	}
	let { avatar, size = 28, class: cls = '' }: Props = $props();
	const gid = `g${Math.random().toString(36).slice(2, 9)}`;

	const paths = {
		blob: 'M21 3c9 1 16 8 15 18-1 9-8 16-17 15C10 35 3 28 4 19 5 10 12 2 21 3z',
		spark: 'M20 2c1.5 10 7.5 16.5 18 18-10.5 1.5-16.5 8-18 18C18.5 28 12.5 21.5 2 20 12.5 18.5 18.5 12 20 2z'
	};
</script>

<svg width={size} height={size} viewBox="0 0 40 40" class="shrink-0 {cls}" aria-hidden="true">
	<defs>
		<radialGradient id={gid} cx="32%" cy="26%" r="80%">
			<stop offset="0" stop-color="#fff" stop-opacity="0.42" />
			<stop offset="0.55" stop-color="#fff" stop-opacity="0" />
			<stop offset="1" stop-color="#000" stop-opacity="0.22" />
		</radialGradient>
	</defs>
	{#if avatar.shape === 'orb'}
		<circle cx="20" cy="20" r="18" fill={avatar.color} />
		<circle cx="20" cy="20" r="18" fill="url(#{gid})" />
	{:else if avatar.shape === 'square'}
		<rect x="3" y="3" width="34" height="34" rx="10" fill={avatar.color} />
		<rect x="3" y="3" width="34" height="34" rx="10" fill="url(#{gid})" />
	{:else}
		<path d={paths[avatar.shape]} fill={avatar.color} />
		<path d={paths[avatar.shape]} fill="url(#{gid})" />
	{/if}
</svg>
