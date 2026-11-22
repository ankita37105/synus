// Who really serves a key, and who made a model, in words people know: "APIClaw", "OpenRouter",
// "Qwen 3.8 Max (Qwen)". Used by the composer's model picker so a row never just says
// "Custom (OpenAI-compatible)".
//
// providerOf(key) looks, in order, at the key's label ("apiclaw"), its base URL host (apiclaw.biz),
// and its provider kind (openai, anthropic, ...). familyOf(modelId) reads the model family from the id.
import { PROVIDER_LABELS } from '$lib/api/pools';

export interface ProviderInfo {
	/** "APIClaw", "OpenRouter", "OpenAI"; "" when nothing identifies it */
	name: string;
	/** the base URL host, when the key has one ("apiclaw.biz") */
	host?: string;
}

export interface KeyLike {
	label?: string | null;
	/** the provider kind ("openai", "custom", ...) */
	provider?: string | null;
	base_url?: string | null;
}

interface Known {
	name: string;
	/** words in a label that name it (lowercase, matched as whole words or squashed); provider names
	 * only, never model names: a "Claude" label on a gateway key says nothing about the gateway */
	words: string[];
	/** host suffixes ("apiclaw.biz" matches "api.apiclaw.biz") */
	hosts: string[];
}

// gateways and model companies, most specific first
const KNOWN: Known[] = [
	{ name: 'APIClaw', words: ['apiclaw'], hosts: ['apiclaw.biz', 'apiclaw.com', 'apiclaw.ai'] },
	{ name: 'OpenRouter', words: ['openrouter'], hosts: ['openrouter.ai'] },
	{ name: 'Azure OpenAI', words: ['azure'], hosts: ['openai.azure.com', 'azure.com'] },
	{ name: 'OpenAI', words: ['openai'], hosts: ['openai.com'] },
	{ name: 'Anthropic', words: ['anthropic'], hosts: ['anthropic.com'] },
	{ name: 'Google', words: ['google', 'vertex'], hosts: ['generativelanguage.googleapis.com', 'googleapis.com'] },
	{ name: 'xAI', words: ['xai'], hosts: ['x.ai'] },
	{ name: 'Groq', words: ['groq'], hosts: ['groq.com'] },
	{ name: 'DeepSeek', words: ['deepseek'], hosts: ['deepseek.com'] },
	{ name: 'Moonshot', words: ['moonshot'], hosts: ['moonshot.ai', 'moonshot.cn'] },
	{ name: 'Zhipu (GLM)', words: ['zhipu', 'bigmodel'], hosts: ['bigmodel.cn'] },
	{ name: 'Z.ai', words: ['zai', 'z.ai'], hosts: ['z.ai'] },
	{ name: 'Alibaba Cloud (Qwen)', words: ['dashscope', 'alibaba', 'aliyun'], hosts: ['aliyuncs.com', 'alibabacloud.com'] },
	{ name: 'Mistral', words: ['mistral'], hosts: ['mistral.ai'] },
	{ name: 'Together', words: ['together'], hosts: ['together.xyz', 'together.ai'] },
	{ name: 'Fireworks', words: ['fireworks'], hosts: ['fireworks.ai'] },
	{ name: 'DeepInfra', words: ['deepinfra'], hosts: ['deepinfra.com'] },
	{ name: 'SiliconFlow', words: ['siliconflow'], hosts: ['siliconflow.cn', 'siliconflow.com'] },
	{ name: 'Novita', words: ['novita'], hosts: ['novita.ai'] },
	{ name: 'Perplexity', words: ['perplexity'], hosts: ['perplexity.ai'] },
	{ name: 'Cerebras', words: ['cerebras'], hosts: ['cerebras.ai'] },
	{ name: 'Hugging Face', words: ['huggingface', 'hf'], hosts: ['huggingface.co', 'hf.space'] },
	{ name: 'Nebius', words: ['nebius'], hosts: ['nebius.ai', 'nebius.com'] },
	{ name: 'Hyperbolic', words: ['hyperbolic'], hosts: ['hyperbolic.xyz'] },
	{ name: 'MiniMax', words: ['minimax'], hosts: ['minimax.chat', 'minimaxi.com', 'minimax.io'] },
	{ name: 'Cohere', words: ['cohere'], hosts: ['cohere.ai', 'cohere.com'] },
	{ name: 'Ollama', words: ['ollama'], hosts: ['ollama.com', 'ollama.ai'] },
	{ name: 'LM Studio', words: ['lmstudio'], hosts: [] }
];

const squash = (s: string) => s.toLowerCase().replace(/[^a-z0-9.]+/g, '');

