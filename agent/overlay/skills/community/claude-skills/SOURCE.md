# Source: alirezarezvani/claude-skills

- Repository: https://github.com/alirezarezvani/claude-skills
- Commit: 9ca476d8401f8750f92f4a7b31ec68efaa61ab02
- License: MIT (Copyright (c) 2025 Alireza Rezvani), see `LICENSE` in this folder
- Imported: 2026-11-11

Files are copied as-is from the upstream skill folders, except that long
`description` frontmatter values were shortened to about 200 characters.
Bundled scripts were reviewed but never executed during import.

## Imported skills (35)

a11y-audit, agent-designer, agent-memory, api-design-reviewer,
app-store-optimization, autoresearch-agent, aws-solution-architect,
changelog-generator, chaos-engineering, ci-cd-pipeline-builder, cloud-security,
code-reviewer, codebase-onboarding, commit-craft, data-quality-auditor,
docker-development, financial-analyst, helm-chart-builder, i18n-localization,
incident-commander, incident-response, information-security-manager-iso27001,
kubernetes-operator, llm-cost-optimizer, month-end-close, saas-metrics-coach,
security-guidance, senior-devops, senior-security, skill-security-auditor,
slo-architect, statistical-analyst, terraform-patterns,
universal-scraping-architect, workflow-builder

## Not imported

- handoff: same name as the existing `community/skills/handoff` skill.
- browser-automation: ships a bot-detection and fingerprint evasion ("stealth") stack.

## Notes

- universal-scraping-architect: Firecrawl mode needs your own Firecrawl API key (a paid service with a free tier). Local Python mode needs no key.
- autoresearch-agent: runs the eval command you give it in a loop (`shell=True`), so only use trusted commands.
- workflow-builder and security-guidance are written for Claude Code (Workflow tool, PreToolUse hooks).
