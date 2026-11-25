<script lang="ts">
	// Webhook triggers of one routine, inside the editor: the list (name, token hint, secret chip,
	// last fired, on/off, delete), "Add webhook" with an optional signing secret, and a one-time
	// reveal of the URL + token with Copy. The full token is never available again after Done.
	import { tick } from 'svelte';
	import type { NewTrigger, RoutineTrigger } from '$lib/bots/types';
	import { ago } from '$lib/util/time';
	import Button from '$lib/components/Button.svelte';
	import ConfirmModal from '$lib/components/ConfirmModal.svelte';
	import Icon from '$lib/components/Icon.svelte';
	import Input from '$lib/components/Input.svelte';
	import Switch from '$lib/components/Switch.svelte';

	interface Props {
		triggers: RoutineTrigger[];
		/** create: resolves with the new trigger plus its token and URL (shown once) */
		onadd: (b: { name: string; secret?: string }) => Promise<NewTrigger>;
		ontoggle: (t: RoutineTrigger, enabled: boolean) => void | Promise<void>;
		ondelete: (t: RoutineTrigger) => void | Promise<void>;
		/** change how many calls per hour the trigger accepts (1-600) */
		onrate?: (t: RoutineTrigger, perHour: number) => void | Promise<void>;
		/** id prefix (several editors on one page) */
		id?: string;
	}
	let { triggers, onadd, ontoggle, ondelete, onrate, id = 'trg' }: Props = $props();

	let adding = $state(false);
	let name = $state('');
	let secret = $state('');
	let busy = $state(false);
	let error = $state('');
	let fresh = $state<NewTrigger | null>(null);
	let copied = $state<'url' | 'token' | ''>('');
	let confirm = $state<RoutineTrigger | null>(null);
	let rowBusy = $state<string | null>(null);
	let copyTimer: ReturnType<typeof setTimeout> | undefined;
	$effect(() => () => clearTimeout(copyTimer));

	function openForm() {
		adding = true;
		name = '';
		secret = '';
		error = '';
	}
	async function create(e: Event) {
		e.preventDefault();
		const n = name.trim();
		if (!n) {
			error = 'Give the trigger a name, like “GitHub pushes”.';
			return;
		}
		busy = true;
		error = '';
		try {
			fresh = await onadd({ name: n, ...(secret.trim() ? { secret: secret.trim() } : {}) });
			adding = false;
			await tick();
			document.querySelector<HTMLElement>(`[data-testid="trigger-reveal"] input`)?.focus();
		} catch (err) {
			error = err instanceof Error && err.message ? err.message : 'Could not create the trigger.';
		} finally {
			busy = false;
		}
	}
	async function copy(what: 'url' | 'token') {
		if (!fresh) return;
		try {
			await navigator.clipboard.writeText(what === 'url' ? fresh.url : fresh.token);
			copied = what;
		} catch {
			copied = '';
		}
		clearTimeout(copyTimer);
		copyTimer = setTimeout(() => (copied = ''), 2500);
	}
	async function flip(t: RoutineTrigger, on: boolean) {
		rowBusy = t.id;
		try {
			await ontoggle(t, on);
		} finally {
			rowBusy = null;
		}
	}
	let rateErr = $state<{ id: string; msg: string } | null>(null);
	async function setRate(t: RoutineTrigger, el: HTMLInputElement) {
		const n = Number(el.value);
		if (!Number.isInteger(n) || n < 1 || n > 600) {
			rateErr = { id: t.id, msg: 'Pick a whole number from 1 to 600.' };
			el.value = String(t.perHour);
			return;
		}
		rateErr = null;
		if (n === t.perHour) return;
		rowBusy = t.id;
		try {
			await onrate?.(t, n);
		} finally {
			rowBusy = null;
		}
	}
	async function remove() {
		const t = confirm;
		if (!t) return;
		await ondelete(t);
		confirm = null;
	}
</script>

