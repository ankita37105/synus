<script lang="ts" module>
	import type { BotLook, BotShape, BotStatus } from '$lib/bots/types';

	// All shapes are drawn in a 40x40 box. Paths are built once per module.
	function roundedPoly(pts: [number, number][], r: number): string {
		const n = pts.length;
		let d = '';
		for (let i = 0; i < n; i++) {
			const [vx, vy] = pts[i]!;
			const [px, py] = pts[(i - 1 + n) % n]!;
			const [nx, ny] = pts[(i + 1) % n]!;
			const lp = Math.hypot(px - vx, py - vy);
			const ln = Math.hypot(nx - vx, ny - vy);
			const ax = vx + ((px - vx) * r) / lp, ay = vy + ((py - vy) * r) / lp;
			const bx = vx + ((nx - vx) * r) / ln, by = vy + ((ny - vy) * r) / ln;
			const f = (v: number) => v.toFixed(2);
			d += `${i === 0 ? 'M' : 'L'}${f(ax)} ${f(ay)}Q${f(vx)} ${f(vy)} ${f(bx)} ${f(by)}`;
		}
		return d + 'Z';
	}
	const hexPts: [number, number][] = Array.from({ length: 6 }, (_, i) => {
		const a = (Math.PI / 3) * i - Math.PI / 2;
		return [20 + 18.5 * Math.cos(a), 20 + 18.5 * Math.sin(a)];
	});

	const PATHS: Record<BotShape, string> = {
		orb: 'M2 20a18 18 0 1 0 36 0a18 18 0 1 0 -36 0Z',
		square: 'M13 3h14a10 10 0 0 1 10 10v14a10 10 0 0 1 -10 10h-14a10 10 0 0 1 -10 -10v-14a10 10 0 0 1 10 -10Z',
		blob: 'M21 3c9 1 16 8 15 18-1 9-8 16-17 15C10 35 3 28 4 19 5 10 12 2 21 3z',
		spark: 'M20 2c1.5 10 7.5 16.5 18 18-10.5 1.5-16.5 8-18 18C18.5 28 12.5 21.5 2 20 12.5 18.5 18.5 12 20 2z',
		diamond: roundedPoly([[20, 1.5], [38.5, 20], [20, 38.5], [1.5, 20]], 6),
		hex: roundedPoly(hexPts, 4.5),
		// a leaf: two opposite corners fully round, the other two nearly sharp
		petal: 'M3 20A17 17 0 0 1 20 3h13a4 4 0 0 1 4 4v13A17 17 0 0 1 20 37h-13a4 4 0 0 1 -4 -4Z',
		// annulus (even-odd fill)
		ring: 'M2 20a18 18 0 1 0 36 0a18 18 0 1 0 -36 0ZM11.5 20a8.5 8.5 0 1 0 17 0a8.5 8.5 0 1 0 -17 0Z'
	};

	const SIZES = { sm: 'var(--avatar-sm)', md: 'var(--avatar-md)', lg: 'var(--avatar-lg)' } as const;

	const STATUS_WORDS: Partial<Record<BotStatus, string>> = {
		running: 'working',
		waiting: 'needs you',
		error: 'has a problem',
		offline: 'offline'
	};

	export interface BotAvatarProps {
		look: BotLook;
		size?: 'sm' | 'md' | 'lg' | number;
		status?: BotStatus;
		unread?: boolean;
		stack?: BotLook[];
		label?: string;
		class?: string;
	}
</script>

<script lang="ts">
	import { colorVar } from '$lib/bots/look';

	let { look, size = 'md', status, unread = false, stack, label, class: cls = '' }: BotAvatarProps =
		$props();

	const uid = $props.id();
	const s = $derived(typeof size === 'number' ? `${size}px` : SIZES[size]);

	// channel mode: up to 3 members; with more, 2 members and a "+N" disc in the third slot
	const members = $derived(stack && stack.length > 1 ? stack : null);
	const shown = $derived(members ? (members.length > 3 ? members.slice(0, 2) : members) : []);
	const more = $derived(members && members.length > 3 ? members.length - 2 : 0);
	const slots = $derived(shown.length + (more ? 1 : 0));
	const single = $derived(members ? null : stack?.length === 1 ? stack[0]! : look);

	// slot geometry, as fractions of the box
	const LAYOUT: Record<number, { m: number; pos: [number, number][] }> = {
		2: { m: 0.66, pos: [[0, 0], [0.34, 0.34]] },
		3: { m: 0.56, pos: [[0.22, 0], [0, 0.44], [0.44, 0.44]] }
	};
	const geo = $derived(LAYOUT[slots] ?? LAYOUT[2]!);

	const name = $derived.by(() => {
		if (!label) return undefined;
		const parts = [label];
		const w = status ? STATUS_WORDS[status] : undefined;
		if (w) parts.push(w);
		if (unread) parts.push('unread');
		return parts.join(', ');
	});
