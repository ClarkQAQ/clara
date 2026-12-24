# Configure Alipay Vibe Pay

Clara uses [Vibe Pay web payments](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/ai-web-app-payment-integration-guide.html) for manual top-ups, purchases, renewals and tier changes on CNY installations. This integration is optional. See [subscriptions and balances](configuration.md#subscriptions-and-balances) to configure the offers themselves.

## Configure a merchant

1. Confirm `BILLING_CURRENCY=CNY` on the existing deployment. Keep its `SECRETS_CONFIG_KEY`. Enable computer website payments for the merchant, [bind the application](https://opendocs.alipay.com/open/0128wr.md) and configure RSA2 signing.
2. From the public site, open **Administration → Billing → Payment providers** (`/admin/payment-providers`). Add a named application and choose sandbox or production. Supply the App ID, seller ID, application private key (PKCS#1 or PKCS#8) and Alipay public key (X.509 SubjectPublicKeyInfo). Use PEM or the Base64 contents.
3. Confirm the displayed notification URL uses the public host and scheme. The [proxy](api.md#reverse-proxies-and-the-webui) must forward form POST requests to `/api/payments/alipay_vibe_pay/notify`. Checkout uses `/settings/orders` for the browser return.
4. Enable the application and make it current. This exposes one provider choice to accounts. Switching applications affects new orders and requires refreshing outstanding quotes. Disabling the current one pauses new checkouts until another is selected.

Replace individual keys in the edit dialog. Cloud encrypts them with the deployment key and omits them from responses and audit snapshots. Create a separate application to change the App ID, merchant or environment. Each order keeps using its original application even after disabling it. Retain its keys for settlement and refunds. Recover applications and orders together from an [installation backup](upgrades.md#back-up-the-installation).

## Test the integration

| Environment | Gateway |
| --- | --- |
| Sandbox | `https://openapi-sandbox.dl.alipaydev.com/gateway.do` |
| Production | `https://openapi.alipay.com/gateway.do` |

Match the [sandbox application](https://opendocs.alipay.com/open/00dn7o.md), keys and buyer account. **A sandbox purchase credits the selected Clara instance.** Use an isolated installation for this check.

| Exercise | Expected result |
| --- | --- |
| Configure a top-up priced at CNY 90 with CNY 100 credit. Pay once and refresh **Settings → Orders**. | The order shows 90 paid. Balance history shows one credit of 100. |
| Purchase a subscription. | Confirm its expiry and the app and trade number in **Administration → Orders**. |
| Start another checkout. Change the offer price before completing payment. | Inspect the original order for a full refund. |

A sandbox trade supports one full refund. The [signed local test fixtures](../../internal/server/payments_test.go) cover partial and repeated refunds without a gateway account.

```sh
go test ./internal/server -run '^TestVibePay'
```

## Amounts and recovery

- **Unavailable method.** Clara accepts a payable amount of 0.01 to 100,000,000 CNY inclusive in whole cents. `10.000` qualifies. `10.005` keeps its precision and makes this method unavailable. Usage and balance credits retain ledger precision. Zero due completes directly.
- **Expiring quote.** The [cashier link](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/api-list/alipay-trade-page-pay.html) shares the quote deadline, up to 15 minutes or the earlier subscription expiry. The provider lifetime range is one minute to 15 days. Below one minute, request another quote or finish closing the previous order. Retrying keeps the deadline.
- **Pending after return.** Refresh the original order. A verified callback or signed server query confirms payment. A timely payment may settle later. Duplicate notifications cannot grant a second credit. Late or conflicting payments trigger a refund of the actual charge.
- **Resume or cancel.** Use **Settings → Orders**. Cloud queries first and closes unpaid trades when required. A missing trade may still open before link expiry. The worker checks at startup and every five seconds, in successive batches of 100 through the last order.
- **Uncertain refund.** Each refund follows the original payment. For 10.005 CNY owed on one trade, 0.005 goes to balance and 10 to Alipay. A definitive rejection credits the remaining 10 once. The [refund API](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/api-list/alipay-trade-refund.html) requires three seconds between requests for a trade. Cloud records the attempt and waits at least ten seconds before [checking the outcome](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/api-list/alipay-trade-fastpay-refund-query.html). Retries keep the request number. A timeout alone triggers no extra credit.
- **Pending account deletion.** Both deletion paths check eligibility and settle payments and refunds first. On `billing_payments_pending` the account remains available while the worker continues. Request deletion again after settlement.

## Provider identifiers

Use `alipay_vibe_pay` in [the billing API](api.md#payments). The identifier `alipay` is reserved for standard Alipay. Both products use `alipay.trade.page.pay` and `FAST_INSTANT_TRADE_PAY`. Consult the matching [Vibe Pay callback guide](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/api-list/async-notify-verify.html) or [standard web payment guide](https://opendocs.alipay.com/open/00dn7l.md) for their different closed and finished transaction defaults.
