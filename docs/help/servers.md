# Servers

A server is your own Linux machine (a VPS you rent, for example) where the Synus agent can work. It is optional: Synus cloud works without one. Connect a server when you want the agent to run programs, keep project files, host websites or work on your own machine.

What you need:

- Ubuntu 22.04 or newer, or Debian 12 or newer. Other systems are not supported.
- An amd64 or arm64 machine.
- 2 GB of memory, or 1 GB plus swap. On a server with less than 2 GB, Synus adds 2 GB of swap (extra memory on disk) by itself during setup. You can switch this off.
- Internet access from the server. You do not need to open any ports.

Manage servers in **Settings → Servers**.

More about servers:

- [Managing the agent on a server](servers-managing.md): approvals, root actions, Telegram and Discord, schedules, logs, restart.
- [Server problems](servers-troubleshooting.md): failed installs, offline servers, "Your server is not ready".

## Add a server

Pick a **Connection method**.

**Run one command** (safest)

1. Enter a name and click **Get install command**.
2. Copy the command and run it in a terminal on your server.

You do not share any login with Synus this way. The command works once and expires after 30 minutes. If you are logged in as root, the command works as is. If you are not root, the command runs with `sudo`, so the server asks for your sudo password.

**Connect over SSH**

1. Enter a name, the server's address, the port (usually 22) and the username.
2. Choose a password or a private key. If you log in with a key as a normal user, you can also enter that user's sudo password.
3. Click **Connect**.

Your SSH login is kept in memory only, for at most 10 minutes, and dropped once the install starts. It is never saved.

Either way, you see the install progress live until the server shows **Online**. The first install can take several minutes.

### Install options

Open **Install options** before you start to choose extras. All of them are off by default except swap:

- **Install Docker**: lets the agent run containers. This gives the agent full control of the server, so only tick it if you need it.
- **Install browser libraries**: the system libraries a headless web browser needs, so the agent can use a browser.
- **Don't add a swapfile**: by default Synus adds 2 GB of swap when the server has less than 2 GB of memory.

System changes such as installing packages, nginx or the firewall are not install options. The agent does them later, and each one asks for your approval in chat.

For **Run one command**, the options you tick are added to the command Synus shows you.

You can change your mind later by running the install again (see [Server problems](servers-troubleshooting.md#retry-or-repair)).

## Check the fingerprints

There are two checks. They protect you from someone pretending to be your server.

1. **Host key (SSH only).** Before installing, Synus shows your server's fingerprint. On the server, run `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`, or look in your provider's console. Synus also shows the key type and the exact command to run for it. If it matches, tick **It matches** and click **Trust and install**.
2. **Server key.** After install, each server shows a key fingerprint. On the server, run `sudo synus fingerprint` (or `sudo synus-link pubkey --fingerprint`). The one-command install also prints it at the end. Confirm it once. Keys locked to your server, and website logins, are only sent to servers you have verified.

Synus remembers the confirmed key in this browser. On a new browser or computer, you confirm it once more.

If you ever see **This server's key changed**, Synus stops sending anything to that server. This is expected after a reinstall. If you did not reinstall, remove the server and start over.

## Model keys on a server

The agent on your server needs a model key, like Synus cloud does.

- **Keys set to Use on Synus.** Your server can use these without any extra setup. The key stays on Synus; your server sends its model requests through Synus. A brand-new server works straight away if you already have such a key.
- **Keys set to Locked to my server.** The key is sent only to that server, encrypted so that only the server can open it. Model requests then go straight from your server to the provider, not through Synus. See [Model keys](model-keys.md#where-your-key-is-kept).

After you verify a new server, Synus offers a step to add a key to it if it has none.

## Which server runs a message

Pick a server in the message box, or leave it on **Auto**.

- A chat in a project always uses the project's server.
- Once a chat has run on a server, its next messages stay on that server. The server picker shows it as locked.
- Otherwise Auto picks the least busy online server whose agent is working and that has a model key.
- Servers with less than 2 GB free disk, or more than 90% of memory in use, are skipped.

**If your server is not ready.** Synus never moves your work to Synus cloud without asking. If the server you chose is offline, still installing, updating, or has no model key, you see **Your server is offline** (or **installing**, and so on) with two buttons:

- **Run in Synus cloud this time**: runs only this message on Synus cloud. It needs a key set to **Use on Synus**. Synus cloud has no shell and cannot reach your server's files.
- **Wait**: keeps the message until the server is back.

If you have no server at all, Synus cloud runs your messages when you have a key set to **Use on Synus**.

## Talking to the agent while it works

On a server, as on Synus cloud, you can send another message while a task runs. The agent reads it at its next step. If the agent needs to ask you something, a question card appears in the chat; type your answer there.

For approvals ("May I run this command?"), see [Managing the agent](servers-managing.md#approvals).

## Files

Files you attach to a message are copied to the server before the agent starts: into the project's folder for a project chat, or into `~/synus/inbox/<task>` for a quick chat. Files the agent makes on the server come back to the chat as file cards you can preview and download, like on Synus cloud.

## Automatic updates

Your servers update themselves with each new Synus release. You do not need to do anything.

On each server, Synus:

1. Downloads the new version and checks it against its checksum before installing.
2. Installs it next to the old one and runs a health check.
3. If the new version fails, switches back to the previous version and reports the problem.

Up to five servers update at the same time. If a version fails on a server, that server waits for the next release before trying again. You can click **Update** on an online server to update it now.

An update does not start while the agent is working on a task on that server: Synus knows the server is busy, and the update waits until the task ends. There is no setting to turn automatic updates off yet.

## Removing a server

Click **Remove** on the server card. If the server is online, Synus uninstalls the agent from it. Keys locked to that server can no longer be used there.

To uninstall by hand on the server, run `sudo synus uninstall`. If the `synus` command is gone, run `curl -fsSL https://<your Synus address>/uninstall.sh | sudo bash`.
