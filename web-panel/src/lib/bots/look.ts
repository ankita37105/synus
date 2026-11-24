// Pure helpers for the bot avatar look (shape + palette index). No DOM, no state.
import type { Avatar } from '$lib/api/types';
import type { BotColor, BotLook, BotShape } from './types';

/** every avatar shape, legacy four first */
export const SHAPES: readonly BotShape[] = ['orb', 'square', 'blob', 'spark', 'diamond', 'hex', 'petal', 'ring'];

export interface PaletteEntry {
	index: BotColor;
	name: string;
	/** dark-theme fill, mirrored from --av-N in tokens.css; used only to map legacy hex colours */
	ref: string;
}

/** the --av-1..--av-10 palette with human names (ref hex is for matching only, never for painting) */
export const COLORS: readonly PaletteEntry[] = [
	{ index: 1, name: 'ember', ref: '#fa7500' },
	{ index: 2, name: 'coral', ref: '#e8706a' },
	{ index: 3, name: 'amber', ref: '#e3a643' },
	{ index: 4, name: 'moss', ref: '#5cb87f' },
	{ index: 5, name: 'teal', ref: '#3fb8aa' },
	{ index: 6, name: 'sky', ref: '#7ea6f2' },
	{ index: 7, name: 'iris', ref: '#9d8cf0' },
	{ index: 8, name: 'rose', ref: '#e07bb8' },
	{ index: 9, name: 'sand', ref: '#c9a27e' },
	{ index: 10, name: 'stone', ref: '#a3a3a3' }
];

const DEFAULT_COLOR: BotColor = 6;

/** CSS fill for a palette index: `var(--av-N)`, or `var(--av-N-soft)` for the tint */
export function colorVar(n: BotColor, soft = false): string {
	return `var(--av-${n}${soft ? '-soft' : ''})`;
}

export function isBotColor(n: unknown): n is BotColor {
	return typeof n === 'number' && Number.isInteger(n) && n >= 1 && n <= 10;
}

export function isBotShape(s: unknown): s is BotShape {
	return typeof s === 'string' && (SHAPES as readonly string[]).includes(s);
}

function parseHex(hex: string): [number, number, number] | null {
	const m = /^#?([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(hex.trim());
	if (!m) return null;
	let h = m[1]!;
	if (h.length === 3) h = h.replace(/./g, (c) => c + c);
	const n = parseInt(h, 16);
	return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}

/** hue 0..360, saturation 0..1, lightness 0..1 */
function hsl([r, g, b]: [number, number, number]): [number, number, number] {
	const R = r / 255, G = g / 255, B = b / 255;
	const max = Math.max(R, G, B), min = Math.min(R, G, B);
	const l = (max + min) / 2;
	const d = max - min;
	if (d === 0) return [0, 0, l];
	const s = d / (1 - Math.abs(2 * l - 1));
	let h: number;
	if (max === R) h = ((G - B) / d) % 6;
	else if (max === G) h = (B - R) / d + 2;
	else h = (R - G) / d + 4;
	h *= 60;
	if (h < 0) h += 360;
	return [h, s, l];
}

const PALETTE_HSL = COLORS.map((c) => ({ index: c.index, hsl: hsl(parseHex(c.ref)!) }));

/**
 * Nearest palette entry for any hex colour. Greys map to stone; otherwise the closest hue wins,
 * with saturation and lightness as tie-breakers (so a vivid orange is ember, a dusty one sand).
 * Unparseable input falls back to sky (the old default blue).
 */
export function nearestColor(hex: string): BotColor {
	const rgb = parseHex(hex ?? '');
	if (!rgb) return DEFAULT_COLOR;
	const [h, s, l] = hsl(rgb);
	if (s < 0.12 || l < 0.08 || l > 0.95) return 10;
	let best: BotColor = DEFAULT_COLOR;
	let bestD = Infinity;
	for (const p of PALETTE_HSL) {
		if (p.index === 10) continue;
		const [ph, ps, pl] = p.hsl;
		const dh = Math.min(Math.abs(h - ph), 360 - Math.abs(h - ph)) / 180;
		const d = dh * dh * 4 + (s - ps) ** 2 * 0.5 + (l - pl) ** 2 * 0.5;
		if (d < bestD) {
			bestD = d;
			best = p.index;
		}
	}
	return best;
}

/** legacy `{shape, color: '#hex'}` agent avatar -> v2 look */
export function lookFromAvatar(avatar: Partial<Avatar> | null | undefined): BotLook {
	const shape = isBotShape(avatar?.shape) ? avatar.shape : 'orb';
	return { shape, color: nearestColor(avatar?.color ?? '') };
}

/** a stable palette index for an id (same hash as agentHue in components/agents/meta.ts) */
export function colorFromId(id: string): BotColor {
	let h = 0;
	for (let i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) | 0;
	return ((Math.abs(h) % 10) + 1) as BotColor;
}

export function colorName(n: BotColor): string {
	return COLORS[n - 1]?.name ?? 'sky';
}
