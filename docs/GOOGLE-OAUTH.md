# Setting up Google (and GitHub) sign-in for Synus connectors

This guide is for the person who runs the Synus hub. It walks you through
creating your own Google "OAuth app" so Synus users can connect Gmail, Google
Calendar and Google Drive. It also covers the shorter GitHub setup at the end.

You do not need to be a developer. Allow about 20 minutes. You need:

- A Google account. A personal Gmail account works.
- Your Synus hub running on Coolify at a public `https://` address. In this
  guide that address is `<domain>`, for example `synus.example.com`.
- Access to the Coolify dashboard so you can change environment variables.

> Google renamed its console pages in 2025. The old "OAuth consent screen" is
> now called **Google Auth Platform**, with tabs named **Branding**,
> **Audience**, **Data Access** and **Clients**. If your screen looks a little
> different from what is described here, look for those names.

---

## Part 1: Google

### Step 1. Create a Google Cloud project

1. Open <https://console.cloud.google.com/> and sign in.
2. Click the project picker at the top of the page (next to the Google Cloud
   logo), then click **New project**.
3. Name it `Synus` and click **Create**. You do not need an organization or a
   billing account for this.
4. Make sure the new `Synus` project is selected in the project picker before
   you continue.

### Step 2. Turn on the Gmail, Calendar and Drive APIs

