import { create } from '@bufbuild/protobuf'
import { ArrowDown, ArrowUp, Archive, ArchiveRestore } from 'lucide-react'
import { useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import { api } from './api'
import { useAdminCatalog } from './admin-billing'
import { moveTier, saveTier, subscriptionInput, validateSubscription } from './admin-billing-values'
import { AdminRefreshButton, type AdminHeading } from './admin-components'
import { ByteSizeInput, DurationInput, SubscriptionDuration } from './admin-settings-inputs'
import { billingAmountPattern, byteSizeSetting } from './admin-settings-values'
import { ConfirmAction, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { errorMessage } from './errors'
import { ChipSelect, RoundedTextarea, Switch } from './form-controls'
import { ArrowLeftIcon, PlusIcon, TrashIcon } from './openai-icons'
import { PanelStatus, RowActions, usePanel } from './panels'
import { usePwaUpdateGuard } from './pwa'
import {
  BillingOfferSchema, BillingRightsSchema, ToolRightSchema, SubscriptionQuotaWindowSchema, SubscriptionTierSchema,
  type BillingCatalog, type BillingRights, type SubscriptionTier,
} from './rpc/cloud/v1/billing_pb'
import { PageHeading, SettingRow, SettingsGroup, SettingsTabPanels, StatusLabel } from './settings-components'
import { capacityLabel, SubscriptionCard } from './subscription-card'
import { toolKinds, toolProviderLabel } from './tool-rights'
import { TooltipButton } from './tooltip'

const tabs = [
  {id: 'tiers', label: '订阅档位'},
  {id: 'base', label: '默认与基础权益'}, {id: 'archived', label: '已归档'},
]
type SaveCatalog = (catalog: BillingCatalog) => Promise<void>

function previewTier(tier: SubscriptionTier, catalog: BillingCatalog) {
  if (!tier.rights) return tier
  const rights = {...tier.rights}
  if (tier.inheritStorage) rights.storageBytes = catalog.base!.storageBytes
  for (const {id} of toolKinds) {
    if (rights[id]?.inherit) rights[id] = catalog.base?.[id]
  }
  return {...tier, rights}
}

export function AdminSubscriptions({heading}: {heading: AdminHeading}) {
  const catalog = useAdminCatalog()
  const [tab, setTab] = useState('tiers')
  const [editing, setEditing] = useState<SubscriptionTier | 'new'>()
  function close() {
    setEditing(undefined)
    requestAnimationFrame(() => {
      const selector = editing === 'new' ? '.billing-new-tier' : '.billing-edit-tier[data-tier="' + editing?.id + '"]'
      document.querySelector<HTMLButtonElement>(selector)?.focus()
    })
  }
  if (editing && catalog.data) return <TierEditor catalog={catalog.data} initial={editing} save={catalog.save} close={close} />
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void catalog.refresh()} />
      {tab === 'tiers' && <button type="button" className="primary billing-new-tier" disabled={!catalog.data}
        onClick={() => setEditing('new')}><PlusIcon />新建档位</button>}
    </>)}
    <SettingsTabPanels label="订阅管理" tabs={tabs} active={tab} select={setTab}>
      <PanelStatus {...catalog} />
      {catalog.data && (tab === 'base'
        ? <BaseSettings key={String(catalog.data.revision)} catalog={catalog.data} save={catalog.save} />
        : <TierList catalog={catalog.data} archived={tab === 'archived'} save={catalog.save} edit={setEditing} />)}
    </SettingsTabPanels>
  </>
}

