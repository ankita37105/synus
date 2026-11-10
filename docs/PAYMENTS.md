# Payments

Nexus sells credit through two hosted-checkout gateways. Both are dormant until configured.

| Gateway | Good for | Checkout | Charged in |
| --- | --- | --- | --- |
| Razorpay | UPI, cards, net-banking (India) | Payment Link (hosted page) | `NX_RAZORPAY_CURRENCY` (default INR) |
| NOWPayments | Crypto | Hosted invoice | USD |

## How it works

1. The client calls `POST /api/billing/checkout`. The hub stores a **pending order** with a server-side price and credit amount, asks the gateway for a hosted page, and returns `checkout_url`.
2. The buyer pays on the gateway's page.
3. The gateway calls the hub's webhook. The hub verifies the signature, checks provider, currency and amount against the stored order, then credits the balance in one SQLite transaction.

Orders live in the `payment_orders` table of `control.db`. Status is `pending`, `paid`, `failed` or `expired`.

## Enabling a gateway

A gateway is enabled only when **all** of its variables and `NX_PUBLIC_URL` are set. If it is partly configured, the hub logs a warning at boot (for example `razorpay disabled: missing NX_RAZORPAY_KEY_SECRET`) and leaves it disabled. With nothing set, the whole feature is off and checkout returns `503`.

`NX_PUBLIC_URL` is the https origin of nx-hub, for example `https://nexus.example.com`, with no trailing path. It builds the webhook URL and the buyer return URL (`<NX_PUBLIC_URL>/dashboard/billing?order=<id>`).

Check what is live:

```sh
curl -s https://nexus.example.com/api/billing/gateways -H "Authorization: Bearer $TOKEN"
```

### Razorpay

Variables:

| Variable | Notes |
| --- | --- |
| `NX_RAZORPAY_KEY_ID` | `rzp_test_...` first, `rzp_live_...` at launch |
| `NX_RAZORPAY_KEY_SECRET` | API key secret |
| `NX_RAZORPAY_WEBHOOK_SECRET` | Same value you enter on the dashboard webhook |
| `NX_RAZORPAY_CURRENCY` | Default `INR` |
| `NX_RAZORPAY_FX_RATE` | Units of the currency per 1 USD, for example `84`. Required if the currency is not `USD`. |

Prices are set in USD and converted at `NX_RAZORPAY_FX_RATE`, rounded up. Update the rate yourself as exchange rates move; it is not fetched automatically.

Setup, test mode first:

1. In the Razorpay dashboard, switch to **Test Mode** and generate API keys (`rzp_test_...`).
2. Go to **Settings -> Webhooks -> Add new webhook**.
   - URL: `<NX_PUBLIC_URL>/api/billing/webhook/razorpay`
   - Secret: a random string; use the same value for `NX_RAZORPAY_WEBHOOK_SECRET`
   - Events: `payment_link.paid`, `payment_link.expired`, `payment_link.cancelled`
3. Set the variables, redeploy, and confirm `razorpay` shows `enabled: true`.
4. Create a test order and pay it with Razorpay's test UPI/card details.
5. When done, repeat with Live Mode keys and a live-mode webhook (test and live webhooks are configured separately).

The hub verifies `X-Razorpay-Signature`, the hex HMAC-SHA256 of the raw body. Payment links stay payable for 24 hours.

### NOWPayments

Variables:

| Variable | Notes |
| --- | --- |
| `NX_NOWPAYMENTS_API_KEY` | Dashboard API key |
| `NX_NOWPAYMENTS_IPN_SECRET` | IPN secret from the dashboard |
| `NX_NOWPAYMENTS_SANDBOX` | `1` to use the sandbox API |

Setup, sandbox first:

1. Create a NOWPayments **sandbox** account and API key, and set `NX_NOWPAYMENTS_SANDBOX=1`.
2. In the dashboard (Store Settings), generate the **IPN secret** and set it as `NX_NOWPAYMENTS_IPN_SECRET`.
3. No dashboard callback URL is needed: the hub sets `ipn_callback_url` to `<NX_PUBLIC_URL>/api/billing/webhook/nowpayments` on every invoice.
4. Set the variables, redeploy, confirm `nowpayments` shows `enabled: true`, and pay a sandbox invoice.
5. For launch, use production keys, a production IPN secret, and unset `NX_NOWPAYMENTS_SANDBOX`.

