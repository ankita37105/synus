<!-- Review by a lawyer before launch -->
<script lang="ts">
	import LegalPage from '$lib/components/legal/LegalPage.svelte';
</script>

<svelte:head>
	<title>Terms of Service · Synus</title>
	<meta
		name="description"
		content="The rules for using Synus: your account, your own model keys and servers, what agents do on your behalf, availability, liability, ending your use and changes to these terms."
	/>
</svelte:head>

<LegalPage
	title="Terms of Service"
	summary="Synus is free software-as-a-service for running your own AI agent. You bring your own model API keys and, if you like, your own servers, and you pay those providers directly. Your agent acts on your instructions, so you are responsible for what you ask it to do and for checking its work. Synus is early software provided as is. You can delete your account yourself at any time."
>
	<p>
		These terms are the agreement between you and Synus for using the Synus website, web app and
		the Synus software that runs on servers you connect. We have tried to keep them short and in
		plain English. By creating an account or using Synus, you agree to them. If you do not agree,
		please do not use Synus.
	</p>
	<p>
		Our <a href="/privacy">Privacy Policy</a> explains how we handle your data, and our
		<a href="/acceptable-use">Acceptable Use Policy</a> lists what you may not do with Synus. Both
		are part of these terms.
	</p>

	<h2 id="the-service">The service</h2>
	<p>
		Synus is a web platform for running an AI agent (named "maya" by default; you can rename it).
		You chat with the agent in your browser. It can search the web, read pages, create documents
		and work with accounts you choose to connect, such as Gmail, Google Calendar, Google Drive or
		GitHub.
	</p>
	<p>Synus has two parts:</p>
	<table>
		<thead>
			<tr>
				<th>Part</th>
				<th>Who runs it</th>
				<th>What it does</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td><strong>The Synus hub</strong></td>
				<td>Us</td>
				<td>
					The website and service. It holds your account, chats, files and settings, runs cloud
					chats, and coordinates your agents.
				</td>
			</tr>
			<tr>
				<td><strong>Your servers</strong> (optional)</td>
				<td>You</td>
				<td>
					Virtual private servers (VPS) you own or rent and choose to connect. Synus installs an
					agent and a small connector program on them, and the agent does its work there.
				</td>
			</tr>
		</tbody>
	</table>
	<p>
		Synus is currently free to use. You pay your model provider, and your server host if you use
		one, directly at their own rates. We may add, change or remove features, set usage limits, or
		introduce paid plans in the future. We will give you notice before anything you rely on starts
		to cost money, and you can choose not to continue.
	</p>

	<h2 id="your-account">Your account</h2>
	<ul>
		<li>You must be at least 13 years old, or the minimum age in your country if that is higher.</li>
		<li>Give a valid email address and keep it up to date. You can change it in Settings.</li>
		<li>
			Keep your password safe. We recommend turning on two-factor authentication (an authenticator
			app, backup codes or a passkey).
		</li>
		<li>
			You are responsible for what happens under your account, including what your agents do when
			you or someone using your account asks them to.
		</li>
		<li>
			One person per account. Do not share your login, and do not create accounts by automated
			means.
		</li>
		<li>
			If you think someone else has accessed your account, change your password, sign out other
			sessions in Settings, and tell us at
