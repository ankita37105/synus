---
name: game-design-document
description: "Write a lean, buildable game design document (GDD): pillars, core loop, mechanics with numbers, scope, milestones, and a playtest plan."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [game-dev, game-design, gdd, scope, prototyping, playtesting, docs]
    related_skills: [godot-2d-game, html5-canvas-game-loop, game-asset-pipeline, mobile-game-dev, plan-and-execute]
---

# Game design document

Use when the user has a game idea and wants it pinned down before building, wants a pitch/design doc to share, or a build keeps drifting because nobody agreed what the game is. The goal is a short document a developer (you) can build from, not a novel. One to five pages for a small game.

## 1. Ask for (once, then fill gaps with labelled assumptions)
- The idea in one or two sentences, reference games ("X meets Y"), and the feeling it should give.
- Platform(s), target player, session length, monetization if any (default: none/premium).
- Team and time budget (solo + agent, a weekend jam, 3 months), and hard constraints (engine, art skill, no audio).
- What the doc is for: internal build plan, pitch to collaborators, or a game jam.
Mark every assumption you make with `[ASSUMPTION]` so the user can correct it.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/design ~/synus/outputs/<slug> && cd $P && git init 2>/dev/null
```
Write `design/GDD.md`. Optional exports: `pandoc design/GDD.md -o ~/synus/outputs/<slug>/GDD.pdf` (apt `pandoc` + a TeX engine, or `--pdf-engine=weasyprint` with apt `weasyprint`, or installed in a venv since Ubuntu 24.04 blocks system-wide pip); `.docx` with `pandoc -o GDD.docx` needs no TeX.

## 3. Template (keep the order, cut empty sections)
1. **One-liner and hook**: what the player does and why it is interesting, in one sentence each.
2. **Pillars** (3 max): design values used to say no ("tense, readable, short runs").
3. **Core loop**: 30-second loop, session loop, long-term loop. Draw it as a list or a Mermaid flowchart:
   ```mermaid
   flowchart LR
     Explore --> Fight --> Loot --> Upgrade --> Explore
   ```
4. **Player verbs and controls**: table of action, input (keyboard / gamepad / touch), notes.
5. **Mechanics with numbers**: for each system, the rule plus starting values (move speed px/s, jump height in tiles, HP, damage, cooldowns, spawn rates, prices). Put tunable values in a table that maps 1:1 to a config file (`data/balance.json`) so code reads them.
6. **Progression and economy**: levels/waves, difficulty curve, unlock order; sources and sinks for each currency. A simple spreadsheet or Python check of time-to-unlock is better than guesses.
7. **Content list**: levels, enemies, items, with a count each. This is the scope.
8. **Art and audio direction**: style references (describe them, link only to sources the user provided or public pages), resolution, palette size, list of required assets. Source plan per `game-asset-pipeline`.
9. **UI flow**: screens and transitions (title, settings, play, pause, results), HUD contents.
10. **Tech**: engine, target devices, save system, performance budget, analytics (none by default).
11. **Scope tiers**: Must (vertical slice), Should, Could, Won't. The Must tier alone is a complete, shippable game.
12. **Milestones**: prototype (core loop with grey boxes) -> vertical slice (one polished level) -> content complete -> polish -> release. Each with an exit criterion and rough effort.
13. **Risks and open questions**: the 3-5 things most likely to fail (fun, scope, tech) and how to test each early.
14. **Playtest plan**: what to observe, 3-5 questions to ask, the metric that says the loop works (e.g. "players retry within 10 s of dying in 4 of 5 sessions").

## 4. Procedure
1. Draft sections 1-5 and 11 first; send the user a short summary with the assumptions and ask for corrections before writing the rest.
2. Sanity-check numbers: simulate simple ones in Python (e.g. jump apex `h = v^2 / (2g)`, time-to-kill, economy over N sessions) and record the result next to the value.
3. Cut scope until the Must tier fits the time budget with ~30% slack. Say what was cut.
4. Finish the remaining sections; keep each mechanic testable ("Done when ...").
5. If a build follows, convert the Must tier into a task list in the project README and the balance table into `data/balance.json`.
6. Commit; export to `~/synus/outputs/<slug>/` if the user wants a shareable file.

## 5. Definition of done
- One-liner, pillars, core loop, verbs, mechanics with concrete starting numbers, scope tiers, milestones, risks, playtest plan all present.
- Every assumption marked; the user has confirmed or corrected the core loop and scope.
- Must tier is achievable within the stated budget; content counts are explicit.
- Balance values exist as a table ready to become a config file.

## Pitfalls
- Lore and story pages before the core loop is fun. Mechanics first.
- "Open world, multiplayer, crafting, procedural" in a solo two-week scope. Cut early, cut hard.
- Adjectives instead of numbers ("fast jump"). Every mechanic needs a starting value.
- Copying a reference game so closely that it becomes a clone (names, art, level layouts). Mechanics are generally not protectable, but specific expression and trademarks are.
- Treating the GDD as frozen: update it after each playtest and note what changed.

## Safety
- Never put vault secrets or private user data in the document.
- Monetization: avoid manipulative patterns (pay-to-win loot boxes aimed at minors, fake timers). Loot boxes and games for children fall under consumer and child-protection rules that differ by country; this is not legal advice, so recommend the user check with a professional before shipping such systems.
- Ask before sharing or publishing the document anywhere public.
