import { useState, type ReactNode } from 'react'
import { formatAccountTime, shortDateTime } from './account-time'
import { Dialog } from './dialog'
import { useErrorReporter } from './error-provider'
import { canEditPack, listPackHistory, listPacks, packLabel, savePack, transferToPack, type PackKind, type ResourcePack } from './library-api'
import { useKnowledgeCursor } from './knowledge-data'
import { PlusIcon } from './openai-icons'
import { EditDialog, field, PanelStatus, usePanel } from './panels'
import { usePreferences } from './preferences'
import { storageKindIcon } from './storage-members'
import { storageApi, useStorageWatch } from './storage-sharing-data'

export function PackNameDialog({kind, pack, close, saved}: {
  kind: PackKind; pack?: ResourcePack; close: () => void; saved: (pack: ResourcePack) => void
}) {
  const label = packLabel[kind]
  return <EditDialog title={pack ? '重命名' + label : '新建' + label} close={close} submit={pack ? '保存' : '创建'}
    save={async data => saved(await savePack(kind, field(data, 'name'), pack))}>
    <label>名称<input name="name" defaultValue={pack?.name} required autoFocus /></label>
  </EditDialog>
}

export function OwnedPacks({kind, detail}: {
  kind: PackKind; detail: (pack: ResourcePack, close: () => void) => ReactNode
}) {
  const list = usePanel(signal => listPacks(kind, signal), kind)
  const [pack, setPack] = useState<ResourcePack>()
  const [creating, setCreating] = useState(false)
  const label = packLabel[kind]
  const Icon = storageKindIcon(kind)
  if (pack) return detail(pack, () => {
    setPack(undefined)
    void list.refresh(true)
  })
  return <>
    <div className="library-managed-toolbar">
      <button type="button" className="primary inline" onClick={() => setCreating(true)}><PlusIcon />新建{label}</button>
    </div>
    <PanelStatus {...list} refresh={() => void list.refresh()} />
    {!list.busy && !list.error && (list.data?.length ?
      <ul className="library-managed-list" aria-label={label}>
        {list.data.map(item => <li className="library-managed-row" key={item.entryId}>
          <button type="button" className="library-open" onClick={() => setPack(item)}>
            <span className="library-file-icon"><Icon /></span><strong>{item.name}</strong>
          </button>
        </li>)}
      </ul> : <div className="library-empty"><Icon /><h2>暂无{label}</h2></div>)}
    {creating && <PackNameDialog kind={kind} close={() => setCreating(false)} saved={setPack} />}
  </>
}

export function PackTransferDialog({kind, paths, move, close, transferred}: {
  kind: PackKind; paths: string[]; move: boolean; close: () => void; transferred: () => void
}) {
  const report = useErrorReporter()
  const [id, setId] = useState('')
  const [busy, setBusy] = useState(false)
  const list = usePanel(async signal => {
    const [owned, shared] = await Promise.all([listPacks(kind, signal), storageApi.listSharedStorage({}, {signal})])
    return [...owned.filter(canEditPack).map(pack => ({...pack, ownerName:''})), ...shared.entries
      .filter(entry => entry.kind === kind && entry.role === 'editor')]
  })
  useStorageWatch(undefined, list.refresh)
  const packs = list.error ? [] : list.data ?? []
  const action = move ? '移动' : '复制'

  return <Dialog title={action + '到' + packLabel[kind]} close={close} closeDisabled={busy}>
    <PanelStatus {...list} refresh={() => void list.refresh()} />
    {!list.busy && !list.error && !packs.length && <p className="subtle">暂无可编辑的{packLabel[kind]}</p>}
    {!!packs.length && <form className="work-form" onSubmit={async event => {
      event.preventDefault()
      if (busy || !packs.some(pack => pack.entryId === id)) return
      setBusy(true)
      try {
        await transferToPack(id, paths, move)
        transferred()
        close()
      } catch (reason) {
        report(reason)
        void list.refresh(true)
      } finally {
        setBusy(false)
      }
    }}>
      <label>目标{packLabel[kind]}<select required value={id} onChange={event => setId(event.target.value)} disabled={busy} autoFocus>
        <option value="">选择{packLabel[kind]}</option>
        {packs.map(pack => <option key={pack.entryId} value={pack.entryId}>{pack.ownerName ? `${pack.name}（${pack.ownerName}）` : pack.name}</option>)}
      </select></label>
      {move && <p className="subtle">移动后，所选内容将从个人{kind === 'skill_pack' ? '技能' : '贴纸'}列表移除。</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={close} disabled={busy}>取消</button>
        <button className="primary" disabled={busy || !packs.some(pack => pack.entryId === id)}>{busy ? '处理中…' : action}</button>
      </div>
    </form>}
  </Dialog>
}

const operationLabel: Record<string, string> = {
  create:'创建', mkdir:'创建文件夹', rename:'重命名', write:'保存', update:'更新', replace:'替换',
  delete:'删除', remove:'删除', import:'导入 ZIP', copy:'复制', move:'移动', meta:'修改属性',
}

export function PackHistory({entryId, version, close}: {entryId: string; version: number; close: () => void}) {
  const {timezone} = usePreferences()
  const history = useKnowledgeCursor(`${entryId}:${version}`, (cursor, signal) => listPackHistory(entryId, cursor, signal))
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
