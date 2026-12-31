import { t } from '../../../../web/src/shared/i18n'

export const purchaseKindLabels = {
  get subscription() { return t('billing.order.purchase') },
  get recharge() { return t('billing.activity.topup') },
}

export const orderKindLabels = (): Record<string, string> => ({...purchaseKindLabels, redeem: t('billing.redemptionCode')})
export const orderStateLabels: Record<string, string> = {
  get pending() { return t('billing.order.pending') },
  get processing() { return t('billing.status.processing') },
  get succeeded() { return t('billing.order.completed') },
  get failed() { return t('billing.status.failed') },
  get canceled() { return t('billing.status.canceled') },
  get expired() { return t('billing.order.expired') },
}

export const refundStateLabels: Record<string, string> = {
  get pending() { return t('billing.order.refundPending') },
  get succeeded() { return t('billing.order.refunded') },
  get balance() { return t('billing.order.refundedBalance') },
  get mixed() { return t('billing.order.splitRefund') },
}

export const operationLabels: Record<string, string> = {
  get open() { return t('billing.plan.subscribe') },
  get renew() { return t('billing.order.renew') },
  get change() { return t('billing.order.switch') },
}

export const vibePay = 'alipay_vibe_pay'

export function paymentLabel(provider: string, sandbox: boolean) {
  if (provider === vibePay) return sandbox ? t('billing.payment.sandbox') : t('billing.payment.alipay')
  return provider === 'debug' ? t('billing.payment.simulated') : provider
}
