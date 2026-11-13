# Troubleshooting

Find your message or symptom below. Messages are shown as Synus displays them, with the error code in brackets where there is one.

## Connectors

### A connector says "Needs sign-in"

The connector's access has expired or was revoked. In **Settings → Connectors**:

- For **Google** and **GitHub**, click **Reconnect** next to the connector.
- For any other connector, click **Disconnect**, then **Connect** again.

Google connections made while Synus's Google app is in testing mode expire after 7 days. Reconnect when it happens. This is a Google rule, not a Synus bug.

### Google says the app is unverified

When you connect Google, you may see **"Google hasn't verified this app."** This is expected while Synus's Google app is in testing mode. Click **Continue**, then allow the permissions you chose.

If Google says access is blocked, or shows **Error 403: access_denied**, your Google account is not on the list of testers. Ask the person who runs your Synus to add it.

### The sign-in link expired ([invalid_state])

You took too long, or opened the sign-in link in a different browser. Start again from **Connect**.

### An approval timed out

The action did not happen, because nobody answered the approval card within 10 minutes. The agent tells you so, and the task carries on. Ask again, and approve the card when it appears.

### Denied an action by mistake

Denying an action stops it, and the agent will not retry it. Ask again if you still want it done, and approve the card this time.

## Tasks and limits

### Too many tasks running at once ([too_many_runs])

Each account can run at most two tasks on Synus at the same time. Wait for one to finish, or stop one, then send your message again.

To add to a task that is already running, write in the same chat. That message goes to the running task and does not start a new one.

### Task stopped after a restart

If Synus restarted while a task on Synus was running, the task is marked **stopped**. Send the request again.

### Task stopped after 30 steps, or after 20 minutes

The task was too big for one run. Ask for a smaller piece of work, or split it into several messages. For bigger jobs, connect a [server](servers.md).

### Storage is full ([quota_exceeded])

Your uploaded files use up your 500 MB total. Delete old files, then upload again.

### File is too large ([file_too_large])

Each file can be up to 20 MB. Split the file or export a smaller version.

### "Connection dropped, retrying"

