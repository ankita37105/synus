<script lang="ts">
	// Kit: TemplateCard (grid, list, added), TemplateGallery, TemplateReview (modal) and ShareTemplate states.
	// Sample data only; the descriptions are our own.
	import type { BotTemplate } from '$lib/bots/types';
	import TemplateCard from '$lib/components/templates/TemplateCard.svelte';
	import TemplateGallery from '$lib/components/templates/TemplateGallery.svelte';
	import TemplateReview from '$lib/components/templates/TemplateReview.svelte';
	import ShareTemplate from '$lib/components/templates/ShareTemplate.svelte';
	import type { TemplateDetail } from '$lib/components/templates/templates';
	import Button from '$lib/components/Button.svelte';

	const templates: BotTemplate[] = [
		{ id: 'cos', name: 'Chief of Staff', author: 'Synus team', category: 'General', look: { shape: 'hex', color: 1 }, routines: 3, connectors: ['Gmail', 'Calendar', 'Slack', 'Notion', 'Drive'], description: 'Keeps a running list of what you promised and to whom, preps each morning and nudges you before things slip. Drafts follow-ups; never sends without you.' },
		{ id: 'inbox', name: 'Inbox Triage', author: 'Synus team', category: 'General', look: { shape: 'petal', color: 6 }, routines: 1, connectors: ['Gmail'], description: 'Sorts new mail into reply today, read later and ignore, and writes short drafts for the easy ones. Drafts stay drafts until you look.' },
		{ id: 'release', name: 'Release Watcher', author: 'Mira K.', category: 'Engineering', look: { shape: 'square', color: 5 }, routines: 2, connectors: ['GitHub', 'Slack'], description: 'Follows a release from merge to production, checks the error rate after each deploy and posts one calm summary. Only rolls back when you say so.' },
		{ id: 'research', name: 'Research Desk', author: 'Synus team', category: 'General', look: { shape: 'spark', color: 7 }, routines: 0, connectors: ['Drive'], description: 'Reads widely on a question you give it, keeps sources next to every claim and hands back a one-page brief with what is still unknown.' },
		{ id: 'bug', name: 'Bug Repro', author: 'Dev tools club', category: 'Engineering', look: { shape: 'diamond', color: 2 }, routines: 0, connectors: ['GitHub', 'Linear'], description: 'Takes a bug report, tries to reproduce it on its own server and writes up the exact steps, logs and a guess at the cause. Opens no PRs on its own.' },
		{ id: 'recap', name: 'Weekly Recap', author: 'Synus team', category: 'Ops', look: { shape: 'orb', color: 3 }, routines: 1, connectors: ['Slack', 'Linear', 'Calendar'], description: 'Every Friday, gathers what shipped, what slipped and what is next into a short note you can edit and share.' },
		{ id: 'leads', name: 'Lead Finder', author: 'Ravi S.', category: 'Sales', look: { shape: 'blob', color: 4 }, routines: 1, connectors: ['HubSpot', 'Gmail', 'LinkedIn', 'Sheets'], description: 'Finds companies that match your best customers, checks they are a fit and adds them to a sheet with a reason for each. Never emails anyone itself.' },
		{ id: 'docs', name: 'Docs Auditor', author: 'Synus team', category: 'Support', look: { shape: 'ring', color: 9 }, routines: 1, connectors: ['GitHub', 'Notion'], description: 'Reads your help docs against the product as it is today and lists pages that are out of date, with the fix it would make.' }
	];

	let added = $state<string[]>(['inbox']);
	let adding = $state<string[]>([]);
	function add(t: BotTemplate) {
		adding = [...adding, t.id];
		setTimeout(() => {
			adding = adding.filter((x) => x !== t.id);
			added = [...added, t.id];
		}, 700);
	}

	const detail: TemplateDetail = {
		...templates[0]!,
		updatedAt: new Date(Date.now() - 3 * 86_400_000).toISOString(),
		instructions:
			'You are a chief of staff for one person.\n\n- Each weekday at 8:30, read the calendar and inbox and write a short plan for the day.\n- Keep a list of open promises (who, what, by when). Remind me a day before each is due.\n- Draft replies and follow-ups, but never send, accept or decline anything without asking.\n- When unsure, ask one short question instead of guessing.',
		memories: ['Prefers bullet points over paragraphs.', 'Meetings before 10:00 need a heads-up the evening before.'],
		connections: [
			{ name: 'Gmail', connected: true },
			{ name: 'Calendar', connected: true },
			{ name: 'Slack', connected: false },
			{ name: 'Notion', connected: false }
		],
		routineList: [
			{ name: 'Morning plan', schedule: 'Weekdays at 8:30 AM' },
			{ name: 'Promise check', schedule: 'Every day at 5:00 PM' },
			{ name: 'Week ahead', schedule: 'Sundays at 6:00 PM' }
		]
	};
	let reviewOpen = $state(false);
	let reviewAdding = $state(false);

	// share card states
	let shareStatus = $state<'draft' | 'shared'>('draft');
	let shareBusy = $state(false);
	let link = $state<string | undefined>(undefined);
	let shareLog = $state('');
