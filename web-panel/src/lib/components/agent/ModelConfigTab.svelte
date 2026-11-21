<script lang="ts">
	import { onMount } from 'svelte';
	import {
		agentApi,
		HELPERS_DEFAULT,
		HELPERS_MAX,
		HELPERS_MIN,
		type AgentConfig,
		type AgentConfigPatchWithHelpers,
		type AgentConfigWithHelpers,
		type ApprovalMode,
		type CronApprovals,
		type DoctorReport,
		type ModelOptions
	} from '$lib/api';
	import { errMessage } from '$lib/api/client';
	import { toast } from '$lib/state/toast.svelte';
	import Button from '$lib/components/Button.svelte';
	import Input from '$lib/components/Input.svelte';
	import Select from '$lib/components/Select.svelte';
	import Segmented from '$lib/components/Segmented.svelte';
	import Spinner from '$lib/components/Spinner.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import AgentNotice from './AgentNotice.svelte';
	import { Loader } from './load.svelte';

	let { nodeId }: { nodeId: string } = $props();

	const data = new Loader<{ config: AgentConfig; models: ModelOptions }>(async () => {
		const [config, models] = await Promise.all([agentApi.config(nodeId), agentApi.modelOptions(nodeId)]);
		return { config, models };
	});

	// form state, filled from the loaded config
	let mode = $state<ApprovalMode>('smart');
	let timeout = $state('300');
	let allowAlways = $state(true);
	let cron = $state<CronApprovals>('queue_to_chat');
	let savingApprovals = $state(false);
	let timeoutError = $state('');

	async function load() {
		await data.run();
		const d = data.data;
		if (!d) return;
		mode = d.config.approvals.mode;
		timeout = String(d.config.approvals.timeout ?? 300);
		allowAlways = d.config.approvals.allow_always !== false;
		cron = d.config.approvals.cron ?? 'queue_to_chat';
		helpers = String((d.config as Partial<AgentConfigWithHelpers>).delegation?.max_concurrent_children ?? HELPERS_DEFAULT);
	}

	// ---- helpers at once (delegation.max_concurrent_children) ----
	let helpers = $state(String(HELPERS_DEFAULT));
	let helpersError = $state('');
	let savingHelpers = $state(false);
	async function saveHelpers() {
		const n = Number(helpers);
		helpersError = '';
		if (!Number.isInteger(n) || n < HELPERS_MIN || n > HELPERS_MAX)
			return void (helpersError = `Use a whole number from ${HELPERS_MIN} to ${HELPERS_MAX}.`);
		savingHelpers = true;
		try {
			const patch: AgentConfigPatchWithHelpers = { delegation: { max_concurrent_children: n } };
			const r = await agentApi.putConfig(nodeId, patch);
			toast.ok(r.restartPending ? 'Saved. It applies once running tasks finish.' : 'Saved.');
		} catch (e) {
			toast.err(e);
		} finally {
			savingHelpers = false;
		}
	}
	onMount(() => void load());

	/** Read-only: the model is chosen per chat in Synus; this shows what the agent has available. */
	const current = $derived.by(() => {
		const m = data.data?.models;
		const prov = m?.providers.find((p) => p.slug === m.current_provider);
		return { provider: prov?.name ?? m?.current_provider ?? '', model: m?.current_model ?? '' };
	});

	async function saveApprovals() {
		const t = Number(timeout);
		timeoutError = '';
		if (!Number.isInteger(t) || t < 30 || t > 3600) return void (timeoutError = 'Use a whole number of seconds from 30 to 3600.');
		savingApprovals = true;
		try {
			await agentApi.putConfig(nodeId, { approvals: { mode, timeout: t, allow_always: allowAlways, cron } });
			toast.ok('Approval settings saved.');
		} catch (e) {
			toast.err(e);
		} finally {
			savingApprovals = false;
		}
	}

	const MODE_HELP: Record<ApprovalMode, string> = {
		smart: 'Asks you before risky steps (deleting files, installing packages, changing system settings). Routine steps run on their own.',
		manual: 'Asks you before every command the agent runs.',
		off: 'Never asks. The agent runs every step on its own. Only use this on a server you can rebuild.'
	};

	// ---- health check ----
	let doctor = $state<DoctorReport | null>(null);
	let doctorBusy = $state(false);
	let doctorError = $state('');
	async function runDoctor() {
		doctorBusy = true;
		doctorError = '';
		try {
			doctor = await agentApi.doctor(nodeId);
		} catch (e) {
			doctorError = errMessage(e);
		} finally {
			doctorBusy = false;
		}
	}
</script>

