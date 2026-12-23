import { locale, t } from '../../../shared/i18n'
import { useEffect, useState, type Ref } from 'react'
import type { BillingOverview } from '../../../rpc/cloud/v1/billing_pb'
import { api } from '../../../shared/api/api'
import { DisplayError } from '../../../shared/errors/errors'
import { PanelStatus } from '../../../shared/ui/forms/panels'
import { billingBalanceLabel, effectivePlan, nextBillingUpdate, planLabel } from '../../billing/billing-display'
import './account-usage.css'

async function loadOverview(signal: AbortSignal) {
  const {overview} = await api.getMyBillingOverview({}, {signal})
  if (!overview) throw new DisplayError(() => t('settings.noUsage'))
  return overview
}

function remainingLabel(value: number) {
  return `${value.toLocaleString(locale(), {maximumFractionDigits: 1})}%`
}

export function useSidebarBilling(open: boolean) {
  const [overview, setOverview] = useState<BillingOverview>()
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const request = new AbortController()
    setFailed(false)
    async function refresh() {
      try {
        const value = await loadOverview(request.signal)
        if (!request.signal.aborted) {setOverview(value);setFailed(false)}
      } catch {
        if (!request.signal.aborted) setFailed(true)
      }
    }
    void refresh()
    window.addEventListener('focus',refresh)
    window.addEventListener('billing-changed', refresh)
    return () => {
      request.abort()
      window.removeEventListener('focus', refresh)
      window.removeEventListener('billing-changed', refresh)
    }
  }, [open, attempt])
  useEffect(() => {
    if (!overview) return
    const sub = overview.subscription
    const now = Date.now()
    let delay = nextBillingUpdate(overview) - now + 100
    if (sub?.endsAt && !sub.active) {
      const retry = Number(sub.endsAt) - now + 6000
      if (retry > 0) delay = Math.min(delay, retry)
    }
    if (!Number.isFinite(delay)) return
    const timeout = setTimeout(() => setAttempt(n => n + 1), Math.min(2147483647, Math.max(1000, delay)))
    return () => clearTimeout(timeout)
  }, [overview])
  return {overview,error:failed ? t('common.loadFailed') : '',retry:()=>setAttempt(value=>value+1)}
}

export function UsagePopover({ref, open, manage, billing}: {ref: Ref<HTMLDivElement>; open: boolean; manage: () => void; billing:ReturnType<typeof useSidebarBilling>}) {
  const {overview,error,retry}=billing
  const plan = effectivePlan(overview)
  return <div ref={ref} id="usage-menu" className="usage-popover" role="group" aria-label={t('settings.quota')}
    data-open={open} inert={!open}>
    <div className="usage-popover-details">
      <PanelStatus busy={!overview && !error} error={error} refresh={retry} />
      {overview && <>
        <div className="usage-line usage-popover-source">
          <span>{t('settings.quotaSource')}</span><span>{plan && !plan.balanceOnly ? planLabel(overview) : t('app.balance')}</span>
        </div>
        <div className="usage-popover-values">
          {plan?.unlimited && <div className="usage-line"><span>{t('settings.planQuota')}</span><span>{t('library.unlimited')}</span></div>}
          {plan?.windows.map((window, index) => <div className="usage-line" key={index}>
            <span>{window.name}</span><span>{t('settings.remaining', { amount: remainingLabel(window.remainingPercent) })}</span>
          </div>)}
          <div className="usage-line"><span>{t('settings.balance')}</span><span>{billingBalanceLabel(overview.balance, overview.currency)}</span></div>
        </div>
      </>}
    </div>
    <hr />
    <button type="button" className="nav-row" onClick={manage}>{t('settings.usage')}</button>
  </div>
}
