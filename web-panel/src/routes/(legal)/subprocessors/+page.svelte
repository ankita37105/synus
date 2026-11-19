<!-- Review by a lawyer before launch -->
<script lang="ts">
	import LegalPage from '$lib/components/legal/LegalPage.svelte';
</script>

<svelte:head>
	<title>Subprocessors &amp; third parties · Synus</title>
	<meta
		name="description"
		content="The outside services involved in running Synus: hosting, model providers you choose, connected accounts, messaging bots and the software your server downloads. What each one receives and why."
	/>
</svelte:head>

<LegalPage
	title="Subprocessors & third parties"
	summary="Synus uses very few outside services of its own. Most third parties on this page are ones you choose and connect yourself, such as your AI model provider, your Google or GitHub account, or a Telegram bot. We use no analytics, advertising or tracking services."
>
	<p>
		This page lists the outside companies and services that can receive data when you use Synus.
		It separates two kinds:
	</p>
	<ul>
		<li>
			<strong>Services we use to run Synus.</strong> These process data on our behalf. In privacy
			law they are usually called subprocessors.
		</li>
		<li>
			<strong>Services you choose.</strong> These are providers you pick and connect yourself, using
			your own account or your own key. Your relationship with them is governed by their terms and
			privacy policies, not ours. Synus only sends them what is needed to do what you asked.
		</li>
	</ul>
	<p>
		For how we handle your data in general, see the <a href="/privacy">Privacy Policy</a>. For how
		long we keep it, see <a href="/data-retention">Data retention</a>.
	</p>

	<h2 id="at-a-glance">At a glance</h2>
	<table>
		<thead>
			<tr>
				<th>Provider</th>
				<th>Who chooses it</th>
				<th>Purpose</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>Hosting server for the Synus hub</td>
				<td>Synus</td>
				<td>Runs the website, the database and file storage</td>
			</tr>
			<tr>
				<td>Backup storage (S3-compatible), if enabled</td>
				<td>Synus</td>
				<td>Copies of the database for recovery</td>
			</tr>
			<tr>
				<td>Email delivery (SMTP), if enabled</td>
				<td>Synus</td>
				<td>Sign-in codes and account emails</td>
			</tr>
			<tr>
				<td>AI model providers</td>
				<td>You</td>
				<td>Answer your chats and run your agent</td>
			</tr>
			<tr>
				<td>Voice transcription (OpenAI or Groq)</td>
				<td>You</td>
				<td>Turn voice notes into text</td>
			</tr>
			<tr>
				<td>Web search (DuckDuckGo by default)</td>
				<td>Synus default, you can change</td>
				<td>Let the agent look things up on the web</td>
			</tr>
			<tr>
				<td>Google and GitHub</td>
				<td>You</td>
				<td>Connected accounts (Gmail, Calendar, Drive, GitHub)</td>
			</tr>
			<tr>
				<td>Other connector (MCP) services</td>
				<td>You</td>
				<td>Tools you add to your agent</td>
			</tr>
			<tr>
				<td>Telegram, Discord, Slack</td>
				<td>You</td>
				<td>Talk to your agent from a chat app</td>
			</tr>
			<tr>
				<td>Your own server (VPS) provider</td>
				<td>You</td>
				<td>Hosts the agent you connect to Synus</td>
			</tr>
		</tbody>
	</table>

	<h2 id="running-synus">Services we use to run Synus</h2>

	<h3 id="hosting">Hosting and database</h3>
	<p>
		The Synus hub (the website and service you sign in to) runs on a virtual server we rent, managed
		with the open-source tool Coolify. Your account, chats, agent activity, files, projects and
		settings are stored in a database on that hosting. The hosting provider has physical and
		administrative control of the machine, so in principle it can access the data stored on it.
	</p>
	<p>
		Chats, agent activity and files are stored in readable form on the hub, not end-to-end
		encrypted. Passwords in your Private Vault and keys you lock to your own server are encrypted in
		your browser before they reach us, so neither we nor our hosting provider can read them. Model
		keys you choose to use on Synus and connector tokens are encrypted on the hub with keys we hold.
	</p>
	<table>
		<thead>
			<tr>
				<th>Item</th>
				<th>Details</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>Provider</td>
				<td><!-- TODO owner: name the hosting company -->To be confirmed before launch</td>
			</tr>
			<tr>
				<td>Data</td>
				<td>Everything stored on the hub, as described in the Privacy Policy</td>
			</tr>
			<tr>
				<td>Location</td>
				<td><!-- TODO owner: state the server region -->To be confirmed before launch</td>
			</tr>
		</tbody>
	</table>
	<p>
		Before we have our own domain name, the hub may be reached through a name provided by sslip.io.
		sslip.io is a public DNS service: it only turns the name into an address. It does not receive or
		store anything you send to Synus.
	</p>

	<h3 id="backups">Backups</h3>
	<p>
		We may keep backups of the database in S3-compatible object storage (for example Cloudflare R2
		or Backblaze B2). Backups contain the same data as the live database. Older backups are removed
		on a rolling schedule, which means data you delete can remain in a backup until that backup
		expires.
	</p>
	<p>
		<!-- TODO owner: confirm whether backups are enabled, which provider, region and how many days they are kept -->
		Provider, location and retention period: to be confirmed before launch.
	</p>

	<h3 id="email">Email delivery</h3>
	<p>
		If email is enabled, Synus sends messages such as sign-in codes and email-change confirmations
		through an email delivery service. That service receives your email address and the content of
		the message. It does not receive your chats.
	</p>
	<p>
		<!-- TODO owner: name the SMTP provider if email is enabled, or remove this section -->
		Provider: to be confirmed before launch.
	</p>

	<h3 id="no-trackers">No analytics, advertising or tracking</h3>
	<p>
		The Synus web app and website do not load any analytics, advertising, error-tracking or session
		recording services. The search index used to find things in your chats is built inside the hub
		itself, so your chat text is not sent to an outside service for that. See
		<a href="/cookies">Cookies</a> for what is stored in your browser.
	</p>

	<h2 id="you-choose">Services you choose</h2>

	<h3 id="models">AI model providers</h3>
	<p>
		Synus does not supply its own AI model. You bring an API key from a provider you choose, and
		that provider generates the replies. Built-in choices include OpenAI, Anthropic, Google Gemini,
		OpenRouter, Groq, Mistral, DeepSeek, xAI, Together and Fireworks. You can also add any other
		provider by its address.
	</p>
	<p>
		The provider receives what is needed to produce a reply: your messages, the conversation so far,
		relevant files or tool results, and instructions from Synus. Where the call comes from depends on
		how you store the key:
	</p>
	<table>
		<thead>
			<tr>
				<th>Key setting</th>
				<th>Who calls the provider</th>
				<th>Does the request pass through the hub?</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>Use on Synus</td>
				<td>The Synus hub, for cloud chats and for your server when it borrows the key</td>
				<td>Yes</td>
			</tr>
			<tr>
				<td>Locked to my server</td>
				<td>Your own server, directly</td>
				<td>No</td>
			</tr>
		</tbody>
	</table>
	<p>
		Each provider handles your data under its own terms, including whether and how long it keeps
		requests. Check your provider's policy, and its account settings, before you send sensitive
		information.
	</p>

	<h3 id="voice">Voice transcription</h3>
	<p>
		If you send a voice note, the audio is sent to OpenAI or Groq for transcription using your own
		key with that provider. The text that comes back is stored as part of your chat.
	</p>

	<h3 id="web">Web search and web pages</h3>
	<p>
		When your agent searches the web from a cloud chat, the search words are sent to DuckDuckGo by
		default. If configured, Brave Search, Tavily or a SearXNG server is used instead. When the agent
		opens a web page, that website sees a normal request from Synus, identified as
		<code>SynusAgent/1.0</code>. These services receive the search or page address, not your chat
		history. On your own server, the agent uses the search service you set up there (for example
		Brave, Tavily or Exa with your own key), or DuckDuckGo if none is set. Websites your agent
		visits from your own server see that server's address.
	</p>

	<h3 id="connected-accounts">Google and GitHub</h3>
	<p>
		You can connect your Google account (Gmail, Google Calendar, Google Drive) or your GitHub
		account so your agent can work with them. You sign in on Google's or GitHub's own page and decide
		which access to grant. Synus stores the access token, encrypted, and uses it only when your agent
		calls those services for you. Google and GitHub see the requests your agent makes, such as reading
		an email or listing files.
	</p>
	<p>
		Synus does not offer &ldquo;Sign in with Google&rdquo; or &ldquo;Sign in with GitHub&rdquo;. You
		sign in to Synus with your email and password; Google and GitHub are used only for connected
		accounts. You can disconnect at any time in Synus, and you can also revoke access in your Google
		or GitHub account settings.
	</p>

	<h3 id="mcp">Other connectors (MCP servers)</h3>
	<p>
		You can add tools to your agent from outside services that use the Model Context Protocol
		(MCP). Synus offers a catalog of known services, for example automation platforms such as Zapier,
		Make or n8n, and you can also add your own by address. When you add one, it receives the requests
		your agent sends to it, which can include parts of your conversation. Each of these is an
		independent service under its own terms. Only add services you trust.
	</p>

	<h3 id="messaging">Telegram, Discord and Slack</h3>
	<p>
		If you switch on a chat-app bot, the bot runs from the agent on your own server, not from the
		Synus hub. The bot token is encrypted in your browser and sent only to that server. Messages you
		exchange with your agent in that app pass through Telegram, Discord or Slack under their own
		terms.
	</p>

	<h3 id="your-server">Your own server and what it downloads</h3>
	<p>
		The server you connect belongs to you, and your hosting company is your provider, not ours. When
		Synus installs or updates its software on your server, the server downloads what it needs from:
	</p>
	<ul>
		<li>the Synus hub (the Synus agent and connector program, and updates)</li>
		<li>GitHub (the <code>uv</code> Python tool and the Python runtime it installs)</li>
		<li>Google's storage service (a pinned, checked version of Chrome for Testing, used for browser tasks)</li>
		<li>your Linux distribution's package mirrors (system packages)</li>
	</ul>
	<p>
		These downloads reveal your server's address to those services, as any download does. Synus
		does not send them your data.
	</p>

	<h2 id="locations">Where data is processed</h2>
	<p>
		The hub's data is stored where our hosting is located (see <a href="#hosting">Hosting</a>).
		Providers you choose may process data in other countries, often the United States. Where data
		leaves your country, the provider's own safeguards and terms apply.
		<!-- TODO owner: describe international transfer safeguards (for example, Standard Contractual Clauses) once the entity and hosting region are set -->
	</p>

	<h2 id="changes">Changes to this list</h2>
	<p>
		If we add a new service that processes your data on our behalf, we will update this page and
		change the &ldquo;Last updated&rdquo; date above. For significant changes, we will also let you know
		in the app or by email before the change takes effect.
	</p>

	<h2 id="contact">Contact</h2>
	<p>
		Questions about this list, or about a specific provider, can be sent to
		<!-- TODO owner: replace contact -->
		<a href="mailto:privacy@synus.example">privacy@synus.example</a>.
	</p>
</LegalPage>
