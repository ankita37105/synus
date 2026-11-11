---
name: onboarding-checklist
description: "Create a role-specific new-hire onboarding plan: preboarding, day 1, week 1, 30/60/90 goals, owners and due dates. Use for new hires."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [hr, onboarding, new-hire, checklist, 30-60-90, people-ops]
    related_skills: [job-description-writer, interview-question-bank, plan-and-execute, docx-pdf-xlsx-generation, scheduled-job-design]
---

# Onboarding checklist

Use when the user is welcoming a new hire (employee or contractor) and wants a concrete onboarding plan, checklist, welcome email or 30/60/90-day goals. Good onboarding turns the JD outcomes into a first-quarter plan with named owners. Informational only, not legal or HR compliance advice.

## 1. Ask for (once, then proceed with defaults)
- Role, team, manager, buddy, start date, work model (remote/hybrid/on-site), time zone, country (paperwork differs).
- Employment type (employee, contractor, intern); what HR/payroll system or provider handles contracts and tax forms.
- Tools and accounts needed (email, chat, code hosting, docs, password manager, VPN, hardware). Who provisions each.
- The JD outcomes or first-quarter goals; key people to meet; recurring meetings to join.
- Existing handbook, policies, or a previous onboarding doc to reuse.
Do not ask for the new hire's ID numbers, bank details or tax forms; those go straight into the HR/payroll system, not into this plan.

## 2. Setup
```bash
P=~/synus/projects/<slug>; mkdir -p $P/{plan,work} ~/synus/outputs/<slug>
(uv venv -q --seed $P/.venv || python3 -m venv $P/.venv) && $P/.venv/bin/python -m pip install -q openpyxl   # only for the xlsx tracker
# Ubuntu 24.04 blocks system pip (PEP 668). If uv is absent and venv creation fails, ask before `sudo -n apt-get install -y python3-venv`
```
Compute dates with `date -d "<start> +7 days" +%F` (GNU date) or Python `datetime`; skip weekends and public holidays the user lists (`$P/.venv/bin/python -m pip install holidays` gives country calendars).

## 3. Procedure
1. Build `$P/plan/checklist.csv` with columns `phase,task,owner,due_date,status,notes`. Phases and default tasks:
   - Preboarding (offer accepted to day -1): signed contract and policies, payroll/tax forms via the HR system, right-to-work check where required, hardware ordered/shipped, accounts created with least privilege, welcome email with day-1 agenda, buddy assigned, calendar invites sent.
   - Day 1: welcome and team intro, hardware and login check, MFA and password manager set up, security and acceptable-use basics, tour of docs/handbook, lunch or call with buddy, first small task.
   - Week 1: 1:1 with manager (expectations, working norms, how feedback works), meet key people, set up dev/work environment, read core docs, ship a small real contribution, mandatory trainings.
   - 30/60/90 days: goals derived from JD outcomes (learn, contribute, own), each measurable; check-ins at day 30, 60, 90 with written feedback both ways.
   - Ongoing/admin: probation review date if applicable, benefits enrolment deadlines, equipment return and access removal process (for offboarding later).
   Each task gets one owner (manager, HR, IT, buddy, new hire) and a real date.
2. Write `$P/plan/onboarding-plan.md`: one-page overview, the checklist by phase, 30/60/90 goals with success measures, key contacts (roles; names only if the user gave them), and a glossary of internal terms.
3. Draft `$P/plan/welcome-email.md` (start time, where/how to join, what to bring, day-1 agenda, buddy, who to contact). Draft only.
4. Tracker: generate `~/synus/outputs/<slug>/onboarding-tracker.xlsx` from the CSV with openpyxl via `$P/.venv/bin/python` (status column with a data-validation list `todo,doing,done,blocked`, conditional fill for overdue items) and export the plan with `pandoc` if installed.
5. Reminders (only if asked): a scheduled job (`cronjob_manage`) that reads the CSV weekly and reports overdue and upcoming items to the user. The job prompt must be self-contained (file path, what to report, who to notify); it must not message the new hire directly unless the user approved that.

## Definition of done
- Every task has an owner and a date; nothing in preboarding is due after day 1.
- 30/60/90 goals are measurable and trace to the JD outcomes.
- Access list follows least privilege, with an owner for removal at offboarding.
- Plan, welcome email draft and tracker in `~/synus/outputs/<slug>/`; summary lists items needing the user's input.

## Pitfalls
- Day 1 spent waiting for laptops and accounts: preboarding must finish IT tasks 2-3 working days before the start.
- Dumping every document on day 1; sequence learning by what the first tasks need.
- Generic goals ("get up to speed"); tie them to real deliverables.
- Treating a contractor like an employee (training mandates, fixed hours) can create misclassification risk; keep contractor onboarding to scope and access.

## Safety
- Do not store the new hire's government IDs, bank details, health information or tax forms in project files, notes or memory; point to the HR/payroll system. Personal data in the plan stays minimal, mode 600.
- Creating real accounts or granting access in company systems is a credential and security action: ask first, use vault labels per SYNUS.md section 5, never print secrets, and never put initial passwords in emails or docs (use the system's invite/reset flow).
- Sending the welcome email or calendar invites is sending on the user's behalf: draft and ask first.
- Employment paperwork and right-to-work rules vary by country; not legal advice, recommend HR/legal review.
