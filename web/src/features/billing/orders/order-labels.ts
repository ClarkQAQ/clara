export const purchaseKindLabels = {subscription: '购买订阅', recharge: '余额充值'}
export const orderKindLabels: Record<string, string> = {...purchaseKindLabels, redeem: '兑换码'}
export const orderStateLabels: Record<string, string> = {
  pending: '待支付', processing: '处理中', succeeded: '已完成', failed: '失败', canceled: '已取消', expired: '已过期',
}
export const refundStateLabels: Record<string, string> = {
  pending: '退款中', succeeded: '已原路退回', balance: '已退至余额', mixed: '已分笔退款',
}
export const operationLabels: Record<string, string> = {open: '开通订阅', renew: '续期', change: '更换档位'}

export const vibePay = 'alipay_vibe_pay'

export function paymentLabel(provider: string, sandbox: boolean) {
  if (provider === vibePay) return sandbox ? '支付宝 Vibe Pay（沙箱）' : '支付宝 Vibe Pay'
  return provider === 'debug' ? 'Debug 模拟支付' : provider
}