/** a label that names a known provider ("apiclaw", "My OpenRouter key") */
function fromLabel(label: string): string {
	// generic labels the add-key form fills in ("Custom (OpenAI-compatible)") name an API style,
	// not a provider: let the base URL decide
	if (/compatible|^\s*custom\b/i.test(label)) return '';
	const words = label.toLowerCase().split(/[^a-z0-9.]+/).filter(Boolean);
	const flat = squash(label);
	for (const k of KNOWN) {
		if (k.words.some((w) => words.includes(w) || (w.length >= 5 && flat.includes(w)))) return k.name;
	}
	return '';
}

/** the host of a base URL ("https://api.apiclaw.biz/v1" -> "api.apiclaw.biz"); "" when it is not a URL */
export function hostOf(baseUrl: string | null | undefined): string {
	const raw = (baseUrl ?? '').trim();
	if (!raw) return '';
	try {
		return new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(raw) ? raw : `https://${raw}`).hostname.toLowerCase();
	} catch {
		return '';
	}
}

function fromHost(host: string): string {
	if (!host) return '';
	for (const k of KNOWN) if (k.hosts.some((h) => host === h || host.endsWith('.' + h))) return k.name;
	if (host === 'localhost' || host === '127.0.0.1' || host === '[::1]' || host === '::1') return 'Local model';
	// an unknown gateway: its domain ("api.foo-ai.com" -> "foo-ai.com")
	const parts = host.split('.');
	return parts.length > 2 && /^(api|www|gateway|llm|ai|openai|v\d+)$/.test(parts[0]) ? parts.slice(1).join('.') : host;
}

/** The real provider behind a key: by its label, then its base URL host, then its provider kind. */
export function providerOf(key: KeyLike): ProviderInfo {
	const host = hostOf(key.base_url) || undefined;
	const kind = String(key.provider ?? '').toLowerCase();
	const name =
		fromLabel(key.label ?? '') ||
		fromHost(host ?? '') ||
		(kind && kind !== 'custom' && kind !== 'auto' ? (PROVIDER_LABELS[kind] ?? kind.charAt(0).toUpperCase() + kind.slice(1)) : '');
	return host ? { name, host } : { name };
}

export interface ModelFamily {
	/** who made the model ("Anthropic", "Qwen"); "" when unknown */
	vendor: string;
	/** a readable name ("Qwen 3.8 Max", "Claude Sonnet 4.5", "GPT-4.1") */
	pretty: string;
}

// [test on the bare id, vendor]; first match wins
const FAMILIES: [RegExp, string][] = [
	[/^claude/, 'Anthropic'],
	[/^(gpt|chatgpt|o\d|codex|davinci|babbage|text-embedding|whisper|dall-e|tts-)/, 'OpenAI'],
	[/^(gemini|gemma|palm|bison)/, 'Google'],
	[/^(qwen|qwq|qvq)/, 'Qwen'],
	[/^(kimi|moonshot)/, 'Moonshot'],
	[/^deepseek/, 'DeepSeek'],
	[/^(glm|chatglm|codegeex)/, 'Zhipu'],
	[/^grok/, 'xAI'],
	[/^(llama|meta-llama|codellama)/, 'Meta'],
	[/^(mistral|mixtral|codestral|ministral|magistral|devstral|pixtral|voxtral)/, 'Mistral'],
	[/^(command|c4ai|aya)/, 'Cohere'],
	[/^phi-?\d/, 'Microsoft'],
	[/^(nemotron|nvidia)/, 'NVIDIA'],
	[/^(minimax|abab)/, 'MiniMax'],
	[/^ernie/, 'Baidu'],
	[/^hunyuan/, 'Tencent'],
	[/^(doubao|seed-)/, 'ByteDance'],
	[/^yi-/, '01.AI'],
	[/^sonar/, 'Perplexity']
];
// route prefixes that name the maker ("anthropic/claude-...", "meta-llama/llama-...")
const PREFIX_VENDOR: Record<string, string> = {
	anthropic: 'Anthropic',
	openai: 'OpenAI',
	google: 'Google',
	qwen: 'Qwen',
	alibaba: 'Qwen',
	moonshotai: 'Moonshot',
	moonshot: 'Moonshot',
	deepseek: 'DeepSeek',
	'deepseek-ai': 'DeepSeek',
	zhipuai: 'Zhipu',
	'z-ai': 'Zhipu',
	thudm: 'Zhipu',
	'x-ai': 'xAI',
	xai: 'xAI',
	'meta-llama': 'Meta',
	meta: 'Meta',
	mistralai: 'Mistral',
	mistral: 'Mistral',
	cohere: 'Cohere',
	microsoft: 'Microsoft',
	nvidia: 'NVIDIA',
	minimax: 'MiniMax'
};

