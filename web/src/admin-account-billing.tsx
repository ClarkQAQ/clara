import { useRef, useState } from 'react'
import { DisplayError } from './errors'
import { api } from './api'
import { DurationInput } from './admin-settings-inputs'
import { billingAmountPattern, billingDurationSetting, unlimitedSubscriptionDuration } from './admin-settings-values'
import { billingAmountLabel, billingBalanceLabel, subscriptionEndLabel } from './billing-display'
import { DataTable, EditDialog, field, PanelStatus, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { AdminBillingOverview, SubscriptionTier } from './rpc/cloud/v1/billing_pb'
import { SettingsGroup, StatusLabel } from './settings-components'
import { Dialog } from './workspace'

export function AccountBillingDialog({accountId, label, close}: {accountId: string; label: string; close: () => void}) {
  const panel = usePanel(async signal => {
    const [{overview}, {settings}] = await Promise.all([
      api.getAccountBilling({accountId}, {signal}),
      api.getRuntimeSettings({}, {signal}),
    ])
    if (!overview?.billing) throw new DisplayError('账户计费信息不可用')
    return {overview, tiers: settings?.billing?.tiers ?? []}
  }, accountId)

  if (!panel.data || !panel.data.overview.billing?.currency) {
    return <Dialog title="订阅与余额" close={close}>
      <div className="work-form">
        <PanelStatus {...panel} />
        {panel.data && <p role="status">站点尚未配置计价币种</p>}
      </div>
    </Dialog>
  }
  return <BillingEditor accountId={accountId} label={label} {...panel.data} close={close} />
}

type Operation = '' | 'open' | 'renew' | 'change' | 'end'

const operationLabels: Record<Operation, string> = {
  '': '调整余额',
  open: '开通订阅',
  renew: '续期',
  change: '更换档位',
  end: '结束订阅',
}

function BillingEditor({accountId, label, overview, tiers, close}: {
  accountId: string
  label: string
  overview: AdminBillingOverview
  tiers: SubscriptionTier[]
  close: () => void
}) {
  const {timezone} = usePreferences()
  const billing = overview.billing
  const currency = billing?.currency ?? ''
  const subscription = billing?.subscription
  const available = subscription?.active ? tiers.filter(tier => tier.id !== overview.tierId) : tiers
  const options: Operation[] = ['']
  if (subscription?.active) {
    if (subscription.endsAt !== 0n) options.push('renew')
    if (available.length > 0) options.push('change')
    options.push('end')
  } else if (tiers.length > 0) options.push('open')

  const [operation, setOperation] = useState<Operation>('')
  const [tierId, setTierId] = useState('')
  const selected = operation === 'open' || operation === 'change' ? available.find(tier => tier.id === tierId) : undefined
  const duration = operation === 'renew' ? overview.defaultDuration : selected?.defaultDuration
  const noExpiration = duration === unlimitedSubscriptionDuration
  const durationLabel = operation === 'renew' ? '延长时长' : '订阅时长'
  const attempt = useRef<{input: string; id: string}>(null)

  return <EditDialog title="订阅与余额" className="admin-detail" close={close} submit={operationLabels[operation]} save={async form => {
    const amount = field(form, 'balanceAmount')
    const balanceDelta = amount && field(form, 'balanceDirection') === 'debit' ? `-${amount}` : amount
    if (!operation && !/[1-9]/.test(balanceDelta)) throw new DisplayError('请输入大于零的调整金额')
    const request = {
      accountId, operation, balanceDelta,
      tierId: operation === 'open' || operation === 'change' ? selected?.id ?? '' : '',
      duration: duration && !noExpiration ? billingDurationSetting(form, 'subscriptionDuration', durationLabel) : '',
    }
    const input = JSON.stringify(request)
    if (attempt.current?.input !== input) attempt.current = {input, id: crypto.randomUUID()}
    await api.updateAccountBilling({...request, idempotencyKey: attempt.current.id})
  }}>
    <SettingsGroup title="当前订阅" headingLevel="h3">
      <dl className="log-fields">
        <dt>账号</dt><dd>{label}</dd>
        <dt>当前套餐</dt><dd>{subscription?.name || '暂无生效订阅'}</dd>
        {subscription && <><dt>到期时间</dt><dd>{subscriptionEndLabel(subscription.endsAt, timezone)}</dd></>}
        {subscription && !subscription.active && <><dt>状态</dt><dd><StatusLabel>已结束</StatusLabel></dd></>}
        <dt>当前余额</dt><dd>{billingBalanceLabel(billing?.balance, currency)}</dd>
      </dl>
    </SettingsGroup>
    {overview.windows.length > 0 && <SettingsGroup title="周期额度" headingLevel="h3">
      <DataTable variant="workspace" label="周期额度列表" columns={['额度', '总额', '已用', '剩余']}
        rows={overview.windows.map(window => ({id: window.id, cells: [
          window.name, billingAmountLabel(window.amount, currency), billingAmountLabel(window.used, currency),
          billingAmountLabel(window.remaining, currency),
        ]}))} />
    </SettingsGroup>}
    <SettingsGroup title="调整账户" headingLevel="h3" className="admin-form-group">
      <label>操作<select value={operation} onChange={event => {
        const next = options.find(option => option === event.target.value) ?? ''
        setOperation(next)
        setTierId(available[0]?.id ?? '')
      }}>
        {options.map(option => <option key={option} value={option}>{operationLabels[option]}</option>)}
      </select></label>
      {(operation === 'open' || operation === 'change') && <label>订阅档位
        <select value={tierId} required onChange={event => setTierId(event.target.value)}>
          {available.map(tier => <option key={tier.id} value={tier.id}>{tier.name}</option>)}
        </select>
      </label>}
      {duration && <div className="billing-input-group">
        <span>{durationLabel}</span>
        {noExpiration ? <span>永不过期</span> :
          <DurationInput key={`${operation}-${tierId}`} name="subscriptionDuration" label={durationLabel} value={duration} />}
      </div>}
      {operation === 'end' && <p>结束订阅后，当期剩余额度立即失效。</p>}
      {operation === 'change' && <p>新档位立即生效，当前套餐的剩余额度随之失效。</p>}
      {operation !== 'end' && <div className="panel-repeat">
        <label>余额调整<select name="balanceDirection">
          <option value="credit">增加</option>
          <option value="debit">减少</option>
        </select></label>
        <label>{billing?.currency ? `调整金额（${billing.currency}）` : '调整金额'}
          <input name="balanceAmount" inputMode="decimal" pattern={billingAmountPattern} required={!operation} />
        </label>
      </div>}
    </SettingsGroup>
  </EditDialog>
}
