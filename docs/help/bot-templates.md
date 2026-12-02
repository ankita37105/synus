# Bot templates

A template is a saved bot that you can add to Synus. It holds the bot's instructions, its memories, its routines and the connectors it uses. A template never holds secrets.

You can add a bot from the gallery, from a link or from a file. You can also share one of your bots as a template.

## Add a bot from the gallery

1. Open the user menu at the bottom of the sidebar and click **Templates**.
2. Browse the gallery, search, or pick a category.
3. Click a template to open it. Nothing is created yet.
4. Read the review, then click **Add bot**.

The review shows the instructions, the memories, the routines and the connectors. It also lists anything that could not be used as it is. For example, it lists skills that are not installed here, and connectors that this Synus does not know.

Routines start **off**. The success dialog lists them as **Off**. Turn a routine on from the bot's **Routines** tab. See [Routines](routines.md).

The dialog also lists the connectors you still need to set up. Click **Connect** to go to [Connectors](connectors.md).

A template's text was written by someone else. Read the instructions before you add it.

## Add a bot from a link or a file

- **Have a link?** On the Templates page, paste the template link, or its id, and click **Review**. Then add the bot as above.
- **Import file**: choose a template file in the `synus.bot/v1` format. Files can be up to 256 KB.

## Share one of your bots

1. Open the bot's **Settings** tab and click **Share as template**. For your default bot, you can also open **Templates** and click **Share a bot**.
2. Synus makes a card marked **Unpublished**. Only you can see it. Nothing is shared yet.
3. Choose who can add the bot:
   - **Public link**: click **Publish**. Synus makes a link. Anyone with the link can add the bot.
   - **Team**: type the email of a Synus account and click **Share**. Add as many people as you like. Only accounts with that exact email can add the bot. Click **Remove** next to a person to take them off.
4. For a public link, click **Copy link** and send it to someone. You can also click **Download file**.
5. To stop sharing a public link, click **Stop sharing**. The link stops working at once.

Click **View details** to see the template before you publish.

The card says what the template keeps. The list is the same everywhere you add a template:

| Included | Not included |
|---|---|
| Instructions | Passwords, keys and tokens |
| Starting memories (a count) | Chat history |
| Connectors you must connect yourself (a count) | Personal memories |
| Routines, turned off | Custom code and files |

What never goes into a template:

- **Secrets**, such as API keys, tokens, passwords and private keys. If Synus finds one, it refuses to share. Remove it from the bot, then click **Check again**.
- **Personal details**, such as email addresses and phone numbers in memories, your server ids, files and chat history. Synus removes these. It lists them under **Left out of the template**.

## New bot by chat

Use this when you would rather describe a bot than fill in a form.

1. Open **Templates** and click **New bot**.
2. Answer the questions: what the bot should do, when it should work, which apps it uses, and what it is called. You can type your own answers.
3. Read the proposal. Click **Edit** to change the name, shape, colour or instructions. Click **Create** to make the bot, or **Cancel** to drop it.

The new bot's routines start off, like any template.

For a quicker way with a single question, use **+** then **New bot** in the sidebar. See [Bots](bots.md#create-a-bot).
