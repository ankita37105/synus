import { describe, expect, it } from 'vitest';
import { familyOf, hostOf, providerOf } from './providers';

describe('providerOf', () => {
	it('uses a label that names a provider first', () => {
		expect(providerOf({ label: 'apiclaw', provider: 'custom' }).name).toBe('APIClaw');
		expect(providerOf({ label: 'My OpenRouter key', provider: 'custom', base_url: 'https://gw.example.com/v1' })).toEqual({ name: 'OpenRouter', host: 'gw.example.com' });
	});

	it('then the base URL host', () => {
		expect(providerOf({ label: 'Work', provider: 'custom', base_url: 'https://apiclaw.biz/v1' })).toEqual({ name: 'APIClaw', host: 'apiclaw.biz' });
		expect(providerOf({ label: 'x', provider: 'custom', base_url: 'https://openrouter.ai/api/v1' }).name).toBe('OpenRouter');
		expect(providerOf({ label: 'x', provider: 'custom', base_url: 'https://api.deepseek.com' }).name).toBe('DeepSeek');
		expect(providerOf({ label: 'x', provider: 'custom', base_url: 'https://api.moonshot.ai/v1' }).name).toBe('Moonshot');
		expect(providerOf({ label: 'x', provider: 'custom', base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1' }).name).toBe('Alibaba Cloud (Qwen)');
	});

	it('names an unknown gateway by its domain', () => {
		expect(providerOf({ label: 'Mine', provider: 'custom', base_url: 'https://api.foo-ai.com/v1' }).name).toBe('foo-ai.com');
		expect(providerOf({ label: 'Mine', provider: 'custom', base_url: 'https://llm.corp.example.org' }).name).toBe('corp.example.org');
	});

	it('then the provider kind, never "Custom (OpenAI-compatible)"', () => {
		expect(providerOf({ label: 'Work', provider: 'openai' }).name).toBe('OpenAI');
		expect(providerOf({ label: 'Home', provider: 'groq' }).name).toBe('Groq');
		expect(providerOf({ label: 'Home', provider: 'custom' }).name).toBe('');
		expect(providerOf({}).name).toBe('');
	});

	it('does not take a model name in the label for the provider', () => {
		expect(providerOf({ label: 'Claude via proxy', provider: 'custom', base_url: 'https://apiclaw.biz' }).name).toBe('APIClaw');
	});
});

describe('hostOf', () => {
	it('reads hosts and survives junk', () => {
		expect(hostOf('https://API.Example.com:8443/v1')).toBe('api.example.com');
		expect(hostOf('example.com/v1')).toBe('example.com');
		expect(hostOf('')).toBe('');
		expect(hostOf('http://')).toBe('');
	});
});

describe('familyOf', () => {
	const cases: [string, string, string][] = [
		['apiclaw/qwen3.8-max-0902', 'Qwen', 'Qwen 3.8 Max'],
		['kimi-k3.1-pro', 'Moonshot', 'Kimi K3.1 Pro'],
		['anthropic/claude-sonnet-4.5', 'Anthropic', 'Claude Sonnet 4.5'],
		['claude-sonnet-4-5-20250929', 'Anthropic', 'Claude Sonnet 4.5'],
		['claude-3-5-sonnet-latest', 'Anthropic', 'Claude 3.5 Sonnet'],
		['gpt-4.1', 'OpenAI', 'GPT-4.1'],
		['gpt-4o-mini-2024-07-18', 'OpenAI', 'GPT-4o Mini'],
		['gpt5', 'OpenAI', 'GPT-5'],
		['o4-mini', 'OpenAI', 'o4 Mini'],
		['gemini-2.5-pro', 'Google', 'Gemini 2.5 Pro'],
		['deepseek-chat', 'DeepSeek', 'DeepSeek Chat'],
		['deepseek-v3.2', 'DeepSeek', 'DeepSeek V3.2'],
		['glm-4.6', 'Zhipu', 'GLM-4.6'],
		['x-ai/grok-4', 'xAI', 'Grok 4'],
		['meta-llama/llama-3.3-70b-instruct', 'Meta', 'Llama 3.3 70B Instruct'],
		['mistral-large-latest', 'Mistral', 'Mistral Large'],
		['qwen3-coder-480b-a35b-instruct', 'Qwen', 'Qwen 3 Coder 480B A35B Instruct'],
		['deepseek/deepseek-r1:free', 'DeepSeek', 'DeepSeek R1 (free)']
	];
	it.each(cases)('%s -> %s / %s', (id, vendor, pretty) => {
		expect(familyOf(id)).toEqual({ vendor, pretty });
	});

	it('takes the maker from a route prefix when the name does not say it', () => {
		expect(familyOf('mistralai/some-model').vendor).toBe('Mistral');
	});

	it('keeps unknown models readable and empty ids empty', () => {
		expect(familyOf('vendor-7/model-200')).toEqual({ vendor: '', pretty: 'Model 200' });
		expect(familyOf('')).toEqual({ vendor: '', pretty: '' });
	});
});

describe('generic add-key labels', () => {
	it('names the gateway from the base URL, not "OpenAI"', () => {
		expect(providerOf({ label: 'Custom (OpenAI-compatible)', provider: 'custom', base_url: 'https://apiclaw.biz/v1' }).name).toBe('APIClaw');
		expect(providerOf({ label: 'Custom (OpenAI-compatible)', provider: 'custom', base_url: 'https://api.kimitk.top/v1' }).name).toBe('kimitk.top');
	});
});
