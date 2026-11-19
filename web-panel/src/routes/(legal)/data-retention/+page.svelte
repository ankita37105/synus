<!-- Review by a lawyer before launch -->
<script lang="ts">
	import LegalPage from '$lib/components/legal/LegalPage.svelte';
</script>

<svelte:head>
	<title>Data Retention · Synus</title>
	<meta
		name="description"
		content="How long Synus keeps each kind of data, where it is stored, and how you delete it: chats, account details, model keys, connector tokens, vault items, files, logs and backups."
	/>
</svelte:head>

<LegalPage
	title="Data Retention"
	summary="Synus keeps your chats, files and projects until you delete them. Nothing you create expires on its own. You can delete single items at any time, or delete your whole account yourself in Settings → Advanced → Danger zone. A few short-lived records, such as sign-in sessions and one-time codes, expire automatically. Deleted data can stay in our backups until those backups roll over."
>
	<p>
		This page explains how long Synus keeps each kind of data, where it is kept, and how you can
		delete it. It adds detail to our <a href="/privacy">Privacy Policy</a>. Where deleting something
		takes a manual step, or where Synus cannot delete it for you, we say so.
	</p>

	<h2 id="where-data-lives">Where your data lives</h2>
	<p>Your data can be in three places:</p>
	<ul>
		<li>
			<strong>The Synus hub</strong>: the service we run. It stores your account, chats, files,
			projects and settings in our database.
		</li>
		<li>
			<strong>Your servers</strong>: the VPS machines you connect. The Synus agent runs there and
			keeps its own working files, configuration and any keys you locked to that server.
		</li>
		<li>
			<strong>Your browser</strong>: a local cache of recent chat activity, your display
			preferences and your Private Vault device keys. See our <a href="/cookies">Cookie Policy</a>
			for the full list.
		</li>
	</ul>

	<h2 id="retention-table">Retention at a glance</h2>
	<p>
		"Until you delete it" means we keep the data for as long as your account exists, unless you
		remove it sooner. Nothing in this table is deleted on a timer unless the table says so.
	</p>
	<table>
		<thead>
			<tr>
				<th>Data</th>
				<th>Where it is stored</th>
				<th>How long we keep it</th>
				<th>How to delete it</th>
			</tr>
		</thead>
		<tbody>
			<tr>
				<td><strong>Account details</strong> (email, name, password hash)</td>
				<td>Hub database</td>
				<td>Until you delete your account</td>
				<td>
					Settings → Advanced → Danger zone → Delete account. You can change your email and
					password at any time in Settings.
				</td>
			</tr>
			<tr>
				<td><strong>Two-factor sign-in</strong> (authenticator secret, backup codes, passkeys)</td>
				<td>Hub database. The authenticator secret is stored encrypted.</td>
				<td>Until you remove them or delete your account</td>
				<td>Settings → Security</td>
			</tr>
			<tr>
				<td><strong>Sign-in sessions</strong> (device description, sign-in time, last seen)</td>
				<td>Hub database. We do not store your IP address with a session.</td>
				<td>30 days, then the session expires and is cleared</td>
				<td>Sign out, or end any session from Settings → Security</td>
			</tr>
			<tr>
				<td><strong>Chats</strong> (messages, agent activity, the agent's memory and search index)</td>
				<td>Hub database, in readable (not end-to-end encrypted) form</td>
				<td>Until you delete the chat or your account</td>
				<td>
					Delete the chat. This removes its messages, activity and memory from the hub. See
					<a href="#chat-delete">what chat deletion does not cover</a>.
				</td>
			</tr>
			<tr>
				<td><strong>Projects, rules, tasks, schedules and settings</strong></td>
				<td>Hub database</td>
				<td>Until you delete them or your account</td>
				<td>Delete each item where it appears in the app, or delete your account</td>
			</tr>
			<tr>
				<td><strong>Files in Synus</strong> (files you upload, and files the agent saves to Synus)</td>
				<td>Hub database or hub storage, up to 500 MiB per account</td>
				<td>Until you delete the file or your account</td>
				<td>
					Delete the file in the app. Deleting a chat does <strong>not</strong> delete the files
					attached to it.
				</td>
			</tr>
			<tr>
				<td><strong>Model keys you use on Synus</strong></td>
				<td>Hub database, encrypted. The hub can decrypt them to make model calls for you.</td>
				<td>Until you remove the key or delete your account</td>
				<td>Settings → Models</td>
			</tr>
			<tr>
				<td><strong>Model keys and bot tokens locked to your server</strong></td>
				<td>
					On your server only. They are encrypted in your browser, passed through the hub, and the
					hub deletes its copy once your server confirms it received them.
				</td>
				<td>Until you remove the key, remove the server, or delete your account</td>
				<td>
					Remove the key in Settings. If the server is offline, the removal is queued and applied
					when it reconnects.
				</td>
			</tr>
			<tr>
				<td><strong>Connector tokens</strong> (Google, GitHub and other connected accounts)</td>
				<td>Hub database, encrypted. The hub can decrypt them to act for you.</td>
				<td>Until you disconnect the connector or delete your account</td>
				<td>
					Settings → Connectors → disconnect. Synus deletes the tokens and asks the provider to
					revoke them; if that request fails, revoke Synus's access in your Google or GitHub
					account settings.
				</td>
			</tr>
			<tr>
				<td><strong>Connector activity records</strong></td>
				<td>Hub database. Records which connector and tool was used, for which task, and when. They do not contain message contents.</td>
				<td>
					The detailed use log is kept for 90 days, then deleted automatically. The basic activity
					record is kept until you delete your account.
				</td>
				<td>Delete your account</td>
			</tr>
			<tr>
				<td><strong>Private Vault items</strong> (saved logins, notes, 2FA secrets)</td>
				<td>
					Hub database, encrypted in your browser. We cannot read them. Logins you allow a server to
					use are also stored on that server.
				</td>
				<td>
					Until you delete them. A deleted item leaves a small marker, with no contents, for 30 days
					so your other devices can sync the deletion.
				</td>
				<td>
					Settings → Vault, or in the vault itself. Deleting a saved login also removes it from your
					servers.
				</td>
			</tr>
			<tr>
				<td><strong>Server records</strong> (address, host fingerprint, agent version, usage figures, install log)</td>
				<td>Hub database. Install logs are stored with credentials removed.</td>
				<td>Until you remove the server or delete your account</td>
				<td>Settings → Servers → remove the server</td>
			</tr>
			<tr>
				<td><strong>Files and data the agent creates on your server</strong></td>
				<td>Your server</td>
				<td>As long as you keep them. Synus does not delete them.</td>
				<td>
					You delete them yourself on the server. Removing the server or deleting your account
					uninstalls the agent but leaves these files in place.
				</td>
			</tr>
			<tr>
				<td><strong>Server setup login</strong> (the SSH password or key you give us to connect a server)</td>
				<td>Hub memory only, never written to disk</td>
				<td>At most 10 minutes, then discarded</td>
				<td>Automatic</td>
			</tr>
			<tr>
				<td><strong>One-time codes and connection links</strong></td>
				<td>Hub database</td>
				<td>
					Email sign-in codes and pending connector sign-ins: 10 minutes. Server join links: 30
					minutes.
				</td>
				<td>Automatic</td>
			</tr>
			<tr>
				<td><strong>Browser cache</strong> (recent chat activity, preferences)</td>
				<td>Your browser</td>
				<td>
					The activity cache keeps the newest 4,000 events. Signing out does not clear it.
				</td>
				<td>Clear site data for Synus in your browser settings</td>
			</tr>
			<tr>
				<td><strong>Service logs</strong></td>
				<td>Our hosting environment</td>
				<td>See <a href="#logs">Logs</a></td>
				<td>Not self-serve. Contact us.</td>
			</tr>
			<tr>
				<td><strong>Backups</strong></td>
				<td>Our backup storage</td>
				<td>See <a href="#backups">Backups</a></td>
				<td>Not self-serve. Removed when the backup rolls over.</td>
			</tr>
		</tbody>
	</table>

	<h2 id="chat-delete">Deleting a chat</h2>
	<p>
		When you delete a chat, the hub removes its messages, the agent activity recorded for it, and
		the memory and search entries built from it. Two things are not removed:
	</p>
	<ul>
		<li>
			<strong>Attached files.</strong> Files you uploaded to the chat, or files the agent saved to
			Synus during it, stay in your files until you delete them separately.
		</li>
		<li>
			<strong>Copies on your server.</strong> If the chat ran on one of your servers, the agent
			there may keep its own working history and any files it created. Deleting the chat in Synus
			does not remove those.
		</li>
	</ul>

	<h2 id="account-delete">Deleting your account</h2>
	<p>
		You can delete your account yourself in <strong>Settings → Advanced → Danger zone</strong>. You
		will be asked for your password. When you confirm, Synus:
	</p>
	<ul>
		<li>signs you out everywhere and stops any runs in progress;</li>
		<li>deletes all your files stored in Synus;</li>
		<li>
			deletes your account and everything linked to it from the hub database: chats, projects,
			settings, encrypted keys and tokens, vault items, server records and activity records;
		</li>
		<li>
			sends an uninstall command to every one of your servers that is online. The server stops the
			agent, removes the Synus software and its connection details, and runs the uninstaller.
		</li>
	</ul>
	<p>Please note:</p>
	<ul>
		<li>
			<strong>Files the agent created on your servers stay where they are.</strong> They are on your
			machine, and you delete them yourself.
		</li>
		<li>
			<strong>Servers that are offline</strong> when you delete your account do not receive the
			uninstall command. To remove Synus from them, bring each server online and remove it in
			Settings → Servers before you delete your account, or uninstall the software on the server
			yourself with <code>sudo synus uninstall</code>.
		</li>
		<li>
			<strong>Connected accounts</strong> such as Google or GitHub may still list Synus as an
			authorised app, because deleting your account removes the tokens from the hub without asking
			the provider to revoke them. Disconnect each account first, or revoke that access in those
			accounts' own settings.
		</li>
		<li>
			<strong>Your browser</strong> may still hold a local cache of recent activity. Clear site data
			for Synus in your browser to remove it.
		</li>
		<li>Account deletion cannot be undone. We cannot restore a deleted account.</li>
	</ul>
	<p>
		Synus does not yet offer a self-serve export of all your data. You can download individual
		files before you delete your account. If you need a copy of other data, contact us before
		deleting.
	</p>

	<h2 id="automatic-expiry">What expires automatically</h2>
	<p>Only these records are deleted on a timer:</p>
	<ul>
		<li>Sign-in sessions: 30 days.</li>
		<li>Email sign-in codes: 10 minutes.</li>
		<li>Pending connector sign-ins: 10 minutes.</li>
		<li>Server join links: 30 minutes.</li>
		<li>Server setup login held in memory: at most 10 minutes.</li>
		<li>Detailed connector use log: 90 days.</li>
		<li>Markers left by deleted vault items: 30 days.</li>
		<li>Temporary vault pairing requests: 1 hour.</li>
	</ul>
	<p>
		Chats, messages, agent activity, files, projects and agent memory never expire on their own.
		If you want them gone, delete them, or delete your account.
	</p>

	<h2 id="logs">Logs</h2>
	<p>
		The hub writes operational logs, for example to record that a server connected or that an
		account was deleted. These logs are handled by our hosting environment. Synus itself does not
		currently set a fixed retention period for them.
		<!-- TODO owner: state the actual log retention configured in the hosting environment -->
		We do not use these logs for advertising or profiling, and we do not sell them.
	</p>
	<p>
		On your own server, the installer writes a setup log to
		<code>/var/log/synus-install.log</code>, readable only by the root account. Synus does not
		rotate or delete this file. You can remove it yourself.
	</p>

	<h2 id="backups">Backups</h2>
	<p>
		Where backups of the hub database are enabled, they are used to recover from failures. They
		are kept on a rolling basis, and older copies are replaced as new ones are made.
		<!-- TODO owner: state the actual backup schedule and retention period (e.g. daily, kept 7 days) -->
	</p>
	<p>
		Data you delete, including a deleted account, can remain in existing backups until those
		backups roll over. We do not restore deleted data from backups except to recover the service
		after a failure. Backups are not used for any other purpose.
	</p>

	<h2 id="your-choices">Your choices</h2>
	<ul>
		<li>Delete single chats, files, projects, keys, connectors, vault items and servers at any time.</li>
		<li>Delete your whole account yourself, without contacting us.</li>
		<li>Change your email address or password in Settings.</li>
		<li>
			See and end your active sign-in sessions, and review connector activity, in Settings.
		</li>
	</ul>
	<p>
		For anything you cannot do yourself, such as a request about logs or backups, contact us and we
		will respond as required by applicable law.
	</p>

	<h2 id="contact">Contact</h2>
	<p>
		Questions about how long we keep your data can go to
		<!-- TODO owner: replace contact -->
		<a href="mailto:privacy@synus.example">privacy@synus.example</a>.
	</p>
</LegalPage>
