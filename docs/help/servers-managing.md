# Managing the agent on a server

How to control what the agent on your server may do, and how to look after the server from Synus. For connecting a server, see [Servers](servers.md).

Open **Settings → Servers** and click a server to see its page. It has the server's health and logs, and tabs for the agent's settings.

## Approvals

Some commands can change or break things, for example deleting files or installing programs. Before the agent runs one, it can ask you first. You see a card in the chat with the command and buttons.

The card offers the choices the agent gives:

- **Allow once**: run this command this one time.
- **Allow for this session**: allow commands like this for the rest of this chat.
- **Always allow**: allow commands like this from now on, on this server.
- **Deny**: do not run it. A reason you type is not passed to the agent yet.

If nobody answers within the wait time, the command is denied. The default wait is 10 minutes. You can change it (see Approval mode below).

To skip these cards in one chat, turn on **Bypass** in that chat. See [Bypass](agents-and-missions.md#bypass).

### Approval mode

Choose how often the agent asks, on the server page:

- **Smart** (default): a second model checks each risky command. Routine work goes ahead; anything risky is sent to you.
- **Manual**: you are asked for every risky command.
- **Off**: the agent does not ask. A short list of dangerous commands (such as wiping the disk) is always blocked anyway.

On the same tab you can set how long a card waits for you, in seconds. **Not built yet:** turning off the **Always allow** button. It is still offered.

### Root actions (system changes)

Some jobs need full control of the server, such as installing a program with apt, setting up a website with nginx and an HTTPS certificate, opening a port in the firewall or starting a system service. The agent never gets full control of your server.

Instead, it asks for each system change on its own card, marked as a **system change**. The card shows exactly what will run. These cards only have **Allow once** and **Deny**, never "Always allow". Only a fixed list of actions is possible: installing or removing packages, starting or stopping allowed services, nginx websites, HTTPS certificates, firewall ports, and settings files in one Synus folder. Anything else is refused.

Read a system change card carefully before you approve it. Installing a package runs that package's own setup with full rights.

Installing a package asks you first on every server, as a system change, through the same approval-gated root helper (`synus-priv`) as the other actions here. There is no option that skips the card. The old `--allow-apt` installer flag is a deprecated no-op.

When you remove a server, the uninstaller also deletes the `synus-*.conf` nginx sites that this helper created, so a removed server leaves no Synus websites behind.

### Scheduled jobs

The agent can run jobs on a schedule, for example "every morning, check my website".

Open **Scheduled** to see, create, edit, pause and delete schedules, run one now, and see past runs. Each server has a **Scheduled** chat where the results of its jobs appear. If a scheduled job needs an approval, the card waits in that chat for you. You can choose to deny such steps instead.

## Telegram and Discord

You can chat with the agent on your server from Telegram or Discord as well as from Synus. This is off unless you set it up.

To set it up:

1. Create a bot. For Telegram, talk to @BotFather and send `/newbot`. For Discord, create an application and a bot in the Discord Developer Portal.
2. Copy the bot token.
3. On the server page, open the tab for chat apps (Telegram and Discord), paste the token and click **Save token**. The token is encrypted in your browser and sent only to this server.
4. Switch the platform on. The tab shows whether it is connected, and any error.

Anyone who can message your bot may be able to talk to your agent, so follow the pairing steps the tab shows to limit it to you. To stop, switch the platform off or remove the token.

## Other agent settings

Other tabs on the server page let you:

- see, install and remove **skills** on that server;
- pick the default **model**;
- turn **tool groups** on or off;
- read and edit the agent's **memory** (what it remembers about you and your work);
- see and delete past **sessions**;
- **not built yet:** allow or block **work from your other servers** (one server handing a task to another). The hub already has the setting; the panel does not show it yet.

## Health, logs and restart

Each server card shows whether it is online, plus CPU, memory and disk use.

On the server page you can also:

- see the agent and link versions, whether the agent is healthy, and the result of the last update;
- fetch diagnostics: recent logs and checks from the server, with one click. Passwords and keys are removed before they leave the server. Add them to a support request or issue report if you need help;
- click **Restart agent**. If the agent is working on a task, the restart waits until the task ends. The panel does not offer an immediate restart yet.

On the server itself you can use `sudo synus status`, `sudo synus logs`, `sudo synus restart` and `sudo synus doctor` (host checks, agent health and recent errors). `synus logs install` shows the install log.

## Apps the agent starts

Websites and other programs the agent starts with the `synus-app` helper keep running when the agent restarts or updates. Programs started any other way stop when the agent restarts.

## Automatic updates

Servers update themselves when a new version is out, and never while they are working on a task. To turn this off, open **Settings > Servers** and switch off **Update my servers automatically**. You can still update a server by hand.
