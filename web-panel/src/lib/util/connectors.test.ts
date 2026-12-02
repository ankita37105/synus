import { describe, expect, it } from 'vitest';

import { accountsOf, featuredOf, pluginCategories, pluginEntries, FEATURED } from './connectors';
describe('plugins dialog helpers', () => {
	const mk = (id: string, category: string) => ({ id, name: id, category, description: '', kind: 'remote_oauth', docs_url: '', maintainer: '' }) as never;
	const list = [mk('linear', 'Engineering'), mk('notion', 'Productivity'), mk('slack', 'Productivity'), mk('zed', 'Other')];
	it('puts Featured first and filters by category', () => {
		expect(pluginCategories(list)).toEqual([FEATURED, 'Engineering', 'Other', 'Productivity']);
		expect(pluginEntries(list, '', 'Productivity').map((e) => e.id)).toEqual(['notion', 'slack']);
		expect(featuredOf(list).length).toBe(3);
		expect(pluginEntries(list, 'zed', 'Productivity').map((e) => e.id)).toEqual(['zed']);
	});
	it('groups several accounts per service', () => {
		const cs = [{ id: 'a', catalog_id: 'slack', type: 'mcp' }, { id: 'b', catalog_id: 'slack', type: 'mcp' }, { id: 'c', type: 'google' }] as never[];
		expect(accountsOf(cs, { id: 'slack' }).length).toBe(2);
		expect(accountsOf(cs, { id: 'google' }).length).toBe(1);
	});
});
