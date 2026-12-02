<script lang="ts">
	// "What you get / what you do not get" summary shown before adding a template: used by the install review and
	// the public template page. Static copy: the hub never puts these in a template.
	import Icon from '$lib/components/Icon.svelte';

	interface Props {
		memories?: number;
		connectors?: number;
		class?: string;
	}
	let { memories = 0, connectors = 0, class: cls = '' }: Props = $props();

	const included = $derived([
		'Instructions',
		memories ? `${memories} ${memories === 1 ? 'memory' : 'memories'}` : 'No starting memories',
		connectors ? `${connectors} ${connectors === 1 ? 'connector' : 'connectors'} to connect yourself` : 'No connectors',
		'Routines, turned off'
	]);
	const excluded = ['Passwords, keys and tokens', 'Chat history', 'Personal memories', 'Custom code and files'];
</script>

<div class="grid gap-3 sm:grid-cols-2 {cls}" data-testid="template-included">
	<section class="rounded-card bg-raised p-3" aria-label="Included">
		<h4 class="meta mb-1.5">Included</h4>
		<ul class="flex flex-col gap-1">
			{#each included as s (s)}
				<li class="flex items-start gap-2 text-sm text-fg-2"><Icon name="check" size={14} class="mt-0.5 shrink-0 text-done" />{s}</li>
			{/each}
		</ul>
	</section>
	<section class="rounded-card bg-raised p-3" aria-label="Not included" data-testid="template-not-included">
		<h4 class="meta mb-1.5">Not included</h4>
		<ul class="flex flex-col gap-1">
			{#each excluded as s (s)}
				<li class="flex items-start gap-2 text-sm text-fg-2"><Icon name="x" size={14} class="mt-0.5 shrink-0 text-subtle" />{s}</li>
			{/each}
		</ul>
	</section>
</div>
