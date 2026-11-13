<script lang="ts">
	// Create or edit a scheduled job on one server (agent jobs API through the hub).
	import { agentApi, scheduleInput, type AgentJob } from '$lib/api';
	import { errMessage } from '$lib/api/client';
	import type { SynusNode } from '$lib/api/types';
	import { toast } from '$lib/state/toast.svelte';
	import Modal from '$lib/components/Modal.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';
	import Select from '$lib/components/Select.svelte';
	import Textarea from '$lib/components/Textarea.svelte';

	interface Props {
		open: boolean;
		/** servers the job may go to (online only) */
		nodes: SynusNode[];
		/** edit this job (its server is fixed) */
		job?: AgentJob | null;
		nodeId?: string;
		onclose: () => void;
		onsaved: (nodeId: string, job: AgentJob) => void;
	}
	let { open, nodes, job = null, nodeId = '', onclose, onsaved }: Props = $props();

	let target = $state('');
	let name = $state('');
	let schedule = $state('');
	let prompt = $state('');
	let error = $state('');
	let busy = $state(false);
	let formEl = $state<HTMLFormElement | null>(null);

	const PRESETS = [
		{ value: '', label: 'Choose a preset…' },
		{ value: '0 * * * *', label: 'Every hour' },
		{ value: '0 2 * * *', label: 'Every night at 2:00' },
		{ value: '0 9 * * 1-5', label: 'Weekdays at 9:00' },
		{ value: '0 9 * * 1', label: 'Mondays at 9:00' },
		{ value: 'every 30m', label: 'Every 30 minutes' }
	];
	let preset = $state('');

	$effect(() => {
		if (!open) return;
		target = nodeId || nodes[0]?.id || '';
		name = job?.name ?? '';
		schedule = job ? scheduleInput(job) : '';
		prompt = job?.prompt ?? '';
		preset = '';
		error = '';
	});

	const SCHEDULE_RE = /^((\S+\s+){4}\S+|every\s+\d+\s*[mhd]|\d+\s*[mhd])$/i;

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		error = '';
		const b = { name: name.trim(), schedule: schedule.trim(), prompt: prompt.trim() };
		if (!target) return void (error = 'Pick a server.');
		if (!b.name) return void (error = 'Give the job a name.');
		if (!b.schedule) return void (error = 'Say when it runs.');
		if (!SCHEDULE_RE.test(b.schedule)) return void (error = 'Use a cron expression like “0 2 * * *” or a gap like “every 2h”.');
		if (!b.prompt) return void (error = 'Say what the agent should do.');
		if (b.prompt.length > 5000) return void (error = 'Keep the instructions under 5000 characters.');
		busy = true;
		try {
			const saved = job ? await agentApi.updateJob(target, job.id, b) : await agentApi.createJob(target, b);
			toast.ok(job ? 'Schedule saved.' : 'Schedule created.');
			onsaved(target, saved);
		} catch (err) {
			error = errMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

<Modal {open} title={job ? 'Edit schedule' : 'New schedule'} description="The agent on your server runs this on its own and posts the result to chat." {onclose}>
	<form bind:this={formEl} class="space-y-4" onsubmit={submit} autocomplete="off">
		{#if !job && nodes.length > 1}
			<Select label="Server" bind:value={target} options={nodes.map((n) => ({ value: n.id, label: n.name }))} />
		{/if}
		<Input label="Name" bind:value={name} placeholder="Nightly backup" />
		<div class="grid gap-4 sm:grid-cols-2">
			<Input label="When" bind:value={schedule} placeholder="0 2 * * *" mono hint="Cron, or “every 2h”." />
			<Select label="Preset" bind:value={preset} options={PRESETS} onchange={(v) => v && (schedule = v)} />
		</div>
		<Textarea label="What should the agent do?" rows={4} bind:value={prompt} placeholder="Back up ~/synus/projects to ~/backups and keep the last 7." />
		{#if error}<p class="text-sm text-danger" role="alert">{error}</p>{/if}
	</form>
	{#snippet footer()}
		<Button variant="ghost" onclick={onclose}>Cancel</Button>
		<Button variant="primary" loading={busy} onclick={() => formEl?.requestSubmit()}>
			{job ? 'Save' : 'Create'}
		</Button>
	{/snippet}
</Modal>
