import { ArrowDown, ArrowUp } from 'lucide-react'
import { t } from '../../shared/i18n'
import { ChipSelect, RoundedTextarea, Switch } from '../../shared/ui/form-controls'
import { SettingsDisclosure, SettingsGroup } from '../../shared/ui/forms/settings-components'
import { TooltipButton } from '../../shared/ui/tooltip'
import { newPolicy, parsePolicy, type Capacity, type Entity, type Policy, type State } from './model'
import './containers.css'

export function IntegerField({label, value, change, min = 1}: {
  label: string; value: number; change: (value: number) => void; min?: number
}) {
  return <label>{label}<input type="number" min={min} required step={1} defaultValue={value}
    onChange={event => {
      if (event.currentTarget.validity.valid) change(event.currentTarget.valueAsNumber)
    }} /></label>
}

export function Choice({label, options, value, change, required}: {
  label: string; options: Record<string, string>; value?: string; change: (key: string) => void; required?: boolean
}) {
  return <label>{label}<select aria-label={label} required={required} value={value ?? Object.keys(options)[0]}
    onChange={event => change(event.target.value)}>
    {Object.entries(options).map(([key, text]) => <option key={key} value={key}>{text}</option>)}
    {value && !Object.hasOwn(options, value) && <option disabled value={value}>{value}</option>}
  </select></label>
}

export function names(entities: Record<string, Entity>) {
  return Object.fromEntries(Object.values(entities ?? {}).map(item => [item.id, item.name]))
}

export function imageNames(state: State) {
  return Object.fromEntries(Object.values(state.images ?? {}).map(item =>
    [item.id, [item.name, item.platform, item.digest?.replace(/^sha256:/, '').slice(0, 12)].filter(Boolean).join(' · ')]))
}

export function CapacityFields({value, change}: {value: Capacity; change: (fields: Partial<Capacity>) => void}) {
  return <div className="container-fields container-capacity">
    <IntegerField label={t('container.cpus')} value={value.cpus} change={cpus => change({cpus})} />
    <IntegerField label={t('container.memory')} value={value.memoryMiB} change={memoryMiB => change({memoryMiB})} />
    <IntegerField label={t('container.disk')} value={value.diskMiB} change={diskMiB => change({diskMiB})} />
  </div>
}

export function PoolPicker({state, value, change, ordered}: {
  state: State; value: string[]; change: (ids: string[]) => void; ordered?: boolean
}) {
  function move(index: number, step: number) {
    const reordered = [...value]
    reordered.splice(index + step, 0, ...reordered.splice(index, 1))
    change(reordered)
  }
  const pools = names(state.pools)
  return <>
    <ChipSelect label={t('container.availablePools')} options={Object.entries(pools).map(([value, label]) => ({value, label}))}
      value={value} change={change} />
    {!value.length && <small role="status">{t('container.poolRequired')}</small>}
    {ordered && value.length > 1 && <ol className="container-order">{value.map((id, index) => {
      const name = pools[id] || id
      return <li key={id}><span>{index + 1}. {name}</span>
        <TooltipButton className="icon" label={t('container.priorityUp', {name})} disabled={!index} onClick={() => move(index, -1)}><ArrowUp /></TooltipButton>
        <TooltipButton className="icon" label={t('container.priorityDown', {name})} disabled={index === value.length - 1} onClick={() => move(index, 1)}><ArrowDown /></TooltipButton>
      </li>
    })}</ol>}
  </>
}

type Fields = {state: State; value: Policy; change: (patch: Partial<Policy>) => void}

export function PlacementFields({state, value, change}: Fields) {
  const node = !!value.nodeId
  return <div className="container-fields">
    <Choice label={t('container.target')} options={{pool: t('container.pool'), node: t('container.node')}}
      value={node ? 'node' : 'pool'} change={key => change(key === 'node'
        ? {nodeId: Object.keys(state.nodes)[0], poolIds: undefined, autoMigrate: false}
        : {poolIds: ['default'], nodeId: undefined})} />
    {node ? <Choice label={t('container.nodes')} required options={names(state.nodes)} value={value.nodeId}
      change={nodeId => change({nodeId})} /> :
      <Choice label={t('container.pools')} required options={names(state.pools)} value={value.poolIds?.[0] ?? 'default'}
        change={pool => change({poolIds: [pool]})} />}
  </div>
}