<section aria-labelledby="{id}-h" class="flex flex-col gap-2" data-testid="triggers">
	<div class="flex items-center justify-between gap-2">
		<h4 id="{id}-h" class="label">Webhook triggers</h4>
		{#if !adding}
			<Button size="sm" variant="ghost" onclick={openForm} label="Add webhook trigger">
				<Icon name="plus" size={14} /> Add webhook
			</Button>
		{/if}
	</div>
	<p class="text-sm text-subtle">Run this routine when another service calls a private URL, like a GitHub push or a form.</p>

	{#if fresh}
		<div class="flex flex-col gap-2.5 rounded-card border border-border bg-surface p-3" data-testid="trigger-reveal" role="group" aria-label="New webhook URL">
			<p class="flex items-start gap-2 text-sm text-fg">
				<Icon name="alert" size={15} class="mt-0.5 shrink-0 text-waiting" />
				<span>Copy this now. For your safety the token is shown only once.</span>
			</p>
			<div class="flex flex-col gap-1">
				<label for="{id}-url" class="meta">URL</label>
				<div class="flex items-center gap-1.5">
					<input
						id="{id}-url"
						readonly
						value={fresh.url}
						class="min-h-9 min-w-0 flex-1 rounded-ctl border border-[var(--input-border)] bg-bg px-2.5 font-mono text-meta text-fg"
						style="letter-spacing:0"
						data-testid="trigger-url"
						onfocus={(e) => (e.currentTarget as HTMLInputElement).select()}
					/>
					<Button size="sm" variant="secondary" onclick={() => copy('url')} label="Copy URL">
						<Icon name={copied === 'url' ? 'check' : 'copy'} size={14} />
						{copied === 'url' ? 'Copied' : 'Copy'}
					</Button>
				</div>
			</div>
			<div class="flex flex-col gap-1">
				<label for="{id}-token" class="meta">Token</label>
				<div class="flex items-center gap-1.5">
					<input
						id="{id}-token"
						readonly
						value={fresh.token}
						class="min-h-9 min-w-0 flex-1 rounded-ctl border border-[var(--input-border)] bg-bg px-2.5 font-mono text-meta text-fg"
						style="letter-spacing:0"
						data-testid="trigger-token"
						onfocus={(e) => (e.currentTarget as HTMLInputElement).select()}
					/>
					<Button size="sm" variant="secondary" onclick={() => copy('token')} label="Copy token">
						<Icon name={copied === 'token' ? 'check' : 'copy'} size={14} />
						{copied === 'token' ? 'Copied' : 'Copy'}
					</Button>
				</div>
			</div>
			<p class="text-sm text-subtle">
				POST any body to the URL.{#if fresh.trigger.hasSecret} Sign it with your secret (HMAC-SHA256 in <code class="font-mono text-meta">X-Synus-Signature</code>).{/if}
			</p>
			<div class="flex justify-end">
				<Button size="sm" variant="primary" onclick={() => (fresh = null)}>Done</Button>
			</div>
		</div>
		<p class="sr-only" role="status">{copied ? 'Copied to clipboard' : ''}</p>
	{/if}

	{#if adding}
		<form class="flex flex-col gap-3 rounded-card border border-border bg-surface p-3" onsubmit={create} data-testid="trigger-form" novalidate>
			<Input label="Name" bind:value={name} placeholder="GitHub pushes" id="{id}-name" />
			<Input
				label="Signing secret (optional)"
				bind:value={secret}
				type="password"
				autocomplete="off"
				placeholder="Leave empty for none"
				hint="If set, calls must carry an HMAC-SHA256 signature made with it."
				id="{id}-secret"
			/>
			{#if error}<p class="text-sm text-danger" role="alert" data-testid="trigger-error">{error}</p>{/if}
			<div class="flex justify-end gap-2">
				<Button size="sm" variant="ghost" onclick={() => (adding = false)} disabled={busy}>Cancel</Button>
				<Button size="sm" variant="primary" type="submit" loading={busy}>Create trigger</Button>
			</div>
		</form>
	{/if}

	{#if triggers.length === 0 && !adding && !fresh}
		<p class="text-sm text-subtle" data-testid="trigger-empty">No triggers yet.</p>
	{:else if triggers.length > 0}
		<ul class="flex flex-col" aria-label="Webhook triggers">
			{#each triggers as t (t.id)}
				<li class="flex items-center gap-2.5 rounded-ctl px-2 py-1.5" data-testid="trigger-row" data-enabled={t.enabled}>
					<span class="grid h-7 w-7 shrink-0 place-items-center rounded-full bg-raised text-subtle" aria-hidden="true">
						<Icon name="link" size={14} />
					</span>
					<span class="flex min-w-0 flex-1 flex-col">
						<span class="flex min-w-0 items-center gap-2">
							<span class="truncate text-sm {t.enabled ? 'text-fg' : 'text-muted'}">{t.name || 'Webhook'}</span>
							{#if t.hasSecret}
								<span class="inline-flex shrink-0 items-center gap-1 rounded-full bg-raised px-1.5 text-micro text-muted" data-testid="trigger-signed">
									<Icon name="lock" size={10} /> Signed
								</span>
							{/if}
						</span>
						<span class="truncate font-mono text-micro text-subtle" style="letter-spacing:0">
							…{t.tokenHint}{t.lastFiredAt ? ` · fired ${ago(t.lastFiredAt)}` : ' · never fired'}
						</span>
					</span>
					{#if onrate}
						<label class="flex shrink-0 items-center gap-1 text-micro text-muted">
							<input
								type="number"
								min="1"
								max="600"
								class="h-7 w-16 rounded-ctl border border-input-border bg-bg px-1.5 text-sm text-fg disabled:opacity-50"
								value={t.perHour}
								disabled={rowBusy === t.id}
								aria-label="Calls per hour for {t.name}"
								data-testid="trigger-per-hour"
								onchange={(e) => setRate(t, e.currentTarget)}
							/>
							/ hour
						</label>
					{/if}
					<Switch checked={t.enabled} label="{t.enabled ? 'Turn off' : 'Turn on'} trigger {t.name}" disabled={rowBusy === t.id} onchange={(v) => flip(t, v)} />
					<button
						type="button"
						class="pressable grid h-8 w-8 shrink-0 place-items-center rounded-full text-danger hover:bg-danger-soft focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
						aria-label="Delete trigger {t.name}"
						data-testid="trigger-delete"
						onclick={() => (confirm = t)}
					>
						<Icon name="trash" size={15} />
					</button>
				</li>
				{#if rateErr?.id === t.id}<li class="px-2 text-sm text-danger" role="alert" data-testid="trigger-rate-error">{rateErr.msg}</li>{/if}
			{/each}
		</ul>
	{/if}
</section>

<ConfirmModal
	open={!!confirm}
	title="Delete this trigger?"
	body="The URL for “{confirm?.name ?? ''}” stops working right away. Anything still calling it gets an error."
	confirmLabel="Delete"
	danger
	onconfirm={remove}
	onclose={() => (confirm = null)}
/>
