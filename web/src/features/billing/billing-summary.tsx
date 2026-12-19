import { ChevronRight } from 'lucide-react'
import type { BillingOverview } from '../../rpc/cloud/v1/billing_pb'
import { formatAccountTime } from '../../shared/lib/account-time'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { SettingRow, SettingsGroup } from '../../shared/ui/forms/settings-components'
import { historyPages, statusLabels, type BillingData } from './billing-data'
import { billingAmountLabel, billingBalanceLabel, effectivePlan, planLabel } from './billing-display'
import type { BillingSection } from '../settings/settings-route'

function PlanRow({data: {overview, sub, renewalStatus}, action, open}: {data: BillingData; action: string; open: () => void}) {
  const {timezone} = usePreferences()
  const renew = renewalStatus === 'enabled'
  const end = sub?.endsAt ? formatAccountTime(sub.endsAt, timezone, {dateStyle: 'long'}) : ''
  const description = sub ? (end ? '你的套餐将于 ' + end + (renew ? ' 自动续订' : ' 到期') : '永久') :
    overview.subscription && overview.subscription.name + ' · 已结束'
  return <SettingRow label={planLabel(overview) || '未订阅'} description={description}>
    <button type="button" className="chip" onClick={open}>{action}</button>
  </SettingRow>
}

function Balance({overview}: {overview: BillingOverview}) {
  return <span title={billingAmountLabel(overview.balance, overview.currency)}>{billingBalanceLabel(overview.balance, overview.currency)}</span>
}

export function BillingSummary({data, manage, viewPlans, topup, redeem, select}: {
  data: BillingData; manage: () => void; viewPlans: () => void; topup: () => void; redeem: () => void; select: (tab: BillingSection) => void
}) {
  const canManage = data.sub || data.preferences.autoRenew
  return <div className="billing-summary">
    <SettingsGroup>
      <PlanRow data={data} action={canManage ? '管理' : '查看套餐'} open={canManage ? manage : viewPlans} />
    </SettingsGroup>
    <SettingsGroup title="余额" actions={<>
      <button type="button" className="chip" onClick={redeem}>兑换码</button>
      <button type="button" className="chip" onClick={topup}>充值</button>
    </>}>
      <SettingRow label={<Balance overview={data.overview} />} />
    </SettingsGroup>
    <SettingsGroup title="交易记录">
      {historyPages.map(item => <button type="button" className="billing-history-link" key={item.id} onClick={() => select(item.id)}>
        {item.label}<ChevronRight />
      </button>)}
    </SettingsGroup>
  </div>
}

export function UsageOverview({data, viewPlans, topup, configure}: {
  data: BillingData; viewPlans: () => void; topup: () => void; configure: () => void
}) {
  const {overview, preferences: p} = data
  const {timezone} = usePreferences()
  const plan = effectivePlan(overview)
  const debug = p.providers.includes('debug')
  const money = (value: string) => billingAmountLabel(value, overview.currency)
  return <div className="billing-summary">
    <SettingsGroup title="当前套餐"><PlanRow data={data} action="查看套餐" open={viewPlans} /></SettingsGroup>
    <SettingsGroup title="套餐限额" className="usage-limits">
      {!plan || plan.balanceOnly ? <p>按余额计费</p> : plan.unlimited ? <p>不限使用额度</p> :
        plan.windows.map((item, i) => <div key={i} className="usage-quota">
          <span>{item.name}</span>
          <div className="usage-line">
            <span>{item.resetsAt > 0n && formatAccountTime(item.resetsAt, timezone) + ' 重置'}</span>
            <span>剩余 {+item.remainingPercent.toFixed(1)}%</span>
          </div>
          <progress value={item.remainingPercent} max={100} aria-label={item.name + '剩余额度'} />
        </div>)}
    </SettingsGroup>
    <SettingsGroup title="余额">
      <SettingRow label={<Balance overview={overview} />}>
        <button type="button" className="chip" onClick={topup}>充值</button>
      </SettingRow>
      {(debug || p.topupStatus || p.autoTopup) && <SettingRow label="自动充值"
        description={p.autoTopup ? '余额低于 ' + money(p.threshold) + '，充值至 ' + money(p.target) : undefined}>
        <span>{statusLabels[!debug && p.autoTopup ? 'paused' : p.topupStatus] ?? '已关闭'}</span>
        <button className="chip" type="button" onClick={configure}>管理</button>
      </SettingRow>}
    </SettingsGroup>
  </div>
}
