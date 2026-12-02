import { expect, type Page } from '@playwright/test';

export const API_KEY = 'sk-ant-E2E-SECRET-7d41c9f0aa';
export const ENV_PASSWORD = 'hunter2-E2E-PASSWORD-5b8e';
export const ENV_USER = 'e2e-user-login-3c2d';

/** Everything this origin persists: localStorage, sessionStorage, cookies and all IndexedDB rows. */
export async function dumpBrowserStorage(page: Page): Promise<string> {
	const web = await page.evaluate(async () => {
		const out: Record<string, unknown> = {
			local: { ...localStorage },
			session: { ...sessionStorage },
			cookie: document.cookie
		};
		const dbs = (await indexedDB.databases?.()) ?? [];
		const idb: Record<string, Record<string, unknown[]>> = {};
		for (const info of dbs) {
			if (!info.name) continue;
			const db = await new Promise<IDBDatabase>((res, rej) => {
				const r = indexedDB.open(info.name!);
				r.onsuccess = () => res(r.result);
				r.onerror = () => rej(r.error);
			});
			idb[info.name] = {};
			for (const store of Array.from(db.objectStoreNames)) {
				idb[info.name]![store] = await new Promise<unknown[]>((res, rej) => {
					const r = db.transaction(store).objectStore(store).getAll();
					r.onsuccess = () => res(r.result);
					r.onerror = () => rej(r.error);
				});
			}
			db.close();
		}
		out.indexedDB = idb;
		return JSON.stringify(out);
	});
	return web;
}

export async function expectNoSecretsInStorage(page: Page, secrets: string[]) {
	const dump = await dumpBrowserStorage(page);
	expect(dump.length).toBeGreaterThan(50); // sanity: we really did read something
	for (const s of secrets) expect(dump, `"${s}" leaked into browser storage`).not.toContain(s);
}

/** The chat shows key findings by default; switch it to "All steps" so every step is listed. */
export async function showAllSteps(page: Page) {
	const detail = page.getByTestId('detail-toggle');
	if ((await detail.getAttribute('aria-pressed')) !== 'true') await detail.click();
	await expect(detail).toHaveAttribute('aria-pressed', 'true');
}

/** The composer keeps project / server / model / mode / Keep working / Bypass in its options panel; open it (idempotent). */
export async function openComposerOptions(page: Page) {
	const btn = page.getByTestId('composer-options');
	if ((await btn.getAttribute('aria-expanded')) !== 'true') await btn.click();
	await expect(page.getByTestId('composer-options-panel')).toBeVisible();
}
