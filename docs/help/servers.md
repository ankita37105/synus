# Servers

A server is your own Linux machine (a VPS) where the agent can run. It is optional. Connecting one lets you lock keys to your own hardware, keeps project files there, and lets the agent work on your own machine.

Requirements: Ubuntu or Debian, systemd, amd64 or arm64.

Manage servers in **Settings → Servers**.

## Add a server

Pick a **Connection method**.

**Connect over SSH**

1. Enter a name, host, port (usually 22) and username.
2. Choose a password or a private key.
3. Click **Connect**.

Your SSH login is held in memory only, for at most 10 minutes, and dropped once the install starts. It is never saved.

**Run one command**

1. Enter a name and click **Get install command**.
2. Copy the command and run it in a terminal on your server.

You do not share any SSH login this way. The command works once and expires after 30 minutes.

Either way, you see install progress live until the server shows **online**.

## Check the fingerprints

There are two checks. They protect you from someone pretending to be your server.

1. **Host key (SSH only).** Before installing, Synus shows your server's SHA256 fingerprint. On the server, run `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`, or check your provider's console. If it matches, tick **It matches** and click **Trust and install**.
2. **Server key.** After install, each server shows a key fingerprint. On the server, run `sudo synus-link pubkey --fingerprint` (the one-command install also prints it at the end). Confirm it once. Locked keys and logins are only sent to servers you have verified.

If you ever see **This server's key changed**, Synus stops sending anything to that server. This is expected after a reinstall. If you did not reinstall, remove the server and start over.

## Multiple servers

You can connect as many servers as you like. Each card shows CPU, memory and disk use.

## Auto choice

When you send a message without picking a server, Synus chooses for you:

- If the chat belongs to a project, it uses the project's server.
- Otherwise it picks the least busy online server that has a model key.
- It skips servers with less than 2 GB free disk or more than 90% memory in use.
- With no usable server, it runs on Synus if you have a key set to **Use on Synus**.

## Automatic updates

Your servers update themselves with every new Synus release. You do not need to do anything.

On each server, Synus:

1. Downloads the new version and checks it against its checksum before installing.
2. Installs the new version alongside the old one and runs a health check.
3. If the new version fails, switches the server back to the previous version automatically and reports the problem to Synus.

Up to five servers update at the same time, so a large number of servers may take a little while. If a version fails on a server, that server waits for the next release before trying again.

You can also click **Update** on an online server to update it now.

## Removing a server

Click **Remove** on the server card. If the server is online, Synus uninstalls the agent from it. Keys locked to that server can no longer be used there.
