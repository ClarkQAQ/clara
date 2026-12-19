import { useState } from 'react'
import type { BillingPreferences } from '../../rpc/cloud/v1/billing_pb'
import { api } from '../../shared/api/api'
import { errorMessage } from '../../shared/errors/errors'
import { Dialog } from '../../shared/ui/dialog'
import { Switch } from '../../shared/ui/form-controls'
import { billingAmountPattern } from '../admin/system/admin-settings-values'
import { billingUnits } from './billing-display'

export type BillingOptions = 'topup' | 'debug'

export function AutomaticOptions({mode, currency, preferences: p, close}: {
  mode: BillingOptions; currency: string; preferences: BillingPreferences; close: () => void
}) {
  const available = p.providers.includes('debug')
  const [enabled, toggle] = useState(p.autoTopup)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const title = mode === 'topup' ? '自动充值' : '模拟支付设置'
  async function save(form: FormData) {
    const value = (key: string) => String(form.get(key) ?? '').trim()
    if (enabled && mode === 'topup' && billingUnits(value('target')) <= billingUnits(value('threshold'))) {
      setError('充值目标需高于余额阈值')
      return
    }
    setBusy(true)
    setError('')
    try {
      const change = mode === 'topup' ?
        {autoTopup: enabled, threshold: value('threshold'), target: value('target')} :
        {debugResult: value('result'), debugRefund: value('refund')}
      await api.updateBillingPreferences({section: mode, preferences: {...p, ...change}})
      window.dispatchEvent(new Event('billing-changed'))
      close()
    } catch (reason) {setError(errorMessage(reason))} finally {setBusy(false)}
  }
  return <Dialog title={title} close={close} closeDisabled={busy}>
    <form className="billing-options" onSubmit={event => {event.preventDefault(); void save(new FormData(event.currentTarget))}}>
      {mode === 'debug' ? <>
        <label>自动扣款结果<select name="result" defaultValue={p.debugResult}>
          <option value="succeeded">成功</option><option value="failed">失败</option><option value="processing">处理中</option>
        </select></label>
        <label>原路退款结果<select name="refund" defaultValue={p.debugRefund}>
          <option value="succeeded">成功</option><option value="failed">失败，退至余额</option><option value="pending">处理中</option>
        </select></label>
      </> : <>
        <Switch label={'开启' + title} disabled={!available && !enabled} checked={enabled} onChange={event => toggle(event.currentTarget.checked)} />
        {!available && <p className="subtle">暂无可用支付方式</p>}
        {enabled && available && <>
          <label>余额低于（{currency}）<input name="threshold" inputMode="decimal" pattern={billingAmountPattern} defaultValue={p.threshold} required /></label>
          <label>充值至（{currency}）<input name="target" inputMode="decimal" pattern={billingAmountPattern} defaultValue={p.target} required /></label>
        </>}
        {enabled && available && <p className="subtle">支付方式 · Debug 模拟支付</p>}
      </>}
      {error && <p role="alert" className="danger">{error}</p>}
      <div className="dialog-actions"><button type="button" className="chip" onClick={close}>取消</button>
        <button className="primary" disabled={busy || (enabled && !available)}>{busy ? '正在保存…' : '保存'}</button></div>
    </form>
  </Dialog>
}
