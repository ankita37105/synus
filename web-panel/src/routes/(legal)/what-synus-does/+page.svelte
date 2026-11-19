<!-- Review by a lawyer before launch -->
<script lang="ts">
	import LegalPage from '$lib/components/legal/LegalPage.svelte';
</script>

<svelte:head>
	<title>What Synus does · Synus</title>
	<meta
		name="description"
		content="A plain-English list of what Synus and your agent can do, what they do not do, and the limits you should know about before you rely on them."
	/>
</svelte:head>

<LegalPage
	title="What Synus does, and doesn't"
	summary="Synus gives you your own AI agent. It can chat, research, write code, make files, run work on a schedule and use the accounts you connect. On a server you own, it can also run commands and use a browser, and it can work around the clock. It does not sell your data, train models on it, read your saved passwords, solve CAPTCHAs, or trade or move money. Risky steps ask you first. This page also lists the limits that still apply."
>
	<p>
		This page is a short, honest overview. It is not a contract. The <a href="/terms">Terms</a>,
		the <a href="/privacy">Privacy Policy</a> and the <a href="/security">Security</a> page give the
		details. If this page and one of those disagree, those pages apply.
	</p>

	<h2 id="at-a-glance">At a glance</h2>
	<table>
		<thead>
			<tr>
				<th scope="col">Synus does</th>
				<th scope="col">Synus doesn't</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td>Give you your own agent to chat with, named "maya" by default (you can rename it)</td>
				<td>Sell your data or show you ads</td>
			</tr>
			<tr>
				<td>Run on Synus with your own model key (no server needed), or on a Linux server you own</td>
				<td>Train AI models on your chats or files</td>
			</tr>
			<tr>
				<td>Research the web, write code and make Word, PDF and Excel files</td>
				<td>Use analytics or tracking scripts</td>
			</tr>
			<tr>
				<td>Run commands, install software and deploy your projects on your server</td>
				<td>See the passwords in your Private Vault, or keys you lock to your server</td>
			</tr>
			<tr>
				<td>Use a browser on your server and sign in with logins you saved</td>
				<td>Solve or get around CAPTCHAs</td>
			</tr>
			<tr>
				<td>Run jobs on a schedule and report back</td>
				<td>Trade, buy or sell investments, or move money for you</td>
			</tr>
			<tr>
				<td>Work with Gmail, Calendar, Drive, GitHub and other apps you connect</td>
				<td>Use accounts you have not connected</td>
			</tr>
			<tr>
				<td>Split big tasks into subagents you can watch, pause and steer</td>
				<td>Run risky actions without asking, when approvals are on (the default)</td>
			</tr>
			<tr>
				<td>Ask before risky steps, with approval cards in the chat</td>
				<td>Give you a model for free: you bring your own model key</td>
			</tr>
		</tbody>
	</table>

	<h2 id="does">What Synus does</h2>

	<h3>Your own agent</h3>
	<p>
		You chat with an agent that works for you. It is called "maya" until you rename it. You add a
		key from a model provider you choose, such as OpenAI, Anthropic, Google Gemini, OpenRouter,
		Groq, Mistral, DeepSeek or xAI, and the agent uses it. Synus does not provide a model of its
		own.
	</p>

	<h3>Two ways to run it</h3>
	<table>
		<thead>
			<tr>
				<th scope="col"></th>
				<th scope="col">On Synus</th>
				<th scope="col">On your own server</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<th scope="row">What you need</th>
				<td>A model key. No server.</td>
				<td>A Linux VPS you own (Ubuntu or Debian) and a model key</td>
			</tr>
			<tr>
				<th scope="row">Where the work happens</th>
				<td>On the Synus hub</td>
				<td>On your server, which keeps working when your browser is closed</td>
			</tr>
			<tr>
				<th scope="row">What it can do</th>
				<td>Chat, web search, reading pages, files, connectors</td>
				<td>All of that, plus commands, software installs, a browser, schedules and chat bots</td>
			</tr>
			<tr>
				<th scope="row">Task length</th>
				<td>Up to 20 minutes per task (waiting for your approval does not count)</td>
				<td>Longer work, for as long as your server runs</td>
			</tr>
		</tbody>
	</table>
	<p>
		You connect a server with one install command that you run yourself, so you do not have to
		share a login with Synus. By default, connected servers update themselves when a new version is
		out; you can switch this off in Settings → Servers.
	</p>

	<h3>Research, coding and files</h3>
	<ul>
		<li>Searches the web and reads pages to answer questions and gather sources.</li>
		<li>Writes and edits code. On your server, it can run it, test it and deploy it.</li>
		<li>Reads files you upload and makes new ones, including Word, PDF and Excel files.</li>
	</ul>

	<h3>A browser that can use your saved logins</h3>
	<p>
		Every connected server gets its own browser. The agent can use it to open websites and fill in
		forms for you. If you save a website login in your Private Vault, the agent can sign in with it.
		It sees the login's name, website and username, but not the password.
	</p>

	<h3>Schedules</h3>
	<p>
		The agent can run jobs on your server on a schedule, for example "every morning, check my
		website". You can see, create, edit, pause and delete schedules and run one now. The results
		appear in that server's Scheduled chat.
	</p>

	<h3>Connected apps</h3>
	<p>
		You can connect Gmail, Google Calendar, Google Drive, GitHub and other apps from the connector
		catalog. The agent can only use the accounts you connect, and you can disconnect them at any
		time. Reading and searching do not need approval. Actions that change things outside Synus,
		such as sending an email or creating a calendar event, show an approval card first, unless you
		add a permission rule that lets them run automatically.
	</p>

	<h3>Subagents you can watch and steer</h3>
	<p>
		On your server, the agent can split a big task into several subagents that work side by side.
		You see each one's steps as they happen. You can send it a message to change course, pause it,
		resume it, stop it, or retry it.
	</p>

	<h3>Approvals</h3>
	<p>
		Before a risky step, such as deleting files or installing programs, the agent shows you a card
		in the chat. You can approve it once, allow it for the rest of the chat, always allow it, or
		deny it. If nobody answers in time (10 minutes by default), the step is denied. Actions that
		need root on your server ask every time.
	</p>

	<h3>An encrypted vault</h3>
	<p>
		Your Private Vault and keys you set to "Locked to my server" are encrypted in your browser
		before they reach Synus. Only you, or the server you chose, can unlock them.
	</p>

	<h2 id="doesnt">What Synus doesn't do</h2>
	<ul>
		<li>
			<strong>Sell your data or show ads.</strong> There are no ads and no analytics or tracking
			scripts in the Synus web app.
		</li>
		<li>
			<strong>Train models on your data.</strong> Synus does not train AI models. Chat search runs
			inside Synus and is not sent to an outside service. Your model provider handles the prompts
			you send it under its own terms.
		</li>
		<li>
			<strong>Read your vault passwords.</strong> Passwords, 2FA secrets and other vault items are
			encrypted in your browser. The Synus hub stores only the encrypted form and cannot read it.
		</li>
		<li>
			<strong>Solve CAPTCHAs.</strong> The agent is told never to solve or get around a CAPTCHA and
			not to use solver services. When a site asks it to prove it is human, it stops and asks you
			to finish the check.
		</li>
		<li>
			<strong>Trade or move money.</strong> Synus has no trading or payment features. The agent is
			told to ask you first before spending money or using paid services beyond trivial amounts.
		</li>
		<li>
			<strong>Use accounts you haven't connected.</strong> The agent works with the apps you connect
			and the logins you save, nothing else.
		</li>
		<li>
			<strong>Act on risky steps without asking.</strong> With approvals on (the default), risky
			commands and sensitive actions wait for you. A short list of dangerous commands, such as wiping
			a disk, is always blocked.
		</li>
	</ul>

	<h2 id="limits">Limits you should know</h2>
	<p>We would rather you hear these from us than find them out later.</p>
	<ul>
		<li>
			<strong>Chats and files are stored in readable form.</strong> Your chats, agent activity and
			files are kept on the Synus hub without end-to-end encryption, so the people who run the hub
			can read them. Do not paste passwords into chat. Use the vault instead.
		</li>
		<li>
			<strong>Some keys can be unlocked by Synus.</strong> A model key set to "Use on Synus" and the
			sign-in tokens for connected apps are stored encrypted, but the hub can unlock them to run your
			requests. If you want a key only your server can use, lock it to your server.
		</li>
		<li>
			<strong>Encryption depends on trusting the hub.</strong> A hub that was taken over could send
			you altered web code or push a bad update. The web app and releases are not signed yet.
		</li>
		<li>
			<strong>Some rules are guidance, not hard blocks.</strong> Rules you write for the agent, and
			promises like "no CAPTCHAs" and "ask before spending money", are instructions the model reads.
			Models can make mistakes. Approval cards and the blocked-command list are enforced by code.
		</li>
		<li>
			<strong>"Always allow" and "Off" mean what they say.</strong> If you choose them, the agent
			stops asking for those commands. The setting to hide "Always allow" on a server is not
			working yet, so the option is still offered.
		</li>
		<li>
			<strong>Prompt injection.</strong> A web page, email or file can contain text that tries to
			trick the agent. Synus reduces the risk, but no AI agent can fully prevent it. Keep approvals
			on for anything that matters.
		</li>
		<li>
			<strong>You cannot export everything yet.</strong> You can download single files. A full
			export of your chats, projects and settings is not built yet.
		</li>
		<li>
			<strong>Deleting has limits.</strong> Deleting a chat does not delete files attached to it, so
			delete those separately. Deleting your account removes your data from Synus and uninstalls
			the agent from servers that are online, but files the agent created on your servers stay
			there. Backups may keep deleted data until they rotate. See
			<a href="/data-retention">Data retention</a>.
		</li>
		<li>
			<strong>Your server is yours to run.</strong> Synus does not back up your server, and what
			the agent does there runs with the access you gave it.
		</li>
	</ul>

	<h2 id="contact">Questions</h2>
	<p>
		If something here is unclear or looks wrong, write to
		<!-- TODO owner: replace contact -->
		<a href="mailto:legal@synus.example">legal@synus.example</a>. To report a security problem,
		write to
		<!-- TODO owner: replace contact -->
		<a href="mailto:security@synus.example">security@synus.example</a> and do not open a public
		issue.
	</p>
</LegalPage>