<a href="https://github.com/ankita37105/synus/security/advisories/new">a private security report on GitHub</a>.
		</li>
	</ul>

	<h2 id="keys-and-servers">Your model keys and servers</h2>
	<p>
		Synus does not provide AI models. You bring your own API key from a model provider (for example
		OpenAI, Anthropic, Google, OpenRouter or others), and you can connect your own servers. These
		belong to you, and so does the responsibility for them.
	</p>
	<h3>Model API keys</h3>
	<ul>
		<li>
			You are responsible for the keys you add, for all usage and charges on them, and for
			following your provider's terms. Agents can make many model calls during a long task, so set
			spending limits with your provider if you want a hard cap.
		</li>
		<li>
			A key you choose to "Use on Synus" is stored encrypted on the hub, and the hub can use it to
			make calls for you. A key you lock to your own server is sealed in your browser so that only
			that server can open it.
		</li>
		<li>
			Keep your own copy of keys you lock to a server. If that server is lost or removed, Synus
			cannot recover the key.
		</li>
	</ul>
	<h3>Your servers</h3>
	<ul>
		<li>
			You must own the server or have permission to install software on it. Connecting a server
			gives Synus software administrator-level setup on it.
		</li>
		<li>
			You are responsible for the server: its security, its operating system, what else runs on
			it, the data stored on it, and all costs from your hosting provider, including bandwidth and
			any overage.
		</li>
		<li>
			The Synus software on your servers updates itself when new versions are released (see
			<a href="/what-synus-does">What Synus does</a> and the help pages for current behaviour and
			settings). Updates are checked before they are applied and can roll back if they fail.
		</li>
		<li>
			Removing a server, or deleting your account, uninstalls the agent from servers that are
			online at the time. Files the agent created on your servers stay where they are. Servers that
			are offline need to be cleaned up by you, for example with <code>sudo synus uninstall</code>.
		</li>
	</ul>
	<h3>Connected accounts</h3>
	<p>
		You choose which accounts and services to connect, and you can disconnect them at any time in
		Synus or revoke access with the provider. You must follow the terms of each service you connect.
		Your use of those services is between you and them.
	</p>

	<h2 id="acceptable-use">Acceptable use</h2>
	<p>
		You may not use Synus, or agents run through Synus, for anything illegal, harmful or abusive.
		This includes spam and phishing, attacking or probing systems you do not have permission to
		test, getting around security measures or CAPTCHAs, creating malware, harassment, fraud, and
		infringing other people's rights. The full list is in our
		<a href="/acceptable-use">Acceptable Use Policy</a>.
	</p>
	<p>
		The same rules apply to what you ask your agent to do, and to anything you run on your own
		servers through Synus.
	</p>

	<h2 id="agent-actions">What your agent does, and your responsibility</h2>
	<p>
		Your agent acts on your instructions. It can take real actions: send messages, change files,
		run commands on your servers, sign in to websites with logins you saved, and call paid APIs
		using your keys. Please read this section carefully.
	</p>
	<ul>
		<li>
			<strong>You are responsible for your agent's actions.</strong> Actions your agent takes on
			your behalf are treated as your actions, toward us and toward anyone else.
		</li>
		<li>
			<strong>Approvals are a safeguard, not a guarantee.</strong> By default, Synus asks you to
			approve risky actions, and system changes on your servers need your approval each time. When
			you approve an action, or choose "Always allow", you are accepting it. Rules you write for
			your agent are instructions the model reads; they are not enforced by code, and the model may
			not always follow them.
		</li>
		<li>
			<strong>AI can be wrong.</strong> Agent output can be inaccurate, incomplete, out of date or
			unsuitable for your purpose. Check it before you rely on it, especially for legal, medical,
			financial or safety matters. Synus does not give professional advice.
		</li>
		<li>
			<strong>Untrusted content can mislead agents.</strong> Web pages, emails and files your agent
			reads can contain hidden instructions ("prompt injection"). Synus has protections, but this
			risk cannot be fully removed. Be careful about what you connect and what you let the agent do
			unattended, such as scheduled tasks.
		</li>
		<li>
			<strong>Costs.</strong> You are responsible for any charges your agent runs up with model
			providers, hosts or other services you connect.
		</li>
	</ul>

	<h2 id="your-content">Your content</h2>
	<p>
		You own what you put into Synus and what your agents produce for you. You give us permission to
		store, process and transmit that content only as needed to run Synus for you, keep it secure,
		and fix problems. We do not sell your content, use it for advertising or use it to train AI
		models.
	</p>
	<p>
		You must have the right to use anything you upload or ask the agent to work with. Chats and
		files are stored on the hub in readable form, so do not put information into chats that you are
		not allowed to share with a service provider. The <a href="/privacy">Privacy Policy</a> and
		<a href="/data-retention">Data retention</a> page explain what is stored and for how long.
	</p>
	<p>
		Synus does not offer a full data export yet. You can download individual files. Keep your own
		copies of anything important.
	</p>

	<h2 id="third-party">Third-party services and software</h2>
	<p>
		Synus works with services run by others: model providers, hosting providers, connected apps,
		search engines and community-made agent skills. We do not control them and are not responsible
		for their availability, content or behaviour. Your use of them is governed by their own terms.
	</p>
	<p>
		Parts of Synus are built on open-source software, which is licensed under its own terms.
	</p>

	<h2 id="availability">Availability and no warranty</h2>
	<p>
		Synus is early software. It may have bugs, interruptions, downtime or data loss, and features
		may change or be removed. We do not promise any particular uptime, and we may pause the service
		for maintenance or security reasons.
	</p>
	<p>
		To the fullest extent the law allows, Synus is provided <strong>"as is"</strong> and
		<strong>"as available"</strong>, without warranties of any kind, whether express or implied,
		including warranties of merchantability, fitness for a particular purpose, accuracy and
		non-infringement. We do not warrant that agent output will be correct or that any action an
		agent takes will have the result you intended.
	</p>

	<h2 id="liability">Limits of liability</h2>
	<p>To the fullest extent the law allows:</p>
	<ul>
		<li>
			Synus is not liable for indirect, incidental, special or consequential losses, or for lost
			profits, revenue, data or goodwill.
		</li>
		<li>
			Synus is not liable for charges from your model providers, server hosts or other services, or
			for actions your agent takes on your instructions or with your approval.
		</li>
		<li>
			Synus is not liable for loss or damage to your own servers or the data on them, or to
			accounts you connect.
		</li>
		<li>
			Our total liability to you for all claims relating to Synus is limited to the greater of the
			amount you paid us in the 12 months before the claim and USD 50.
		</li>
	</ul>
	<p>
		Some places do not allow these exclusions or limits, so some of them may not apply to you.
		Nothing in these terms limits liability that cannot be limited by law, or your rights as a
		consumer under the law where you live.
	</p>
	<p>
		You agree to cover our reasonable costs and losses from claims by others caused by your breach
		of these terms or by how you used Synus or your agent, to the extent the law allows.
	</p>

	<h2 id="termination">Ending your use</h2>
	<h3>If you want to leave</h3>
	<p>
		You can stop using Synus at any time. To delete your account, go to
		<strong>Settings → Advanced → Danger zone</strong> and confirm with your password. Deleting
		your account:
	</p>
	<ul>
		<li>signs you out everywhere and stops any work in progress;</li>
		<li>deletes your chats, files, projects, settings, saved keys and connected accounts from the hub;</li>
		<li>uninstalls the agent from your servers that are online at the time.</li>
	</ul>
	<p>
		Files the agent created on your servers stay there. Copies of deleted data may remain in our
		backups, where backups are kept, until those backups are replaced. This cannot be undone.
	</p>
	<h3>If we end or suspend access</h3>
	<p>
		We may suspend or close your account if you break these terms or the Acceptable Use Policy, if
		your use puts other people, their systems or the service at risk, or if the law requires it.
		Where we reasonably can, we will tell you why and give you a chance to fix the problem first.
		We may also stop offering Synus altogether; if we do, we will give reasonable notice so you can
		save your files.
	</p>
	<p>
		Sections that by their nature should continue after your account ends, such as your
		responsibility for agent actions, the warranty disclaimer and the limits of liability, continue
		to apply.
	</p>

	<h2 id="governing-law">Governing law and disputes</h2>
	<!-- TODO owner: choose jurisdiction and venue -->
	<p>
		These terms are governed by the laws of <strong>[jurisdiction to be confirmed]</strong>. Any
		dispute will be handled by the courts of that place, unless the law where you live gives you the
		right to bring a claim in your local courts or under your local law.
	</p>
	<p>
		Before starting a formal dispute, please contact us so we can try to resolve it informally.
	</p>

	<h2 id="changes">Changes to these terms</h2>
	<p>
		We may update these terms as Synus changes. The date at the top shows when they last changed.
		If we make important changes, we will tell you by email or in the app before they take effect.
		If you keep using Synus after that, the new terms apply. If you do not agree, you can delete
		your account.
	</p>

	<h2 id="general">General</h2>
	<ul>
		<li>
			These terms, together with the Privacy Policy and Acceptable Use Policy, are the whole
			agreement between you and us about Synus.
		</li>
		<li>
			If any part of these terms is found unenforceable, the rest still applies.
		</li>
		<li>If we do not enforce a right straight away, we have not given it up.</li>
		<li>
			You may not transfer your account or these terms to someone else. We may transfer them as part
			of a merger, acquisition or sale of the service, and we will tell you if we do.
		</li>
	</ul>

	<h2 id="contact">Contact</h2>
	<!-- TODO operator: insert legal entity name and address -->
	<p>
		Questions about these terms: <a href="https://github.com/ankita37105/synus/issues">the GitHub issues page</a>.
		<br />
		Security issues: <a href="https://github.com/ankita37105/synus/security/advisories/new">a private security report on GitHub</a>. Please
		report vulnerabilities privately and do not open a public issue.
		<br />
		Privacy questions: <a href="https://github.com/ankita37105/synus/issues">the GitHub issues page</a>.
	</p>
</LegalPage>
