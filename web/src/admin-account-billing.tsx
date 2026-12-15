import { toolLabels } from './tool-rights'
import { useRef, useState } from 'react'
import { api } from './api'
import { SubscriptionDuration } from './admin-settings-inputs'
import { billingAmountPattern } from './admin-settings-values'
import { inputTerm } from './admin-billing-values'
import { billingAmountLabel, planLabel, subscriptionEndLabel } from './billing-display'
import { Dialog } from './dialog'
import { DisplayError } from './errors'
import { DataTable, EditDialog, field, PanelStatus, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { AdminBillingOverview, SubscriptionTier } from './rpc/cloud/v1/billing_pb'
import { SettingsGroup } from './settings-components'
import { formatBytes } from './workspace'

const operationLabels = {open: '开通订阅', renew: '续期', change: '更换档位', end: '结束订阅'}
type Operation = keyof typeof operationLabels
type SubscriptionChange = {operation: Operation; tierId?: string; duration?: string}

type AccountBillingProps = {
  accountId: string
  label: string
  view: 'balance' | 'subscription'
  close: () => void
  refresh: () => Promise<void>
}

export function AccountBillingDialog(props: AccountBillingProps) {
  const {accountId, label, view, close, refresh} = props
  const title = view === 'balance' ? '调整余额' : '管理订阅'
  const panel = usePanel(async signal => {
    const [{overview}, catalog] = await Promise.all([
      api.getAccountBilling({accountId}, {signal}),
      view === 'balance' ? undefined : api.getBillingCatalog({admin: true}, {signal}).then(result => result.catalog),
    ])
    if (!overview?.billing) throw new DisplayError('账号计费信息不可用')
    return {overview, tiers: catalog?.tiers.filter(tier => !tier.archived) ?? []}
  }, accountId)
  const attempt = useRef<{input: string; id: string}>(null)
  async function save(change: SubscriptionChange | {balanceDelta: string}) {
    const input = JSON.stringify(change)
    if (attempt.current?.input !== input) attempt.current = {input, id: crypto.randomUUID()}
    await api.updateAccountBilling({...change, accountId, idempotencyKey: attempt.current.id})
    window.dispatchEvent(new Event('billing-changed'))
    await refresh()
  }

  if (!panel.data) return <Dialog title={title} close={close}><PanelStatus {...panel} /></Dialog>
  const {balance, currency} = panel.data.overview.billing!
  if (!currency) return <Dialog title={title} close={close}>
    <p role="status" className="subtle">站点尚未配置计价币种</p>
  </Dialog>
  if (view === 'subscription') return <SubscriptionEditor {...panel.data} label={label} close={close} save={save} />

  return <EditDialog title={title} className="admin-detail" close={close} submit={title} save={form => {
    const amount = field(form, 'balanceAmount')
    if (!/[1-9]/.test(amount)) throw new DisplayError('请输入大于零的调整金额')
    return save({balanceDelta: field(form, 'balanceDirection') === 'debit' ? '-' + amount : amount})
  }}>
    <dl className="log-fields">
      <dt>账号</dt><dd>{label}</dd>
      <dt>当前余额</dt><dd>{billingAmountLabel(balance, currency)}</dd>
    </dl>
    <div className="panel-repeat">
      <label>调整方向<select name="balanceDirection">
        <option value="credit">增加</option>
        <option value="debit">减少</option>
      </select></label>
      <label>调整金额（{currency}）<input name="balanceAmount" inputMode="decimal" pattern={billingAmountPattern} required /></label>
    </div>
  </EditDialog>
}

function SubscriptionEditor({label, overview, tiers, close, save}: {
  label: string; overview: AdminBillingOverview; tiers: SubscriptionTier[]
  close: () => void; save: (change: SubscriptionChange) => Promise<void>
}) {
  const {timezone} = usePreferences()
  const {currency, subscription, rights} = overview.billing!
  const active = subscription?.active
  const available = active ? tiers.filter(tier => tier.id !== overview.tierId) : tiers
  const options: Operation[] = []
  if (active) {
    if (subscription.endsAt !== 0n) options.push('renew')
    if (available.length) options.push('change')
    options.push('end')
  } else if (available.length) options.push('open')
  const [operation, setOperation] = useState<Operation>(options[0])
  const [tierId, setTierId] = useState(available[0]?.id ?? '')
  const selecting = operation === 'open' || operation === 'change'
  const selected = selecting ? available.find(tier => tier.id === tierId) : undefined
  const duration = operation === 'renew' ? overview.defaultDuration : selected?.defaultDuration
  const durationLabel = operation === 'renew' ? '延长时长' : '订阅时长'

  const summary = <dl className="log-fields">
    <dt>账号</dt><dd>{label}</dd>
    <dt>当前档位</dt><dd>{planLabel(overview.billing) || '未订阅'}</dd>
    {active && <><dt>到期时间</dt><dd>{subscriptionEndLabel(subscription.endsAt, timezone)}</dd></>}
    {rights && <>
      <dt>存储空间</dt><dd>{rights.storageDisabled ? '不可用' : rights.storageBytes ? formatBytes(rights.storageBytes) : '不限'}</dd>
      <dt>个人 Agent 与自动化</dt><dd>{rights.personalAgent ? '可用' : '不可用'}</dd>
      {toolLabels(rights) && <><dt>工具</dt><dd>{toolLabels(rights)}</dd></>}
      {rights.modelIds.length > 0 && <><dt>专属模型</dt><dd>{rights.modelIds.join('、')}</dd></>}
    </>}
  </dl>
  if (!options.length) return <Dialog title="管理订阅" className="admin-detail" close={close}>
    {summary}
    <p role="status" className="subtle">暂无可开通的档位</p>
  </Dialog>

  return <EditDialog title="管理订阅" className="admin-detail" close={close} submit={operationLabels[operation]}
    save={form => save({
      operation, tierId: selected?.id,
      duration: duration ? inputTerm(form, 'subscriptionDuration', durationLabel) : undefined,
    })}>
    {summary}
    {overview.windows.length > 0 && <SettingsGroup title="周期额度" headingLevel="h3">
      <DataTable variant="workspace" label="周期额度列表" columns={['额度', '总额', '已用', '剩余']}
        rows={overview.windows.map(window => ({id: window.id, cells: [
          window.name, billingAmountLabel(window.amount, currency), billingAmountLabel(window.used, currency),
          billingAmountLabel(window.remaining, currency),
        ]}))} />
    </SettingsGroup>}
    {options.length > 1 && <label>操作<select value={operation} onChange={event => setOperation(event.target.value as Operation)}>
      {options.map(option => <option key={option} value={option}>{operationLabels[option]}</option>)}
    </select></label>}
    {selecting && <label>订阅档位
      <select value={tierId} required onChange={event => setTierId(event.target.value)}>
        {available.map(tier => <option key={tier.id} value={tier.id}>{tier.name}</option>)}
      </select>
    </label>}
    {duration && <SubscriptionDuration key={operation + tierId} name="subscriptionDuration" label={durationLabel} value={duration} />}
    {operation === 'end' && <p>结束订阅后，当期剩余额度立即失效。</p>}
    {operation === 'change' && <p>新档位立即生效，当前套餐的剩余额度随之失效。</p>}
  </EditDialog>
}