1. Go to **APIs & Services > Library**
   (<https://console.cloud.google.com/apis/library>).
2. Search for each of these, open it and click **Enable**:
   - **Gmail API**
   - **Google Calendar API**
   - **Google Drive API**

Only enable the ones you plan to offer. You can come back and enable more later.

### Step 3. Set up branding (the screen users see when they connect)

1. Go to **Google Auth Platform**
   (<https://console.cloud.google.com/auth/overview>). If you see a
   **Get started** button, click it.
2. Fill in **App information**:
   - **App name:** `Synus`
   - **User support email:** your email address.
3. **Audience:** choose **External**. "Internal" only works for Google
   Workspace organizations and only lets users inside that organization connect.
4. **Contact information:** your email address. Google sends notices about the
   app here.
5. Accept the Google API Services User Data Policy and click **Create**.
6. Open the **Branding** tab and fill in the rest:
   - **Application home page:** `https://<domain>`
   - **Application privacy policy link:** `https://<domain>/privacy`
   - **Application terms of service link:** `https://<domain>/terms`
   - **Authorized domains:** add your domain without `https://` and without a
     path, for example `example.com`. Google wants the top-level part you own,
     so for `synus.example.com` you add `example.com`.
   - Click **Save**.

Open the privacy and terms links in a browser before you save. Google checks
them during verification, and they must load without a login.

### Step 4. Add the permissions (scopes) Synus asks for

1. Open the **Data Access** tab and click **Add or remove scopes**.
2. Tick the scopes you want to offer. Synus knows about these seven:

| Scope | What Synus uses it for | Google's category |
|---|---|---|
| `.../auth/gmail.readonly` | Search and read email | **Restricted** |
| `.../auth/gmail.compose` | Create email drafts | **Restricted** |
| `.../auth/gmail.send` | Send email | Sensitive |
| `.../auth/calendar.events` | List, create and edit calendar events | Sensitive |
| `.../auth/calendar.readonly` | List calendar events | Sensitive |
| `.../auth/drive.readonly` | Search and read any file in Drive | **Restricted** |
| `.../auth/drive.file` | Upload files, and access only files Synus created or the user picked | Not sensitive |

`...` stands for `https://www.googleapis.com`. Synus also always asks for
`openid` and `email`, which are basic and need no review. They only show which
Google account was connected.

3. Click **Update**, then **Save**.

What the categories mean:

- **Not sensitive:** no review needed.
- **Sensitive:** Google must check your app (called "app verification") before
  it can be used by the general public. This is free and usually takes a few
  days to a few weeks.
- **Restricted:** you need app verification *and* a paid yearly security audit.
  Part 2 explains this.

None of this matters while the app is in Testing mode (next step).

### Step 5. Keep the app in Testing mode and add yourself as a test user

1. Open the **Audience** tab. **Publishing status** should say **Testing**.
   Leave it that way for now.
2. Under **Test users**, click **Add users**, enter your own Google account's
   email address, and click **Save**. Add anyone else who will use Synus the
   same way.

Facts about Testing mode:

- You can list up to **100 test users**. A person who is not on the list cannot
  connect.
- Test users see a **"Google hasn't verified this app"** warning when
  connecting. That is expected. Click **Continue**.
- Access granted in Testing mode **expires after 7 days**. After that, the
  Synus connector stops working until the user clicks **Reconnect** in
  **Settings > Connectors**. This is a Google rule, not a Synus bug.

### Step 6. Create the OAuth client (the ID and secret)

1. Open the **Clients** tab and click **Create client**.
2. **Application type:** **Web application**.
3. **Name:** `Synus hub` (only you see this).
4. Leave **Authorized JavaScript origins** empty.
5. Under **Authorized redirect URIs**, click **Add URI** and enter exactly:

   ```
   https://<domain>/api/connectors/oauth/callback
   ```

   It must match exactly: `https`, no trailing slash, and the same domain your
   hub uses.
6. Click **Create**. A box shows the **Client ID** and **Client secret**.
   Copy both now. Google may not show the secret again, and you would have to
   create a new one.

Treat the client secret like a password. Do not paste it into chats, issues or
git.

### Step 7. Give the ID and secret to Synus in Coolify

1. In Coolify, open your Synus hub application, then **Environment Variables**.
2. Add these two variables:

   ```
   SYNUS_GOOGLE_CLIENT_ID=<the Client ID, ends in .apps.googleusercontent.com>
   SYNUS_GOOGLE_CLIENT_SECRET=<the Client secret>
   ```

3. Make sure the hub's public address is known. Coolify usually sets it for
   you. If it does not, also set `SYNUS_PUBLIC_URL=https://<domain>`. The
   redirect URI Synus sends to Google is built from this address, so it must
   match Step 6.
4. Click **Redeploy** (or **Restart**). Synus reads these variables only when
   it starts.

The Google connector stays hidden until both variables are set.

### Step 8. Test it

1. Sign in to Synus with the account that belongs to your Google test user.
2. Go to **Settings > Connectors** and click **Connect** on Google.
3. Pick permissions, for example Calendar only, and continue.
4. Google shows the unverified-app warning. Click **Continue**, then allow the
   permissions.
5. You land back in **Settings > Connectors**, and Google shows as connected
   with your email address.
6. Ask the agent something like "What is on my calendar tomorrow?" to check
   that it works.

If it fails:

| What you see | Likely cause |
|---|---|
| Google says `Error 400: redirect_uri_mismatch` | The redirect URI in Step 6 does not exactly match `https://<domain>/api/connectors/oauth/callback`. Check the domain, `https`, and trailing slashes. |
| Google says `Error 403: access_denied`, or that the app is in testing | Your Google account is not in the **Test users** list (Step 5). |
| The Connect button for Google is missing | The two variables are not set, or you did not redeploy (Step 7). |
| Back in Synus with `error=invalid_state` | The connect attempt timed out or was opened in another browser. Start again from **Connect**. |
| It worked last week and now fails | The 7-day Testing-mode expiry. Click **Reconnect**. |
| `... API has not been used in project ...` | That API is not enabled (Step 2). |

---

## Part 2: Opening Google connectors to the public

Testing mode is fine for you and up to 100 people you list by hand. To let
anyone connect without the warning or the 7-day expiry, you switch
**Audience > Publishing status** to **In production** and pass Google's review.
What that review involves depends on the scopes you request.

### Sensitive scopes: app verification

This applies to `gmail.send`, `calendar.events` and `calendar.readonly`.

- Submit for verification from the **Verification Center** in Google Auth
  Platform.
- Google checks that you own the domain (verify it in Google Search Console),
  that the home page, privacy policy and terms are public and describe how
  Synus uses Google data, and that each scope is justified.
- You usually also record a short demo video showing the connect screen and
  each feature that uses each scope.
- It is free and typically takes a few days to a few weeks, depending on how
  much back-and-forth there is.

### Restricted scopes: verification plus a paid security audit

This applies to `gmail.readonly`, `gmail.compose` and `drive.readonly`.

- Everything from app verification, plus a yearly **security assessment**
  under Google's **CASA** (Cloud Application Security Assessment) program,
  done by a Google-approved third-party lab.
- Synus stores tokens and reads mail and files on your server, so the
  assessment applies.
- It costs money and time. Lab prices change, but expect hundreds to a few
  thousand US dollars per year, several weeks of work, and a renewal every
  12 months. Check current prices with the approved labs before you commit.
- Until you pass, you can keep these scopes in Testing mode.

Note that if you publish to production without being verified, users still see
the warning, and Google caps the app at 100 users in total. Publishing does
not get around the review.

### The cheaper path (recommended to start)

1. Offer only the scopes that do not need the audit:
   - `calendar.events` (or `calendar.readonly`), which is sensitive and needs
     app verification only.
   - `drive.file`, which is not sensitive and needs no review. It lets Synus
     upload files and work with files it created or that the user opened with
     it, but it cannot browse the user's whole Drive.
2. Remove `gmail.*` and `drive.readonly` from **Data Access** in your
   production app, then submit for verification.
3. If you still want Gmail, keep it for yourself and a few people. Create a
   **second** Google Cloud project that stays in Testing mode with the Gmail
   scopes and its own test users. Or accept the CASA cost later when demand
   justifies it.

Synus asks only for the scopes the user ticks when connecting, so a user who
picks Calendar only never triggers the Gmail consent.

---

## Part 3: GitHub (short version)

GitHub's OAuth apps need no review and have no test-user limit.

1. On GitHub, go to **Settings > Developer settings > OAuth Apps** and click
   **New OAuth App**. For an organization, use the organization's
   **Settings > Developer settings > OAuth Apps** instead.
2. Fill in:
   - **Application name:** `Synus`
   - **Homepage URL:** `https://<domain>`
   - **Authorization callback URL:**
     `https://<domain>/api/connectors/oauth/callback` (the same path as for
     Google)
   - Leave **Enable Device Flow** unticked.
3. Click **Register application**.
4. Copy the **Client ID**, then click **Generate a new client secret** and
   copy the secret. GitHub shows the secret only once.
5. In Coolify, add:

   ```
   SYNUS_GITHUB_CLIENT_ID=<Client ID>
   SYNUS_GITHUB_CLIENT_SECRET=<client secret>
   ```

6. Redeploy, then connect GitHub from **Settings > Connectors**.

Synus asks for the `repo` scope by default. That gives full access to the
user's public and private repositories. Users who only want public repositories
can pick `public_repo` instead.

---

## Rotating or revoking secrets

- **Google:** in **Clients**, open the client and add a new secret, update
  `SYNUS_GOOGLE_CLIENT_SECRET` in Coolify, redeploy, then delete the old
  secret.
- **GitHub:** generate a new client secret, update
  `SYNUS_GITHUB_CLIENT_SECRET`, redeploy, then delete the old one.
- Existing user connections keep working after a secret rotation, as long as
  the client ID stays the same.
