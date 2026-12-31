import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { create } from '@bufbuild/protobuf'
import { useState } from 'react'
import {
  SubscriptionBenefitSchema, SubscriptionQuotaWindowSchema, ToolRightSchema, type BillingRights,
  type SubscriptionTier,
} from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { useContainers } from '@clara/containers/web/api'
import { TierContainerFields } from '@clara/containers/web/policy-fields'
import { api } from '../../../../web/src/shared/api/api'
import { ChipSelect, Switch } from '../../../../web/src/shared/ui/form-controls'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { PlusIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { SidebarMenu } from '../../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { benefitIconLabels, benefitIcons } from '@clara/billing/web/subscription-card'
import { toolKinds, toolProviderLabel } from '@clara/billing/web/tool-rights'
import { SortHandle } from '../admin-sort-handle'
import { ByteSizeInput, DurationInput } from '../system/admin-settings-inputs'
import { billingAmountPattern } from '../system/admin-settings-values'
import { moveItem, tierField } from './admin-billing-values'

export function useRightsOptions() {
  const models = usePanel(async signal => {
    const {models} = await api.listManagedModels({}, {signal})
    return models.map(model => ({
      value: model.id, label: model.displayName && model.displayName !== model.id ? model.displayName + ' · ' + model.id : model.id,
    }))
  })
  const channels = usePanel(signal => api.listToolChannels({}, {signal}))
  usePageChange('models', () => {
    void models.refresh(true)
    void channels.refresh(true)
  })
  const containers = useContainers(true)
  return {models, channels, containers}
}

const allServices = '*'

function RightsFields({id, value, change, options}: {
  id: string; value: BillingRights; change: (rights: BillingRights) => void; options: ReturnType<typeof useRightsOptions>
}) {
  const {models, channels} = options
  const [size] = useState(value.storageBytes || 1n << 30n)
  const mode = value.storageDisabled ? 'disabled' : value.storageBytes ? 'limited' : 'unlimited'
  return <>
    <Switch label={t('admin.tier.agent')} checked={value.personalAgent}
      onChange={event => change({...value, personalAgent: event.target.checked})} />
    <div className="billing-storage">
      <label>{t('admin.storage')}<select value={mode} onChange={event => {
        const next = event.target.value
        change({...value, storageDisabled: next === 'disabled', storageBytes: next === 'limited' ? size : 0n})
      }}>
        <option value="disabled">{t('admin.tier.off')}</option>
        <option value="limited">{t('admin.tier.limited')}</option><option value="unlimited">{t('admin.tier.unlimited')}</option>
      </select></label>
      {mode === 'limited' && <ByteSizeInput name={tierField(id)} value={size} minimum={1n} label={t('admin.tier.storage')} />}
    </div>
    <div className="billing-storage">
      {toolKinds.map(({id, label}) => {
        const options = channels.data?.channels.filter(c => c.kind === id) ?? []
        return <label key={id}>{label}<select disabled={!channels.data} value={value[id]?.channelId ?? ''}
          onChange={event => {
            const channelId = event.target.value
            change({...value, [id]: create(ToolRightSchema, {channelId, enabled: !!channelId})})
          }}>
          <option value="">{t('admin.tier.off')}</option>
          {options.map(c => <option key={c.id} value={c.id}>{c.name} · {c.enabled ? toolProviderLabel(c.provider) : t('admin.tier.disabled', {name: toolProviderLabel(c.provider)})}</option>)}
        </select></label>
      })}
    </div>
    {channels.error && <div className="panel-error" role="status">
      <span>{channels.error}</span><button className="chip" type="button" onClick={() => void channels.refresh()}>{t('common.retry')}</button>
    </div>}
    <ChipSelect label={t('admin.subscription.models')} options={models.data} emptyPlaceholder={t('admin.subscription.allModels')} value={value.modelIds}
      change={modelIds => change({...value, modelIds})} />
    <ChipSelect label={t('admin.tier.mcp')} emptyPlaceholder={t('admin.tier.off')} value={value.allMcpServices ? [allServices] : value.mcpChannelIds}
      options={[{value: allServices, label: t('admin.tier.allServices')}, ...channels.data?.channels.filter(c => c.kind === 'mcp').map(c => ({
        value: c.id, label: c.enabled ? c.name : t('admin.tier.disabled', {name: c.name}),
      })) ?? []]}
      change={selected => {
        const allMcpServices = selected.at(-1) === allServices
        change({...value, allMcpServices, mcpChannelIds: allMcpServices ? [] : selected.filter(id => id !== allServices)})
      }} />
    {models.error && <div className="panel-error" role="status">
      <span>{models.error}</span><button className="chip" type="button" onClick={() => void models.refresh()}>{t('common.retry')}</button>
    </div>}
  </>
}

function newWindow() {
  return create(SubscriptionQuotaWindowSchema, {id: crypto.randomUUID(), period: '168h'})
}

export function replaceItem<T extends {id: string}>(items: T[], next: T) {
  return items.map(item => item.id === next.id ? next : item)
}

function BenefitIcon({value, label, change}: {value: string; label: string; change: (icon: string) => void}) {
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const Icon = Object.hasOwn(benefitIcons, value) ? benefitIcons[value] : benefitIcons.check
  return <>
    <TooltipButton className="icon" label={t('admin.benefit.icon', {label})} tooltip={benefitIconLabels[value] || t('admin.benefit.selectIcon')}
      aria-haspopup="menu" aria-expanded={!!anchor} onClick={event => setAnchor(anchor ? null : event.currentTarget)}>
      <Icon />
    </TooltipButton>
    {anchor && <SidebarMenu anchor={anchor} label={t('admin.benefit.selectIcon')} compact close={() => setAnchor(null)}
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

export function TierFields({tier, multiple, currency, isDefault, setDefault, update, options}: {
  tier: SubscriptionTier; multiple: boolean; currency: string; isDefault: boolean; setDefault: (value: boolean) => void
  update: (patch: Partial<SubscriptionTier>) => void; options: ReturnType<typeof useRightsOptions>
}) {
  const quota = tier.unlimited ? 'unlimited' : tier.balanceOnly ? 'balance' : 'windows'
  return <>
    <SettingsGroup title={t('admin.tier.settings')} variant="card" className="billing-form-group" actions={
      <Switch label={t('admin.tier.default')} checked={isDefault} onChange={event => setDefault(event.target.checked)} />}>
      <div className="billing-storage">
        <label>{t('admin.tier.name')}{!multiple && t('admin.optionalSuffix')}<input required={multiple} maxLength={80} value={tier.label}
          onChange={event => update({label: event.target.value})} /></label>
        <label>{t('admin.tier.price')}{currency}<input inputMode="decimal" placeholder={t('admin.optional')} pattern={billingAmountPattern} value={tier.price}
          onChange={event => update({price: event.target.value})} /></label>
      </div>
    </SettingsGroup>
    <SettingsGroup title={t('admin.benefit.list')} variant="card" className="billing-form-group" actions={
      <button type="button" className="chip" onClick={() => update({
        benefits: [...tier.benefits, create(SubscriptionBenefitSchema, {icon: 'check'})],
      })}><PlusIcon />{t('admin.benefit.add')}</button>}>
      {tier.benefits.map((benefit, index) => {
        const label = t('admin.benefit.number', {index: index + 1})
        function edit(patch: Partial<typeof benefit>) {
          update({benefits: tier.benefits.map(item => item === benefit ? {...item, ...patch} : item)})
        }
        return <div className="billing-sort-row" key={index}>
          {tier.benefits.length > 1 && <SortHandle label={label}
            move={(from, to) => update({benefits: moveItem(tier.benefits, from, to)})} />}
          <BenefitIcon value={benefit.icon} label={label} change={icon => edit({icon})} />
          <input required aria-label={label} placeholder={t('admin.benefit.text')} value={benefit.text} onChange={event => edit({text: event.target.value})} />
          <TooltipButton className="icon danger" label={t('admin.removeItem', {label})}
            onClick={() => update({benefits: tier.benefits.filter(item => item !== benefit)})}><TrashIcon /></TooltipButton>
        </div>
      })}
    </SettingsGroup>
    <SettingsGroup title={t('admin.quota.shared')} variant="card" className="billing-form-group">
      <label>{t('admin.quota.billing')}<select value={quota} onChange={event => {
        const mode = event.target.value
        update({unlimited: mode === 'unlimited', balanceOnly: mode === 'balance',
          windows: mode === 'windows' && !tier.windows.length ? [newWindow()] : tier.windows})
      }}>
        <option value="balance">{t('admin.quota.balanceOnly')}</option><option value="windows">{t('admin.subscription.quota')}</option><option value="unlimited">{t('admin.quota.unlimited')}</option>
      </select></label>
      {quota === 'windows' && <>
        {tier.windows.map((window, index) => <div key={window.id} className="billing-line" role="group" aria-label={t('admin.quota.number', {index: index + 1})}>
          <label>{t('admin.quota.name')}<input required maxLength={80} value={window.name}
            onChange={event => update({windows: replaceItem(tier.windows, {...window, name: event.target.value})})} /></label>
          <label>{t('admin.subscription.quota')}{currency}<input required inputMode="decimal" pattern={billingAmountPattern} value={window.amount}
            onChange={event => update({windows: replaceItem(tier.windows, {...window, amount: event.target.value})})} /></label>
          <div className="setting-measurement-field"><span>{t('admin.quota.period')}</span>
            <DurationInput name={tierField(tier.id, window.id)} label={t('admin.quota.period')} value={window.period} />
          </div>
          <TooltipButton className="icon danger" label={t('admin.quota.remove', {index: index + 1})}
            onClick={() => update({windows: tier.windows.filter(item => item.id !== window.id)})}><TrashIcon /></TooltipButton>
        </div>)}
        <button type="button" className="chip" onClick={() => update({windows: [...tier.windows, newWindow()]})}><PlusIcon />{t('admin.quota.add')}</button>
      </>}
    </SettingsGroup>
    <PanelStatus {...options.containers} />
    <TierContainerFields state={options.containers.data} json={tier.containersJson} update={containersJson => update({containersJson})} />
    <SettingsGroup title={t('admin.tier.features')} variant="card" className="billing-form-group">
      <RightsFields id={tier.id} options={options} value={tier.rights!} change={rights => update({rights})} />
    </SettingsGroup>
  </>
}
