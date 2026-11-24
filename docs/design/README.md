# Synus design docs

Index of the design documentation. Start with the design system page; component specs go deeper on one component each.

| Doc | What it covers |
| --- | --- |
| [`../DESIGN-SYSTEM.md`](../DESIGN-SYSTEM.md) | Design system v2: principles, the audit (2026-11-24), every token with its Tailwind name, layout and breakpoints, component index, patterns, voice and copy, the `/dev/kit` route, migration notes |
| [`../specs/GROK-BOT-REFERENCE.md`](../specs/GROK-BOT-REFERENCE.md) | The target product and UI we are matching (described in our own words) |
| [`components/`](components/) | One spec per v2 component: anatomy, props, states, accessibility, kit section |

## Component specs

Sidebar: [BotAvatar](components/BotAvatar.md), [BotListItem](components/BotListItem.md), [ChannelListItem](components/ChannelListItem.md), [BotTile](components/BotTile.md), [FolderHeader](components/FolderHeader.md)

Shell: [RightPanel](components/RightPanel.md) (with `PanelSection`, `PanelEmpty`)

Chat: [ChoiceCard](components/ChoiceCard.md), [WorkCard](components/WorkCard.md), [SystemLine](components/SystemLine.md), [ComposerV2](components/ComposerV2.md) (with `MicButton`, `MentionMenu`, `DropZone`)

Bots and routines: [BotSettings](components/BotSettings.md) (with `LookPicker`), [RoutineEditor](components/RoutineEditor.md) (with `RoutineRow`, `RoutineList`, `SchedulePicker`)

Channels: [ChannelHeader](components/ChannelHeader.md), [ChannelMembers](components/ChannelMembers.md)

Templates: [TemplateCard](components/TemplateCard.md), [TemplateGallery](components/TemplateGallery.md), [TemplateReview](components/TemplateReview.md), [ShareTemplate](components/ShareTemplate.md)

## Rules

- Tokens live in `web-panel/src/lib/styles/tokens.css`; never copy values from docs into code, and never rename a token.
- Every v2 component has a section on `/dev/kit` (`web-panel/src/routes/dev/kit/sections/NN-Name.svelte`).
- A new spec goes in `components/<ComponentName>.md` and gets a line here and in the component index of `DESIGN-SYSTEM.md`.
