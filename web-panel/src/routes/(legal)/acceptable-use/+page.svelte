<!-- Review by a lawyer before launch -->
<script lang="ts">
	import LegalPage from '$lib/components/legal/LegalPage.svelte';
</script>

<svelte:head>
	<title>Acceptable Use Policy · Synus</title>
	<meta
		name="description"
		content="What you may not do with Synus and your agent: spam, attacks, unauthorized access, CAPTCHA bypass, fraud, illegal content, scraping against site rules, automated trading and harassment, and how we enforce these rules."
	/>
</svelte:head>

<LegalPage
	title="Acceptable Use Policy"
	summary="Use Synus and your agent for lawful, honest work. Do not use it to spam, attack or break into systems, get around CAPTCHAs or other bot checks, defraud or harass people, handle illegal content, scrape sites against their rules, or trade and move money automatically. Your agent acts for you, so what it does on your instructions counts as what you do. If you break these rules we may suspend or close your account."
>
	<p>
		This policy explains what you may not do with Synus. It applies to the Synus website and web
		app, to cloud chats run on the Synus hub, and to the Synus agent and connector software running
		on servers you connect. It is part of our <a href="/terms">Terms of Service</a>.
	</p>
	<p>
		Synus gives you an AI agent (named "maya" by default) that can browse the web, use accounts you
		connect and run commands on your own servers. That is a lot of power, so the rules below are
		about what you ask the agent to do as much as what you do yourself.
	</p>

	<h2 id="you-are-responsible">You are responsible for your agent</h2>
	<p>
		Your agent works on your instructions and with your accounts, keys and servers. Anything it
		does because you asked it to, set up a schedule for it, or approved it on an approval card is
		treated as your action under this policy.
	</p>
	<ul>
		<li>
			Check what the agent proposes before you approve it. Approval cards exist so you can say no.
		</li>
		<li>
			Do not give the agent instructions, rules or skills designed to get around the limits in
			this policy.
		</li>
		<li>
			Agents can make mistakes and can be misled by content they read on the web (this is called
			prompt injection). If you notice the agent doing something on this list, stop the run and
			tell us if you think something is wrong with Synus itself.
		</li>
	</ul>

	<h2 id="prohibited-uses">Prohibited uses</h2>
	<p>You may not use Synus, or ask or allow your agent, to do any of the following.</p>
	<table>
		<thead>
			<tr>
				<th>Category</th>
				<th>What is not allowed</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td><strong>Spam</strong></td>
				<td>
					Sending unsolicited bulk messages by email, chat, social media, comments or forms.
					Creating accounts in bulk, posting the same content repeatedly, or inflating likes,
					follows, reviews or votes.
				</td>
			</tr>
			<tr>
				<td><strong>Attacks</strong></td>
				<td>
					Denial-of-service attacks, flooding, port or vulnerability scanning of systems you do not
					own or have written permission to test, spreading malware, or running phishing pages.
				</td>
			</tr>
			<tr>
				<td><strong>Unauthorized access</strong></td>
				<td>
					Logging in to accounts, servers or systems you are not allowed to use, guessing or
					stuffing passwords, using stolen credentials, or getting around access controls. Saved
					logins and connected accounts must be your own, or ones you are clearly authorized to
					use.
				</td>
			</tr>
			<tr>
				<td><strong>CAPTCHA and bot-check bypass</strong></td>
				<td>
					Solving, bypassing or outsourcing CAPTCHAs or other bot-detection, including through
					paid solver services, or disguising automation to avoid a site's checks. The agent is
					instructed to stop and hand a CAPTCHA back to you; do not try to change that.
				</td>
			</tr>
			<tr>
				<td><strong>Fraud and deception</strong></td>
				<td>
					Scams, impersonating a person or organization, fake reviews, forged documents, identity
					theft, payment or refund fraud, or misleading people into thinking they are talking to a
					human when they are not, where that matters.
				</td>
			</tr>
			<tr>
				<td><strong>Illegal content</strong></td>
				<td>
					Creating, storing, sharing or seeking out content that is illegal where you or the
					recipient are, including child sexual abuse material (which we will always report),
					content that infringes someone else's copyright or trade marks, and content that
					promotes terrorism or violent extremism.
				</td>
			</tr>
			<tr>
				<td><strong>Scraping against site rules</strong></td>
				<td>
					Collecting data from websites or services in a way their terms, robots rules or rate
					limits forbid, harvesting personal data (such as email addresses or profiles) to build
					lists, or reselling scraped content you have no right to.
				</td>
			</tr>
			<tr>
				<td><strong>Automated trading and money movement</strong></td>
				<td>
					Using the agent to buy, sell or swap stocks, cryptocurrency or other financial
					products, place bets, or send or move money without you reviewing and approving each
					transaction yourself. Synus is not a trading or payments product and has no features for
					this.
				</td>
			</tr>
			<tr>
				<td><strong>Harassment and harm</strong></td>
				<td>
					Threatening, stalking, bullying or doxxing anyone, sharing someone's private
					information or intimate images without consent, or encouraging violence or self-harm.
				</td>
			</tr>
			<tr>
				<td><strong>Privacy violations</strong></td>
				<td>
					Tracking or profiling people without a lawful basis, or processing other people's
					personal data in ways the law does not allow.
				</td>
			</tr>
		</tbody>
	</table>

	<h2 id="the-platform-itself">Using the Synus platform</h2>
	<p>You also may not misuse Synus itself. In particular, do not:</p>
	<ul>
		<li>
			Try to access other users' accounts, chats, files or servers, or probe the hub for
			weaknesses outside responsible disclosure (see <a href="#reporting">Reporting</a>).
		</li>
		<li>
			Overload the hub, get around rate limits, or create many accounts to avoid limits or a
			suspension.
		</li>
		<li>
			Use the hub's model proxy, file storage or search tools for purposes unrelated to your own
			agent, such as reselling access.
		</li>
		<li>
			Connect servers you do not own or have permission to manage. Synus installs software and
			runs commands on every server you connect.
		</li>
		<li>
			Break the terms of the model providers, connected services (such as Google or GitHub) or
			messaging platforms (such as Telegram, Discord or Slack) you use through Synus. Your use of
			those services is also governed by their own rules.
		</li>
	</ul>

	<h2 id="security-research">Security testing</h2>
	<p>
		Security work is allowed on systems you own or have written permission to test. Keep it to
		those systems, keep it proportionate, and do not use it as cover for anything listed above. If
		you want to test Synus itself, contact us first and follow the guidance under
		<a href="#reporting">Reporting</a>.
	</p>

	<h2 id="enforcement">Enforcement</h2>
	<p>
		We do not read your chats as a matter of routine. We may look into an account when we receive a
		report, when we see signs of abuse such as unusual load on the hub, or when the law requires it.
	</p>
	<p>Depending on how serious the problem is, we may:</p>
	<table>
		<thead>
			<tr>
				<th>Action</th>
				<th>What it means</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td><strong>Warn you</strong></td>
				<td>Ask you to stop or change how you use Synus.</td>
			</tr>
			<tr>
				<td><strong>Remove content or access</strong></td>
				<td>Delete specific content, or disconnect a connector or server.</td>
			</tr>
			<tr>
				<td><strong>Suspend your account</strong></td>
				<td>
					You cannot sign in, your existing sessions are signed out, and your servers stop
					receiving new work from the hub. Schedules that run entirely on your own server may keep
					running there until you stop them.
				</td>
			</tr>
			<tr>
				<td><strong>Close your account</strong></td>
				<td>End your use of Synus permanently, as described in the Terms of Service.</td>
			</tr>
			<tr>
				<td><strong>Report</strong></td>
				<td>
					Pass information to the police or other authorities where the law requires it or where
					someone is at risk of harm.
				</td>
			</tr>
		</tbody>
	</table>
	<p>
		Where it is safe and lawful, we will tell you what we did and why, and give you a chance to
		respond. For serious abuse, or where telling you first would cause harm, we may act straight
		away. If you think we got it wrong, email us and we will review the decision.
	</p>

	<h2 id="reporting">Reporting abuse and vulnerabilities</h2>
	<!-- TODO owner: replace contact -->
	<p>
		To report abuse of Synus, such as spam or an attack coming from a Synus agent, email
		<a href="mailto:legal@synus.example">legal@synus.example</a>. Include what happened, when, and
		any addresses or links that help us find it.
	</p>
	<!-- TODO owner: replace contact -->
	<p>
		To report a security vulnerability in Synus, email
		<a href="mailto:security@synus.example">security@synus.example</a>. Please report it privately
		and do not open a public issue until we have had a chance to fix it.
	</p>

	<h2 id="changes">Changes to this policy</h2>
	<p>
		We may update this policy as Synus changes or new kinds of misuse appear. We will change the
		"Last updated" date at the top, and tell you in the app or by email about important changes.
	</p>
</LegalPage>
