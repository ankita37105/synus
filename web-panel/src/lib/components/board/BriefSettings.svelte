<script lang="ts">
	// Daily brief settings: an on/off switch, the local time and the time zone. Saves on change.
	import { onMount } from 'svelte';
	import { getBriefSettings, saveBriefSettings, type BriefSettings } from '$lib/api/board';
	import { errMessage } from '$lib/api/client';
	import Switch from '$lib/components/Switch.svelte';

	let s = $state<BriefSettings | null>(null);
	let error = $state('');
	let saved = $state(false);
	let busy = $state(false);

	const browserTz = () => {
		try {
			return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
		} catch {
			return 'UTC';
		}
	};

	onMount(async () => {
		try {
			const got = await getBriefSettings();
			s = { ...got, tz: got.tz || browserTz() };
		} catch (e) {
			error = errMessage(e);
		}
	});

	async function save(next: BriefSettings) {
		if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(next.time)) {
			error = 'Pick a time like 08:00.';
			return;
		}
		busy = true;
		error = '';
		saved = false;
		try {
			s = await saveBriefSettings(next);
			saved = true;
		} catch (e) {
			error = errMessage(e);
		} finally {
			busy = false;
		}
	}
</script>

<div class="flex flex-wrap items-center gap-x-4 gap-y-2" data-testid="brief-settings">
	{#if s}
		<div class="flex items-center gap-2.5">
			<Switch checked={s.enabled} label="Send a daily brief" disabled={busy} onchange={(v) => s && save({ ...s, enabled: v })} />
			<span class="text-sm text-fg">Daily brief</span>
		</div>
		<label class="flex items-center gap-2 text-sm text-muted">
			Time
			<input
				type="time"
				class="h-8 rounded-ctl border border-input-border bg-bg px-2 text-sm text-fg disabled:opacity-50"
				value={s.time}
				disabled={!s.enabled || busy}
				data-testid="brief-time"
				onchange={(e) => s && save({ ...s, time: e.currentTarget.value })}
			/>
		</label>
		<label class="flex items-center gap-2 text-sm text-muted">
			Time zone
			<input
				class="h-8 w-44 rounded-ctl border border-input-border bg-bg px-2 text-sm text-fg disabled:opacity-50"
				value={s.tz}
				disabled={!s.enabled || busy}
				data-testid="brief-tz"
				onchange={(e) => s && save({ ...s, tz: e.currentTarget.value.trim() })}
			/>
		</label>
		{#if saved}<span class="text-meta text-done" role="status" data-testid="brief-saved">Saved</span>{/if}
	{:else if !error}
		<span class="text-sm text-muted">Loading...</span>
	{/if}
	{#if error}<span class="text-sm text-danger" role="alert" data-testid="brief-error">{error}</span>{/if}
</div>
