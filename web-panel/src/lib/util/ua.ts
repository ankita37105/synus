// Turn a User-Agent string into something a person recognises ("Chrome on Windows").
export function describeUserAgent(ua: string | undefined | null): string {
	if (!ua) return 'Unknown device';
	const browser = /Edg(e|A|iOS)?\//.test(ua)
		? 'Edge'
		: /OPR\/|Opera/.test(ua)
			? 'Opera'
			: /Firefox\/|FxiOS\//.test(ua)
				? 'Firefox'
				: /Chrome\/|CriOS\//.test(ua)
					? 'Chrome'
					: /Safari\//.test(ua)
						? 'Safari'
						: '';
	const os = /Windows/.test(ua)
		? 'Windows'
		: /Android/.test(ua)
			? 'Android'
			: /iPhone|iPad|iPod/.test(ua)
				? 'iOS'
				: /Mac OS X|Macintosh/.test(ua)
					? 'macOS'
					: /CrOS/.test(ua)
						? 'ChromeOS'
						: /Linux|X11/.test(ua)
							? 'Linux'
							: '';
	if (browser && os) return `${browser} on ${os}`;
	return browser || os || 'Unknown device';
}
