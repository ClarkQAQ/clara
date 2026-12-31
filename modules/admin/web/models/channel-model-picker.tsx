import { t } from '../../../../web/src/shared/i18n'
import { useRef, useState } from 'react'
import type { DiscoverChannelModelsResponse } from '../../../../web/src/rpc/cloud/v1/models_pb'
import { Checkbox } from '../../../../web/src/shared/ui/checkbox'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { Pager } from '../../../../web/src/shared/ui/forms/table'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { selectModels } from './admin-channel-values'
import { channelModelLimit, pageSize, routingOptions } from './routing-options'

export function ChannelModelPicker({catalog, excluded, close, add}: {
  catalog: DiscoverChannelModelsResponse
  excluded: string[]
  close: () => void
  add: (ids: Set<string>) => void
}) {
  const input = useRef<HTMLInputElement>(null)
  const [search, setSearch] = useState('')
  const [offset, setOffset] = useState(0)
  const [selected, setSelected] = useState(() => new Set<string>())
  const pageKey = JSON.stringify([search, offset])
  const page = usePanel(async signal => {
    if (!search.trim() && !offset) return {models: catalog.models, total: catalog.total}
    const result = await routingOptions('discovery', catalog.discoveryId, excluded)(search, offset, signal)
    return {models: result.options.map(option => option.value), total: result.total}
  }, pageKey)
  const {models = [], total = 0} = page.data ?? {}
  const all = models.length > 0 && models.every(id => selected.has(id))
  const remaining = channelModelLimit - excluded.length
  const overLimit = selected.size > remaining
  return <Dialog title={t('admin.channel.selectModel')} className="channel-discovery" close={close} initialFocus={input}>
    <div className="panel-edit">
      <input ref={input} type="search" aria-label={t('admin.channel.search')} placeholder={t('admin.channel.search')} spellCheck={false} value={search}
        onChange={event => { setSearch(event.target.value); setOffset(0) }} />
    </div>
    <PanelStatus {...page} />
    {!page.busy && !page.error && (models.length ? <>
      <div className="channel-discovery-toolbar">
        <label><Checkbox checked={all} onChange={event => setSelected(selectModels(selected, models, event.target.checked))} />{t('admin.channel.selectPage')}</label>
        <span className="subtle">{offset + 1}–{offset + models.length} / {total}</span>
      </div>
      <div className="channel-discovery-list" key={pageKey}>
        {models.map(id => <label key={id}><Checkbox checked={selected.has(id)}
          onChange={event => setSelected(selectModels(selected, [id], event.target.checked))} />
          <span>{id}</span>
        </label>)}
      </div>
      <Pager previous={offset ? () => setOffset(offset - pageSize) : undefined}
        next={offset + models.length < total ? () => setOffset(offset + pageSize) : undefined} />
    </> : <p className="subtle" role="status">{t('admin.model.noResults')}</p>)}
    {overLimit && <p className="error" role="alert">{t('admin.channel.remaining', {count: remaining})}</p>}
    <div className="dialog-actions">
      <button type="button" className="chip" onClick={close}>{t('common.cancel')}</button>
      <button type="button" className="primary" disabled={!selected.size || overLimit}
        onClick={() => add(selected)}>{t('admin.channel.addSelected', {count: selected.size})}</button>
    </div>
  </Dialog>
}
