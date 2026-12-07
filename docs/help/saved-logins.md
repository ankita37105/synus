# Saved logins (Private Vault)

The Private Vault keeps your website logins safe. The agent uses them to sign in for you. Find your logins in **Settings → Vault**.

Your passwords are encrypted in your browser before they are saved. The agent can see a login's name, website and username. It cannot read the password. It can use the login to sign in.

**Your vault opens by itself whenever you are signed in.** There is no unlock step, no passphrase prompt and no Lock button. The same is true on every browser you sign in from. To make that possible, Synus keeps your vault key on the hub, sealed under the hub's master key, so the vault is no longer hidden from the people who run the hub. Anyone who is signed in as you can open it, so protect your account with a strong password and two-factor sign-in.

**New accounts never set a passphrase.** The first time you need the vault (opening Settings → Vault, a login card, saving a key), Synus creates it for you. There is nothing to type and no recovery code to keep. Signing in is the key. (If your hub has no master key configured, the older passphrase setup is shown instead.)

### Locked out of an old vault

If your vault was created with a passphrase on a browser you no longer have, and you have no passphrase or recovery code, the **Open your vault once** card also offers **Start a fresh vault**. It asks you to confirm, then deletes the old encrypted items (the card shows how many) and creates a new vault that opens whenever you are signed in. Logins that were already given to your servers stay on those servers; only the copies in the old vault are lost.

## When the agent asks for a login

Say the agent needs to sign in to a website and has no login saved. It shows a **login card** in the chat. The card asks for:

- **Website** (already filled in, you cannot change it)
- **Name** (for example "Proton - work")
- **Username or email**
- **Password**
- **2FA secret** (optional)

Then choose:

- **Save to vault.** Your login is saved. The agent carries on.
- **Skip.** Nothing is saved. The agent tells you it cannot finish that step.

The vault is already open when you are signed in, so you can fill in the form straight away. The one exception is an account that has not opened its vault since this change: the card then asks for your vault passphrase (or recovery code) once. After that it never asks again.

You only fill this in once. Next time the agent reuses the saved login.

Your password is never sent in the chat message. Only the login's name is.

## Use it on every server

A login saved from the card works on all your trusted servers. You do not need to save it again for each one.

## Several accounts for one website

You can save more than one login for the same website. For example, five accounts on proton.me.

To help the agent pick the right one:

- Give each login a clear name, like "Proton - work" or "Proton - shop".
- Make sure each one has its own username or email.
- Tell the agent which one you want, for example "use the work account".

If the agent cannot tell which to use, it asks you to choose.

To add another account for a website you already have, click **Add another account** in **Settings → Vault**. The website is filled in for you.

## When the agent creates an account for you

Sometimes a task needs a new account on a website. The agent can create it for you, even when the site asks for a password.

- The vault makes a strong password. The AI never sees it.
- The agent fills in the sign-up form and saves the new login to your vault before it goes on.
- You do not need to copy or remember the password. You can still look at it in Settings.

### Where to see it

Go to **Settings → Vault**. Logins are grouped by website. Each account shows its username or email, an **Added by the agent** label, the server that made it, the date, and why it was made. You can reveal or copy the password from there.

### Other servers

The new login works straight away on the server that made it. To use it on your other servers, open Synus in your browser. The vault opens by itself and your browser shares the login with your other servers, encrypted for each one.

### Several accounts on one website

Ask the agent for another account, and it creates one with a different email or username. You can also add one yourself (see above).

### Logins waiting

When your servers have saved new logins, your browser picks them up the next time the vault opens. If your account has not opened its vault since this change, a banner says: "N new logins from your servers are waiting." Open your vault once and they are saved. The banner only counts them. It does not show them.

### Stop the agent from creating accounts

To make the agent ask you first, add a permission rule: **create accounts = ask first**. The agent then checks with you before it signs up anywhere.

### Delete or revoke an agent-made login

Delete it in **Settings → Vault**, the same as any other login. This removes it from your servers too. Deleting the login does not close the account on the website. To close the account, use the website's own settings.

If a site rejects the password, the agent makes a new one and replaces the unused login. You do not end up with two.

### CAPTCHAs during sign-up

If a sign-up page shows a CAPTCHA, the agent stops and asks you to finish it. Complete it, then reply "done". The agent does not solve CAPTCHAs.

## CAPTCHAs

The agent does not solve CAPTCHAs. It does not use tools that solve them either.

If a site asks "verify you are human", the agent stops and asks you to finish the check. Complete it, then reply "done". The agent carries on.

## Edit or delete a login

1. Go to **Settings → Vault**.
2. Pick the login.
3. Change the name, website, username or password, or delete it.

Deleting a login removes it from your servers too.

## Troubleshooting

**"Saved, but not on this server yet"**
The login is saved but has not reached the server doing the work. Usually the server is not trusted yet.

1. Go to **Settings → Vault**.
2. Find the server and trust it.
3. Ask the agent to try again.

**The Save button is greyed out.**
Your account has not opened its vault since this change. Enter your vault passphrase (or recovery code) once on the card. After that the vault opens by itself, also on your other browsers. If it keeps asking, the hub has no master key configured; ask whoever runs your hub.

**The agent keeps asking for a login I saved.**
Check the website in the saved login. It must match the site the agent is using. Check that the server is trusted.

**The agent picked the wrong account.**
Rename your logins so they are easy to tell apart. Then tell the agent which one to use.

Still stuck? See [Troubleshooting](troubleshooting.md) and [Server problems](servers-troubleshooting.md).