function TierList({catalog, archived, save, edit}: {
  catalog: BillingCatalog; archived: boolean; save: SaveCatalog; edit: (tier: SubscriptionTier) => void
}) {
  const [confirmation, setConfirmation] = useState<ConfirmActionOptions>()
  const [saving, setSaving] = useState(false)
  const report = useErrorReporter()
  const tiers = catalog.tiers.filter(tier => tier.archived === archived)
  async function update(next: BillingCatalog) {
    setSaving(true)
    try {
      await save(next)
    } catch (error) {
      report(error)
    } finally {
      setSaving(false)
    }
  }
  if (!tiers.length) return <p className="subtle">{archived ? '暂无已归档的档位' : '暂无订阅档位'}</p>
  return <>
    {saving && <p role="status" className="subtle">正在保存…</p>}
    <div className="admin-tier-grid">
      {tiers.map((tier, index) => {
        const isDefault = catalog.defaultTierId === tier.id
        return <SubscriptionCard key={tier.id} tier={previewTier(tier, catalog)} currency={catalog.currency}>
          {!archived && <>
            <StatusLabel tone={tier.published ? 'success' : 'neutral'}>{tier.published ? '已上架' : '未上架'}</StatusLabel>
            {isDefault && <StatusLabel>新账号默认</StatusLabel>}
          </>}
          <div className="admin-tier-controls">
            {archived ? <button type="button" className="chip" disabled={saving} onClick={() =>
              void update(saveTier(catalog, {...tier, archived: false}))}><ArchiveRestore size={16} />恢复</button> : <>
              <button type="button" className="chip billing-edit-tier" data-tier={tier.id} disabled={saving} onClick={() => edit(tier)}>编辑</button>
              <RowActions label={tier.name + '的操作'} items={[
                {id: 'publish', label: tier.published ? '下架' : '上架', disabled: saving, action: () => {
                  if (!tier.published && !tier.offers.length) edit({...tier, published: true, offers: [newOffer()]})
                  else void update(saveTier(catalog, {...tier, published: !tier.published}))
                }},
                {id: 'default', label: isDefault ? '取消默认档位' : '设为新账号默认', disabled: saving,
                  action: () => void update({...catalog, defaultTierId: isDefault ? '' : tier.id})},
                {id: 'up', label: '上移', icon: <ArrowUp />, disabled: saving || index === 0, separated: true,
                  action: () => void update(moveTier(catalog, tier, -1))},
                {id: 'down', label: '下移', icon: <ArrowDown />, disabled: saving || index === tiers.length - 1,
                  action: () => void update(moveTier(catalog, tier, 1))},
                {id: 'archive', label: '归档', icon: <Archive />, separated: true, disabled: saving, action: () => setConfirmation({
                  title: '归档订阅档位', label: '归档', danger: true,
                  description: '归档「' + tier.name + '」将停止新开通' + (isDefault ? '并取消新账号默认档位' : '') + '，已生效的订阅保留至到期。',
                  run: () => save(saveTier(catalog, {...tier, archived: true, published: false})),
                })},
              ]} />
            </>}
          </div>
        </SubscriptionCard>
      })}
    </div>
    {confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
  </>
}

function RightsFields({value, base, inherit, change}: {
  value: BillingRights; base?: BillingRights; inherit?: boolean; change: (rights: BillingRights, inherit: boolean) => void
}) {
  const models = usePanel(async signal => {
    const {models} = await api.listManagedModels({}, {signal})
    return models.filter(model => model.subscriptionOnly).map(model => ({
      value: model.id, label: model.displayName && model.displayName !== model.id ? model.displayName + ' · ' + model.id : model.id,
    }))
  })
  const channels = usePanel(signal => api.listToolChannels({}, {signal}))
  const [size] = useState(value.storageBytes || base?.storageBytes || 1n << 30n)
  const mode = inherit ? 'inherit' : value.storageBytes ? 'limited' : 'unlimited'
  return <>
    <Switch label="个人 Agent 和自动化" checked={value.personalAgent}
      onChange={event => change({...value, personalAgent: event.target.checked}, !!inherit)} />
    <div className="billing-storage">
      <label>存储空间<select value={mode} onChange={event =>
        change({...value, storageBytes: event.target.value === 'limited' ? size : 0n}, event.target.value === 'inherit')}>
        {base && <option value="inherit">使用基础额度（{capacityLabel(base.storageBytes)}）</option>}
        <option value="limited">指定容量</option><option value="unlimited">不限容量</option>
      </select></label>
      {mode === 'limited' && <ByteSizeInput name="storage" value={size} minimum={1n} label="存储容量" />}
    </div>
    <div className="billing-storage">
      {toolKinds.map(({id, label}) => {
        const selected = value[id]
        const options = channels.data?.channels.filter(c => c.kind === id) ?? []
        const baseOption = options.find(c => c.id === base?.[id]?.channelId)
        return <label key={id}>{label}<select disabled={!channels.data}
          value={selected?.inherit ? 'inherit' : selected?.channelId ?? ''}
          onChange={event => {
            const key = event.target.value
            const next = key === 'inherit' ? {inherit: true} : {channelId: key, enabled: !!key}
            change({...value, [id]: create(ToolRightSchema, next)}, !!inherit)
          }}>
          {base && <option value="inherit">继承基础权益（{baseOption?.name ?? '关闭'}）</option>}
          <option value="">关闭</option>
          {options.map(c => <option key={c.id} value={c.id}>{c.name} · {toolProviderLabel(c.provider)}{c.enabled ? '' : '（停用）'}</option>)}
        </select></label>
      })}
    </div>
    {channels.error && <div className="panel-error" role="status">
      <span>{channels.error}</span><button className="chip" type="button" onClick={() => void channels.refresh()}>重试</button>
    </div>}
    <ChipSelect label="专属模型" options={models.data} placeholder="搜索模型" value={value.modelIds}
      change={modelIds => change({...value, modelIds}, !!inherit)} />
    {models.error && <div className="panel-error" role="status">
      <span>{models.error}</span><button className="chip" type="button" onClick={() => void models.refresh()}>重试</button>
    </div>}
  </>
}

function BaseSettings({catalog, save}: {catalog: BillingCatalog; save: SaveCatalog}) {
  const [rights, setRights] = useState(catalog.base!)
  const [defaultTierId, setDefaultTierId] = useState(catalog.defaultTierId)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  return <form className="panel-edit billing-base-settings" onSubmit={async event => {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    setSaving(true)
    setError('')
    try {
      const base = {...rights, storageBytes: form.has('storage') ? byteSizeSetting(form, 'storage', '存储空间', 1n) : 0n}
      await save({...catalog, base, defaultTierId})
    } catch (reason) {
      setError(errorMessage(reason))
    } finally {
      setSaving(false)
    }
  }}>
    <fieldset disabled={saving}>
      <SettingsGroup title="新账号" variant="card">
        <SettingRow label="默认订阅档位">
          <select aria-label="默认订阅档位" value={defaultTierId} onChange={event => setDefaultTierId(event.target.value)}>
            <option value="">不分配</option>
            {catalog.tiers.filter(tier => !tier.archived).map(tier => <option value={tier.id} key={tier.id}>{tier.name}</option>)}
          </select>
        </SettingRow>
      </SettingsGroup>
      <SettingsGroup title="无有效订阅时的权益" variant="card" className="billing-form-group">
        <RightsFields value={rights} change={value => setRights(value)} />
      </SettingsGroup>
      <div className="panel-actions billing-editor-actions">
        {error && <p role="alert" className="error">{error}</p>}
        <button type="submit" className="primary">{saving ? '正在保存…' : '保存'}</button>
      </div>
    </fieldset>
  </form>
}

function newOffer() {
  return create(BillingOfferSchema, {id: crypto.randomUUID(), duration: '720h'})
}

function newWindow() {
  return create(SubscriptionQuotaWindowSchema, {id: crypto.randomUUID(), period: '168h'})
}

function replaceItem<T extends {id: string}>(items: T[], next: T) {
  return items.map(item => item.id === next.id ? next : item)
}

function TierEditor({initial, catalog, save, close}: {
  initial: SubscriptionTier | 'new'; catalog: BillingCatalog; save: SaveCatalog; close: () => void
}) {
  const creating = initial === 'new'
  const [tier, setTier] = useState(() => creating
    ? create(SubscriptionTierSchema, {id: crypto.randomUUID(), defaultDuration: '720h', balanceOnly: true,
      inheritStorage: true, rights: create(BillingRightsSchema, {
        personalAgent: catalog.base?.personalAgent, storageBytes: catalog.base?.storageBytes, modelIds: catalog.base?.modelIds,
        search: {inherit: true}, speech: {inherit: true}, asr: {inherit: true}, document: {inherit: true},
      })})
    : {...initial, rights: initial.rights ?? create(BillingRightsSchema)})
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [dirty, setDirty] = useState(false)
  const form = useRef<HTMLFormElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const [preview, setPreview] = useState(tier)
  const [version, setVersion] = useState(0)
  const [offerId, setOfferId] = useState('')
  const quota = tier.unlimited ? 'unlimited' : tier.balanceOnly ? 'balance' : 'windows'
  usePwaUpdateGuard({dirty, busy: saving})
  useLayoutEffect(() => {
    form.current?.closest('.page-content')?.scrollTo(0, 0)
    input.current?.focus({preventScroll: true})
  }, [])
  useLayoutEffect(() => {
    try {
      setPreview(subscriptionInput(tier, new FormData(form.current!)))
    } catch {
      // Keep the last valid preview while a duration or capacity is incomplete.
    }
  }, [tier, version])
  function update(patch: Partial<SubscriptionTier>) {
    setTier({...tier, ...patch})
    setDirty(true)
  }
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (saving) return
    try {
      const value = subscriptionInput(tier, new FormData(event.currentTarget))
      validateSubscription(value)
      setError('')
      setSaving(true)
      await save(saveTier(catalog, value))
      close()
    } catch (reason) {
      setError(errorMessage(reason))
    } finally {
      setSaving(false)
    }
  }
  const title = creating ? '新建订阅档位' : '编辑订阅档位'
  const currency = catalog.currency ? '（' + catalog.currency + '）' : ''
  return <form ref={form} className="panel-edit billing-tier-form" aria-label={title} onSubmit={submit}
    onChange={() => {setVersion(value => value + 1); setDirty(true)}}>
    <PageHeading title={title} actions={<>
      <button className="chip" type="button" disabled={saving} onClick={close}><ArrowLeftIcon />返回</button>
      <button className="primary" type="submit" disabled={saving}>{saving ? '正在保存…' : '保存档位'}</button>
    </>} />
    {error && <p role="alert" className="error billing-save-error">{error}</p>}
    <div className="billing-tier-layout">
      <fieldset disabled={saving}>
        <SettingsGroup title="基本信息" variant="card" className="billing-form-group">
          <label>档位名称<input ref={input} required maxLength={80} value={tier.name} onChange={event => update({name: event.target.value})} /></label>
          <label>简介<RoundedTextarea rows={2} value={tier.description} onChange={event => update({description: event.target.value})} /></label>
          <SubscriptionDuration name="duration" label="默认时长" value={tier.defaultDuration} />
          <div className="billing-switches">
            <Switch label="上架" checked={tier.published} onChange={event => {
              const published = event.target.checked
              update({published, offers: published && !tier.offers.length ? [newOffer()] : tier.offers})
            }} />
            <Switch label="推荐" checked={tier.featured} onChange={event => update({featured: event.target.checked})} />
          </div>
        </SettingsGroup>
        <SettingsGroup title="购买期限与售价" variant="card" className="billing-form-group" actions={
          <button type="button" className="chip" onClick={() => {
            const offer = newOffer()
            update({offers: [...tier.offers, offer]})
            setOfferId(offer.id)
          }}><PlusIcon />添加售价</button>}>
          {tier.offers.map((offer, index) => <div key={offer.id} className="billing-line" role="group"
            aria-label={'售价 ' + (index + 1)} onFocus={() => setOfferId(offer.id)}>
            <label>期限名称<input required value={offer.name} maxLength={80} placeholder="例如月付"
              onChange={event => update({offers: replaceItem(tier.offers, {...offer, name: event.target.value})})} /></label>
            <label>售价{currency}<input required inputMode="decimal" pattern={billingAmountPattern} value={offer.price}
              onChange={event => update({offers: replaceItem(tier.offers, {...offer, price: event.target.value})})} /></label>
            <SubscriptionDuration name={offer.id + 'Term'} label="购买期限" value={offer.duration} />
            <TooltipButton className="icon danger" label={'移除售价 ' + (index + 1)}
              onClick={() => update({offers: tier.offers.filter(item => item.id !== offer.id)})}><TrashIcon /></TooltipButton>
          </div>)}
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
                <DurationInput name={window.id + 'Period'} label="重置周期" value={window.period} />
              </div>
              <TooltipButton className="icon danger" label={'移除额度 ' + (index + 1)}
                onClick={() => update({windows: tier.windows.filter(item => item.id !== window.id)})}><TrashIcon /></TooltipButton>
            </div>)}
            <button type="button" className="chip" onClick={() => update({windows: [...tier.windows, newWindow()]})}><PlusIcon />添加额度</button>
          </>}
        </SettingsGroup>
        <SettingsGroup title="功能与存储" variant="card" className="billing-form-group">
          <RightsFields value={tier.rights!} base={catalog.base} inherit={tier.inheritStorage}
            change={(rights, inheritStorage) => update({rights, inheritStorage})} />
        </SettingsGroup>
      </fieldset>
      <aside className="admin-tier-preview" aria-label="档位预览">
        <SubscriptionCard tier={previewTier(preview, catalog)} currency={catalog.currency} offerId={offerId} onOfferChange={setOfferId}>
          <StatusLabel tone={preview.published ? 'success' : 'neutral'}>{preview.published ? '已上架' : '未上架'}</StatusLabel>
        </SubscriptionCard>
      </aside>
    </div>
  </form>
}