{#if data.loading && !data.data}
	<div class="flex justify-center py-10 text-subtle"><Spinner size={18} /></div>
{:else if data.error}
	<AgentNotice error={data.error} onretry={load} />
{:else}
	<div class="space-y-10">
		<section class="space-y-3" aria-labelledby="model-h">
			<div>
				<h2 id="model-h" class="text-lg">Model</h2>
				<p class="mt-1 text-sm text-muted">
					Pick the model for each chat in the chat box. Keys stored on Synus work on this server without any setup.
				</p>
			</div>
			<dl class="grid gap-x-6 gap-y-1 text-base sm:grid-cols-[auto_1fr]" data-testid="model-current">
				<dt class="text-muted">Provider</dt>
				<dd>{current.provider || 'Not set'}</dd>
				<dt class="text-muted">Model</dt>
				<dd class="font-mono" style="letter-spacing:0">{current.model || 'Not set'}</dd>
			</dl>
		</section>

		<section class="space-y-4" aria-labelledby="helpers-h">
			<div>
				<h2 id="helpers-h" class="text-lg">Helpers</h2>
				<p class="mt-1 text-sm text-muted">How many helpers the agent can run at the same time. More helpers finish big jobs faster but use more of the server.</p>
			</div>
			<div class="grid gap-4 sm:grid-cols-2">
				<Input
					label="Helpers at once"
					type="number"
					bind:value={helpers}
					error={helpersError}
					hint="From {HELPERS_MIN} to {HELPERS_MAX}. Default {HELPERS_DEFAULT}."
					id="helpers-at-once"
				/>
			</div>
			<Button variant="primary" loading={savingHelpers} onclick={saveHelpers}>Save helpers</Button>
		</section>

		<section class="space-y-4" aria-labelledby="appr-h">
			<div>
				<h2 id="appr-h" class="text-lg">Approvals</h2>
				<p class="mt-1 text-sm text-muted">When the agent stops and asks you in chat before it does something.</p>
			</div>
			<Segmented
				label="Approval mode"
				bind:value={mode}
				options={[
					{ value: 'smart', label: 'Smart' },
					{ value: 'manual', label: 'Ask every time' },
					{ value: 'off', label: 'Off' }
				]}
			/>
			<p class="text-sm {mode === 'off' ? 'text-danger' : 'text-muted'}" data-testid="mode-help">{MODE_HELP[mode]}</p>
			<div class="grid gap-4 sm:grid-cols-2">
				<Input label="Wait for an answer (seconds)" type="number" bind:value={timeout} error={timeoutError} hint="After this the step is denied." />
				<Select
					label="Risky steps in scheduled jobs"
					bind:value={cron}
					options={[
						{ value: 'queue_to_chat', label: 'Ask me in chat' },
						{ value: 'deny', label: 'Always deny' }
					]}
				/>
			</div>
			<label class="flex items-start gap-2.5 text-base">
				<input type="checkbox" class="mt-1 h-4 w-4 accent-[var(--accent)]" bind:checked={allowAlways} />
				<span>
					Offer “Always allow” on approval cards
					<span class="block text-sm text-muted">Lets you approve a kind of step once for good on this server.</span>
				</span>
			</label>
			<Button variant="primary" loading={savingApprovals} onclick={saveApprovals}>Save approvals</Button>
		</section>

		<section class="space-y-4" aria-labelledby="doc-h">
			<div class="flex items-end justify-between gap-4">
				<div>
					<h2 id="doc-h" class="text-lg">Health check</h2>
					<p class="mt-1 text-sm text-muted">Checks the agent, its model key, disk space and optional parts.</p>
				</div>
				<Button size="sm" loading={doctorBusy} onclick={runDoctor}>Run check</Button>
			</div>
			{#if doctorError}
				<p class="text-sm text-danger" role="alert">{doctorError}</p>
			{:else if doctor}
				<ul class="divide-y divide-border border-y border-border" aria-label="Health check results">
					{#each doctor.checks as c (c.name)}
						<li class="flex items-start gap-3 py-3" data-testid="doctor-check" data-status={c.status}>
							<Icon
								name={c.status === 'ok' ? 'check' : 'alert'}
								class="mt-0.5 {c.status === 'ok' ? 'text-done' : c.status === 'warn' ? 'text-waiting' : 'text-danger'}"
								label={c.status === 'ok' ? 'Passed' : c.status === 'warn' ? 'Warning' : 'Failed'}
							/>
							<div class="min-w-0">
								<p class="text-base">{c.name}</p>
								{#if c.detail}<p class="text-sm text-muted">{c.detail}</p>{/if}
							</div>
						</li>
					{/each}
				</ul>
			{/if}
		</section>
	</div>
{/if}
