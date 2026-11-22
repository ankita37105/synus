<script module lang="ts">
	import type { MemEdge, MemEntity } from '$lib/api/types';

	export interface GraphNode {
		entity: MemEntity;
		x: number;
		y: number;
		/** relation text(s) between the centre and this neighbour, "uses" or "← owns" */
		rel: string;
	}

	/** Places the neighbours of `center` evenly on a circle around it (first one at the top).
	 * Neighbours come from the edges, so an entity without an edge is left out; at most `max`. */
	export function radialLayout(
		center: MemEntity,
		entities: MemEntity[],
		edges: MemEdge[],
		{ cx = 200, cy = 140, r = 105, max = 12 } = {}
	): GraphNode[] {
		const byId = new Map(entities.map((e) => [e.id, e]));
		const rels = new Map<string, string[]>();
		for (const e of edges) {
			const out = e.src === center.id;
			const other = out ? e.dst : e.src;
			if (other === center.id || !byId.has(other)) continue;
			const l = rels.get(other) ?? [];
			l.push(out ? e.rel : `← ${e.rel}`);
			rels.set(other, l);
		}
		const ids = [...rels.keys()].slice(0, max);
		return ids.map((id, i) => {
			const a = -Math.PI / 2 + (2 * Math.PI * i) / ids.length;
			return {
				entity: byId.get(id)!,
				x: Math.round((cx + r * Math.cos(a)) * 10) / 10,
				y: Math.round((cy + r * Math.sin(a)) * 10) / 10,
				rel: rels.get(id)!.join(', ')
			};
		});
	}

	const short = (s: string, n = 16) => (s.length > n ? `${s.slice(0, n - 1)}…` : s);
</script>

<script lang="ts">
	// A small radial graph: the entity in the middle, its neighbours around it. Click one to move there.
	interface Props {
		entity: MemEntity;
		entities: MemEntity[];
		edges: MemEdge[];
		onselect?: (e: MemEntity) => void;
	}
	let { entity, entities, edges, onselect }: Props = $props();

	const W = 400;
	const H = 280;
	const cx = W / 2;
	const cy = H / 2;
	const nodes = $derived(radialLayout(entity, entities, edges, { cx, cy }));
	const labels = $derived(nodes.length <= 8);
</script>

<figure class="rounded-card border border-border bg-surface p-2" data-testid="neighbour-graph">
	<svg viewBox="0 0 {W} {H}" class="h-auto w-full" role="group" aria-label="{entity.name} and what it is linked to">
		{#each nodes as n (n.entity.id)}
			<line x1={cx} y1={cy} x2={n.x} y2={n.y} stroke="var(--border-strong)" stroke-width="1" />
			{#if labels}
				<text x={(cx + n.x) / 2} y={(cy + n.y) / 2 - 4} text-anchor="middle" font-size="10" fill="var(--subtle)">{short(n.rel, 18)}</text>
			{/if}
		{/each}
		<g>
			<circle {cx} {cy} r="30" fill="var(--surface)" />
			<circle {cx} {cy} r="30" fill="var(--accent-soft)" stroke="var(--accent)" stroke-width="1" />
			<text x={cx} y={cy + 4} text-anchor="middle" font-size="12" font-weight="600" fill="var(--text)">{short(entity.name, 12)}</text>
		</g>
		{#each nodes as n (n.entity.id)}
			<g
				class="cursor-pointer outline-none [&:focus-visible>circle]:stroke-[var(--ring)] [&:hover>circle]:fill-[var(--hover)]"
				role="button"
				tabindex="0"
				aria-label="{n.entity.name}, {n.rel}"
				onclick={() => onselect?.(n.entity)}
				onkeydown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), onselect?.(n.entity))}
				data-testid="graph-node"
			>
				<title>{n.entity.name} ({n.entity.type}): {n.rel}</title>
				<circle cx={n.x} cy={n.y} r="7" fill="var(--raised)" stroke="var(--border-strong)" stroke-width="1.5" />
				<text
					x={n.x}
					y={n.y + (n.y >= cy ? 20 : -12)}
					text-anchor="middle"
					font-size="11"
					fill="var(--text-2)">{short(n.entity.name)}</text
				>
			</g>
		{/each}
		{#if nodes.length === 0}
			<text x={cx} y={cy + 52} text-anchor="middle" font-size="11" fill="var(--subtle)">No links yet</text>
		{/if}
	</svg>
</figure>
