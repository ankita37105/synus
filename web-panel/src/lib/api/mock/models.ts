// Model keys stored on Synus (cloud mode): providers, API styles, the fake model lists a key test
// reports, and GET /api/models. The key values themselves live in hubKeys (./state.ts, memory only).
import { S, json, mine, hubModelLists, svc } from './state';
import type { Handler } from './router';

export const PROVIDERS = ['openai', 'anthropic', 'openrouter', 'google', 'xai', 'groq', 'deepseek', 'mistral', 'together', 'fireworks', 'ollama', 'custom'];
export const STYLES = ['openai_chat', 'openai_responses', 'anthropic_messages'];
export const badKey = (v: string | undefined) => !!v && /bad|invalid/i.test(v);
export const isHub = (s: { meta: unknown }) => (s.meta as { storage?: string })?.storage === 'hub';
/** a key whose value contains "many-models" lists 200 fake models (like an OpenRouter or gateway key does) */
export const manyModels = () => Array.from({ length: 200 }, (_, i) => `vendor-${String(i % 8)}/model-${String(i + 1).padStart(3, '0')}`);
export const MODEL_LISTS: Record<string, string[]> = {
	openai: ['gpt-4.1', 'gpt-4.1-mini', 'o4-mini'],
	anthropic: ['claude-sonnet-5-5', 'claude-haiku-5-5', 'claude-opus-5-5'],
	openrouter: ['anthropic/claude-sonnet-4.5', 'openai/gpt-4.1'],
	google: ['gemini-2.5-pro', 'gemini-2.5-flash'],
	xai: ['grok-4'],
	groq: ['llama-3.3-70b-versatile'],
	deepseek: ['deepseek-chat', 'deepseek-reasoner'],
	mistral: ['mistral-large-latest'],
	together: ['meta-llama/Llama-3.3-70B-Instruct-Turbo'],
	fireworks: ['accounts/fireworks/models/llama-v3p3-70b-instruct'],
	ollama: ['llama3.2', 'qwen2.5'],
	custom: ['custom-model-1', 'custom-model-2']
};
/** GET /api/models (registered by ./secrets.ts, between the key test and key update routes) */
export const listModels: Handler = ({ uid }) => {
	const out: { secret_id: string; provider: string; model: string; label: string; storage: 'hub' | 'node' }[] = [];
	for (const s of mine(S.secrets, uid)) {
		if (s.kind !== 'model') continue;
		const meta = s.meta as { provider: string; default_model?: string };
		const storage = isHub(s) ? 'hub' : 'node';
		const list = [...(storage === 'hub' ? (hubModelLists.get(s.id) ?? []) : [])];
		if (meta.default_model && !list.includes(meta.default_model)) list.unshift(meta.default_model);
		for (const model of list) out.push({ secret_id: s.id, provider: meta.provider, model, label: s.label, storage });
	}
	// like the hub: a virtual "auto" entry when a key stored on Synus can run
	if (out.some((x) => x.storage === 'hub')) out.unshift({ secret_id: '', provider: 'auto', model: 'auto', label: 'Auto (best for each task)', storage: 'hub' });
	return json(200, { models: [...out, ...svc.pools.modelEntries(uid)] });
};
