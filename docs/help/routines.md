# Routines

A routine is a job that one bot runs for you. It runs on a schedule, or when a webhook calls it. Each routine has a name, an instruction (what the bot should do), and one or more times to run.

## Create a routine

1. Open the bot, then open the **Routines** tab in the right panel.
2. Click **+** (Add routine).
3. Fill in the editor:
   - **Name**.
   - **Instruction**: what the bot should do each time. Say when it should stay quiet. Up to 5,000 characters.
   - **When to run**: see [When to run](#when-to-run) below.
   - **Stay quiet unless something needs me** (optional). See [Quiet runs](#quiet-runs).
4. Click **Save**.

To turn a routine off, use the **Active** switch at the top of the editor, then click **Save**. Turn it on the same way.

## When to run

Pick a pattern. Then set the time or times.

| Pattern | Example |
|---|---|
| **Every day** | Every day at 9:00 AM |
| **Weekdays** | Weekdays at 9:00 AM |
| **Weekly** | Pick one or more days of the week |
| **Monthly** | Pick a day from 1 to 31 |
| **Every few hours** | Every 1, 2, 3, 4, 6, 8 or 12 hours |
| **Custom (cron)** | A 5-field cron expression, such as `0 9 * * 1-5` |

- Use **Add another** to add a second schedule. A routine can have up to 8 schedules.
- Each schedule has its own time zone. The default is your browser's time zone.
- Under each row, the editor writes the schedule in plain words, such as "Weekdays at 9:00 AM". Check it before you save.
- The shortest gap between runs is 2 minutes.
- For a custom cron, the five fields are: minute, hour, day of month, month and weekday.

## Test run

Click **Test run** to run the routine now. A test run works even when the routine is off. The result shows up in **Run history**. You can start up to 10 test runs a minute.

## Quiet runs

Many routines have nothing to say most of the time. Turn on **Stay quiet unless something needs me**. The bot then posts only when it finds something.

When the bot has nothing to report, it ends the run with `[quiet]`. A quiet run posts nothing to the bot's main chat. Synus still records the run in **Run history**, marked **Nothing to report**.

## Run history

The editor lists recent runs, newest first. Each row shows the time and the outcome.

| Outcome | Meaning |
|---|---|
| **Posted** | The result was posted to the bot's main chat |
| **Nothing to report** | A quiet run. Nothing was posted |
| **Failed** | The run failed. Open the row to read the summary |
| **Running** | The run is still going |
| **Skipped** | The run was skipped |

A row that has a tag shows whether the run was a **Test** or a **Trigger** run. Click a row that has a summary to read it. Click **Show all** to see every run.

A posted result appears in the bot's main chat, after a **From routine** line.

## Routines a bot creates

A bot can set up a routine when you ask it in chat. A routine that a bot creates starts **off**. Its editor shows "Created by <bot> — off until you turn it on". Click **Enable** to turn it on.

A bot can change the routines it created, but it cannot turn them on. Only you can.

## Webhook triggers

A webhook trigger runs a routine when another service calls a private URL. Examples are a GitHub push or a form submission.

1. Open the routine and scroll to **Webhook triggers**. Click **Add webhook**.
2. Type a name, such as "GitHub pushes". You can also add a signing secret.
3. Click **Create trigger**.
4. Copy the URL and the token now. Synus shows them only once.

Anything that sends a request to the URL starts a run. The body of the request goes to the bot as data, not as instructions. The bot reads the first 16 KB.

If you set a secret, sign the request body with HMAC-SHA256 using that secret. Send the signature in the `X-Synus-Signature` header, or as `X-Hub-Signature-256: sha256=<hex>`. Requests without a valid signature are refused.

Calls with the same delivery ID (`X-Synus-Delivery`, `X-GitHub-Delivery` or `Idempotency-Key`) start only one run. If a call has no ID, the same body also starts only one run.

Limits:

- 10 triggers per routine.
- Each trigger accepts 30 calls an hour by default.
- The server accepts up to 120 requests a minute from one IP address, with bodies up to 64 KB.

Turn a trigger off with its switch. Delete it to stop its URL at once.

## Server jobs (legacy)

Older schedules that ran on one of your servers are listed under **Server jobs (legacy)**. Open the user menu at the bottom of the sidebar and click **Server jobs (legacy)**.

For each job, click **Move to routine**. Synus creates a routine for your default bot with the same name, instruction, schedule and time zone, and turns it on. It also pauses the old server job, so the work does not run twice.

The server must be online to move a job. If it is offline, nothing changes.

## Limits

- 8 schedules per routine.
- 5,000 characters for the instruction.
- 50 routines per bot.
- 10 test runs a minute.
- 10 webhook triggers per routine.
