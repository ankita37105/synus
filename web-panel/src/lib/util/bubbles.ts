/**
 * Texting style: a reply made of a few short plain paragraphs reads as separate bubbles. Anything
 * structured (code, lists, tables, headings, quotes) or long stays one bubble so markdown is intact.
 */
const STRUCTURED = /(^|\n)\s*(```|~~~|#{1,6}\s|[-*+]\s|\d+[.)]\s|>|\|)/;
const BLANK = /\n\s*\n/;
const MAX_BUBBLES = 6;
const MAX_PARA = 320;

export function splitBubbles(text: string): string[] {
	const t = text.trim();
	if (!t || STRUCTURED.test(t)) return [text];
	const parts = t.split(BLANK).map((p) => p.trim()).filter(Boolean);
	if (parts.length < 2 || parts.length > MAX_BUBBLES) return [text];
	if (parts.some((p) => p.length > MAX_PARA)) return [text];
	return parts;
}