</script>

<div class="flex flex-col gap-10">
	<div class="flex flex-col gap-3">
		<h3 class="meta">TemplateCard · grid, added, adding</h3>
		<div class="grid gap-3 sm:grid-cols-3">
			<TemplateCard template={templates[0]!} onopen={() => (reviewOpen = true)} onadd={add} />
			<TemplateCard template={templates[1]!} added />
			<TemplateCard template={templates[2]!} adding />
		</div>
		<h3 class="meta mt-2">TemplateCard · list rows</h3>
		<div class="flex flex-col gap-2">
			<TemplateCard template={templates[6]!} variant="list" onadd={add} added={added.includes('leads')} adding={adding.includes('leads')} />
			<TemplateCard template={templates[7]!} variant="list" added />
		</div>
	</div>

	<div class="flex flex-col gap-3">
		<h3 class="meta">TemplateGallery · interactive (try "Sales", or search "github")</h3>
		<TemplateGallery {templates} addedIds={added} addingIds={adding} onadd={add} onopen={() => (reviewOpen = true)} />
		<h3 class="meta mt-2">TemplateGallery · empty (no templates)</h3>
		<TemplateGallery templates={[]} />
	</div>

	<div class="flex flex-col items-start gap-3">
		<h3 class="meta">TemplateReview · modal</h3>
		<Button onclick={() => (reviewOpen = true)}>Open review</Button>
		<TemplateReview
			template={detail}
			bind:open={reviewOpen}
			adding={reviewAdding}
			onconnect={() => {}}
			onadd={() => {
				reviewAdding = true;
				setTimeout(() => {
					reviewAdding = false;
					reviewOpen = false;
					added = [...added, detail.id];
				}, 700);
			}}
		/>
	</div>

	<div class="flex flex-col gap-3">
		<h3 class="meta">ShareTemplate · draft, shared (static), interactive</h3>
		<div class="grid items-start gap-4 md:grid-cols-3">
			<ShareTemplate name="Release Watcher" look={templates[2]!.look} status="draft" memories={2} connectors={2} />
			<ShareTemplate
				name="Weekly Recap"
				look={templates[5]!.look}
				status="shared"
				link="https://synus.example/t/weekly-recap-7f3a"
				memories={1}
				connectors={3}
			/>
			<div class="flex flex-col gap-2">
				<ShareTemplate
					name="Chief of Staff"
					look={templates[0]!.look}
					status={shareStatus}
					{link}
					memories={2}
					connectors={2}
					busy={shareBusy}
					onview={() => (reviewOpen = true)}
					oncreatelink={() => {
						shareBusy = true;
						setTimeout(() => {
							shareBusy = false;
							link = 'https://synus.example/t/chief-of-staff-19c2';
							shareStatus = 'shared';
							shareLog = 'link created';
						}, 600);
					}}
					oncopy={() => (shareLog = 'copied')}
					onstop={() => {
						shareStatus = 'draft';
						link = undefined;
						shareLog = 'sharing stopped';
					}}
				/>
				<p class="meta" aria-live="polite">{shareLog}</p>
			</div>
		</div>
	</div>
</div>
