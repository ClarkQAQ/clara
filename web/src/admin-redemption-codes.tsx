import { useState } from 'react'
import { formatAccountTime, shortDateTime } from './account-time'
import { readBillingCatalog } from './admin-billing'
import { inputTerm } from './admin-billing-values'
import { AdminRefreshButton, type AdminHeading } from './admin-components'
import { SubscriptionDuration } from './admin-settings-inputs'
import { billingAmountPattern, settingInteger } from './admin-settings-values'
import { api } from './api'
import { billingAmountLabel } from './billing-display'
import { BillingHistory } from './billing-history'
import { DateTimePicker } from './date-time-picker'
import { ConfirmAction, Dialog } from './dialog'
import { useErrorReporter } from './error-provider'
import { DisplayError } from './errors'
import { Switch } from './form-controls'
import { CheckIcon, CopyIcon, PlusIcon } from './openai-icons'
import { DataTable, EditDialog, field, Filters, Pager, PanelStatus, RowActions, timeValue, usePagination, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { BillingCatalog, RedemptionCode } from './rpc/cloud/v1/billing_pb'
import { StatusLabel } from './settings-components'
import { termLabel } from './subscription-card'
import { TooltipButton } from './tooltip'

function CodeStatus({item}: {item: RedemptionCode}) {
  if (item.disabled) return <StatusLabel>已停用</StatusLabel>
  if (item.expiresAt && item.expiresAt <= Date.now()) return <StatusLabel tone="warning">已过期</StatusLabel>
  if (item.maxUses && item.used >= item.maxUses) return <StatusLabel>已用完</StatusLabel>
  return <StatusLabel tone="success">可用</StatusLabel>
}

function CopyCode({code}: {code: string}) {
  const [copied, setCopied] = useState(false)
  const report = useErrorReporter()
  return <div className="billing-code">
    <code>{code}</code>
    <TooltipButton className="icon" label={(copied ? '已复制 ' : '复制兑换码 ') + code} onClick={async () => {
      try {
        await navigator.clipboard.writeText(code)
        setCopied(true)
      } catch {
        report(new DisplayError('无法写入剪贴板，请选中兑换码后复制'))
      }
    }}>{copied ? <CheckIcon /> : <CopyIcon />}</TooltipButton>
  </div>
}

export function AdminRedemptionCodes({heading}: {heading: AdminHeading}) {
  const [search, setSearch] = useState('')
  const [creating, setCreating] = useState(false)
  const [result, setResult] = useState<RedemptionCode>()
  const [toggle, setToggle] = useState<RedemptionCode>()
  const [history, setHistory] = useState<RedemptionCode>()
  const {timezone} = usePreferences()
  const page = usePagination(0n)
  const catalog = usePanel(readBillingCatalog)
  const panel = usePanel(signal => api.listRedemptionCodes({search, before: page.cursor}, {signal}), search + ':' + page.cursor)
  function describe(item: RedemptionCode) {
    const tier = catalog.data?.tiers.find(tier => tier.id === item.tierId)
    return item.tierId ? (tier?.name || item.tierId) + ' · ' + termLabel(item.duration)
      : billingAmountLabel(item.amount, catalog.data?.currency ?? '')
  }
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => {void catalog.refresh(); void panel.refresh()}} />
      <button type="button" className="primary" disabled={!catalog.data} onClick={() => setCreating(true)}><PlusIcon />新建兑换码</button>
    </>)}
    <Filters variant="workspace" apply={form => {setSearch(field(form, 'search')); page.reset()}}>
      <label>搜索兑换码<input name="search" type="search" /></label>
    </Filters>
    {catalog.error && <PanelStatus {...catalog} />}
    <PanelStatus {...panel} />
    {panel.data && <DataTable label="兑换码列表" variant="workspace" columns={['兑换码', '兑换内容', '已用 / 总次数', '有效期至', '状态', '操作']}
      rows={panel.data.codes.map(item => ({
        id: item.code, cells: [
          <CopyCode code={item.code} />, describe(item),
          <>{String(item.used)} / {item.maxUses ? String(item.maxUses) : '不限'}<small>每人{item.perAccount ? ' ' + item.perAccount + ' 次' : '不限'}</small></>,
          item.expiresAt ? formatAccountTime(item.expiresAt, timezone, shortDateTime) : '永久',
          <CodeStatus item={item} />,
          <RowActions label={item.code + '的操作'} items={[
            {id: 'history', label: '兑换记录', action: () => setHistory(item)},
            {id: 'toggle', label: item.disabled ? '启用' : '停用', danger: !item.disabled, action: () => setToggle(item)},
          ]} />,
        ],
      }))} />}
    <Pager variant="workspace" previous={page.previous}
      next={panel.data?.nextBefore ? () => page.next(panel.data!.nextBefore) : undefined} />
    {creating && catalog.data && <NewCode catalog={catalog.data} close={() => setCreating(false)} created={item => {
      setResult(item)
      if (page.cursor) page.reset()
      else void panel.refresh()
    }} />}
    {result && <Dialog title="已创建兑换码" close={() => setResult(undefined)}>
      <div className="billing-code-result">
        <CopyCode code={result.code} />
        <p>{describe(result)}</p>
      </div>
    </Dialog>}
    {toggle && <ConfirmAction close={() => setToggle(undefined)} action={{
      title: toggle.disabled ? '启用兑换码' : '停用兑换码', label: toggle.disabled ? '启用' : '停用', danger: !toggle.disabled,
      description: (toggle.disabled ? '启用' : '停用') + '「' + toggle.code + '」？',
      run: async () => {
        await api.setRedemptionCodeStatus({code: toggle.code, disabled: !toggle.disabled})
        await panel.refresh()
      },
    }} />}
    {history && <Dialog className="billing-history-dialog" title="兑换记录" close={() => setHistory(undefined)}>
      <CopyCode code={history.code} />
      <BillingHistory admin code={history.code} view="orders" />
    </Dialog>}
  </>
}