The hub verifies `x-nowpayments-sig`, the hex HMAC-SHA512 of the key-sorted JSON body.

Status handling:

| `payment_status` | Result |
| --- | --- |
| `finished` | Order paid, credit granted |
| `failed`, `refunded` | Order marked failed |
| `expired` | Order marked expired |
| `partially_paid` and all other statuses | Ignored, no credit |

Invoices are priced in USD, so a buyer who sends too little crypto is not credited.

## Products and prices

Prices are fixed on the server. The credit is fixed when the order is created.

| `product_id` | Buyer pays | Credit |
| --- | --- | --- |
| `pack_starter` | US$5 | US$5 |
| `pack_plus` | US$20 | US$22 |
| `pack_pro` | US$50 | US$57.50 |
| `pass_lite` | US$10 | US$11 |
| `pass_studio` | US$40 | US$48 |

Passes are one-time purchases for now; there is no recurring billing. A custom `amount_microusd` between US$1 and US$1000 is accepted when no `product_id` is sent.

## Testing webhooks locally

The gateways must reach your hub over public https. Use a tunnel:

```sh
# Cloudflare Tunnel (no account needed for a quick tunnel)
cloudflared tunnel --url http://localhost:8642
# or: ngrok http 8642
```

1. Copy the `https://...` URL the tunnel prints and set it as `NX_PUBLIC_URL`, then restart the hub.
2. Razorpay: set the dashboard webhook URL to `<tunnel>/api/billing/webhook/razorpay`. A free quick tunnel URL changes on restart, so update the webhook each time.
3. NOWPayments: nothing to update; the callback URL is built from `NX_PUBLIC_URL` per invoice.
4. Register a user, call checkout, open `checkout_url`, pay with test credentials.
5. Watch `GET /api/billing/orders/{id}` change from `pending` to `paid` and `GET /api/billing/balance` increase.

No gateway yet? With `NX_DEV_FREE_CREDITS=1` and the gateway unconfigured, checkout grants credit instantly (HTTP `200`, `status: completed`). Local use only.

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| Checkout returns `503` | Gateway not configured. Check the boot log for a `... disabled:` warning; every variable plus `NX_PUBLIC_URL` must be set. |
| Checkout returns `502` | The provider rejected the request: wrong or wrong-mode API key, or (Razorpay) the account lacks Payment Links. The hub log has the provider's error body. |
| Checkout returns `429` | More than 20 checkouts in an hour for that user. |
| Webhook returns `401` | Secret mismatch. Razorpay: dashboard secret differs from `NX_RAZORPAY_WEBHOOK_SECRET`. NOWPayments: wrong IPN secret, or a proxy rewrote the body. |
| Webhook returns `400` | Malformed payload. |
| Webhook returns `500` | Storage error. The provider retries automatically; check disk space and the volume. |
| Paid, but order stays `pending` | The webhook never arrived or was ignored. Check the gateway's delivery log, the webhook URL and event selection, and that `NX_PUBLIC_URL` is reachable. For NOWPayments, `partially_paid` is ignored. |
| Paid, but no credit | The webhook's amount, currency or provider did not match the order. Nothing is credited on a mismatch. Check the hub log, compare with the order, and credit manually if the payment is genuine. |
| Test and live mixed up | Razorpay test keys need a test-mode webhook; live keys need a live-mode one. |

## Limitations

- **Refunds and chargebacks are not clawed back.** Credit already granted stays; reverse it manually.
- A late payment on an expired or failed order still credits, since the money arrived.
- A paid order never credits twice: settlement is a single idempotent SQLite transaction, so retried or duplicate webhooks are harmless.
- Razorpay prices follow a fixed `NX_RAZORPAY_FX_RATE` that you maintain.
- Passes are one-time purchases, not subscriptions.

## Selling from an external website

The operator plans to sell through a separate website later. That site can either:

- call the same checkout API with the buyer's session token (`POST /api/billing/checkout`) and redirect to `checkout_url`, or
- link buyers to the Nexus panel, which handles checkout and the return page.

Either way, credit is granted only by the verified webhook, so the website never has to be trusted with payment state.

See also: [API.md](API.md), [SECURITY.md](SECURITY.md), [DEPLOY.md](DEPLOY.md).
