<script lang="ts">
	// Admin area. Only rendered for admins (the route guard also redirects everyone else);
	// the hub independently answers 403 to non-admins. Metadata and counts only: nothing here
	// can reach secrets, chats or tokens.
	import { app } from '$lib/state/app.svelte';
	import PageHeader from '$lib/components/PageHeader.svelte';
	import AdminStats from '$lib/components/admin/AdminStats.svelte';
	import AdminUsers from '$lib/components/admin/AdminUsers.svelte';
	import AdminAnnouncements from '$lib/components/admin/AdminAnnouncements.svelte';
	import AdminReleases from '$lib/components/admin/AdminReleases.svelte';
	import AdminFleet from '$lib/components/admin/AdminFleet.svelte';
</script>

<svelte:head><title>Admin · Synus</title></svelte:head>

{#if app.isAdmin}
	<div class="mx-auto w-full max-w-4xl px-5 py-10 sm:px-8">
		<PageHeader title="Admin" subtitle="Account metadata and counts. No secrets, chats or tokens are visible here." />

		<section aria-labelledby="admin-overview">
			<h2 id="admin-overview" class="mb-4 text-label">Overview</h2>
			<AdminStats />
		</section>

		<section class="mt-12" aria-labelledby="admin-users">
			<h2 id="admin-users" class="mb-4 text-label">Users</h2>
			<AdminUsers />
		</section>

		<section class="mt-12" aria-labelledby="admin-announcements">
			<h2 id="admin-announcements" class="mb-4 text-label">Announcements</h2>
			<AdminAnnouncements />
		</section>

		<section class="mt-12" aria-labelledby="admin-releases">
			<h2 id="admin-releases" class="mb-4 text-label">Releases</h2>
			<AdminReleases />
		</section>

		<section class="mt-12" aria-labelledby="admin-fleet">
			<h2 id="admin-fleet" class="mb-4 text-label">Fleet updates</h2>
			<AdminFleet />
		</section>
	</div>
{/if}