const BRAND: Record<string, string> = {
	gpt: 'GPT',
	chatgpt: 'ChatGPT',
	glm: 'GLM',
	chatglm: 'ChatGLM',
	deepseek: 'DeepSeek',
	qwq: 'QwQ',
	qvq: 'QvQ',
	minimax: 'MiniMax',
	codellama: 'Code Llama',
	ernie: 'ERNIE'
};
const UPPER = new Set(['vl', 'tts', 'ocr', 'moe', 'it', 'hd', 'xl', 'xxl', 'ai', 'api', 'r1', 'r2', 'v1', 'v2', 'v3', 'v4']);
// brands written with a dash before the version ("GPT-4.1", "GLM-4.6")
const DASHED = new Set(['GPT', 'GLM', 'ChatGLM']);

function prettyToken(t: string, first: boolean): string {
	const low = t.toLowerCase();
	if (BRAND[low]) return BRAND[low];
	if (first && /^o\d/.test(low)) return low; // o3, o4
	if (/^\d+(\.\d+)?[bkmt]$/.test(low)) return low.toUpperCase(); // 70b -> 70B
	if (/^a\d+(\.\d+)?b$/.test(low)) return low.toUpperCase(); // a35b -> A35B
	if (/^[vkrm]\d/.test(low)) return low.toUpperCase(); // v3.2, k3.1, r1, m2
	if (UPPER.has(low)) return low.toUpperCase();
	if (/^\d/.test(low)) return low; // 4o, 4.1
	return low.charAt(0).toUpperCase() + low.slice(1);
}

/** "apiclaw/qwen3.8-max-0902" -> { vendor: "Qwen", pretty: "Qwen 3.8 Max" } */
export function familyOf(modelId: string): ModelFamily {
	const raw = (modelId ?? '').trim();
	if (!raw) return { vendor: '', pretty: '' };
	const segs = raw.split('/').filter(Boolean);
	let bare = segs[segs.length - 1] ?? raw;
	// ":free", ":beta" (OpenRouter variants) become a quiet suffix
	let tag = '';
	const colon = bare.indexOf(':');
	if (colon > 0) {
		tag = bare.slice(colon + 1);
		bare = bare.slice(0, colon);
	}
	const low = bare.toLowerCase();
	let vendor = '';
	for (const [re, v] of FAMILIES) if (re.test(low)) { vendor = v; break; }
	if (!vendor) for (const p of segs.slice(0, -1)) if (PREFIX_VENDOR[p.toLowerCase()]) { vendor = PREFIX_VENDOR[p.toLowerCase()]; break; }

	let tokens = bare.split(/[-_\s]+/).filter(Boolean);
	// drop trailing dates and "latest" ("-0902", "-20250514", "-2024-08-06", "-latest")
	while (tokens.length > 1) {
		const last = tokens[tokens.length - 1].toLowerCase();
		const prev = tokens[tokens.length - 2];
		if (last === 'latest' || /^(\d{4}|\d{6}|\d{8})$/.test(last)) tokens = tokens.slice(0, -1);
		else if (/^\d{2}$/.test(last) && /^\d{2}$/.test(prev) && tokens.length > 3 && /^\d{4}$/.test(tokens[tokens.length - 3])) tokens = tokens.slice(0, -3);
		else break;
	}
	// "qwen3.8" -> "qwen", "3.8"; "phi4" -> "phi", "4" (not "o3", "4o", "k2")
	const split: string[] = [];
	tokens.forEach((t, idx) => {
		const m = /^([a-z]{3,})(\d[\w.]*)$/i.exec(t);
		if (idx === 0 && m) split.push(m[1], m[2]);
		else split.push(t);
	});
	// "claude-3-5-sonnet" / "claude-sonnet-4-5": a version written with a dash -> "3.5", "4.5"
	const out: string[] = [];
	for (const t of split) {
		const prev = out[out.length - 1];
		if (prev !== undefined && /^\d$/.test(prev) && /^\d{1,2}$/.test(t)) out[out.length - 1] = `${prev}.${t}`;
		else out.push(t);
	}
	const words = out.map((t, idx) => prettyToken(t, idx === 0));
	let pretty = '';
	words.forEach((w, idx) => {
		if (idx === 0) pretty = w;
		else pretty += (idx === 1 && DASHED.has(words[0]) && /^\d/.test(w) ? '-' : ' ') + w;
	});
	if (tag) pretty += ` (${tag})`;
	return { vendor, pretty: pretty || raw };
}
