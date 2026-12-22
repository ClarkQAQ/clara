import { create } from '@bufbuild/protobuf'
import { useState } from 'react'
import {
  SubscriptionBenefitSchema, SubscriptionQuotaWindowSchema, ToolRightSchema, type BillingRights,
  type SubscriptionTier,
} from '../../../rpc/cloud/v1/billing_pb'
import { api } from '../../../shared/api/api'
import { ChipSelect, Switch } from '../../../shared/ui/form-controls'
import { usePanel } from '../../../shared/ui/forms/panels'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { PlusIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { SidebarMenu } from '../../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { benefitIconLabels, benefitIcons } from '../../billing/subscription-card'
import { toolKinds, toolProviderLabel } from '../../billing/tool-rights'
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
  return {models, channels}
}

const allServices = '*'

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
    <ChipSelect label="可用 MCP" emptyPlaceholder="关闭" value={value.allMcpServices ? [allServices] : value.mcpChannelIds}
      options={[{value: allServices, label: '全部服务'}, ...channels.data?.channels.filter(c => c.kind === 'mcp').map(c => ({
        value: c.id, label: c.name + (c.enabled ? '' : '（停用）'),
      })) ?? []]}
      change={selected => {
        const allMcpServices = selected.at(-1) === allServices
        change({...value, allMcpServices, mcpChannelIds: allMcpServices ? [] : selected.filter(id => id !== allServices)})
      }} />
    {models.error && <div className="panel-error" role="status">
      <span>{models.error}</span><button className="chip" type="button" onClick={() => void models.refresh()}>重试</button>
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

export function TierFields({tier, multiple, currency, isDefault, setDefault, update, options}: {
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
