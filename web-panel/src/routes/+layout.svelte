<script lang="ts">
	import '../app.css';

	// Svelte 5 runes: nested routes render through `children`.
	let { children } = $props();
</script>

<!--
	App shell: a Telegram-style two-pane layout.
	- <aside class="sidebar">  holds the brand header and the thread-list region.
	  The thread list itself is provided by the dashboard routes (another role);
	  this scaffold exposes the slot container and styling only.
	- <main> is the active conversation / page area.
	On narrow viewports the panes stack and the sidebar collapses to full width.
-->
<div class="shell">
	<aside class="sidebar" aria-label="Threads">
		<header class="sidebar__head">
			<a class="brand" href="/dashboard/chat">
				<span class="brand__dot" aria-hidden="true"></span>
				<span class="brand__name">Nexus</span>
			</a>
		</header>
		<nav class="sidebar__list" aria-label="Thread list">
			<!-- Thread-list slot: populated by /dashboard routes. -->
		</nav>
	</aside>

	<main class="main">
		{@render children()}
	</main>
</div>

<style>
	.shell {
		display: grid;
		grid-template-columns: minmax(260px, 320px) 1fr;
		height: 100%;
		min-height: 0;
		background: var(--bg);
	}

	.sidebar {
		display: flex;
		flex-direction: column;
		min-height: 0;
		background: var(--bg-elev);
		border-right: 1px solid var(--border);
	}

	.sidebar__head {
		display: flex;
		align-items: center;
		height: 56px;
		padding: 0 var(--sp-4);
		border-bottom: 1px solid var(--border);
		flex: 0 0 auto;
	}

	.brand {
		display: inline-flex;
		align-items: center;
		gap: var(--sp-2);
		color: var(--text);
		font-size: var(--fs-lg);
		font-weight: 600;
	}
	.brand:hover {
		color: var(--text);
	}
	.brand__dot {
		width: 10px;
		height: 10px;
		border-radius: var(--r-full);
		background: var(--accent);
		box-shadow: 0 0 0 4px color-mix(in srgb, var(--accent) 22%, transparent);
	}

	.sidebar__list {
		flex: 1 1 auto;
		min-height: 0;
		overflow-y: auto;
		padding: var(--sp-2);
	}

	.main {
		display: flex;
		flex-direction: column;
		min-width: 0;
		min-height: 0;
		background: var(--bg);
	}

	@media (max-width: 720px) {
		.shell {
			grid-template-columns: 1fr;
		}
		.sidebar {
			display: none;
		}
	}
</style>
