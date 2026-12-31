import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { t } from '../../../web/src/shared/i18n'
import { useState } from 'react'
import type { BillingPreferences } from '../../../web/src/rpc/cloud/v1/billing_pb'
import { api } from '../../../web/src/shared/api/api'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { Switch } from '../../../web/src/shared/ui/form-controls'
import { billingAmountPattern } from '@clara/admin/web/system/admin-settings-values'
import { billingUnits } from './billing-display'

export type BillingOptions = 'topup' | 'debug'

export function AutomaticOptions({mode, currency, preferences: p, close}: {
  mode: BillingOptions; currency: string; preferences: BillingPreferences; close: () => void
}) {
  const available = p.providers.includes('debug')
  const [enabled, toggle] = useState(p.autoTopup)
  const [error, setError] = useErrorMessage()
  const [busy, setBusy] = useState(false)
  const title = mode === 'topup' ? t('billing.auto.topup') : t('billing.auto.testSettings')
  async function save(form: FormData) {
    const value = (key: string) => String(form.get(key) ?? '').trim()
    if (enabled && mode === 'topup' && billingUnits(value('target')) <= billingUnits(value('threshold'))) {
      setError(new DisplayError(() => t('billing.auto.invalidTarget')))
      return
    }
    setBusy(true)
    setError(undefined)
    try {
      const change = mode === 'topup' ?
        {autoTopup: enabled, threshold: value('threshold'), target: value('target')} :
        {debugResult: value('result'), debugRefund: value('refund')}
      await api.updateBillingPreferences({section: mode, preferences: {...p, ...change}})
      window.dispatchEvent(new Event('billing-changed'))
      close()
    } catch (reason) {setError(reason)} finally {setBusy(false)}
  }
  return <Dialog title={title} close={close} closeDisabled={busy}>
    <form className="billing-options" onSubmit={event => {event.preventDefault(); void save(new FormData(event.currentTarget))}}>
      {mode === 'debug' ? <>
        <label>{t('billing.auto.chargeResult')}<select name="result" defaultValue={p.debugResult}>
          <option value="succeeded">{t('billing.status.success')}</option><option value="failed">{t('billing.status.failed')}</option><option value="processing">{t('billing.status.processing')}</option>
        </select></label>
        <label>{t('billing.auto.refundResult')}<select name="refund" defaultValue={p.debugRefund}>
          <option value="succeeded">{t('billing.status.success')}</option><option value="failed">{t('billing.auto.refundFailed')}</option><option value="pending">{t('billing.status.processing')}</option>
        </select></label>
      </> : <>
        <Switch label={t('billing.auto.enable', {title})} disabled={!available && !enabled} checked={enabled} onChange={event => toggle(event.currentTarget.checked)} />
        {!available && <p className="subtle">{t('billing.auto.unavailable')}</p>}
        {enabled && available && <>
          <label>{t('billing.auto.threshold', {currency})}<input name="threshold" inputMode="decimal" pattern={billingAmountPattern} defaultValue={p.threshold} required /></label>
          <label>{t('billing.auto.target', {currency})}<input name="target" inputMode="decimal" pattern={billingAmountPattern} defaultValue={p.target} required /></label>
        </>}
        {enabled && available && <p className="subtle">{t('billing.auto.method')}</p>}
      </>}
      {error && <p role="alert" className="danger">{error}</p>}
      <div className="dialog-actions"><button type="button" className="chip" onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={busy || (enabled && !available)}>{busy ? t('common.saving') : t('common.save')}</button></div>
    </form>
  </Dialog>
}
