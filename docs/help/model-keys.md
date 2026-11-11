# Model keys

Synus uses your own API key from an AI provider to run the model. Add keys in **Settings → Models**.

## Providers

Pick one from the list: OpenAI, Anthropic, OpenRouter, Google, xAI, Groq, DeepSeek, Mistral, Together, Fireworks, Ollama, or **Custom** for any OpenAI-compatible service.

Together, Fireworks and Ollama work only with **Use on Synus**. The other providers, and Custom, can be used either way.

Set a **Default model**, or leave it blank to use the suggestion. After a successful test you can pick from the models your key can use.

## Where your key is kept

When you add a key, choose one of two options. You can have both kinds of key at the same time.

**Use on Synus (no server needed)**

- Works straight away, with no server.
- Sent over HTTPS and stored encrypted on Synus. Synus unlocks it in memory only, to run your requests. It is never shown again and never written to logs.
- This is the only option that works without a server.
- Trade-off: Synus itself can use the key on your behalf.

**Locked to my server**

- Needs a connected, verified [server](servers.md).
- Your browser encrypts the key so that only your server can unlock it. Synus passes the encrypted copy along but cannot read it.
- Synus keeps the encrypted copy only until your server confirms it has received it.
- Requests that use this key run on your server.
- Before your first locked key, check your server's key fingerprint (see [Servers](servers.md#check-the-fingerprints)).
- A locked key is not used for tasks that run on Synus itself. To chat without a server, keep at least one key set to **Use on Synus**.

If you have a verified server, **Locked to my server** is selected by default. Switch to **Use on Synus** if you want to chat without a server.

If privacy matters most to you, connect a server and choose **Locked to my server**.

## API style

Shown for keys used on Synus. The default already fits your provider. Change it only if you use a compatible gateway.

| API style | Use it for |
|---|---|
| OpenAI Chat Completions | Most providers and OpenAI-compatible gateways |
| OpenAI Responses | OpenAI's newer Responses API |
| Anthropic Messages | Anthropic, or gateways that speak the Anthropic format |

## Base URL

Needed for **Custom**, and for **Ollama** on Synus. Enter an address such as `https://api.example.com/v1`. It must start with `https://`. For keys used on Synus, it must also be reachable from the internet.

## Test key

Shown for keys used on Synus. **Test key** saves the key, checks that it works, and lists the models it can use. If the check fails, Synus removes the key again. If the test fails, see [Troubleshooting](troubleshooting.md#key-test-failures).

## Changing or removing a key

Paste a new key to replace it, or delete the key. Deleting a locked key also removes it from your servers. After saving, only the label is shown; the key itself is never displayed.
