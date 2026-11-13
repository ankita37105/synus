<script lang="ts">
	// "Default model": what the chat box starts with (Auto, a load-balancing group, or one model).
	// It is the same remembered choice the model picker in the chat box changes.
	import { app } from '$lib/state/app.svelte';
	import { prefs } from '$lib/state/prefs.svelte';
	import { AUTO_MODEL } from '$lib/state/runtarget';
	import Select from '../Select.svelte';

	const hasHub = $derived(app.models.some((m) => m.storage === 'hub'));
	const pools = $derived(app.models.filter((m) => m.pool));
	const real = $derived(app.models.filter((m) => !m.pool && !m.auto && m.model !== AUTO_MODEL));

	const options = $derived([
		...(hasHub ? [{ value: AUTO_MODEL, label: 'Auto (best for each task)' }] : []),
		...pools.map((p) => ({ value: `::${p.model}`, label: `Group: ${p.model}` })),
		...real.map((m) => ({ value: `${m.secret_id}::${m.model}`, label: `${m.model} · ${m.label}` }))
	]);
	const current = $derived.by(() => {
		if (!prefs.model || prefs.model === AUTO_MODEL) return hasHub ? AUTO_MODEL : (options[0]?.value ?? '');
		const v = `${prefs.secretId}::${prefs.model}`;
		return options.some((o) => o.value === v) ? v : hasHub ? AUTO_MODEL : (options[0]?.value ?? '');
	});

	function change(v: string) {
		if (v === AUTO_MODEL) {
			prefs.secretId = '';
			prefs.model = AUTO_MODEL;
		} else {
			const i = v.indexOf('::');
			prefs.secretId = v.slice(0, i);
			prefs.model = v.slice(i + 2);
		}
		prefs.save();
	}
</script>

{#if options.length}
	<Select label="Model for new chats" value={current} {options} onchange={change} hint="What a new chat starts with. You can still change it in the chat box." />
{:else}
	<p class="rounded-lg border border-dashed border-border px-4 py-5 text-sm text-muted">Add a provider key to choose a default model.</p>
{/if}
