// Catalogue of upstream providers a user can bring their own key (BYOK) for.
//
// This is a legitimate BYOK vault: the user pastes a key they already own with
// the provider, Nexus stores it encrypted (control.db `api_keys`, kind "byok")
// and the gateway passes requests straight through to that provider. There is
// no subscription proxying, no account sharing — just the user's own key.
//
// `hintPrefix` is a *soft* signal used only to warn when a pasted secret does
// not look right for the chosen provider; it never blocks submission, because
// provider key formats change over time and we do not want to reject a valid
// key the server would have accepted.

export interface Provider {
  /** Stable id stored in `api_keys.provider` (lowercase, matches the gateway). */
  id: string;
  /** Human label shown in the UI. */
  label: string;
  /** One-line description of what the key unlocks. */
  blurb: string;
  /** Expected secret prefix, for a soft format hint (optional). */
  hintPrefix?: string;
  /** Example/placeholder shown in the secret field. */
  placeholder: string;
  /** Short monochrome glyph used as the provider avatar. */
  glyph: string;
  /** Where the user can create/find the key. */
  consoleUrl: string;
}

export const PROVIDERS: readonly Provider[] = [
  {
    id: 'openai',
    label: 'OpenAI',
    blurb: 'GPT-4o, o-series and embeddings.',
    hintPrefix: 'sk-',
    placeholder: 'sk-…',
    glyph: 'AI',
    consoleUrl: 'https://platform.openai.com/api-keys'
  },
  {
    id: 'anthropic',
    label: 'Anthropic',
    blurb: 'Claude Opus, Sonnet and Haiku.',
    hintPrefix: 'sk-ant-',
    placeholder: 'sk-ant-…',
    glyph: 'AN',
    consoleUrl: 'https://console.anthropic.com/settings/keys'
  },
  {
    id: 'openrouter',
    label: 'OpenRouter',
    blurb: 'One key, hundreds of models.',
    hintPrefix: 'sk-or-',
    placeholder: 'sk-or-…',
    glyph: 'OR',
    consoleUrl: 'https://openrouter.ai/keys'
  },
  {
    id: 'groq',
    label: 'Groq',
    blurb: 'Low-latency open models on LPUs.',
    hintPrefix: 'gsk_',
    placeholder: 'gsk_…',
    glyph: 'GQ',
    consoleUrl: 'https://console.groq.com/keys'
  },
  {
    id: 'deepseek',
    label: 'DeepSeek',
    blurb: 'DeepSeek-V and reasoning models.',
    hintPrefix: 'sk-',
    placeholder: 'sk-…',
    glyph: 'DS',
    consoleUrl: 'https://platform.deepseek.com/api_keys'
  },
  {
    id: 'xai',
    label: 'xAI',
    blurb: 'Grok models.',
    hintPrefix: 'xai-',
    placeholder: 'xai-…',
    glyph: 'XA',
    consoleUrl: 'https://console.x.ai'
  },
  {
    id: 'google',
    label: 'Google',
    blurb: 'Gemini models via AI Studio.',
    hintPrefix: 'AIza',
    placeholder: 'AIza…',
    glyph: 'GG',
    consoleUrl: 'https://aistudio.google.com/app/apikey'
  }
] as const;

const BY_ID = new Map<string, Provider>(PROVIDERS.map((p) => [p.id, p]));

/** Look up a provider by id; returns undefined for unknown ids. */
export function providerById(id: string): Provider | undefined {
  return BY_ID.get(id);
}

/** Display label for a provider id, falling back to the raw id. */
export function providerLabel(id: string): string {
  return BY_ID.get(id)?.label ?? id;
}

/**
 * Soft format check: true when the secret plausibly matches the provider's
 * expected prefix. Providers without a known prefix always pass. Used only to
 * surface a non-blocking warning.
 */
export function looksValidForProvider(providerId: string, secret: string): boolean {
  const p = BY_ID.get(providerId);
  if (!p?.hintPrefix) return true;
  return secret.trim().startsWith(p.hintPrefix);
}

/** Prefix every purchased Nexus wholesale key carries. */
export const NEXUS_KEY_PREFIX = 'sk-nexus-';
