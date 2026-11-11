import 'fake-indexeddb/auto';
import { afterEach } from 'vitest';

afterEach(() => {
	try {
		localStorage.clear();
	} catch {
		/* not available in node-environment tests */
	}
});
