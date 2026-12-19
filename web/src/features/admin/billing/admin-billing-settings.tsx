import { Archive, ArchiveRestore, CircleCheck } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useAdminCatalog } from './admin-billing'
import { defaultTierChange, movePlan, savePlan } from './admin-billing-values'
import type { AdminHeading } from '../admin-components'
import { PlanEditor, PlanStatus } from './admin-plan-editor'
import { SortHandle } from '../admin-sort-handle'
import { ConfirmAction, type ConfirmActionOptions } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { ArrowLeftIcon, PlusIcon } from '../../../shared/ui/openai-icons'
import { PanelStatus } from '../../../shared/ui/forms/panels'
import { RowActions } from '../../../shared/ui/forms/table'
import type { BillingCatalog, SubscriptionPlan } from '../../../rpc/cloud/v1/billing_pb'
import { PageHeading } from '../../../shared/ui/forms/settings-components'
import { SubscriptionCard } from '../../billing/subscription-card'

export function AdminSubscriptions({heading}: {heading: AdminHeading}) {
  const panel = useAdminCatalog()
  const [archived, setArchived] = useState(false)
  const [editing, setEditing] = useState<SubscriptionPlan | 'new'>()
  const [selected, setSelected] = useState<Record<string, string>>({})
  const [pending, setPending] = useState<BillingCatalog>()
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  const [toast, setToast] = useState('')
  const report = useErrorReporter()
  const catalog = pending ?? panel.data
  const plans = catalog?.plans.filter(plan => plan.archived === archived) ?? []

  useEffect(() => {
    if (!toast) return
    const timer = window.setTimeout(() => setToast(''), 3000)
    return () => window.clearTimeout(timer)
  }, [toast])

  async function update(next: BillingCatalog) {
    if (pending) return
    setPending(next)
    try {
      await panel.save(next)
    } catch (error) {
      report(error)
    } finally {
      setPending(undefined)
    }
  }

  function close(savedTierId?: string) {
    if (savedTierId && editing && editing !== 'new') setSelected({...selected, [editing.id]: savedTierId})
    setEditing(undefined)
    requestAnimationFrame(() => {
      const selector = editing === 'new' ? '.billing-new-plan' : '.billing-edit-plan[data-plan="' + editing?.id + '"]'
      document.querySelector<HTMLButtonElement>(selector)?.focus()
    })
  }

  async function save(next: BillingCatalog, savedTierId?: string, archive?: SubscriptionPlan) {
    if (!catalog || confirmation || pending) return
    const change = defaultTierChange(catalog, next)
    async function run() {
      await panel.save(next)
      if (savedTierId) close(change && next.defaultTierId ? next.defaultTierId : savedTierId)
      if (change) setToast(change.success)
    }
    if (!change && !archive) return run()
    setToast('')
    if (archive) {
      setConfirmation({
        title: '归档订阅套餐', label: '归档', danger: true,
        description: '归档「' + archive.name + '」将停止新开通，已生效的订阅保留至到期。' + (change?.description ?? ''),
        run,
      })
    } else if (change) setConfirmation({...change, run})
  }

  const notices = <>
    {confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
    <div className="app-toast billing-toast" role="status" aria-atomic="true">
      {toast && <span><CircleCheck aria-hidden="true" />{toast}</span>}
    </div>
  </>
  if (editing && catalog) return <>
    <PlanEditor catalog={catalog} initial={editing} save={save} close={() => close()}
      initialTierId={editing === 'new' ? undefined : selected[editing.id]} />
    {notices}
  </>
  return <>
    {archived ? <PageHeading title="已归档" actions={
      <button type="button" className="chip" onClick={() => setArchived(false)}><ArrowLeftIcon />返回</button>
    } /> : heading(<>
      <button type="button" className="chip" onClick={() => setArchived(true)}><Archive />已归档</button>
      <button type="button" className="primary billing-new-plan" disabled={!catalog || !!pending}
        onClick={() => setEditing('new')}><PlusIcon />新建套餐</button>
    </>)}
    <PanelStatus {...panel} />
    {catalog && !plans.length && <p className="subtle">{archived ? '暂无已归档的套餐' : '暂无订阅套餐'}</p>}
    {catalog && <div className="admin-tier-grid" aria-busy={!!pending}>
      {plans.map(plan => {
        const fallback = plan.tiers.find(tier => tier.id === catalog.defaultTierId)
        const tier = plan.tiers.find(item => item.id === selected[plan.id]) ?? fallback ?? plan.tiers[0]
        const isDefault = tier.id === catalog.defaultTierId
        return <SubscriptionCard key={plan.id} plan={plan} currency={catalog.currency} tierId={tier.id}
          onTierChange={id => setSelected({...selected, [plan.id]: id})} footer={<>
            {!archived && plans.length > 1 && <SortHandle label={plan.name} disabled={!!pending}
              move={(from, to) => void update(movePlan(catalog, from, to))} />}
            {!archived && <PlanStatus plan={plan} isDefault={isDefault} />}
            <div className="admin-tier-controls">
              {archived ? <button type="button" className="chip" disabled={!!pending} onClick={() =>
                void update(savePlan(catalog, {...plan, archived: false}))}><ArchiveRestore size={16} />恢复</button> : <>
                <button type="button" className="chip billing-edit-plan" data-plan={plan.id} disabled={!!pending}
                  onClick={() => setEditing(plan)}>编辑</button>
                <RowActions label={plan.name + '的操作'} items={[
                  {id: 'publish', label: plan.published ? '下架' : '上架', disabled: !!pending,
                    action: () => void update(savePlan(catalog, {...plan, published: !plan.published}))},
                  {id: 'default', label: isDefault ? '取消默认档位' : '设为默认档位', disabled: !!pending,
                    action: () => void save({...catalog, defaultTierId: isDefault ? '' : tier.id})},
                  {id: 'archive', label: '归档', icon: <Archive />, separated: true, disabled: !!pending,
                    action: () => void save(savePlan(catalog, {...plan, archived: true, published: false}), undefined, plan)},
                ]} />
              </>}
            </div>
          </>} />
      })}
    </div>}
    {notices}
  </>
}
