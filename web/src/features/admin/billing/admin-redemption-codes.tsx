import { useState } from 'react'
import type { RedemptionCode } from '../../../rpc/cloud/v1/billing_pb'
import { api } from '../../../shared/api/api'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { DisplayError } from '../../../shared/errors/errors'
import { formatAccountTime, shortDateTime } from '../../../shared/lib/account-time'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { ConfirmAction, Dialog } from '../../../shared/ui/dialog'
import { DataTable, RowActions } from '../../../shared/ui/forms/table'
import { field } from '../../../shared/ui/forms/form-data'
import { Filters } from '../../../shared/ui/forms/filters'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../shared/ui/forms/paged-list'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { StatusLabel } from '../../../shared/ui/forms/settings-components'
import { CheckIcon, CopyIcon, PlusIcon } from '../../../shared/ui/openai-icons'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { billingAmountLabel } from '../../billing/billing-display'
import { BillingHistory } from '../../billing/orders/billing-history'
import { termLabel } from '../../billing/subscription-card'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'
import { catalogTiers, readBillingCatalog } from './admin-billing'
import { NewCode } from './new-code'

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
  const catalog = usePanel(readBillingCatalog)
  const panel = usePagedList({
    key: search, first: 0n,
    load: (before, signal) => api.listRedemptionCodes({search, before}, {signal}),
    next: page => page.nextBefore,
    merge: (current, page, mode) => ({...page, codes: mergeListRows(current.codes, page.codes, mode, item => item.code)}),
  })
  const tiers = catalogTiers(catalog.data)
  function describe(item: RedemptionCode) {
    const tier = tiers.find(tier => tier.id === item.tierId)
    return item.tierId ? [tier?.name || item.tierId, termLabel(item.duration) || tier?.term].filter(Boolean).join(' · ')
      : billingAmountLabel(item.amount, catalog.data?.currency ?? '')
  }
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => {void catalog.refresh(); void panel.refresh()}} />
      <button type="button" className="primary" disabled={!catalog.data} onClick={() => setCreating(true)}><PlusIcon />新建兑换码</button>
    </>)}
    <Filters variant="workspace" apply={form => {
      const value = field(form, 'search')
      if (value === search) void panel.refresh()
      else setSearch(value)
    }}>
      <label>搜索兑换码<input name="search" type="search" /></label>
    </Filters>
    {catalog.error && <PanelStatus {...catalog} />}
    <ListStatus {...panel} columns={6} />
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
    <ListContinuation {...panel} columns={6} />
    {creating && catalog.data && <NewCode catalog={catalog.data} close={() => setCreating(false)} created={item => {
      setResult(item)
      void panel.refresh()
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
