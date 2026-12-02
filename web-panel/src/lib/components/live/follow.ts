// Svelte action: keep a scrollable box (a command's output) pinned to its newest line while `on`,
// and stop as soon as the reader scrolls up in it. Scrolling back to the bottom resumes.
import { nextFollow } from './model';

export function followTail(node: HTMLElement, on: boolean) {
	let active = on;
	let follow = true;
	let last = node.scrollTop;
	const toEnd = () => {
		node.scrollTop = node.scrollHeight;
		last = node.scrollTop;
	};
	const onScroll = () => {
		follow = nextFollow(follow, node, last);
		last = node.scrollTop;
	};
	node.addEventListener('scroll', onScroll, { passive: true });
	const mo =
		typeof MutationObserver === 'function'
			? new MutationObserver(() => {
					if (active && follow) toEnd();
				})
			: null;
	mo?.observe(node, { childList: true, characterData: true, subtree: true });
	if (active) toEnd();
	return {
		update(next: boolean) {
			if (next && !active) {
				follow = true;
				toEnd();
			}
			active = next;
		},
		destroy() {
			node.removeEventListener('scroll', onScroll);
			mo?.disconnect();
		}
	};
}
