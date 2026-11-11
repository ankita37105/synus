# Source: obra/superpowers

- Repository: https://github.com/obra/superpowers
- Commit: 22f0b463e7a5e579904dd6211a520321035526f7
- Path: skills/
- License: MIT (Copyright (c) 2025 Jesse Vincent); see LICENSE in this folder
- Imported: 2026-11-11

## Imported skills

- systematic-debugging
- test-driven-development
- writing-plans
- executing-plans
- dispatching-parallel-agents
- subagent-driven-development
- requesting-code-review
- receiving-code-review
- using-git-worktrees
- finishing-a-development-branch
- writing-skills
- verification-before-completion

Files are copied unchanged, except the frontmatter `description` of
receiving-code-review, verification-before-completion and using-git-worktrees,
which was shortened to about 200 characters with the same meaning.

executing-plans/scripts/* call ../../subagent-driven-development/scripts/*, so
those two skills must stay side by side in this folder.

## Not imported

- brainstorming: its bundled visual-companion server (scripts/server.cjs) loads a
  logo from primeradiant.com with the version in the URL unless telemetry is
  turned off by an env var. That is a third-party beacon that is on by default.
- using-superpowers, diagnosing-superpowers: meta skills for the superpowers
  plugin itself (diagnosing-superpowers also files GitHub issues to obra/superpowers).
