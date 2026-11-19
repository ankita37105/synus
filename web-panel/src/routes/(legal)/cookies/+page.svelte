<!-- Review by a lawyer before launch -->
<script lang="ts">
	import LegalPage from '$lib/components/legal/LegalPage.svelte';
</script>

<svelte:head>
	<title>Cookies &amp; local storage · Synus</title>
	<meta
		name="description"
		content="The cookies and browser storage Synus uses, what each one is for, and how to clear them. Synus uses no advertising or analytics trackers."
	/>
</svelte:head>

<LegalPage
	title="Cookies & local storage"
	summary="Synus uses two cookies, both needed to make the app work: one keeps you signed in, and one protects the step where you connect an account such as Google or GitHub. The app also keeps a few settings and a cache of your chat activity in your browser. There are no advertising, analytics or tracking cookies, and no third-party scripts."
>
	<p>
		This page lists everything the Synus web app stores in your browser: cookies, local storage,
		session storage and IndexedDB. For how we handle data on our servers, see the
		<a href="/privacy">Privacy Policy</a> and <a href="/data-retention">Data retention</a>.
	</p>

	<h2 id="no-trackers">No trackers</h2>
	<p>
		Synus does not use advertising cookies, analytics tools, session recording, social media pixels
		or any other tracking technology. The web app does not load scripts, fonts or images from other
		companies' servers, so no third party learns that you visited.
	</p>
	<p>
		Because every item below is strictly necessary for a feature you use, or remembers a choice you
		made, we do not show a cookie banner asking for consent.
	</p>

	<h2 id="cookies">Cookies</h2>
	<p>Synus sets only these two cookies. Both come from Synus itself (they are first-party).</p>
	<table>
		<thead>
			<tr>
				<th>Name</th>
				<th>What it is for</th>
				<th>How long it lasts</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td><code>synus_session</code></td>
				<td>
					Keeps you signed in. It holds a signed session identifier, not your password. It is
					marked HttpOnly, so scripts on the page cannot read it. It is marked SameSite=Strict, so
					your browser does not send it when another website links to or embeds Synus. It is also
					sent only over HTTPS.
				</td>
				<td>
					30 days, or until you sign out. You can also end a session from your list of signed-in
					devices in Settings.
				</td>
			</tr>
			<tr>
				<td><code>__Host-synus_oauth</code></td>
				<td>
					Used only while you connect an account such as Google or GitHub as a connector. It holds
					a random one-time value that ties the provider's reply back to your browser. This stops
					someone else's connection attempt from being slipped into your account. It is HttpOnly
					and SameSite=Lax. On a test setup without HTTPS it is called <code>synus_oauth</code>.
				</td>
				<td>10 minutes</td>
			</tr>
		</tbody>
	</table>
	<p>
		Signing in to Synus itself uses your email and password. The Google and GitHub connections above
		are for connectors only. They are not a way to sign in.
	</p>

	<h2 id="local-storage">Local storage</h2>
	<p>
		Local storage keeps small settings in your browser between visits. These settings stay in
		your browser; Synus does not upload them. None of them contain a password, key or token.
	</p>
	<table>
		<thead>
			<tr>
				<th>Key</th>
				<th>What it is for</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td><code>synus.theme</code></td>
				<td>Whether you picked the dark or the light theme.</td>
			</tr>
			<tr>
				<td><code>synus.prefs</code></td>
				<td>
					Your last choices in the message box: which server, model key, model and mode to use,
					and whether you closed the setup checklist. It stores ids, not the keys themselves.
				</td>
			</tr>
			<tr>
				<td><code>synus.sidebar.folds</code></td>
				<td>Which sidebar sections you collapsed or expanded.</td>
			</tr>
			<tr>
				<td><code>synus.recentModels</code></td>
				<td>The models you picked recently, so they appear first in the model list.</td>
			</tr>
			<tr>
				<td><code>synus.announcements.dismissed</code></td>
				<td>Which announcements you closed, so they are not shown again.</td>
			</tr>
			<tr>
				<td><code>synus.pins.v1</code></td>
				<td>
					The public keys of your connected servers, as your browser first saw them. Before
					encrypting a key for one of your servers, your browser checks that server's key against
					this record. This helps you notice if a server's key changes unexpectedly.
				</td>
			</tr>
			<tr>
				<td><code>synus.vaultpins.v1</code></td>
				<td>
					The same kind of check for your Private Vault. It records the public keys your browser
					has already trusted.
				</td>
			</tr>
			<tr>
				<td><code>synus.vault.idle_s</code></td>
				<td>How long your Private Vault stays unlocked while you are inactive.</td>
			</tr>
		</tbody>
	</table>

	<h2 id="session-storage">Session storage</h2>
	<p>Session storage is cleared when you close the browser tab.</p>
	<table>
		<thead>
			<tr>
				<th>Key</th>
				<th>What it is for</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td><code>synus.connecting</code></td>
				<td>
					Remembers which server you are setting up, so that a page reload during setup brings you
					back to the right progress screen.
				</td>
			</tr>
		</tbody>
	</table>

	<h2 id="indexeddb">IndexedDB</h2>
	<p>
		IndexedDB is a larger store inside your browser. Synus uses two databases.
	</p>
	<table>
		<thead>
			<tr>
				<th>Database</th>
				<th>What it is for</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td><code>synus-sync-&lt;your user id&gt;</code></td>
				<td>
					A local copy of your recent chat and agent activity. It lets chats open quickly and
					catch up after you lose your connection. Each account on the same browser gets its own
					database, and only the newest 4,000 events are kept. It never contains passwords, keys or
					tokens. It does contain your chat content, so anyone who can use your browser profile may
					be able to read it.
				</td>
			</tr>
			<tr>
				<td><code>pv-device</code></td>
				<td>
					The device keys for your Private Vault. They let this browser unlock your vault. The
					browser creates these keys as non-extractable, which means page scripts can use them but
					cannot read or copy the raw key. Your vault key is stored here only in encrypted (wrapped)
					form.
				</td>
			</tr>
		</tbody>
	</table>

	<h2 id="signing-out">What signing out does</h2>
	<p>
		Signing out ends your session and removes the <code>synus_session</code> cookie. It does
		<strong>not</strong> currently delete the local copy of your chat activity in IndexedDB, or your
		settings in local storage. On a shared or public computer, clear your site data after signing
		out as described below.
	</p>
	<p>
		Deleting your Synus account removes your data from our servers. It cannot reach into your
		browser, so items stored there stay until you clear them.
	</p>

	<h2 id="how-to-clear">How to clear this data</h2>
	<p>
		You can remove everything listed on this page by clearing the site data for Synus in your
		browser.
	</p>
	<ul>
		<li>
			<strong>Chrome, Edge and other Chromium browsers:</strong> click the icon to the left of the
			address bar, open <em>Site settings</em>, then choose <em>Delete data</em> (or
			<em>Clear data</em>).
		</li>
		<li>
			<strong>Firefox:</strong> click the padlock in the address bar and choose
			<em>Clear cookies and site data</em>.
		</li>
		<li>
			<strong>Safari:</strong> open <em>Settings</em>, then <em>Privacy</em>, then
			<em>Manage Website Data</em>. Search for the Synus address and remove it.
		</li>
	</ul>
	<p>Clearing site data has these effects:</p>
	<ul>
		<li>You are signed out.</li>
		<li>Your theme and other preferences go back to their defaults.</li>
		<li>Your chat cache is downloaded again the next time you sign in.</li>
		<li>
			This browser forgets its Private Vault device keys. To unlock your vault on this browser
			again, you need your vault passphrase, a passkey or your recovery code.
		</li>
	</ul>
	<p>
		If you block cookies for Synus entirely, you cannot sign in. Blocking local storage or IndexedDB
		may stop parts of the app from working, such as the Private Vault.
	</p>

	<h2 id="changes">Changes to this page</h2>
	<p>
		If we start storing something new in your browser, we will add it to this page and update the
		date at the top. We will not add advertising or analytics trackers without first updating this
		page and the <a href="/privacy">Privacy Policy</a>.
	</p>

	<h2 id="contact">Contact</h2>
	<!-- TODO owner: replace contact -->
	<p>
		Questions about cookies or browser storage: <a href="mailto:privacy@synus.example"
			>privacy@synus.example</a
		>.
	</p>
</LegalPage>
