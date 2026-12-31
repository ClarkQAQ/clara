import { locale, t } from '../../../../web/src/shared/i18n'
import { Archive, ArchiveRestore, CircleCheck } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useAdminCatalog } from './admin-billing'
import { defaultTierChange, movePlan, savePlan } from './admin-billing-values'
import type { AdminHeading } from '../admin-components'
import { PlanEditor, PlanStatus } from './admin-plan-editor'
import { SortHandle } from '../admin-sort-handle'
import { ConfirmAction, type ConfirmActionOptions } from '../../../../web/src/shared/ui/dialog'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { ArrowLeftIcon, PlusIcon } from '../../../../web/src/shared/ui/openai-icons'
import { PanelStatus } from '../../../../web/src/shared/ui/forms/panels'
import { RowActions } from '../../../../web/src/shared/ui/forms/table'
import type { BillingCatalog, SubscriptionPlan } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { PageHeading } from '../../../../web/src/shared/ui/forms/settings-components'
import { SubscriptionCard } from '@clara/billing/web/subscription-card'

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
        title: t('admin.plan.archive'), label: t('admin.archive'), danger: true,
        description: [t('admin.plan.confirmArchive', {name: archive.name}), change?.description].filter(Boolean).join(locale() === 'en' ? ' ' : ''),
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
    {archived ? <PageHeading title={t('admin.archived')} actions={
      <button type="button" className="chip" onClick={() => setArchived(false)}><ArrowLeftIcon />{t('admin.back')}</button>
    } /> : heading(<>
      <button type="button" className="chip" onClick={() => setArchived(true)}><Archive />{t('admin.archived')}</button>
      <button type="button" className="primary billing-new-plan" disabled={!catalog || !!pending}
        onClick={() => setEditing('new')}><PlusIcon />{t('admin.plan.new')}</button>
    </>)}
    <PanelStatus {...panel} />
    {catalog && !plans.length && <p className="subtle">{archived ? t('admin.plan.noArchived') : t('admin.plan.empty')}</p>}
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
                void update(savePlan(catalog, {...plan, archived: false}))}><ArchiveRestore size={16} />{t('admin.restore')}</button> : <>
                <button type="button" className="chip billing-edit-plan" data-plan={plan.id} disabled={!!pending}
                  onClick={() => setEditing(plan)}>{t('common.edit')}</button>
                <RowActions label={t('admin.actions', {name: plan.name})} items={[
                  {id: 'publish', label: plan.published ? t('admin.plan.unpublish') : t('admin.plan.publish'), disabled: !!pending,
                    action: () => void update(savePlan(catalog, {...plan, published: !plan.published}))},
                  {id: 'default', label: isDefault ? t('admin.tier.clearDefault') : t('admin.tier.setDefault'), disabled: !!pending,
                    action: () => void save({...catalog, defaultTierId: isDefault ? '' : tier.id})},
                  {id: 'archive', label: t('admin.archive'), icon: <Archive />, separated: true, disabled: !!pending,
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
