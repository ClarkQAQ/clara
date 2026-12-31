import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { t } from '../../../../web/src/shared/i18n'
import { create } from '@bufbuild/protobuf'
import { Archive } from 'lucide-react'
import { useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import { usePwaUpdateGuard } from '../../../../web/src/app/pwa/pwa-context'
import {
  BillingRightsSchema, SubscriptionNoteSchema, SubscriptionPlanSchema, type BillingCatalog,
  type SubscriptionPlan, type SubscriptionTier,
} from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { RoundedTextarea, Switch } from '../../../../web/src/shared/ui/form-controls'
import { PageHeading, SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { ArrowLeftIcon, CopyIcon, PlusIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { SubscriptionCard } from '@clara/billing/web/subscription-card'
import { SortHandle } from '../admin-sort-handle'
import { moveItem, newTier, planInput, savePlan, tierInput } from './admin-billing-values'
import { replaceItem, TierFields, useRightsOptions } from './tier-fields'

export function PlanStatus({plan, isDefault}: {plan: SubscriptionPlan; isDefault: boolean}) {
  return <div className="admin-tier-status">
    <StatusLabel tone={plan.published ? 'success' : 'neutral'}>{plan.published ? t('admin.plan.published') : t('admin.plan.unpublished')}</StatusLabel>
    {isDefault && <StatusLabel>{t('admin.default')}</StatusLabel>}
  </div>
}

function planDraft(initial: SubscriptionPlan | 'new') {
  if (initial === 'new') return create(SubscriptionPlanSchema, {id: crypto.randomUUID(), term: 'monthly', tiers: [newTier()]})
  return {...initial, tiers: initial.tiers.map(tier => ({
    ...tier, rights: tier.rights ?? create(BillingRightsSchema, {storageDisabled: true}),
  }))}
}

export function PlanEditor({initial, initialTierId, catalog, save, close}: {
  initial: SubscriptionPlan | 'new'; initialTierId?: string; catalog: BillingCatalog
  save: (catalog: BillingCatalog, tierId: string) => Promise<void>; close: () => void
}) {
  const [plan, setPlan] = useState<SubscriptionPlan>(() => planDraft(initial))
  const [tierId, select] = useState(initialTierId || catalog.defaultTierId)
  const [defaultTierId, setDefault] = useState(catalog.defaultTierId)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useErrorMessage()
  const [dirty, setDirty] = useState(false)
  const form = useRef<HTMLFormElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const options = useRightsOptions()
  const active = plan.tiers.find(tier => tier.id === tierId) ?? plan.tiers[0]
  const [preview, setPreview] = useState(plan)
  const [version, setVersion] = useState(0)
  usePwaUpdateGuard({dirty, busy: saving})
  useLayoutEffect(() => {
    form.current?.closest('.page-content')?.scrollTo(0, 0)
    input.current?.focus({preventScroll: true})
  }, [])
  useLayoutEffect(() => {
    try {
      const tier = tierInput(active, new FormData(form.current!))
      setPreview({...plan, tiers: replaceItem(plan.tiers, tier)})
    } catch {
      setPreview(plan)
    }
  }, [plan, active, version])

  function update(patch: Partial<SubscriptionPlan>) {
    setPlan({...plan, ...patch})
    setDirty(true)
  }
  function add(source?: SubscriptionTier) {
    try {
      const tier = newTier(source && tierInput(source, new FormData(form.current!)))
      const tiers = plan.tiers.slice()
      tiers.splice(source ? tiers.indexOf(source) + 1 : tiers.length, 0, tier)
      update({tiers})
      select(tier.id)
      setError(undefined)
    } catch (reason) {
      if (source) select(source.id)
      setError(reason)
    }
  }
  function remove(tier: SubscriptionTier) {
    const tiers = plan.tiers.filter(item => item !== tier)
    if (active === tier) select((tiers[plan.tiers.indexOf(tier)] ?? tiers.at(-1)!).id)
    if (tier.id === defaultTierId) setDefault('')
    update({tiers})
  }
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (saving) return
    const invalid = event.currentTarget.querySelector<HTMLInputElement>('input:invalid, textarea:invalid, select:invalid')
    if (invalid) {
      const owner = invalid.closest<HTMLElement>('[data-editor-tier]')?.dataset.editorTier
      if (owner) select(owner)
      requestAnimationFrame(() => invalid.reportValidity())
      return
    }
    try {
      const value = planInput(plan, new FormData(event.currentTarget))
      setError(undefined)
      setSaving(true)
      await save(savePlan(catalog, value, defaultTierId), active.id)
    } catch (reason) {
      setError(reason)
    } finally {
      setSaving(false)
    }
  }
  const title = initial === 'new' ? t('admin.plan.new') : t('admin.plan.edit')
  const currency = catalog.currency ? t('admin.currency', {currency: catalog.currency}) : ''
  return <form ref={form} noValidate className="panel-edit billing-tier-form" aria-label={title} onSubmit={submit}
    onChange={() => {setVersion(value => value + 1); setDirty(true)}}>
    <PageHeading title={title} actions={<>
      <button className="chip" type="button" disabled={saving} onClick={close}><ArrowLeftIcon />{t('admin.back')}</button>
      <button className="primary" type="submit" disabled={saving}>{saving ? t('common.saving') : t('admin.plan.save')}</button>
    </>} />
    {error && <p role="alert" className="error billing-save-error">{error}</p>}
    <div className="billing-tier-layout">
      <fieldset disabled={saving}>
        <SettingsGroup title={t('admin.plan.info')} variant="card" className="billing-form-group">
          <div className="billing-storage">
            <label>{t('admin.plan.name')}<input ref={input} required maxLength={80} value={plan.name}
              onChange={event => update({name: event.target.value})} /></label>
            <label>{t('admin.plan.duration')}<select value={plan.term} onChange={event => update({term: event.target.value})}>
              <option value="monthly">{t('admin.plan.monthly')}</option><option value="unlimited">{t('admin.plan.lifetime')}</option>
            </select></label>
          </div>
          <label>{t('admin.plan.headline')}<input value={plan.headline} onChange={event => update({headline: event.target.value})} /></label>
          <label>{t('admin.plan.summary')}<RoundedTextarea rows={2} value={plan.description} onChange={event => update({description: event.target.value})} /></label>
          <div className="billing-switches">
            <Switch label={t('admin.plan.publish')} checked={plan.published} onChange={event => update({published: event.target.checked})} />
            <Switch label={t('admin.plan.recommended')} checked={plan.featured} onChange={event => update({featured: event.target.checked})} />
          </div>
        </SettingsGroup>
        <SettingsGroup title={t('admin.plan.tiers')} variant="card" className="billing-form-group" actions={
          <button type="button" className="chip" onClick={() => add()}><PlusIcon />{t('admin.plan.addTier')}</button>}>
          {plan.tiers.map((tier, index) => {
            const label = tier.label || t('admin.tier.number', {index: index + 1})
            const saved = initial !== 'new' && initial.tiers.some(item => item.id === tier.id)
            return <div key={tier.id} className="billing-sort-row billing-tier-choice" data-selected={active === tier || undefined}>
              {plan.tiers.length > 1 && <SortHandle label={label}
                move={(from, to) => update({tiers: moveItem(plan.tiers, from, to)})} />}
              <button type="button" aria-pressed={active === tier} onClick={() => select(tier.id)}>
                <span>{label}</span>{defaultTierId === tier.id && <StatusLabel>{t('admin.default')}</StatusLabel>}
              </button>
              <TooltipButton className="icon" label={t('admin.copyItem', {label})} onClick={() => add(tier)}><CopyIcon /></TooltipButton>
              {plan.tiers.length > 1 && <TooltipButton className="icon danger" label={t(saved ? 'admin.tier.archive' : 'admin.tier.delete', {label})}
                onClick={() => remove(tier)}>{saved ? <Archive /> : <TrashIcon />}</TooltipButton>}
            </div>
          })}
        </SettingsGroup>
        {plan.tiers.map(tier => <div key={tier.id} data-editor-tier={tier.id} hidden={tier !== active}>
          <TierFields tier={tier} currency={currency} multiple={plan.tiers.length > 1} options={options}
            isDefault={defaultTierId === tier.id} setDefault={checked => setDefault(checked ? tier.id : '')}
            update={patch => update({tiers: replaceItem(plan.tiers, {...tier, ...patch})})} />
        </div>)}
        <SettingsGroup title={t('admin.plan.notes')} variant="card" className="billing-form-group" actions={
          <button type="button" className="chip" onClick={() => update({
            notes: [...plan.notes, create(SubscriptionNoteSchema)],
          })}><PlusIcon />{t('admin.plan.addNote')}</button>}>
          {plan.notes.map((note, index) => {
            function edit(patch: Partial<typeof note>) {
              update({notes: plan.notes.map(item => item === note ? {...item, ...patch} : item)})
            }
            return <div className="billing-line" key={index} role="group" aria-label={t('admin.note.number', {index: index + 1})}>
              <label>{t('admin.note.text')}<input value={note.text} onChange={event => edit({text: event.target.value})} /></label>
              <label>{t('admin.note.linkText')}<input value={note.linkText} required={!!note.url} onChange={event => edit({linkText: event.target.value})} /></label>
              <label>{t('admin.note.linkURL')}<input type="url" placeholder="https://" required={!!note.linkText} value={note.url}
                onChange={event => edit({url: event.target.value})} /></label>
              <TooltipButton className="icon danger" label={t('admin.note.delete', {index: index + 1})}
                onClick={() => update({notes: plan.notes.filter(item => item !== note)})}><TrashIcon /></TooltipButton>
            </div>
          })}
        </SettingsGroup>
      </fieldset>
      <aside className="admin-tier-preview" aria-label={t('admin.plan.preview')}>
        <SubscriptionCard plan={preview} currency={catalog.currency} tierId={active.id} onTierChange={select}
          footer={<PlanStatus plan={plan} isDefault={active.id === defaultTierId} />} />
      </aside>
    </div>
  </form>
}
