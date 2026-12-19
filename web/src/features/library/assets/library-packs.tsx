import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { formatAccountTime, shortDateTime } from '../../../shared/lib/account-time'
import { Dialog } from '../../../shared/ui/dialog'
import { listPackHistory, listPacks, packLabel, savePack, type PackKind, type ResourcePack } from '../library-api'
import { LibrarySearch } from '../browser/library-search'
import { useCursor } from '../../../shared/lib/use-cursor'
import { ChevronRightIcon } from '../../../shared/ui/openai-icons'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { roleLabel, storageKindIcon } from '../../sharing/share-target'
import { useStorageWatch } from '../../sharing/storage-sharing-data'

export function PackNameDialog({kind, pack, close, saved}: {
  kind: PackKind; pack?: ResourcePack; close: () => void; saved: (pack: ResourcePack) => void
}) {
  const label = packLabel[kind]
  return <EditDialog title={pack ? '重命名' + label : '新建' + label} close={close} submit={pack ? '保存' : '创建'}
    save={async data => saved(await savePack(kind, field(data, 'name'), pack))}>
    <label>名称<input name="name" defaultValue={pack?.name} required autoFocus /></label>
  </EditDialog>
}

export function LibraryPacks({kind, detail}: {
  kind: PackKind; detail: (pack: ResourcePack, close: (deleted?: boolean) => void) => ReactNode
}) {
  const list = usePanel(signal => listPacks(kind, signal), kind)
  const refresh = list.refresh
  useStorageWatch(undefined, refresh)
  const [selected, setSelected] = useState<ResourcePack>()
  const [creating, setCreating] = useState(false)
  const [term, setTerm] = useState('')
  const [deletedId, setDeletedId] = useState('')
  const createButton = useRef<HTMLButtonElement>(null)
  const cards = useRef<HTMLUListElement>(null)
  const returnTo = useRef<string>(undefined)
  const label = packLabel[kind]
  const Icon = storageKindIcon(kind)

  useEffect(() => {
    const onFocus = () => void refresh(true)
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [refresh])

  useLayoutEffect(() => {
    if (selected || list.busy || returnTo.current === undefined) return
    const card = returnTo.current && cards.current?.querySelector<HTMLButtonElement>(
      `[data-pack-id="${CSS.escape(returnTo.current)}"]`,
    )
    const target = card || createButton.current
    target?.focus()
    returnTo.current = undefined
  }, [selected, list.busy])

  const query = term.trim().toLocaleLowerCase()
  const packs = list.data?.filter(pack => pack.entryId !== deletedId && (
    pack.name.toLocaleLowerCase().includes(query) ||
    (pack.role !== 'owner' && pack.ownerName.toLocaleLowerCase().includes(query))
  ))
  const openPack = selected && (list.data?.find(pack => pack.entryId === selected.entryId) ?? selected)
  return <section className="library-page library-managed" aria-label={label}>
    <header className="library-heading">
      <h1>{label}</h1>
      {!openPack && <div className="library-actions">
        <LibrarySearch label={'搜索' + label} value={term} change={setTerm} />
        <button ref={createButton} type="button" className="primary inline" aria-label={'创建' + label}
          onClick={() => setCreating(true)}>创建</button>
      </div>}
    </header>
    {openPack ? detail(openPack, deleted => {
      if (deleted) setDeletedId(openPack.entryId)
      returnTo.current = deleted ? '' : openPack.entryId
      setSelected(undefined)
      void refresh(true)
    }) : <>
      <PanelStatus {...list} refresh={() => void refresh()} />
      {!list.busy && !list.error && (packs?.length ?
        <ul ref={cards} className="library-pack-cards" aria-label={label}>
          {packs.map(pack => <li key={pack.entryId}>
            <button type="button" className="library-pack-card" data-pack-id={pack.entryId} onClick={() => setSelected(pack)}>
              <span className="library-pack-cover" aria-hidden="true"><Icon /></span>
              <span className="library-pack-caption">
                <span className="library-pack-title"><strong>{pack.name}</strong><ChevronRightIcon aria-hidden="true" /></span>
                {pack.role !== 'owner' && <small>{[pack.ownerName, roleLabel[pack.role]].filter(Boolean).join(' · ')}</small>}
              </span>
            </button>
          </li>)}
        </ul> : <div className="library-empty"><Icon aria-hidden="true" /><h2>{query ? '没有匹配的' + label : '暂无' + label}</h2></div>)}
      {creating && <PackNameDialog kind={kind} close={() => setCreating(false)} saved={pack => {
        setTerm('')
        setSelected(pack)
        void refresh(true)
      }} />}
    </>}
  </section>
}

const operationLabel: Record<string, string> = {
  create:'创建', mkdir:'创建文件夹', rename:'重命名', write:'保存', update:'更新', replace:'替换',
  delete:'删除', remove:'删除', import:'导入 ZIP', copy:'复制', move:'移动', meta:'修改属性',
}

export function PackHistory({entryId, version, close}: {entryId: string; version: number; close: () => void}) {
  const {timezone} = usePreferences()
  const history = useCursor(`${entryId}:${version}`, (cursor, signal) => listPackHistory(entryId, cursor, signal))
  return <Dialog title="变更历史" close={close}>
    <PanelStatus {...history} refresh={() => void history.refresh()} />
    {!history.error && history.items.length > 0 && <ul className="library-managed-list" aria-label="变更历史">
      {history.items.map(change => {
        const paths = [change.previousPaths?.join('、'), change.paths?.join('、')].filter(Boolean).join(' → ')
        return <li className="library-managed-row" key={change.id}>
          <div className="library-managed-name">
            <strong>{operationLabel[change.operation] || '修改'}{change.actorName && ' · ' + change.actorName}</strong>
            <small><time dateTime={new Date(change.createdAt).toISOString()}>{formatAccountTime(change.createdAt, timezone, shortDateTime)}</time></small>
            {paths && <small>{paths}</small>}
          </div>
        </li>
      })}
    </ul>}
    {!history.busy && !history.error && !history.items.length && <p className="subtle">暂无变更记录</p>}
    {history.cursor && <button type="button" className="chip" disabled={history.busy} onClick={history.more}>加载更多</button>}
  </Dialog>
}
