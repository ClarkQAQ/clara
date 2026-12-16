import { create } from '@bufbuild/protobuf'
import { Archive } from 'lucide-react'
import { useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import { moveItem, newTier, planInput, savePlan, tierField, tierInput } from './admin-billing-values'
import { ByteSizeInput, DurationInput } from './admin-settings-inputs'
import { billingAmountPattern } from './admin-settings-values'
import { SortHandle } from './admin-sort-handle'
import { api } from './api'
import { errorMessage } from './errors'
import { ChipSelect, RoundedTextarea, Switch } from './form-controls'
import { ArrowLeftIcon, CopyIcon, PlusIcon, TrashIcon } from './openai-icons'
import { usePanel } from './panels'
import { usePwaUpdateGuard } from './pwa'
import {
  BillingRightsSchema, SubscriptionBenefitSchema, SubscriptionNoteSchema, SubscriptionPlanSchema,
  SubscriptionQuotaWindowSchema, ToolRightSchema, type BillingCatalog, type BillingRights, type SubscriptionPlan, type SubscriptionTier,
} from './rpc/cloud/v1/billing_pb'
import { PageHeading, SettingsGroup, StatusLabel } from './settings-components'
import { SidebarMenu } from './sidebar-menu'
import { benefitIconLabels, benefitIcons, SubscriptionCard } from './subscription-card'
import { toolKinds, toolProviderLabel } from './tool-rights'
import { TooltipButton } from './tooltip'

export function PlanStatus({plan, isDefault}: {plan: SubscriptionPlan; isDefault: boolean}) {
  return <div className="admin-tier-status">
    <StatusLabel tone={plan.published ? 'success' : 'neutral'}>{plan.published ? '已上架' : '未上架'}</StatusLabel>
    {isDefault && <StatusLabel>默认</StatusLabel>}
  </div>
}

function useRightsOptions() {
  const models = usePanel(async signal => {
    const {models} = await api.listManagedModels({}, {signal})
    return models.map(model => ({
      value: model.id, label: model.displayName && model.displayName !== model.id ? model.displayName + ' · ' + model.id : model.id,
    }))
  })
  const channels = usePanel(signal => api.listToolChannels({}, {signal}))
  return {models, channels}
}

function RightsFields({id, value, change, options}: {
  id: string; value: BillingRights; change: (rights: BillingRights) => void; options: ReturnType<typeof useRightsOptions>
}) {
  const {models, channels} = options
  const [size] = useState(value.storageBytes || 1n << 30n)
  const mode = value.storageDisabled ? 'disabled' : value.storageBytes ? 'limited' : 'unlimited'
  return <>
    <Switch label="个人 Agent 和自动化" checked={value.personalAgent}
      onChange={event => change({...value, personalAgent: event.target.checked})} />
    <div className="billing-storage">
      <label>存储空间<select value={mode} onChange={event => {
        const next = event.target.value
        change({...value, storageDisabled: next === 'disabled', storageBytes: next === 'limited' ? size : 0n})
      }}>
        <option value="disabled">关闭</option>
        <option value="limited">指定容量</option><option value="unlimited">不限容量</option>
      </select></label>
      {mode === 'limited' && <ByteSizeInput name={tierField(id)} value={size} minimum={1n} label="存储容量" />}
    </div>
    <div className="billing-storage">
      {toolKinds.map(({id, label}) => {
        const options = channels.data?.channels.filter(c => c.kind === id) ?? []
        return <label key={id}>{label}<select disabled={!channels.data} value={value[id]?.channelId ?? ''}
          onChange={event => {
            const channelId = event.target.value
            change({...value, [id]: create(ToolRightSchema, {channelId, enabled: !!channelId})})
          }}>
          <option value="">关闭</option>
          {options.map(c => <option key={c.id} value={c.id}>{c.name} · {toolProviderLabel(c.provider)}{c.enabled ? '' : '（停用）'}</option>)}
        </select></label>
      })}
    </div>
    {channels.error && <div className="panel-error" role="status">
      <span>{channels.error}</span><button className="chip" type="button" onClick={() => void channels.refresh()}>重试</button>
    </div>}
    <ChipSelect label="可用模型" options={models.data} emptyPlaceholder="全部模型" value={value.modelIds}
      change={modelIds => change({...value, modelIds})} />
    {models.error && <div className="panel-error" role="status">
      <span>{models.error}</span><button className="chip" type="button" onClick={() => void models.refresh()}>重试</button>
    </div>}
  </>
}

function newWindow() {
  return create(SubscriptionQuotaWindowSchema, {id: crypto.randomUUID(), period: '168h'})
}

function replaceItem<T extends {id: string}>(items: T[], next: T) {
  return items.map(item => item.id === next.id ? next : item)
}

function BenefitIcon({value, label, change}: {value: string; label: string; change: (icon: string) => void}) {
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const Icon = Object.hasOwn(benefitIcons, value) ? benefitIcons[value] : benefitIcons.check
  return <>
    <TooltipButton className="icon" label={label + '图标'} tooltip={benefitIconLabels[value] || '选择图标'}
      aria-haspopup="menu" aria-expanded={!!anchor} onClick={event => setAnchor(anchor ? null : event.currentTarget)}>
      <Icon />
    </TooltipButton>
    {anchor && <SidebarMenu anchor={anchor} label="选择图标" compact close={() => setAnchor(null)}
      items={Object.entries(benefitIcons).map(([id, ItemIcon]) => ({
        id, label: benefitIconLabels[id], icon: <ItemIcon />, checked: id === value,
        action: () => {
          change(id)
          anchor.focus({preventScroll: true})
          setAnchor(null)
        },
      }))} />}
  </>
}

function TierFields({tier, multiple, currency, isDefault, setDefault, update, options}: {
  tier: SubscriptionTier; multiple: boolean; currency: string; isDefault: boolean; setDefault: (value: boolean) => void
  update: (patch: Partial<SubscriptionTier>) => void; options: ReturnType<typeof useRightsOptions>
}) {
  const quota = tier.unlimited ? 'unlimited' : tier.balanceOnly ? 'balance' : 'windows'
  return <>
    <SettingsGroup title="档位设置" variant="card" className="billing-form-group" actions={
      <Switch label="默认档位" checked={isDefault} onChange={event => setDefault(event.target.checked)} />}>
      <div className="billing-storage">
        <label>档位名称{!multiple && '（可选）'}<input required={multiple} maxLength={80} value={tier.label}
          onChange={event => update({label: event.target.value})} /></label>
        <label>售价{currency}<input inputMode="decimal" placeholder="可选" pattern={billingAmountPattern} value={tier.price}
          onChange={event => update({price: event.target.value})} /></label>
      </div>
    </SettingsGroup>
    <SettingsGroup title="展示权益" variant="card" className="billing-form-group" actions={
      <button type="button" className="chip" onClick={() => update({
        benefits: [...tier.benefits, create(SubscriptionBenefitSchema, {icon: 'check'})],
      })}><PlusIcon />添加权益</button>}>
      {tier.benefits.map((benefit, index) => {
        const label = '权益 ' + (index + 1)
        function edit(patch: Partial<typeof benefit>) {
          update({benefits: tier.benefits.map(item => item === benefit ? {...item, ...patch} : item)})
        }
        return <div className="billing-sort-row" key={index}>
          {tier.benefits.length > 1 && <SortHandle label={label}
            move={(from, to) => update({benefits: moveItem(tier.benefits, from, to)})} />}
          <BenefitIcon value={benefit.icon} label={label} change={icon => edit({icon})} />
          <input required aria-label={label} placeholder="权益内容" value={benefit.text} onChange={event => edit({text: event.target.value})} />
          <TooltipButton className="icon danger" label={'移除' + label}
            onClick={() => update({benefits: tier.benefits.filter(item => item !== benefit)})}><TrashIcon /></TooltipButton>
        </div>
      })}
    </SettingsGroup>
    <SettingsGroup title="共享额度" variant="card" className="billing-form-group">
      <label>计费方式<select value={quota} onChange={event => {
        const mode = event.target.value
        update({unlimited: mode === 'unlimited', balanceOnly: mode === 'balance',
          windows: mode === 'windows' && !tier.windows.length ? [newWindow()] : tier.windows})
      }}>
        <option value="balance">仅使用余额</option><option value="windows">周期额度</option><option value="unlimited">不限额度</option>
      </select></label>
      {quota === 'windows' && <>
        {tier.windows.map((window, index) => <div key={window.id} className="billing-line" role="group" aria-label={'周期额度 ' + (index + 1)}>
          <label>额度名称<input required maxLength={80} value={window.name}
            onChange={event => update({windows: replaceItem(tier.windows, {...window, name: event.target.value})})} /></label>
          <label>周期额度{currency}<input required inputMode="decimal" pattern={billingAmountPattern} value={window.amount}
            onChange={event => update({windows: replaceItem(tier.windows, {...window, amount: event.target.value})})} /></label>
          <div className="setting-measurement-field"><span>重置周期</span>
            <DurationInput name={tierField(tier.id, window.id)} label="重置周期" value={window.period} />
          </div>
          <TooltipButton className="icon danger" label={'移除额度 ' + (index + 1)}
            onClick={() => update({windows: tier.windows.filter(item => item.id !== window.id)})}><TrashIcon /></TooltipButton>
        </div>)}
        <button type="button" className="chip" onClick={() => update({windows: [...tier.windows, newWindow()]})}><PlusIcon />添加额度</button>
      </>}
    </SettingsGroup>
    <SettingsGroup title="功能与存储" variant="card" className="billing-form-group">
      <RightsFields id={tier.id} options={options} value={tier.rights!} change={rights => update({rights})} />
    </SettingsGroup>
  </>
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
  const [error, setError] = useState('')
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
      setError('')
    } catch (reason) {
      if (source) select(source.id)
      setError(errorMessage(reason))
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
      setError('')
      setSaving(true)
      await save(savePlan(catalog, value, defaultTierId), active.id)
    } catch (reason) {
      setError(errorMessage(reason))
    } finally {
      setSaving(false)
    }
  }
  const title = initial === 'new' ? '新建套餐' : '编辑套餐'
  const currency = catalog.currency ? '（' + catalog.currency + '）' : ''
  return <form ref={form} noValidate className="panel-edit billing-tier-form" aria-label={title} onSubmit={submit}
    onChange={() => {setVersion(value => value + 1); setDirty(true)}}>
    <PageHeading title={title} actions={<>
      <button className="chip" type="button" disabled={saving} onClick={close}><ArrowLeftIcon />返回</button>
      <button className="primary" type="submit" disabled={saving}>{saving ? '正在保存…' : '保存套餐'}</button>
    </>} />
    {error && <p role="alert" className="error billing-save-error">{error}</p>}
    <div className="billing-tier-layout">
      <fieldset disabled={saving}>
        <SettingsGroup title="套餐信息" variant="card" className="billing-form-group">
          <div className="billing-storage">
            <label>套餐名称<input ref={input} required maxLength={80} value={plan.name}
              onChange={event => update({name: event.target.value})} /></label>
            <label>订阅期限<select value={plan.term} onChange={event => update({term: event.target.value})}>
              <option value="monthly">月付</option><option value="unlimited">永久</option>
            </select></label>
          </div>
          <label>主文案<input value={plan.headline} onChange={event => update({headline: event.target.value})} /></label>
          <label>简介<RoundedTextarea rows={2} value={plan.description} onChange={event => update({description: event.target.value})} /></label>
          <div className="billing-switches">
            <Switch label="上架" checked={plan.published} onChange={event => update({published: event.target.checked})} />
            <Switch label="推荐" checked={plan.featured} onChange={event => update({featured: event.target.checked})} />
          </div>
        </SettingsGroup>
        <SettingsGroup title="套餐档位" variant="card" className="billing-form-group" actions={
          <button type="button" className="chip" onClick={() => add()}><PlusIcon />添加档位</button>}>
          {plan.tiers.map((tier, index) => {
            const label = tier.label || '档位 ' + (index + 1)
            const saved = initial !== 'new' && initial.tiers.some(item => item.id === tier.id)
            return <div key={tier.id} className="billing-sort-row billing-tier-choice" data-selected={active === tier || undefined}>
              {plan.tiers.length > 1 && <SortHandle label={label}
                move={(from, to) => update({tiers: moveItem(plan.tiers, from, to)})} />}
              <button type="button" aria-pressed={active === tier} onClick={() => select(tier.id)}>
                <span>{label}</span>{defaultTierId === tier.id && <StatusLabel>默认</StatusLabel>}
              </button>
              <TooltipButton className="icon" label={'复制' + label} onClick={() => add(tier)}><CopyIcon /></TooltipButton>
              {plan.tiers.length > 1 && <TooltipButton className="icon danger" label={(saved ? '归档' : '删除') + label}
                onClick={() => remove(tier)}>{saved ? <Archive /> : <TrashIcon />}</TooltipButton>}
            </div>
          })}
        </SettingsGroup>
        {plan.tiers.map(tier => <div key={tier.id} data-editor-tier={tier.id} hidden={tier !== active}>
          <TierFields tier={tier} currency={currency} multiple={plan.tiers.length > 1} options={options}
            isDefault={defaultTierId === tier.id} setDefault={checked => setDefault(checked ? tier.id : '')}
            update={patch => update({tiers: replaceItem(plan.tiers, {...tier, ...patch})})} />
        </div>)}
        <SettingsGroup title="套餐底注" variant="card" className="billing-form-group" actions={
          <button type="button" className="chip" onClick={() => update({
            notes: [...plan.notes, create(SubscriptionNoteSchema)],
          })}><PlusIcon />添加底注</button>}>
          {plan.notes.map((note, index) => {
            function edit(patch: Partial<typeof note>) {
              update({notes: plan.notes.map(item => item === note ? {...item, ...patch} : item)})
            }
            return <div className="billing-line" key={index} role="group" aria-label={'底注 ' + (index + 1)}>
              <label>文字<input value={note.text} onChange={event => edit({text: event.target.value})} /></label>
              <label>链接文字<input value={note.linkText} required={!!note.url} onChange={event => edit({linkText: event.target.value})} /></label>
              <label>链接地址<input type="url" placeholder="https://" required={!!note.linkText} value={note.url}
                onChange={event => edit({url: event.target.value})} /></label>
              <TooltipButton className="icon danger" label={'删除底注 ' + (index + 1)}
                onClick={() => update({notes: plan.notes.filter(item => item !== note)})}><TrashIcon /></TooltipButton>
            </div>
          })}
        </SettingsGroup>
      </fieldset>
      <aside className="admin-tier-preview" aria-label="套餐预览">
        <SubscriptionCard plan={preview} currency={catalog.currency} tierId={active.id} onTierChange={select}
          footer={<PlanStatus plan={plan} isDefault={active.id === defaultTierId} />} />
      </aside>
    </div>
  </form>
}
