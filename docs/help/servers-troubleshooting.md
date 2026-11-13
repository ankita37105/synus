# Server problems

Fixes for the most common problems with your own server. For other errors, see [Troubleshooting](troubleshooting.md). For connecting a server, see [Servers](servers.md).

## The install failed

The server card shows a short reason and the last lines of the install log. Common reasons:

| What you see | What to do |
| --- | --- |
| Not enough memory | The server needs about 1 GB of memory. Leave swap on (the default) or use a bigger server. |
| Not enough disk space | At least 3 GB must be free. Free some space, or pick a bigger server. |
| Unsupported system | Use Ubuntu 22.04 or newer, or Debian 12 or newer, on amd64 or arm64, with systemd. |
| The package manager failed or is busy | The server may still be installing updates. Wait a few minutes, then click **Retry install**. Check the server can reach its package sources. |
| Could not download | The server could not reach Synus or a download site. Check its internet access (and any proxy), then retry. |
| The link did not connect | The agent software installed, but the server could not reach Synus within 90 seconds. Check a firewall or proxy that blocks outgoing HTTPS. |
| The join token was refused | The one-command install expires after 30 minutes and works once. Click **Retry install** to get a new command. |
| This server is registered with another Synus address | Add `--reregister` to the command and use a new install command. |
| The sudo password was rejected | Check the sudo password for that user, then retry. |
| The host key changed | The server you reached is not the one you confirmed. Do not continue unless you just rebuilt it. |
| The agent could not start | The server is connected but the agent is not running. Click **Repair**. |

The full log is on the server, in `/var/log/synus-install.log` (read it with `sudo synus logs install`, or `sudo less /var/log/synus-install.log`). Passwords and keys are removed from what Synus shows you. If the card shows no reason, run `sudo synus logs install` on the server to see why.

### Retry or repair

On a failed server card:

- **Retry install** starts the install again. For a one-command install, you get a new command to run on the server.
- **Repair** (SSH servers) connects again, checks the host key you already confirmed, and fixes the install in place. Your server's registration and keys are kept.

You can also run the install command again on the server yourself. It is safe to run more than once and keeps the existing registration. If the server was connected to a different Synus address, or you want a fresh start, add `--reregister` to the end of the command and use a new install command.

### The install is stuck

If an install stops reporting for 25 minutes, Synus marks it failed, with the reason `install_timeout`, so you can retry. You do not need to remove the server.

## Your server is offline

The server is not connected to Synus.

1. Check the server is running in your provider's console.
2. On the server, run `sudo synus status`. If the link is stopped, run `sudo synus restart link`.
3. Check that the server can reach the internet over HTTPS.

A task that was running when the server went offline carries on when the server comes back, if the server still runs it. A task that the server no longer runs is marked failed when the server reconnects without it, so it does not hold up the project's queue.

## "Your server is not ready"

You sent a message to a server that cannot take it right now. The message tells you why:

| Reason | Meaning | What to do |
| --- | --- | --- |
| Offline | The server is not connected. | See [Your server is offline](#your-server-is-offline). |
| Installing | The install has not finished. | Wait for it, or check [The install failed](#the-install-failed). |
| Updating | A new version is being installed. | Wait a minute. |
| Agent down | The server is connected, but the agent is not running. | Restart the agent from the server page, or click **Repair**. |
| No model key | The server has no key it can use. | Add a key set to **Use on Synus**, or a key locked to this server. See [Model keys](model-keys.md). |

Click **Run in Synus cloud this time** to run just this message on Synus cloud, or **Wait** to keep it for the server. Synus never moves your work to the cloud without asking.

## The agent is slow, stuck or acting strangely

- Restart the agent from the server page, or run `sudo synus restart agent` on the server.
- Fetch diagnostics from the server page, or run `sudo synus doctor` and `sudo synus logs agent -n 200` on the server.
- Check that the server is not out of memory or disk on its card.

## An update failed

The server goes back to the version it had before, on its own, and keeps working. It tries again when the next Synus version comes out. You can also click **Update** on the server card to try now. The server page shows the result of the last update.

## This server's key changed

Synus stops sending keys and logins to that server. This is expected after a reinstall. If you did not reinstall, remove the server and connect it again. See [Servers](servers.md#check-the-fingerprints).

## Telegram or Discord does not answer

On the server page, check the chat apps tab. It shows whether each platform is connected and the last error. Most often the bot token is wrong or was reset: paste a new one.