function Schedule({state, value, change}: Fields) {
  const timing = {immediate: t('container.immediate'), idle: t('container.idle'), next_start: t('container.nextStart')}
  return <SettingsDisclosure title={t('container.scheduling')}>
    <div className="container-policy">
      <PoolPicker state={state} value={value.poolIds ?? ['default']} change={poolIds => change({poolIds})}
        ordered={value.placement === 'priority'} />
      <div className="container-fields">
        <Choice label={t('container.placement')} value={value.placement} change={placement => change({placement})}
          options={{balanced: t('container.balanced'), priority: t('container.priority')}} />
        <Choice label={t('container.admission')} value={value.admission} change={admission => change({admission})}
          options={{queue: t('container.queue'), strict: t('container.strict')}} />
        <Choice label={t('container.poolChange')} value={value.poolChange} change={poolChange => change({poolChange})}
          options={{keep: t('container.keep'), next_start: t('container.nextMigration'), immediate: t('container.nowMigration')}} />
        <Choice label={t('container.up')} value={value.up || 'next_start'} change={up => change({up})} options={timing} />
        <Choice label={t('container.down')} value={value.down} change={down => change({down})} options={timing} />
        <Choice label={t('container.mixed')} value={value.mixed} change={mixed => change({mixed})} options={{earliest: t('container.earlier'), ...timing}} />
      </div>
    </div>
  </SettingsDisclosure>
}

function Runtime({value, change}: Fields) {
  return <SettingsDisclosure title={t('container.runtime')}>
    <div className="container-policy">
      <div className="container-fields">
        <Choice label={t('container.startPolicy')} value={value.start} change={start => change({start})}
          options={{on_demand: t('container.onDemand'), immediate: t('container.immediateStart')}} />
        <Choice label={t('container.command')} value={value.command} change={command => change({command})}
          options={{workspace: t('container.workspace'), image: t('container.imageCommand'), custom: t('container.custom')}} />
      </div>
      {value.command === 'custom' && <label>{t('container.custom')}<RoundedTextarea rows={3} required value={value.script ?? ''}
        onChange={event => change({script: event.target.value})} /></label>}
      {(value.command === 'image' || value.command === 'custom') && <>
        <div className="container-fields">
          <Choice label={t('container.exit')} value={value.exit} change={exit => change({exit})}
            options={{keep: t('container.stay'), stop: t('container.exitStop'), restart: t('container.exitRestart')}} />
          {value.exit === 'restart' && <Choice label={t('container.restartScope')} value={value.restart} change={restart => change({restart})}
            options={{command: t('container.commandOnly'), container: t('container.whole')}} />}
        </div>
        {value.exit === 'restart' && <>
          <Switch label={t('container.unlimited')} checked={!value.maxRetries}
            onChange={event => change({maxRetries: event.target.checked ? 0 : 1})} />
          {!!value.maxRetries && <IntegerField label={t('container.maxRetries')} value={value.maxRetries} change={maxRetries => change({maxRetries})} />}
        </>}
      </>}
      <Switch label={t('container.idleShutdown')} checked={!value.alwaysRunning}
        onChange={event => change({alwaysRunning: !event.target.checked})} />
      {!value.alwaysRunning && <>
        <IntegerField label={t('container.idleMinutes')} value={value.idleMinutes ?? 30} change={idleMinutes => change({idleMinutes})} />
        <Switch label={t('container.reserve')} checked={!!value.reserveCompute} onChange={event => change({reserveCompute: event.target.checked})} />
        {!value.nodeId && !value.reserveCompute && <Switch label={t('container.autoMigrate')} checked={!!value.autoMigrate}
          onChange={event => change({autoMigrate: event.target.checked})} />}
      </>}
    </div>
  </SettingsDisclosure>
}

export function PolicyFields({tier, existing, ...fields}: Fields & {tier?: boolean; existing?: boolean}) {
  const {state, value, change} = fields
  const images = imageNames(state)
  const inherited = images[state.settings.defaultImageId]
  return <>
    <CapacityFields value={value} change={change} />
    {!existing && <Choice label={t('container.image')} value={value.imageId} change={imageId => change({imageId})}
      options={{'': [t('container.inherit'), inherited].filter(Boolean).join(' · '), ...images}} />}
    <Switch label={t('container.network')} checked={!value.offline} onChange={event => change({offline: !event.target.checked})} />
    {tier ? <Schedule {...fields} /> : <PlacementFields {...fields} />}
    <Runtime {...fields} />
  </>
}

export function TierContainerFields({json, update, state}: {json: string; update: (value: string) => void; state?: State}) {
  const value = parsePolicy(json) ?? {...newPolicy(), count: 0}
  function change(fields: Partial<Policy>) {
    update(JSON.stringify({...value, ...fields}))
  }
  return <SettingsGroup title={t('container.title')} variant="card" className="billing-form-group">
    <IntegerField label={t('container.count')} min={0} value={value.count} change={count => change({count})} />
    {value.count > 0 && state && <PolicyFields tier state={state} value={value} change={change} />}
  </SettingsGroup>
}