The link to the model provider broke during the answer. Synus tries again on its own, up to 3 times, so you usually do not need to do anything. If all tries fail, the task is marked failed but keeps the text it already got. Send the message again, or pick another model. See [Chats](chats.md#when-the-connection-drops).

### Messages from the model provider

| Message | What to do |
|---|---|
| The model provider rejected the API key. | Check the key in **Settings → Models**. Paste a fresh key if needed. |
| The model provider is rate limiting this key, or its quota is used up. | Wait a while, or check billing on your provider's site. |
| The model provider did not answer in time. | Try again in a few minutes. |
| The model request failed. | Try again. If it keeps failing, check the key and the model name. |
| Choose a model. ([model_required]) | Pick a model, or set a default model for the key. |
| Add a model key first. ([no_model]) | Add a key in **Settings → Models**, set to **Use on Synus**. |
| This model key cannot be used on Synus. ([model_unavailable]) | The key is a locked key, or it cannot be used on Synus. Add a key set to **Use on Synus**. |

## Files and images

### The model can't see images

The agent answers, but starts its reply with this note:

> Note: this model can't see images, so I answered without them. Pick a vision model (e.g. claude-opus-5-5, gpt-*o, gemini) to have images read.

Some models cannot see pictures. In **Settings → Models**, or in the model list, pick a model that can, such as Claude Opus 5.5, a GPT model or a Gemini model. Then send your message again with the image attached.

If the agent still cannot see your picture:

- **Too many images**: a message can include up to 4 images. Send the rest in a second message.
- **Too large**: "the image is too large (over 40 megapixels)". Take a smaller screenshot or crop the picture.
- **Not a supported picture**: use PNG, JPG, GIF, WebP, BMP or TIFF. Photos saved as HEIC (the default on many iPhones) must be exported as JPG first.

### A web page preview looks broken or empty

Previews run in a sealed box that cannot reach the network or your account. A page that loads data or scripts from the internet will be missing those parts. Images and fonts from `https://` addresses still show. Click **Download** and open the file in your browser to see it fully. See [Chats](chats.md#web-pages-are-kept-apart).

### Audio or video is too large

Audio and video files can be up to **25 MB** for transcription. The agent says:

> file is larger than the 25 MB transcription limit ...

Split the recording into shorter parts and attach each one, or export it at a lower bitrate (for example, as `mp3` or `m4a`). Then send it again.

Other transcription messages:

- **"transcription needs an OpenAI or Groq key"**: add an OpenAI or Groq key in **Settings → Models**. Transcription uses your own key.
- **"can't read this video's audio"**: the provider could not read the video's sound track. Export the audio as `mp3` or `m4a` and attach that instead.
- **"the provider returned an empty transcript"**: no speech was found. Check that the recording has audible speech.

### File type not supported

The agent says:

> cannot read "name.ext": unsupported file type

It can read the types listed in [Files and tools](files-and-tools.md#reading-files). To use a file it cannot read, save or export it to a supported format:

- Older Office files (`.doc`, `.ppt`, `.xls`): save as `.docx`, `.pptx` or `.xlsx`.
- Spreadsheet data: save as `.csv` or `.xlsx`.
- Pictures: use PNG, JPG, GIF, WebP, BMP or TIFF.
- Audio: use `mp3`, `m4a`, `wav`, `webm`, `ogg`, `flac` or `mp4`.

## Servers and projects

### No server available ([no_server_available])

Synus had nowhere to run your message. Fix one of these:

- Add a model key set to **Use on Synus** in **Settings → Models**, or
- Connect a server in **Settings → Servers**, and make sure it is online and has a model key.

Servers that are almost out of disk (under 2 GB free) or memory (over 90% used) are skipped.

### This project lives on another server ([project_pinned])

You picked a different server than the project's. Use **Auto**, pick the project's server, or move the project first.

### Project busy ([project_busy])

You tried to move a project while a task is running or queued. Wait for it to finish or stop it, then try again.

### Queued task not starting

A queued task starts when the project's current task ends. If it seems stuck, stop the running task, or send another message to the project.

### Server offline

- Check that the machine is running and has internet access.
- On the server, run `sudo systemctl status synus-link`. Restart it if needed with `sudo systemctl restart synus-link`.
- A task that was running when the server went offline stays running until the server comes back, and it can hold up its project's queue.

### This server's key changed

Expected if you reinstalled. If not, remove the server and connect it again. See [Servers](servers.md#check-the-fingerprints).

### Installer messages

| Message | What to do |
|---|---|
| `run as root (use sudo)` | Run the command with `sudo`. |
| `unsupported OS ...: Ubuntu/Debian only` | Use an Ubuntu or Debian server. |
| `unsupported CPU architecture` | Use an amd64 or arm64 server. |
| `systemd is required` | Use a standard Ubuntu/Debian install, not a minimal container. |
| `join token missing` | Copy the whole command again from **Run one command**. |
| Token rejected or expired | The command works once and lasts 30 minutes. Get a new one. |
| `hub URL must start with https://` | Copy the command exactly as shown. |
| `sha256 mismatch` | The download was damaged or changed. Run the command again. |
| `the agent did not become healthy` | Run `journalctl -u synus-agent` on the server to see why, then retry. |

For SSH installs, also check the host, port, username and password or key, and that the fingerprint you confirmed matches your server.

## Model keys

### Key test failures

- **Wrong or expired key**: paste a fresh key from your provider.
- **No credit or quota**: check billing on your provider's site.
- **Wrong API style**: switch back to the default for your provider.
- **Custom base URL fails**: it must start with `https://`, usually ends in `/v1`, and must be reachable from the internet.
- **Model not found**: pick a model from the list after a successful test.

After a failed test, Synus removes the key again. Paste it again once you have fixed the problem.
