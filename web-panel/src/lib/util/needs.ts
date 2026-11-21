// What a blocked mission (or a digest row) needs from the user. Only a need that names a
// connector gets a "Connect" link; anything else (a token, a decision, a file) is answered by
// replying in the chat.

/** Connectors the hub offers; matched by whole word, case-insensitive. */
export const KNOWN_CONNECTORS = [
	'Gmail',
	'Google Drive',
	'Google Calendar',
	'Google Docs',
	'Google Sheets',
	'Google',
	'Outlook',
	'Slack',
	'Notion',
	'Linear',
	'Jira',
	'Asana',
	'Trello',
	'HubSpot',
	'Salesforce',
	'Stripe',
	'Dropbox',
	'Airtable',
	'Figma',
	'Discord',
	'Telegram',
	'GitHub'
];

// a need that asks for a secret value is answered in the chat, not on the connectors page
const SECRET_WORDS = /\b(token|api key|key|password|secret|credential|passphrase|ssh)\b/i;

function escape(s: string): string {
	return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/** The connector a need names ("Connect Gmail" -> "Gmail"), or '' when it is not a connector need. */
export function needConnector(text: string | undefined, names: readonly string[] = KNOWN_CONNECTORS): string {
	const t = (text ?? '').trim();
	if (!t || SECRET_WORDS.test(t)) return '';
	for (const n of names) {
		if (new RegExp(`(^|[^a-z0-9])${escape(n)}([^a-z0-9]|$)`, 'i').test(t)) return n;
	}
	return '';
}
