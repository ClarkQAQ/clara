import { useEffect, useState, type Ref } from 'react'
import type { BillingOverview } from '../../../rpc/cloud/v1/billing_pb'
import { api } from '../../../shared/api/api'
import { DisplayError } from '../../../shared/errors/errors'
import { PanelStatus } from '../../../shared/ui/forms/panels'
import { billingBalanceLabel, effectivePlan, nextBillingUpdate, planLabel } from '../../billing/billing-display'
import './account-usage.css'

async function loadOverview(signal: AbortSignal) {
  const {overview} = await api.getMyBillingOverview({}, {signal})
  if (!overview) throw new DisplayError('用量概览不可用')
  return overview
}

function remainingLabel(value: number) {
  return `${value.toLocaleString('zh-CN', {maximumFractionDigits: 1})}%`
}

export function useSidebarBilling(open: boolean) {
  const [overview, setOverview] = useState<BillingOverview>()
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const request = new AbortController()
    setError('')
    async function refresh() {
      try {
        const value = await loadOverview(request.signal)
        if (!request.signal.aborted) {setOverview(value);setError('')}
      } catch {
        if (!request.signal.aborted) setError('读取失败，请重试')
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
  return {overview,error,retry:()=>setAttempt(value=>value+1)}
}

export function UsagePopover({ref, open, manage, billing}: {ref: Ref<HTMLDivElement>; open: boolean; manage: () => void; billing:ReturnType<typeof useSidebarBilling>}) {
  const {overview,error,retry}=billing
  const plan = effectivePlan(overview)
  return <div ref={ref} id="usage-menu" className="usage-popover" role="group" aria-label="额度"
    data-open={open} inert={!open}>
    <div className="usage-popover-details">
      <PanelStatus busy={!overview && !error} error={error} refresh={retry} />
      {overview && <>
        <div className="usage-line usage-popover-source">
          <span>额度来源</span><span>{plan && !plan.balanceOnly ? planLabel(overview) : '账户余额'}</span>
        </div>
        <div className="usage-popover-values">
          {plan?.unlimited && <div className="usage-line"><span>套餐额度</span><span>不限</span></div>}
          {plan?.windows.map((window, index) => <div className="usage-line" key={index}>
            <span>{window.name}</span><span>剩余 {remainingLabel(window.remainingPercent)}</span>
          </div>)}
          <div className="usage-line"><span>余额</span><span>{billingBalanceLabel(overview.balance, overview.currency)}</span></div>
        </div>
      </>}
    </div>
    <hr />
    <button type="button" className="nav-row" onClick={manage}>使用情况</button>
  </div>
}