function LimitField({name, label}: {name: string; label: string}) {
  const [unlimited, setUnlimited] = useState(false)
  return <div className="billing-limit">
    <div className="billing-duration-label"><span>{label}</span>
      <Switch label="不限" aria-label={label + '不限'} checked={unlimited} onChange={event => setUnlimited(event.target.checked)} />
    </div>
    {!unlimited && <input type="number" name={name} aria-label={label} min={1} step={1} required defaultValue={1} />}
  </div>
}

function NewCode({catalog, close, created}: {catalog: BillingCatalog; close: () => void; created: (code: RedemptionCode) => void}) {
  const {timezone} = usePreferences()
  const [kind, setKind] = useState('balance')
  const [expires, setExpires] = useState(false)
  const tiers = catalog.tiers.filter(tier => !tier.archived)
  const [tierId, setTierId] = useState(tiers[0]?.id ?? '')
  const tier = kind === 'subscription' ? tiers.find(tier => tier.id === tierId) : undefined
  return <EditDialog title="新建兑换码" close={close} submit="创建" save={async form => {
    const amount = field(form, 'amount')
    if (!tier && !/[1-9]/.test(amount)) throw new DisplayError('请输入大于零的兑换金额')
    const expiresAt = timeValue(form, 'expiresAt', timezone)
    if (expires && expiresAt <= Date.now()) throw new DisplayError('请选择晚于当前时间的截止时间')
    const {code} = await api.createRedemptionCode({code: {
      code: field(form, 'code'), tierId: tier?.id, amount, expiresAt,
      duration: tier ? inputTerm(form, 'duration', '订阅时长') : '',
      maxUses: form.has('maxUses') ? settingInteger(field(form, 'maxUses'), '总次数', 1n) : 0n,
      perAccount: form.has('perAccount') ? settingInteger(field(form, 'perAccount'), '每人次数', 1n) : 0n,
    }})
    if (!code) throw new DisplayError('未收到兑换码')
    created(code)
  }}>
    <label>自定义兑换码（可选）<input name="code" maxLength={128} pattern="[A-Za-z0-9_\-]+" placeholder="字母、数字、下划线或短横线" /></label>
    <div className="panel-repeat">
      <label>兑换内容<select value={kind} onChange={event => setKind(event.target.value)}>
        <option value="balance">余额</option><option value="subscription" disabled={!tiers.length}>订阅</option>
      </select></label>
      {tier ? <label>订阅档位<select value={tierId} onChange={event => setTierId(event.target.value)}>
        {tiers.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select></label> : <label>兑换金额{catalog.currency && '（' + catalog.currency + '）'}
        <input required name="amount" inputMode="decimal" pattern={billingAmountPattern} /></label>}
    </div>
    {tier && <SubscriptionDuration key={tier.id} name="duration" label="订阅时长" value={tier.defaultDuration} />}
    <div className="panel-repeat">
      <LimitField name="maxUses" label="总次数" />
      <LimitField name="perAccount" label="每人次数" />
    </div>
    <Switch label="设置兑换截止时间" checked={expires} onChange={event => setExpires(event.target.checked)} />
    {expires && <DateTimePicker name="expiresAt" label="截止时间" mode="date-time" timezone={timezone} required />}
  </EditDialog>
}