</script>

{#snippet shape(l: BotLook, gid: string)}
	<svg viewBox="0 0 40 40" class="block h-full w-full" aria-hidden="true" focusable="false">
		<defs>
			<radialGradient id={gid} cx="32%" cy="26%" r="80%">
				<stop offset="0" class="hl" />
				<stop offset="0.55" class="hl0" />
				<stop offset="1" class="sh" />
			</radialGradient>
		</defs>
		<path d={PATHS[l.shape] ?? PATHS.orb} fill-rule="evenodd" style="fill:{colorVar(l.color)}" />
		<path d={PATHS[l.shape] ?? PATHS.orb} fill-rule="evenodd" fill="url(#{gid})" />
	</svg>
{/snippet}

<span
	class="bot-av relative inline-block shrink-0 align-middle {cls}"
	style="--s:{s}"
	role={name ? 'img' : undefined}
	aria-label={name}
	aria-hidden={name ? undefined : 'true'}
	data-testid="bot-avatar"
	data-shape={single?.shape ?? 'stack'}
	data-status={status ?? 'idle'}
>
	{#if single}
		{@render shape(single, `${uid}-g`)}
	{:else}
		{#each shown as m, i (i)}
			{@const [x, y] = geo.pos[i]!}
			<span
				class="mini absolute rounded-full"
				style="left:{x * 100}%;top:{y * 100}%;width:{geo.m * 100}%;height:{geo.m * 100}%"
			>
				{@render shape(m, `${uid}-g${i}`)}
			</span>
		{/each}
		{#if more}
			{@const [x, y] = geo.pos[2]!}
			<span
				class="mini more absolute grid place-items-center rounded-full font-semibold leading-none text-fg-2"
				style="left:{x * 100}%;top:{y * 100}%;width:{geo.m * 100}%;height:{geo.m * 100}%">+{more}</span
			>
		{/if}
	{/if}
	{#if status === 'running' || status === 'waiting' || status === 'error' || status === 'offline' || status === 'idle'}
		<span class="dot dot-{status} absolute rounded-full" data-testid="bot-avatar-status"></span>
	{/if}
	{#if unread}
		<span class="dot dot-unread absolute rounded-full" data-testid="bot-avatar-unread"></span>
	{/if}
</span>

<style>
	.bot-av {
		width: var(--s);
		height: var(--s);
		/* highlight / shade for the inner gradient; override per theme if ever needed */
		--av-hl: white;
		--av-sh: black;
	}
	.hl {
		stop-color: var(--av-hl);
		stop-opacity: 0.42;
	}
	.hl0 {
		stop-color: var(--av-hl);
		stop-opacity: 0;
	}
	.sh {
		stop-color: var(--av-sh);
		stop-opacity: 0.22;
	}
	.mini {
		background: var(--av-cut, var(--bg));
		/* ring in the page colour so overlapping members read as separate */
		box-shadow: 0 0 0 max(1px, calc(var(--s) * 0.04)) var(--av-cut, var(--bg));
	}
	.mini.more {
		background: var(--raised);
		font-size: max(7px, calc(var(--s) * 0.22));
		letter-spacing: -0.02em;
	}
	.dot {
		--d: clamp(6px, calc(var(--s) * 0.28), 16px);
		width: var(--d);
		height: var(--d);
		box-shadow: 0 0 0 max(1.5px, calc(var(--d) * 0.2)) var(--av-cut, var(--bg));
	}
	.dot-running,
	.dot-waiting,
	.dot-error,
	.dot-idle,
	.dot-offline {
		right: -4%;
		bottom: -4%;
	}
	.dot-unread {
		right: -4%;
		top: -4%;
	}
	/* online and ready: a steady green dot */
	.dot-idle {
		background: var(--st-done);
	}
	/* unread: blue, top right, so it never sits on the status dot */
	.dot-unread {
		background: var(--st-running);
	}
	.dot-running {
		background: var(--st-running);
		animation: pulse-dot 1.4s var(--ease) infinite;
	}
	.dot-waiting {
		background: var(--st-waiting);
	}
	.dot-error {
		background: var(--st-error);
	}
	.dot-offline {
		background: var(--av-cut, var(--bg));
		border: max(1.5px, calc(var(--d) * 0.2)) solid var(--subtle);
	}
	@media (prefers-reduced-motion: reduce) {
		.dot-running {
			animation: none;
		}
	}
</style>
