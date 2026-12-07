<!-- Review by a lawyer before launch -->
<script lang="ts">
	import LegalPage from '$lib/components/legal/LegalPage.svelte';
</script>

<svelte:head>
	<title>Privacy Policy · Synus</title>
	<meta
		name="description"
		content="How Synus collects, uses, stores, shares and deletes your data: your account, chats, files, model keys, connected servers and connected accounts."
	/>
</svelte:head>

<LegalPage
	title="Privacy Policy"
	summary="We collect what we need to run Synus for you and nothing more. We do not sell your data, show ads, use trackers or train models on your data. Chats and files are stored on our servers in readable form; passwords in your Private Vault and keys you lock to your own server are encrypted in your browser, and we cannot read them. You can delete your account yourself at any time."
>
	<p>
		This policy explains, in plain English, what personal data Synus handles when you use the
		Synus web app and the Synus software that runs on servers you connect, why we handle it, where
		it is kept, who else sees it, and what you can do about it. If something here is unclear, write
		to us using the details in <a href="#contact">Contact</a>.
	</p>

	<h2 id="who-we-are">Who we are</h2>
	<p>
		Synus is a web platform for running AI agents. It has two parts:
	</p>
	<ul>
		<li>
			<strong>The Synus hub</strong>: the website and service we run. It holds your account, your
			chats, your files and your settings, and it coordinates your agents.
		</li>
		<li>
			<strong>Your servers</strong>: virtual private servers (VPS) that you own or rent and choose
			to connect. When you connect one, Synus installs an agent and a small connector program on it.
			That server belongs to you, not to us.
		</li>
	</ul>
	<p>
		For data held on the hub, Synus is the controller. <!-- TODO owner: insert legal entity name and registered address --> For
		data on your own servers, you control the server and decide what runs there; we act on your
		instructions when we install, update or uninstall the Synus software.
	</p>

	<h2 id="what-we-collect">What we collect</h2>
	<p>We only collect data that you give us or that Synus needs to work.</p>
	<table>
		<thead>
			<tr>
				<th>Category</th>
				<th>What it includes</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>Account</td>
				<td>
					Your email address, name, and a one-way hash of your password (we never store the password
					itself). If you turn on two-factor sign-in: your authenticator secret (stored encrypted),
					backup codes and passkey details.
				</td>
			</tr>
			<tr>
				<td>Sign-in sessions</td>
				<td>
					The browser's user-agent string and when each session was created and last used, so you
					can see and sign out your devices. We do not record your IP address with your sessions.
				</td>
			</tr>
			<tr>
				<td>Chats and agent activity</td>
				<td>
					Your messages, your agent's replies, the steps your agent took (tool calls and their
					results), and the agent's memory and search index built from your chats.
				</td>
			</tr>
			<tr>
				<td>Files</td>
				<td>Files you upload and files your agent creates and saves to Synus.</td>
			</tr>
			<tr>
				<td>Projects and settings</td>
				<td>
					Projects, rules, tasks, schedules, model choices, your agent's name and other preferences.
				</td>
			</tr>
			<tr>
				<td>Connected servers</td>
				<td>
					The server's address and port, its SSH host fingerprint and public key, the agent version,
					basic CPU and memory figures, and an installation log with secrets removed. Server access
					tokens are stored only as hashes.
				</td>
			</tr>
			<tr>
				<td>Model API keys</td>
				<td>
					Keys you add for model providers. How they are stored depends on the option you pick; see
					<a href="#security">How we protect your data</a>.
				</td>
			</tr>
			<tr>
				<td>Connected accounts</td>
				<td>
					If you connect services such as Google (Gmail, Calendar, Drive), GitHub or other tool
					servers: the access tokens for those services (stored encrypted), and a record of which
					connector and tool was used, for which task and when.
				</td>
			</tr>
			<tr>
				<td>Private Vault</td>
				<td>
					Saved website logins and other vault items. These are encrypted in your browser before
					they reach us. We see only technical details such as item type, size, timestamps and a
					scrambled site identifier that does not reveal the site.
				</td>
			</tr>
		</tbody>
	</table>
	<p>
		<strong>Server setup credentials.</strong> If you give us an SSH password or key to set up a
		server, we hold it in memory only for the setup, for at most 10 minutes, and never write it to
		disk.
	</p>
	<p>
		<strong>What we do not collect.</strong> We do not use analytics, advertising or tracking
		tools, and the Synus web app does not load third-party scripts for those purposes.
	</p>

	<h2 id="how-we-use">How we use your data and our legal bases</h2>
	<p>
		Where data protection laws such as the GDPR or UK GDPR apply, we must have a legal basis for
		each use of your personal data. These are ours:
	</p>
	<table>
		<thead>
			<tr>
				<th>Purpose</th>
				<th>Legal basis</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>
					Creating and running your account, storing your chats, files and settings, running your
					agents, and connecting your servers and accounts
				</td>
				<td>Performance of our contract with you (our <a href="/terms">Terms</a>)</td>
			</tr>
			<tr>
				<td>
					Sending your prompts to the model provider you chose, and acting on connected accounts when
					you ask your agent to
				</td>
				<td>Performance of our contract with you</td>
			</tr>
			<tr>
				<td>Sending account emails such as sign-in codes and email verification</td>
				<td>Performance of our contract with you</td>
			</tr>
			<tr>
				<td>
					Keeping Synus secure: sign-in rate limits, two-factor sign-in, preventing abuse, and
					investigating problems
				</td>
				<td>Our legitimate interest in running a safe and reliable service</td>
			</tr>
			<tr>
				<td>Keeping records and responding to lawful requests</td>
				<td>Compliance with legal obligations</td>
			</tr>
		</tbody>
	</table>
	<p>
		We do not sell your data. We do not use it for advertising. We do not use your chats, files or
		connected account data to train AI models, and we do not share them so that others can.
	</p>
	<p>
		<strong>Google user data.</strong> Synus's use of information received from Google APIs adheres
		to the
		<a href="https://developers.google.com/terms/api-services-user-data-policy" rel="noopener"
			>Google API Services User Data Policy</a
		>, including the Limited Use requirements. We use Gmail, Calendar and Drive data only to do the
		tasks you ask your agent to do, and we do not transfer it to others except as needed to do
		those tasks, to comply with the law, or with your consent.
	</p>

	<h2 id="where-stored">Where your data is stored</h2>
	<h3>On the Synus hub</h3>
	<p>
		Your account, chats, agent activity, files, projects, settings, server details, connector
		tokens and encrypted vault items are stored in the hub's database on the server that hosts
		Synus. <!-- TODO owner: state hosting provider and country/region of the hub server -->
	</p>
	<p>
		<strong>Please note:</strong> chat messages, agent activity and files are stored on the hub in
		readable form, not end-to-end encrypted. People who operate Synus with access to the database
		could read them. Do not put information in a chat that you would not want stored this way. Use
		the Private Vault for passwords.
	</p>
	<p>
		Search over your chats is computed inside the hub itself; your chat text is not sent to an
		outside service to build the search index.
	</p>
	<h3>On your own servers</h3>
	<p>
		When you connect a server, the agent runs there and keeps its working files, its own history,
		and the model keys and bot tokens you lock to that server. Website logins you send to that
		server are kept there so the agent can use them. This data stays on your server under your
		control. The server's provider handles it under their own terms, not ours.
	</p>
	<h3>In your browser</h3>
	<p>
		Your browser keeps a sign-in cookie, your preferences, a local cache of recent chat activity,
		and the keys that unlock your Private Vault on that device. See our
		<a href="/cookies">Cookie Policy</a> for the full list.
	</p>

	<h2 id="security">How we protect your data</h2>
	<p>Different kinds of data get different protection. The main points:</p>
	<ul>
		<li>
			<strong>Passwords for your Synus account</strong> are stored only as a bcrypt hash.
		</li>
		<li>
			<strong>Private Vault items</strong> are encrypted in your browser before they are sent. We
			never see your saved passwords or two-factor secrets in readable form.
		</li>
		<li>
			<strong>Keys and logins locked to your server</strong> are sealed in your browser to that
			server's own public key. Only that server can open them. Once your server confirms it has
			them, the hub deletes its sealed copy.
		</li>
		<li>
			<strong>Keys you choose to use on Synus, and connector tokens,</strong> are encrypted on the
			hub with AES-256-GCM (or XChaCha20-Poly1305 for newer records), using keys held by Synus. This
			protects them if the database alone is exposed. Because the hub must use these keys to make
			calls for you, Synus can decrypt them.
		</li>
		<li>
			<strong>Connections</strong> between your browser and the hub use HTTPS, and connections
			between the hub and your servers use encrypted WebSockets (WSS).
		</li>
		<li>
			<strong>Two-factor sign-in</strong> with an authenticator app, backup codes or passkeys is
			available in your settings.
		</li>
	</ul>
	<p>
		No system is perfectly secure. In particular, protections that rely on your browser assume the
		web app you load from us has not been tampered with. Our
		<a href="/security">Security page</a> describes our measures and their known limits in more
		detail.
	</p>

	<h2 id="sharing">Who we share data with</h2>
	<p>
		We share data only with the services needed to run Synus and to do what you ask. Many of them
		are services <em>you</em> choose and connect with your own account.
	</p>
	<table>
		<thead>
			<tr>
				<th>Recipient</th>
				<th>What they receive</th>
				<th>When</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>Our hosting provider</td>
				<td>All hub data, as stored on their infrastructure</td>
				<td>Always, to run Synus</td>
			</tr>
			<tr>
				<td>
					The AI model provider you choose (for example OpenAI, Anthropic, Google, OpenRouter, Groq,
					Mistral, DeepSeek, xAI, Together, Fireworks or a custom endpoint)
				</td>
				<td>Your prompts, chat context, files you share in the chat, and the agent's tool results</td>
				<td>When your agent calls a model, using your own API key</td>
			</tr>
			<tr>
				<td>Voice transcription (OpenAI or Groq)</td>
				<td>Your voice recording</td>
				<td>When you dictate a message, using your own API key</td>
			</tr>
			<tr>
				<td>Web search providers (DuckDuckGo by default)</td>
				<td>Search queries your agent makes, and requests to pages it opens</td>
				<td>When your agent searches or reads the web</td>
			</tr>
			<tr>
				<td>Connected services (such as Google, GitHub or other tool servers)</td>
				<td>Requests your agent makes on your behalf</td>
				<td>Only for accounts you connect</td>
			</tr>
			<tr>
				<td>Chat apps (Telegram, Discord, Slack)</td>
				<td>Messages exchanged with your agent through that app</td>
				<td>Only if you turn on a bot; it runs from your own server</td>
			</tr>
			<tr>
				<td>Email delivery provider</td>
				<td>Your email address and the content of account emails</td>
				<td>If email is enabled, when we send sign-in codes or verification emails</td>
			</tr>
			<tr>
				<td>Backup storage</td>
				<td>Copies of the hub database</td>
				<td>If backups are enabled</td>
			</tr>
		</tbody>
	</table>
	<p>
		Each of these providers handles data under its own terms and privacy policy. You can see the
		current list of providers we use on our <a href="/subprocessors">Subprocessors</a> page.
	</p>
	<p>
		We may also disclose data if the law requires it, to protect the safety or rights of people or
		of Synus, or as part of a merger or sale of the business, in which case this policy will
		continue to apply to your data.
	</p>

	<h2 id="transfers">International transfers</h2>
	<p>
		The model providers and other services listed above may process data in countries other than
		your own, including the United States. When you choose a provider, your data is sent to it
		under that provider's terms. Where we transfer personal data from the European Economic Area,
		the UK or Switzerland to a country without an adequacy decision, we rely on appropriate
		safeguards such as the European Commission's Standard Contractual Clauses.
		<!-- TODO owner: confirm hub hosting region and transfer mechanism with counsel -->
	</p>

	<h2 id="retention">How long we keep data</h2>
	<p>
		We keep your account data, chats, files, projects and settings for as long as you have an
		account, unless you delete them sooner. Some short-lived data expires on its own:
	</p>
	<ul>
		<li>Sign-in sessions: 30 days.</li>
		<li>Email sign-in codes: 10 minutes.</li>
		<li>Pending connection requests for connected accounts: 10 minutes.</li>
		<li>Server join tokens: 30 minutes.</li>
		<li>Detailed connector use records: 90 days.</li>
		<li>Records of deleted vault items: 30 days.</li>
		<li>Temporary vault pairing requests: 1 hour.</li>
	</ul>
	<p>
		Chats, files, projects and agent memory are never deleted on a timer: they stay until you
		delete them. Deleted data may remain in backups, where backups are kept, until those backups
		are replaced in the normal cycle. Our
		<a href="/data-retention">Data retention</a> page has the full details.
	</p>

	<h2 id="deletion">Deleting your data</h2>
	<p>
		You can delete your account yourself in <strong>Settings → Advanced → Danger zone</strong>. You
		will be asked for your password. Deleting your account:
	</p>
	<ul>
		<li>signs you out everywhere and stops any running tasks;</li>
		<li>
			deletes your account, chats, agent activity, files, projects, settings, keys, connector
			tokens and vault items from the hub;
		</li>
		<li>
			uninstalls the Synus agent from your servers that are online at the time. Files the agent
			created on your servers stay where they are, and servers that are offline keep the software
			until you remove it.
		</li>
	</ul>
	<p>
		You can also delete individual chats, files, projects, servers, keys, connected accounts,
		schedules and vault items at any time. Deleting a chat does not delete files attached to it;
		delete those separately in your files. When you disconnect an account, Synus deletes its
		tokens and asks the provider to revoke them. That request can fail, so you can also revoke
		access at the provider (for Google, in your Google Account's security settings). Deleting your
		whole account does not send that request, so revoke access at the provider as well.
	</p>

	<h2 id="your-rights">Your rights</h2>
	<p>
		Depending on where you live, you may have the right to access, correct, delete, or receive a
		copy of your personal data, to object to or restrict how we use it, and to withdraw consent
		where we rely on it. Here is how to use them:
	</p>
	<table>
		<thead>
			<tr>
				<th>Right</th>
				<th>How</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>Access</td>
				<td>
					Your chats, files, projects, settings, signed-in sessions and connector use history are
					visible in the app. For anything else, contact us.
				</td>
			</tr>
			<tr>
				<td>Correction</td>
				<td>Change your email (with verification), password, agent name and settings in Settings.</td>
			</tr>
			<tr>
				<td>Deletion</td>
				<td>Delete items yourself, or delete your whole account as described above.</td>
			</tr>
			<tr>
				<td>Copy of your data (portability)</td>
				<td>
					You can download individual files today. A full self-serve export is not available yet;
					until it is, contact us and we will help.
				</td>
			</tr>
			<tr>
				<td>Objection and restriction</td>
				<td>
					Contact us. You can also disconnect any connected account or server at any time.
				</td>
			</tr>
		</tbody>
	</table>
	<p>
		We will answer requests within one month. We may need to confirm your identity first. You also
		have the right to complain to your local data protection authority.
	</p>
	<p>
		<strong>California residents.</strong> We do not sell or share personal information for
		cross-context behavioral advertising, and we do not use sensitive personal information to infer
		characteristics about you. You may exercise the rights above without being treated differently
		for doing so.
	</p>

	<h2 id="children">Children</h2>
	<p>
		Synus is not intended for children. You must be at least 13 years old, or the minimum age
		required in your country, to use Synus. We do not knowingly collect data from children under
		that age. If you believe a child has given us personal data, contact us and we will delete it.
	</p>

	<h2 id="changes">Changes to this policy</h2>
	<p>
		We will update this policy when Synus changes in ways that affect your data. The date at the
		top shows when it last changed. If we make a significant change, we will tell you in the app or
		by email before it takes effect.
	</p>

	<h2 id="contact">Contact</h2>
	<p>
		For privacy questions or to exercise your rights, email
		<a href="https://github.com/ankita37105/synus/issues">the GitHub issues page</a>. To report a security issue,
		open <a href="https://github.com/ankita37105/synus/security/advisories/new">a private security report on GitHub</a> and please do not post
		it publicly.
	</p>
	<p>
		See also our <a href="/terms">Terms of Service</a>, <a href="/cookies">Cookie Policy</a>,
		<a href="/data-retention">Data retention</a> and
		<a href="/what-synus-does">What Synus does</a> pages.
	</p>
</LegalPage>
