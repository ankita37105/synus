# Files and tools

The agent has built-in tools. It uses them on its own when they help, and you see each step as it happens.

## Web search

The agent can search the web and use the results in its answer. No key or setup is needed.

## Reading pages

The agent can open a web page and read its text. Pages are limited to 2 MB. For safety, it cannot open private network or local addresses.

## Seeing images

Attach a picture and ask about it. The agent can see PNG, JPG, GIF, WebP, BMP and TIFF images. You can ask it to describe a photo, read the text in a screenshot, or compare two pictures.

- Large pictures are shrunk automatically, so you do not need to resize them first.
- You can attach up to 4 images in one message.
- Images over 40 megapixels are refused. Take a smaller screenshot or crop the picture.

Seeing images needs a **vision-capable model**, such as Claude Opus 5.5, a GPT model or a Gemini model. Not every model can see images. If yours cannot, the agent still answers, but it leaves the pictures out and tells you so. Pick a vision-capable model and send the message again. See [Troubleshooting](troubleshooting.md#the-model-cant-see-images).

## Creating files

Ask for a document and the agent makes a file you can download:

- Word (`.docx`)
- PowerPoint (`.pptx`), as a 16:9 slide deck
- PDF
- Excel (`.xlsx`), CSV (`.csv`) and Markdown (`.md`)
- Plain text (`.txt`) and HTML
- JSON, YAML, XML and SVG

Example: "Make a one-page PDF summary of this", "Build a five-slide deck on our Q3 results" or "Put these numbers in an Excel sheet."

Click **Preview** on a file to look at it in the chat first, then **Download** it when you are happy. See [Chats](chats.md#previewing-files).

## Reading files

Attach a file to a chat and the agent can read what is inside. It can read:

- **Office documents:** Word (`.docx`), Excel (`.xlsx`), PowerPoint (`.pptx`), and OpenDocument files (`.odt`, `.ods`, `.odp`)
- **PDF** files
- **Rich Text** (`.rtf`) and **EPUB** books
- **Email** files (`.eml`)
- **Text files:** `.txt`, `.md`, `.csv`, `.json`, `.yaml`, `.xml`, `.html`, `.log`, `.ini`, `.toml`, and source code and config files
- **Zip archives:** the agent lists the files inside the zip. It does not open them one by one.

Files that are not on this list cannot be read. See [Troubleshooting](troubleshooting.md#file-type-not-supported).

## Transcribing audio and video

Attach a recording and ask for a transcript. The agent turns the speech into text. You can use:

- Audio: `mp3`, `m4a`, `wav`, `webm`, `ogg`, `flac`
- Video: `mp4` (and `mpeg`). The agent transcribes the sound track.

Each file can be up to **25 MB**. Transcription uses **your own OpenAI or Groq key**, so the audio is sent to that provider and billed to your account there. Add the key in **Settings → Models**. Without one, the agent tells you that transcription needs an OpenAI or Groq key.

For a long recording, split it into parts or export it at a lower bitrate. For a video the provider cannot read, export the audio as `mp3` or `m4a` and attach that instead. See [Troubleshooting](troubleshooting.md#audio-or-video-is-too-large).

## Skills

The agent has a library of about 330 skills. A skill is a set of written instructions for a kind of job, such as writing a report or building a spreadsheet model. You do not need to pick one. Before it starts a task, the agent searches the library for a matching skill and follows it. You can see which skill it loaded in the task's steps.

Some skills need a server, for example to install software or run commands. Synus cannot do those on its own. The agent says so and suggests that you connect a server. See [Servers](servers.md).

## Uploading files

Attach files to a chat so the agent can use them. Images work the same way. See the sections above for what the agent can read.

| Limit | Size |
|---|---|
| Per file | 20 MB |
| Total per account | 500 MB |

Delete old files to free up space. An upload that would take you over the total is refused.

## Limits on Synus

These limits apply to tasks that run on Synus itself, not on your own server:

- Up to **30 steps** per task.
- Up to **20 minutes** per task. Time spent waiting for your approval does not count.
- Up to **2 tasks at a time** per account. A third task is refused until one of the two finishes. A message you send in a chat that is already working does not count as a new task. The running task picks it up. See [Chats](chats.md#sending-a-message-while-synus-is-working).

For bigger jobs, connect a [server](servers.md).

## Connected accounts

If you connect accounts such as Gmail, Google Calendar, Google Drive or GitHub, the agent can use them too. See [Connectors](connectors.md). Actions that change something ask for your approval first, unless your [permission rules](connectors.md#permission-rules) allow them.
