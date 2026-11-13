<script lang="ts">
	import DeleteAccount from '../../DeleteAccount.svelte';
</script>

<section aria-labelledby="adv-export">
	<h3 id="adv-export" class="mb-3 text-label">Export your data</h3>
	<p class="rounded-lg border border-dashed border-border px-4 py-5 text-sm text-muted">
		Download your chats, projects and settings — coming next
	</p>
</section>

<section class="mt-12 border-t border-border pt-8" aria-labelledby="danger-h" data-testid="danger-zone">
	<h3 id="danger-h" class="mb-3 text-label text-danger">Danger zone</h3>
	<DeleteAccount />
</section>
