# Alipay Vibe Pay

Clara uses [Vibe Pay web payments](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/ai-web-app-payment-integration-guide.html) for manual top-ups, new subscriptions, renewals and tier changes. The provider ID is `alipay_vibe_pay`. The identifier `alipay` remains reserved for a separate standard Alipay integration. Both products use `alipay.trade.page.pay` and `FAST_INSTANT_TRADE_PAY`. The [Vibe Pay](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/api-list/async-notify-verify.html) and [standard web payment](https://opendocs.alipay.com/open/00dn7l.md) guides describe different notification defaults for closed and finished transactions.

## Configure a merchant

1. Use a deployment with `BILLING_CURRENCY=CNY` and retain its `SECRETS_CONFIG_KEY`. Enable computer website payments for the merchant and [bind the application](https://opendocs.alipay.com/open/0128wr.md). Configure RSA2 signing and obtain the merchant's seller ID and the Alipay public key for the application.
2. Open **Administration → Billing → Payment providers** at `/admin/payment-providers` through the public site. Create a named application. Choose sandbox or production and enter its App ID, seller ID, application private key and Alipay public key. The private key may use PKCS#1 or PKCS#8. The Alipay public key uses X.509 SubjectPublicKeyInfo. Paste PEM or the Base64 contents.
3. Check the displayed notification URL against the external origin. The [proxy](api.md#reverse-proxies-and-the-webui) must preserve the public host and scheme. The gateway must be able to POST to `/api/payments/alipay_vibe_pay/notify`. Each checkout sends that URL and the return URL `/settings/orders`.
4. Enable the application and select it as current. All accounts see one entry for the provider. Switching to another application changes new checkouts. An outstanding price preview must be refreshed after a switch. Disabling the current application pauses new Vibe Pay orders until an enabled application is selected.

Use the edit dialog to replace either key independently. Keys are encrypted with the deployment key and omitted from management responses and audit snapshots. To change the App ID, seller or environment, create a separate application. An existing order always uses its original application, even if disabled. Keep its keys usable for pending payments and future refunds. Recover the application records and orders together from an [installation backup](upgrades.md).

## Test the integration

| Environment | Gateway |
| --- | --- |
| Sandbox | `https://openapi-sandbox.dl.alipaydev.com/gateway.do` |
| Production | `https://openapi.alipay.com/gateway.do` |

Use the [sandbox](https://opendocs.alipay.com/open/00dn7o.md) application, keys and buyer account together. **Sandbox payments grant actual balance and subscription benefits in the selected Clara deployment.** Sandbox transactions support a single full refund. Test partial and repeated refunds with the signed HTTP fixtures in `internal/server/payments_test.go`.

For an end-to-end check, offer a 90 CNY top-up that credits 100 CNY. Pay once, return to **Settings → Orders**, then refresh the order. The order should show 90 paid and the balance history should contain one credit of 100. Repeat with a subscription, verify its expiration, and check the application and Alipay transaction number under **Administration → Orders**. To exercise a full refund, open checkout in an isolated sandbox deployment, change the offer price before completing the payment and inspect the original order's refund status. Select the production application when ready.

## Amounts and recovery

- The gateway accepts an exact payable amount from 0.01 to 100,000,000 CNY inclusive in whole cents. A price of 10.000 is valid. A price of 10.005 remains unchanged and Vibe Pay is unavailable. Credited amounts and usage charges retain ledger precision. A zero balance due grants the purchase directly.
- The [cashier link](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/api-list/alipay-trade-page-pay.html) uses the quote deadline, at most 15 minutes and potentially earlier at the end of a subscription. Alipay accepts a remaining lifetime of one minute to 15 days. With less than one minute left, refresh a new quote or finish closing the previous order. The deadline never extends on retry.
- The browser return identifies an order for refresh. A verified notification or a signed server query confirms payment. A timely payment can settle after delayed delivery. A late payment or a payment that conflicts with the current offer or subscription triggers a refund of the actual charge. Repeated notifications cannot grant the purchase twice.
- To resume or cancel, open the order in **Settings → Orders**. The server queries first and closes unpaid trades when required. A missing trade can still be opened while its link remains valid. If the outcome is unclear, refresh the original order. The background worker also checks outstanding orders on startup and every five seconds, processing successive batches of 100 until it reaches the end.
- Each refund follows the original payment. For 10.005 CNY owed on one payment, 0.005 goes to the Clara balance and 10 goes to Alipay. If the latter is definitively rejected, the balance receives the remaining 10 once. The [refund API](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/api-list/alipay-trade-refund.html) requires a three-second gap between requests on the same trade. Clara persists the attempt and waits at least ten seconds before [querying an uncertain result](https://aipay.alipay.com/docs/vibe-pay/ai-web-app-payment-qianyi/api-list/alipay-trade-fastpay-refund-query.html). A retry keeps the original refund request number. A timeout never triggers a duplicate balance credit.
- Both account deletion flows check eligibility first, close unpaid trades and settle receipts and refunds. If a transaction remains open the account is retained and the RPC returns `billing_payments_pending`. The worker continues settlement. Submit a new deletion request after settlement to delete the account.
