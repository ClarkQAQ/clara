import { useState } from 'react'
import { DisplayError } from '../../shared/errors/errors'
import { t } from '../../shared/i18n'
import { Switch } from '../../shared/ui/form-controls'
import { EditDialog } from '../../shared/ui/forms/edit-dialog'
import { field } from '../../shared/ui/forms/form-data'
import { action } from './api'
import type { Entity, Image, Node, State, Volume } from './model'
import { CapacityFields, Choice, imageNames, IntegerField, names, PoolPicker } from './policy-fields'

export type CreatedNode = {id: string; token: string}
export type EditorProps = {state: State; refresh: () => void; close: () => void}

function Name({item}: {item?: Entity}) {
  return <label>{t('common.name')}<input name="name" defaultValue={item?.name} required /></label>
}

export function NodeEditor({state, node, close, refresh, created}: EditorProps & {node?: Node; created: (value: CreatedNode) => void}) {
  const [value, set] = useState(node ?? {
    cpus: 1, memoryMiB: 4096, diskMiB: 102400, poolIds: ['default'], graceSeconds: 60, disabled: false,
    disconnect: 'continue', reconnect: 'policy',
  })
  return <EditDialog className="container-editor" title={node?.name ?? t('container.newNode')} close={close} save={async form => {
    if (!value.poolIds.length) throw new DisplayError(() => t('container.poolRequired'))
    const result = await action<CreatedNode>(true, 'node', node?.id, {...value, name: field(form, 'name')})
    if (result?.token) created(result)
    refresh()
  }}>
    <Name item={node} />
    <Switch label={t('common.enable')} checked={!value.disabled} onChange={event => set({...value, disabled: !event.target.checked})} />
    <CapacityFields value={value} change={fields => set({...value, ...fields})} />
    <PoolPicker state={state} value={value.poolIds ?? []} change={poolIds => set({...value, poolIds})} />
    {node?.id !== 'builtin' && <>
      <div className="container-fields">
        <Choice label={t('container.disconnect')} value={value.disconnect} change={disconnect => set({...value, disconnect})}
          options={{continue: t('container.continue'), immediate: t('container.stopNow'), grace: t('container.grace')}} />
        <Choice label={t('container.reconnect')} value={value.reconnect} change={reconnect => set({...value, reconnect})}
          options={{policy: t('container.policy'), previous: t('container.previous'), manual: t('container.keepStopped')}} />
      </div>
      {value.disconnect === 'grace' && <IntegerField label={t('container.graceSeconds')} value={value.graceSeconds}
        change={graceSeconds => set({...value, graceSeconds})} />}
    </>}
  </EditDialog>
}

export function PoolEditor({pool, close, refresh}: EditorProps & {pool?: Entity}) {
  return <EditDialog title={pool?.name ?? t('container.newPool')} close={close} save={async form => {
    await action(true, 'pool', pool?.id, {id: pool?.id, name: field(form, 'name')})
    refresh()
  }}><Name item={pool} /></EditDialog>
}

export function VolumeEditor({state, volume, close, refresh}: EditorProps & {volume?: Volume}) {
  const [nodeId, setNode] = useState(volume?.nodeId || Object.keys(state.nodes)[0] || '')
  const [containerId, setContainer] = useState(volume?.containerId || '')
  const [sizeMiB, setSize] = useState(volume?.sizeMiB || 1024)
  const containers = Object.values(state.containers).filter(item => item.nodeId === nodeId)
  return <EditDialog title={volume?.name ?? t('container.newVolume')} close={close} save={async form => {
    await action(true, 'volume', volume?.id, {
      id: volume?.id, name: field(form, 'name'), retain: form.has('retain'), nodeId, containerId, sizeMiB, path: field(form, 'path'),
    })
    refresh()
  }}>
    <Name item={volume} />
    <IntegerField label={t('container.volumeSize')} value={sizeMiB} min={volume?.sizeMiB} change={setSize} />
    {!volume && <Choice label={t('container.nodes')} options={names(state.nodes)} value={nodeId}
      required change={value => {setNode(value); setContainer('')}} />}
    <Choice label={t('container.title')} value={containerId} change={setContainer}
      options={{'': t('container.unmounted'), ...Object.fromEntries(containers.map(item => [item.id, item.name + ' · ' + item.id]))}} />
    {containerId && <label>{t('container.mount')}<input name="path" defaultValue={volume?.path} required placeholder="/data" /></label>}
    {[volume?.containerId, containerId].some(id => id && state.containers[id]?.status === 'running') &&
      <small>{t('container.volumeRestart')}</small>}
    <Switch label={t('container.retain')} name="retain" defaultChecked={volume?.retain} />
  </EditDialog>
}

export function PullImage({close, refresh}: EditorProps) {
  const title = t('container.pull')
  return <EditDialog title={title} submit={title} close={close} save={async form => {
    await action(true, 'pull', '', {name: field(form, 'name'), platform: field(form, 'platform')})
    refresh()
  }}>
    <label>{t('container.imageRef')}<input name="name" placeholder="alpine:latest" required /></label>
    <label>{t('container.platform')}<input name="platform" placeholder="linux/amd64" /></label>
  </EditDialog>
}

export function Distribute({state, image, close, refresh}: EditorProps & {image: Image}) {
  const [node, setNode] = useState(false)
  const title = t('container.distribute')
  return <EditDialog title={title} submit={title} close={close} save={async form => {
    await action(true, 'distribute', image.id, {[node ? 'nodeId' : 'poolId']: field(form, 'target')})
    refresh()
  }}>
    <p>{image.name} · {image.platform}</p>
    <Choice label={t('container.target')} options={{pool: t('container.pool'), node: t('container.node')}}
      value={node ? 'node' : 'pool'} change={key => setNode(key === 'node')} />
    <label>{t(node ? 'container.nodes' : 'container.pools')}<select required name="target" key={String(node)}>
      {Object.entries(names(node ? state.nodes : state.pools)).map(([id, name]) => <option value={id} key={id}>{name}</option>)}
    </select></label>
  </EditDialog>
}

export function SettingsEditor({state, close, refresh}: EditorProps) {
  const [value, set] = useState(state.settings)
  return <EditDialog title={t('container.settings')} close={close} save={async () => {
    await action(true, 'settings', '', value)
    refresh()
  }}>
    <Choice label={t('container.defaultImage')} value={value.defaultImageId} options={{'': t('container.none'), ...imageNames(state)}}
      change={defaultImageId => set({...value, defaultImageId})} />
    <IntegerField label={t('container.retentionDays')} min={0} value={value.retentionDays} change={retentionDays => set({...value, retentionDays})} />
    <IntegerField label={t('container.exportHours')} min={0} value={value.exportHours} change={exportHours => set({...value, exportHours})} />
    <IntegerField label={t('container.backupDays')} min={0} value={value.backupDays} change={backupDays => set({...value, backupDays})} />
  </EditDialog>
}
