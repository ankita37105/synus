# Env vault

The Env vault stores website logins the agent can use, for example to sign in and publish something for you. Find it in **Settings → Env vault**.

You need a connected, verified [server](servers.md). Logins are locked to your server: they are encrypted in your browser so only your server can unlock them. Synus cannot read them.

## Save a login

1. Enter the **Website** (for example `https://github.com`) and a **Label**.
2. Enter the **Username** and **Password**.
3. Optional: **Extra** for things like a backup code or API token.
4. Optional: a **Note for the agent**, for example "Use only for publishing releases".
5. If you have more than one server, choose which ones get it.
6. Click **Encrypt and save login**.

After saving, only the label and website are shown.

## Tips

- Use a separate account or a limited token where the site allows it.
- Use the note to tell the agent when it may use the login.
- Delete a login when you no longer need it. It is removed from your servers too.
