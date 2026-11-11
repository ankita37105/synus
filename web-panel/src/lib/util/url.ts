// Validation for a custom model provider's base URL. The node daemon accepts plain http only
// for a model server on the server itself (localhost / 127.x / ::1, e.g. Ollama); everything
// else must be https. We mirror that here so the user gets a clear message up front.

/** Returns an error message, or null when the URL is acceptable. */
export function validateBaseUrl(raw: string): string | null {
	const v = raw.trim();
	if (!v) return 'A custom provider needs a base URL.';
	let u: URL;
	try {
		u = new URL(v);
	} catch {
		return 'Enter a full URL, for example https://api.example.com/v1.';
	}
	const loopback = u.hostname === 'localhost' || u.hostname === '[::1]' || /^127\.\d+\.\d+\.\d+$/.test(u.hostname);
	if (u.protocol === 'http:' && !loopback)
		return 'The base URL must use https. Plain http is only allowed for a model running on your server itself (localhost).';
	if (u.protocol === 'http:' && loopback) {
		if (u.search || u.hash) return 'Remove the query string or #fragment from the base URL.';
		if (u.username || u.password) return 'Don’t put credentials in the base URL. Use the API key field.';
		return null;
	}
	if (u.protocol !== 'https:') return 'Enter a full URL, for example https://api.example.com/v1.';
	if (!u.hostname) return 'Enter a full URL, for example https://api.example.com/v1.';
	if (u.username || u.password) return 'Don’t put credentials in the base URL. Use the API key field.';
	return null;
}
