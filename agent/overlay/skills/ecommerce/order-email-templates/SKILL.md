---
name: order-email-templates
description: "Write and test transactional order emails (confirmation, shipping, refund, abandoned cart) in HTML and text. Use when a store needs order email templates."
version: 1.0.0
author: Synus
license: MIT
platforms: [linux]
metadata:
  hermes:
    tags: [ecommerce, email, transactional, order-confirmation, jinja2, mjml, woocommerce, medusa]
    related_skills: [store-setup-woocommerce-or-medusa, email-campaign, product-listing-copy, accessibility-audit]
---

# Order email templates

Use when the user's store needs transactional emails written, branded or fixed. Transactional emails are triggered by a customer's own action; marketing emails (newsletters, promos) belong to `email-campaign` and need opt-in.

## 1. Inputs to ask for
- Platform (WooCommerce, Medusa, Shopify, custom app) and how it sends mail (SMTP provider, API). This decides the final template format.
- Brand: logo URL (https), 1-2 colors, font preference, sender name and reply-to address, support contact, store address (often legally required in the footer).
- Policies as they actually are: shipping times, return window, refund method, tax display. Never invent policy text.
- Languages needed.

## 2. Standard set
| Template | Trigger | Must contain |
|---|---|---|
| order-confirmation | order paid/placed | order number, items, qty, prices, totals, tax, shipping address and method, payment method (last 4 only), support link |
| payment-failed / on-hold | payment issue | what happened, one clear action, no blame |
| shipping-confirmation | fulfilled | carrier, tracking number + link, items shipped, expected date |
| delivered / review-request | delivered + few days | thanks, optional review link (no incentive for positive reviews) |
| refund-issued | refund | amount, method, when it appears, items |
| order-cancelled | cancelled | reason if known, refund status |
| abandoned-cart | cart left (only where lawful and opted in) | items, return link, one reminder at most unless consented |
| password-reset / account-created | account events | expiring link, "ignore if not you" |

## 3. Procedure
1. Work in `~/synus/projects/<slug>/emails/` with `templates/`, `samples/`, `previews/`.
2. Write each email as `templates/<name>.html.j2` and `templates/<name>.txt.j2` (Jinja2). HTML rules: single-column table layout max 600 px, inline CSS (or MJML: `npx mjml in.mjml -o out.html`), web-safe font stack, real text not images, alt text on images, 14 px+ body, 44 px tap targets, dark-mode-safe colors, preheader text.
3. Put realistic fake data in `samples/default.json` (one long product name, a discount line, two quantities, a non-ASCII name). Never use real customer data in samples.
4. Render and lint:
   ```bash
   uv venv -q && uv pip install -q jinja2
   .venv/bin/python <this-skill-dir>/scripts/render_preview.py --templates templates --samples samples --out previews
   ```
   It fails on missing variables, missing text version, http links, missing alt text and size over the Gmail clip limit.
5. Visual check: open previews with Playwright at 375 px and 600 px and screenshot to `~/synus/outputs/<slug>/email-previews/`. Optional local SMTP catcher for end-to-end tests: `docker run -d -p 127.0.0.1:8025:8025 -p 127.0.0.1:1025:1025 axllent/mailpit`.
6. Port to the platform:
   - WooCommerce: copy `wp-content/plugins/woocommerce/templates/emails/*.php` into the child theme at `woocommerce/emails/` and edit there (never edit the plugin). Use Woo's variables (`$order->get_order_number()` etc.); set colors/logo in WooCommerce -> Settings -> Emails. Send test orders in payment test mode.
   - Medusa: add a notification provider module (SMTP via nodemailer, or the provider's module) and subscribers for `order.placed`, `order.fulfillment_created`, etc.; render the Jinja-equivalent markup in JS (e.g. react-email or handlebars).
   - Custom app: send the rendered HTML + text as `multipart/alternative`.
7. Deliverability: tell the user the exact SPF, DKIM and DMARC DNS records for their sending provider; DNS changes are theirs to make.

## 4. Definition of done
- Every template renders with the sample data, passes the lint script, and has a text version.
- Test emails received in at least Gmail and one other client; no broken images, no spam-folder landing (check headers for `spf=pass dkim=pass`).
- Totals in the email match the order in the store for one real test order.
- Copy is plain, specific and in the store's voice; one primary action per email.

## 5. Pitfalls
- Showing prices before discounts or without tax as the total; currency formatting per locale.
- Escaping: product names with `&` or `<` must be escaped in HTML (autoescape is on in the script).
- Promotional content in transactional emails can make them "marketing" under CAN-SPAM/GDPR rules; keep promos minimal or absent.
- Links to the admin panel or internal hosts; tracking links without https.

## 6. Safety
- Do not send emails to real customers, or turn on new templates in a live store, without the user's approval. Test with addresses the user controls or a local SMTP catcher.
- SMTP/API credentials come from the Env vault by label only; never print them or commit them. Never include full card numbers, passwords or reset tokens in logs.
- No spam: abandoned-cart and review emails only where the user has a lawful basis and an unsubscribe link; no buying lists. Legal footer requirements vary by country; this is not legal advice.
