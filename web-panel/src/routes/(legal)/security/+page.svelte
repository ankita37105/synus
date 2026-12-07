<!-- Review by a lawyer before launch -->
<script lang="ts">
	import LegalPage from '$lib/components/legal/LegalPage.svelte';
</script>

<svelte:head>
	<title>Security · Synus</title>
	<meta
		name="description"
		content="How Synus protects your account, chats, keys and servers: what runs on our hub and what runs on your server, encryption, the sealed vault, approvals, the root broker, updates, known limits and how to report a vulnerability."
	/>
</svelte:head>

<LegalPage
	title="Security"
	summary="Synus has two parts: our hub, which runs the web app and stores your account and chats, and the agent on your own server, which does the work. Keys you lock to your server and logins in your Private Vault are encrypted in your browser, so the hub cannot read them. Chats and files on the hub are not end-to-end encrypted, and we say so plainly. Risky actions on your server need your approval, and root actions need it every time. Found a problem? Report it privately through GitHub security advisories on the Synus repository."
>
	<p>
		This page explains how Synus is built to keep your data and your servers safe, where the
		limits are, and how to report a security problem. We try to describe what the software does
		today, not what we hope it will do. Where a protection is missing or only partial, we say so.
	</p>

	<h2 id="architecture">How Synus is put together</h2>
	<p>Synus has two main parts, and they hold different things.</p>
	<table>
		<thead>
			<tr>
				<th>Part</th>
				<th>Where it runs</th>
				<th>What it does</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td><strong>The hub</strong></td>
				<td>Our servers</td>
				<td>
					Serves the web app, keeps your account, chats, projects, settings and uploaded files,
					runs Synus cloud chats, and relays messages to and from your servers.
				</td>
			</tr>
			<tr>
				<td><strong>Your server</strong></td>
				<td>A VPS you own and connect</td>
				<td>
					Runs the Synus agent and a small connection service called synus-link. The agent does
					the actual work: runs commands, uses the browser, builds and runs your apps.
				</td>
			</tr>
		</tbody>
	</table>
	<p>
		Your server opens the connection to the hub, not the other way round. Once it is set up, the
		hub has no SSH access to your server. Each server has its own key pair, created on the server.
		The private key never leaves it.
	</p>
	<p>
		If you connect a server by giving Synus an SSH password or key, the hub holds that credential
		in memory only, for at most 10 minutes, and never writes it to disk. The server's SSH host key
		is pinned during setup. We still recommend a dedicated password or key that you rotate
		afterwards. The one-line install command gives Synus no SSH access at all.
	</p>

	<h2 id="transport">Encryption in transit</h2>
	<ul>
		<li>Your browser talks to the hub over HTTPS.</li>
		<li>Your server talks to the hub over a secure WebSocket (WSS).</li>
		<li>
			When the agent on your server calls a model with a key locked to that server, the call goes
			straight from your server to the model provider. It does not pass through the hub.
		</li>
	</ul>

	<h2 id="at-rest">Encryption at rest</h2>
	<p>Different kinds of data get different protection. This table is the honest version.</p>
	<table>
		<thead>
			<tr>
				<th>Data</th>
				<th>How it is stored on the hub</th>
				<th>Can the hub read it?</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>Your password</td>
				<td>A bcrypt hash only</td>
				<td>No</td>
			</tr>
			<tr>
				<td>Chats, agent activity, uploaded and created files</td>
				<td>Not encrypted by Synus</td>
				<td>Yes</td>
			</tr>
			<tr>
				<td>Model keys set to <strong>Use on Synus</strong>, connector tokens (Gmail, GitHub and others)</td>
				<td>
					AES-256-GCM with a random key per item, wrapped by a key derived from the hub's master
					key (newer records use XChaCha20-Poly1305 with per-account keys). Model keys and
					connector tokens use separate derived keys.
				</td>
				<td>Yes, in memory, when it needs to make a call for you</td>
			</tr>
			<tr>
				<td>Model keys set to <strong>Locked to my server</strong>, website logins, bot tokens</td>
				<td>
					Sealed in your browser to your server's public key. The hub keeps the sealed copy only
					until your server confirms it has it, then deletes it.
				</td>
				<td>No</td>
			</tr>
			<tr>
				<td>Private Vault items</td>
				<td>
					Encrypted in your browser. The hub sees only an id, type, version, size, timestamps and a
					keyed hash of the site, which does not reveal the site.
				</td>
				<td>No</td>
			</tr>
		</tbody>
	</table>
	<p>
		<strong>Chats are not end-to-end encrypted.</strong> Please do not paste passwords, keys or
		other secrets into chat. Use the private forms for keys and the Private Vault for logins
		instead.
	</p>
	<p>
		Newer encrypted keys that the hub can use are handled by a separate key-custody process inside
		the hub. Encryption protects these keys if someone copies the database alone. It does not protect them from
		someone who controls the whole hub, because the hub needs those keys to work for you. If you
		want a model key the hub can never read, lock it to your server.
	</p>

	<h2 id="vault">The sealed vault</h2>
	<p>
		Website logins and keys you lock to a server are encrypted in your browser before they leave
		it, using libsodium sealed boxes addressed to that server's own key. Only that server can open
		them. Private Vault items are encrypted in your browser with keys that stay on your devices.
	</p>
	<ul>
		<li>The hub never sees the password or two-factor secret of a saved login.</li>
		<li>
			When the agent needs a login, it asks you in chat. You approve the request, and your browser
			sends the login, sealed, to your server.
		</li>
		<li>
			On your server, the agent uses a login by passing it to a single command's environment, so it
			does not need to print it. Deleting a saved login also removes it from your servers.
		</li>
		<li>
			Your browser remembers each server's key fingerprint and warns you if it changes. A new
			browser trusts the key on first use, so you can compare the fingerprint with the one shown on
			the server.
		</li>
	</ul>
	<p>
		<strong>What zero knowledge does not cover.</strong> The web app itself is delivered by the
		hub. Someone who took over the hub could serve changed JavaScript that captures what you type
		before it is sealed. The web build is not signed or pinned today. The agent on your server also
		has to use your logins to do its job, and anyone with root on your server can read what is
		installed there.
	</p>

	<h2 id="approvals">Approvals for risky actions</h2>
	<p>
		The agent asks before it does something risky. Approval cards appear in your chat with the
		choices <strong>Once</strong>, <strong>This session</strong>, <strong>Always</strong> and
		<strong>Deny</strong>.
	</p>
	<ul>
		<li>
			<strong>Smart mode</strong> is the default: a reviewer model lets routine commands through
			and escalates risky ones to you. <strong>Manual</strong> mode asks for every dangerous
			command.
		</li>
		<li>A card nobody answers is denied after 10 minutes by default.</li>
		<li>
			Scheduled jobs send their approval cards to the server's Scheduled chat and wait up to an
			hour, or can be set to deny automatically.
		</li>
		<li>
			A short list of hard blocks applies in every mode, such as wiping the disk or reading the
			agent's own secret files from the terminal. These are pattern checks, so they are a safety
			net, not a guarantee.
		</li>
	</ul>
	<p>
		The agent is also instructed to ask before spending money, sending messages, deleting things,
		publishing, or changing DNS, firewall rules or user accounts, and never to solve or bypass
		CAPTCHAs. Those are instructions the model follows, not hard technical locks. The same goes for
		the rules you write in settings. Approvals and hard blocks are the enforced layer.
	</p>
	<p>
		<strong>Prompt injection.</strong> The agent reads web pages, files and emails, and those can
		contain instructions meant to hijack it. Approvals and hard blocks limit the damage, but no AI
		agent can rule this out completely. Read approval cards before you accept them.
	</p>

	<h2 id="privileges">Privileges on your server</h2>
	<p>The installer splits the work between separate system accounts:</p>
	<ul>
		<li><code>synus</code> runs the agent. It has no sudo.</li>
		<li>
			<code>synus-link</code> runs the connection service and keeps the server's key and token in a
			folder the agent cannot see.
		</li>
		<li>Both services run with systemd hardening, such as no new privileges and a read-only system.</li>
	</ul>
	<p>
		The optional <code>--with-docker</code> install flag adds the agent to the docker group. That is
		equivalent to root and removes the benefit of the account split, so only use it if you need it.
	</p>

	<h3 id="broker">The root broker</h3>
	<p>
		The agent never gets full root. When a task needs root, for example installing a package or
		setting up a web server, the request goes through a small broker that only accepts a fixed set
		of actions:
	</p>
	<ul>
		<li>install, remove or update packages with apt</li>
		<li>start, stop, restart, enable or check allowed services</li>
		<li>add an nginx site (tested before it is used, restored if the test fails)</li>
		<li>get a certificate for one domain with certbot</li>
		<li>allow or deny a firewall port (closing SSH on port 22 is refused)</li>
		<li>write or remove files in one dedicated folder</li>
	</ul>
	<p>
		Every root action needs its own approval in chat, and the card offers only
		<strong>Once</strong> or <strong>Deny</strong>. There is no "Always" for root. Each approval
		is tied to that exact request, works once and expires within an hour. Every call is written to
		the server's system journal.
	</p>
	<p>
		One honest limit: an approved package install still runs that package's own install scripts as
		root. The approval card is the control, so read it.
	</p>

	<h2 id="updates">Updates</h2>
	<p>Your server gets agent and synus-link updates from the hub automatically.</p>
	<ul>
		<li>Every download is checked against the SHA-256 checksum the hub announces.</li>
		<li>An update that fails its health check rolls back to the previous version.</li>
		<li>Updates wait while the agent is in the middle of a task.</li>
		<li>The agent's Python dependencies install from a locked dependency file.</li>
	</ul>
	<p>
		<strong>Releases are not signed yet.</strong> Today your server trusts the hub, over HTTPS, to
		announce the right checksum. That means someone who took over the hub could push code to
		connected servers. We protect the accounts that can publish releases with two-factor login.
		Support for checking release signatures on servers is in development and is not switched on.
	</p>

	<h2 id="account">Account protection</h2>
	<ul>
		<li>Passwords are stored as bcrypt hashes.</li>
		<li>
			Sessions last 30 days, are tied to a record on the hub and end when you sign out. You can see
			and end your sessions in settings.
		</li>
		<li>
			You can add two-factor login with an authenticator app, backup codes or passkeys.
		</li>
		<li>Login attempts are rate limited.</li>
		<li>Requests are checked against cross-site request forgery.</li>
		<li>Every request is scoped to your own account, so you only see your own data.</li>
		<li>
			Uploaded PDF and spreadsheet files are opened in a short-lived, resource-limited process
			without access to the hub's secrets.
		</li>
	</ul>

	<h2 id="limits">Known limits</h2>
	<p>No system is perfect. These are the main limits today:</p>
	<table>
		<thead>
			<tr>
				<th>Limit</th>
				<th>What it means for you</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>Chats and files are stored readable on the hub</td>
				<td>Do not put secrets in chat. Use the private forms and the vault.</td>
			</tr>
			<tr>
				<td>The web app and releases are not signed</td>
				<td>Security depends on the hub not being compromised.</td>
			</tr>
			<tr>
				<td>The hub can send commands to your agent</td>
				<td>
					A compromised hub could drive your agent and answer its approval cards. Messages from
					your devices are not separately signed yet.
				</td>
			</tr>
			<tr>
				<td>Your rules are guidance for the model</td>
				<td>Approvals and hard blocks are what is enforced in code.</td>
			</tr>
			<tr>
				<td>"Always allow" cannot be turned off per server yet</td>
				<td>Choose <strong>Once</strong> when you are unsure.</td>
			</tr>
			<tr>
				<td>You are root on your own server</td>
				<td>Anyone with root there can read the agent's files and keys stored on it.</td>
			</tr>
			<tr>
				<td>Model calls that use a <strong>Use on Synus</strong> key pass through the hub</td>
				<td>To keep model traffic off the hub, lock the key to your server.</td>
			</tr>
		</tbody>
	</table>

	<h2 id="disclosure">Reporting a vulnerability</h2>
	<p>
		If you think you have found a security problem in Synus, please tell us privately first. Do not
		open a public issue or post details until we have had a chance to fix it.
	</p>
	<h3 id="how-to-report">How to report</h3>
	<p>
		Open <a href="https://github.com/ankita37105/synus/security/advisories/new">a private security report on GitHub</a> with:
	</p>
	<ul>
		<li>what you found and where (page, API route, component or version)</li>
		<li>steps to reproduce it, or a proof of concept</li>
		<li>what an attacker could do with it</li>
		<li>how you would like to be credited, if at all</li>
	</ul>
	<p>
		Please do not include other people's personal data in your report. We will confirm we received
		it, keep you updated while we look into it, and let you know when it is fixed.
	</p>

	<h3 id="scope">Scope</h3>
	<table>
		<thead>
			<tr>
				<th>In scope</th>
				<th>Out of scope</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>
					The Synus web app and hub API; synus-link and the server installer; the Synus agent as we
					ship it; how keys, vault items and approvals are handled.
				</td>
				<td>
					Third-party services (model providers, Google, GitHub, connector servers); servers you do
					not own; problems that need root on your own server or a compromised device; prompt
					injection that only leads to an action you approved; denial of service, spam and social
					engineering of our staff.
				</td>
			</tr>
		</tbody>
	</table>

	<h3 id="safe-harbour">Testing in good faith</h3>
	<p>
		Only test against your own account and your own servers. Do not access, change or delete other
		users' data, do not degrade the service for others, and stop and report as soon as you find a
		problem. If you follow these rules and act in good faith, we will not pursue action against you
		for your research.
	</p>

	<h2 id="contact">Security contact</h2>
	<p>
		Security reports: <a href="https://github.com/ankita37105/synus/security/advisories/new">a private security report on GitHub</a><br />
		Privacy questions: <a href="https://github.com/ankita37105/synus/issues">the GitHub issues page</a>
	</p>
	<p>
		For how we handle your personal data, see the <a href="/privacy">Privacy Policy</a> and
		<a href="/data-retention">Data retention</a>.
	</p>
</LegalPage>
