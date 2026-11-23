// How many sealed items are waiting in the vault inbox. Rows are sealed and carry no type in clear, so this only
// counts; nothing is decrypted. Any failure counts as 0 so the banner simply stays hidden.
import { pvault } from '$lib/api/pvault';

export async function inboxCount(): Promise<number> {
	try {
		return (await pvault.inbox()).length;
	} catch {
		return 0;
	}
}

export function inboxBannerText(n: number): string {
	return n === 1
		? '1 new item from your servers is waiting. Unlock your vault to save it.'
		: `${n} new items from your servers are waiting. Unlock your vault to save them.`;
}
