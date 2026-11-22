// NeighbourGraph: the radial layout (neighbours from edges, both directions, evenly spaced, capped)
// and the rendered SVG (one node per neighbour, a click selects it).
import { afterEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import NeighbourGraph, { radialLayout } from './NeighbourGraph.svelte';
import type { MemEdge, MemEntity } from '$lib/api/types';

const ent = (id: string, name = id): MemEntity => ({ id, name, type: 'service' });
const edge = (src: string, dst: string, rel: string): MemEdge => ({ id: `${src}-${dst}`, src, dst, rel });

const center = ent('c', 'Checkout');
const others = [ent('a', 'Stripe'), ent('b', 'Login'), ent('d', 'GA4'), ent('z', 'Unlinked')];
const edges = [edge('c', 'a', 'pays through'), edge('b', 'c', 'feeds'), edge('c', 'd', 'tracked in'), edge('c', 'a', 'refunds via')];

let comps: ReturnType<typeof mount>[] = [];
afterEach(() => {
	for (const c of comps) unmount(c);
	comps = [];
	document.body.innerHTML = '';
});

describe('radialLayout', () => {
	it('places each linked neighbour once on the circle, first at the top', () => {
		const nodes = radialLayout(center, others, edges, { cx: 100, cy: 100, r: 50 });
		expect(nodes.map((n) => n.entity.id)).toEqual(['a', 'b', 'd']);
		expect(nodes[0]).toMatchObject({ x: 100, y: 50, rel: 'pays through, refunds via' });
		expect(nodes[1].rel).toBe('← feeds');
		for (const n of nodes) expect(Math.hypot(n.x - 100, n.y - 100)).toBeCloseTo(50, 0);
	});

	it('caps the number of neighbours and ignores edges to unknown entities', () => {
		const many = Array.from({ length: 20 }, (_, i) => ent(`n${i}`));
		const es = [...many.map((e) => edge('c', e.id, 'has')), edge('c', 'ghost', 'has')];
		expect(radialLayout(center, many, es, { max: 5 })).toHaveLength(5);
		expect(radialLayout(center, [], es)).toEqual([]);
	});
});

describe('NeighbourGraph', () => {
	it('renders a node per neighbour and selects one on click and Enter', () => {
		const onselect = vi.fn();
		comps.push(mount(NeighbourGraph, { target: document.body, props: { entity: center, entities: others, edges, onselect } }));
		flushSync();
		const nodes = document.querySelectorAll<SVGGElement>('[data-testid="graph-node"]');
		expect(nodes).toHaveLength(3);
		expect(document.body.textContent).toContain('Checkout');
		expect(document.body.textContent).not.toContain('Unlinked');
		nodes[1].dispatchEvent(new MouseEvent('click', { bubbles: true }));
		expect(onselect).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'b' }));
		nodes[2].dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
		expect(onselect).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'd' }));
	});

	it('says so when the entity has no links', () => {
		comps.push(mount(NeighbourGraph, { target: document.body, props: { entity: center, entities: [], edges: [] } }));
		flushSync();
		expect(document.querySelectorAll('[data-testid="graph-node"]')).toHaveLength(0);
		expect(document.body.textContent).toContain('No links yet');
	});
});
