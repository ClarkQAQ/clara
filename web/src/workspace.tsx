import { useEffect, useRef, useState } from 'react'
import { Check, ChevronLeft, ChevronRight, File, Folder, FolderPlus, Search } from 'lucide-react'
import { api } from './api'
import { Dialog } from './dialog'
import type { ComposerAttachment } from './home-composer-draft'
import { useKnowledgeCursor } from './knowledge-data'
import { libraryAttachment } from './library-nodes'
import { TooltipButton } from './tooltip'
import type { GetUsageResponse } from './rpc/cloud/v1/accounts_pb'
import { SettingRow, SettingsGroup } from './settings-components'

export { Dialog }

type Report = (reason:unknown) => void

export { ModelPicker, type ModelPickerHandle } from './model-picker'

function parentPath(path: string) {
  return path.slice(0, path.lastIndexOf('/')) || '/'
}

export function FilePicker({ close, pick, root = '/', includeFolders = false }: {
  close: () => void; pick: (files: ComposerAttachment[]) => void; root?: string; includeFolders?: boolean
}) {
  const [path, setPath] = useState(root)
  const [term, setTerm] = useState('')
  const [selected, setSelected] = useState<Map<string, ComposerAttachment>>()
  const search = useRef<HTMLInputElement>(null)
  const {items, busy, error, refresh} = useKnowledgeCursor(JSON.stringify([path, term]), async (_cursor, signal) => {
    const result = await api.listFiles({path, term}, {signal})
    return {items: result.files, cursor: ''}
  })

  function submit(files: ComposerAttachment[]) {
    pick(files)
    close()
  }

  function choose(file: ComposerAttachment, multiple: boolean) {
    if (!selected && !multiple) return submit([file])
    setSelected(current => {
      const next = new Map(current)
      if (!next.delete(file.path)) next.set(file.path, file)
      return next
    })
  }

  function open(folder: string) {
    setPath(folder)
    setTerm('')
  }

  return <Dialog title={includeFolders ? '从项目文件夹添加' : '从资料库添加'} close={close}>
    <div className="picker-search"><Search aria-hidden="true" />
      <input ref={search} aria-label="搜索资料库" value={term} onChange={event => setTerm(event.target.value)} />
    </div>
    <div className="file-picker-path">
      <button type="button" className="icon" aria-label="上一级" disabled={path === root} onClick={() => setPath(parentPath(path))}>
        <ChevronLeft aria-hidden="true" />
      </button><span className="file-picker-name">{path}</span>
      {includeFolders && !selected && <button type="button" className="chip" onClick={() => setSelected(new Map())}>多选</button>}
    </div>
    <div className="file-picker-list">
      {busy && <p className="subtle" role="status">正在读取文件…</p>}
      {error && <div className="file-picker-error" role="status">
        {error}<button type="button" className="chip" onClick={() => void refresh()}>重试</button>
      </div>}
      {!busy && !error && !items.length && <p className="subtle">没有匹配的文件</p>}
      {items.map(file => {
        const parent = parentPath(file.path)
        const name = file.path.split('/').at(-1) || file.path
        const selectableFolder = includeFolders && file.directory && !!file.entryId
        const attachment = selectableFolder
          ? libraryAttachment({id: file.entryId, path: file.path, name, kind: 'folder'})
          : {path: file.path, name}
        const browse = file.directory && !(selectableFolder && selected)
        const checked = !browse && selected?.has(attachment.path)
        return <div className="library-picker-row" key={file.path}>
          <button type="button" className="nav-row" aria-pressed={browse ? undefined : checked}
            onClick={event => browse ? open(file.path) : choose(attachment, event.ctrlKey || event.metaKey)}>
            {file.directory ? <Folder aria-hidden="true" /> : <File aria-hidden="true" />}
            <span className="file-picker-name">
              {name}
              {parent !== path && <small>{parent}</small>}
            </span>
            {browse && includeFolders ? <ChevronRight aria-hidden="true" /> : checked && <Check size={18} aria-hidden="true" />}
          </button>
          {selectableFolder && (selected
            ? <TooltipButton className="icon" label={'浏览子项 ' + name} onClick={() => open(file.path)}><ChevronRight aria-hidden="true" /></TooltipButton>
            : <TooltipButton className="icon" label={'添加文件夹 ' + name} onClick={event => choose(attachment, event.ctrlKey || event.metaKey)}><FolderPlus aria-hidden="true" /></TooltipButton>)}
        </div>
      })}
    </div>
    {selected && <div className="dialog-actions file-picker-selection">
      <span role="status">已选择 {selected.size} {includeFolders ? '项' : '个文件'}</span>
      <button type="button" className="chip" onClick={() => {
        setSelected(undefined)
        search.current?.focus()
      }}>取消多选</button>
      <button type="button" className="primary" disabled={!selected.size} onClick={() => submit([...selected.values()])}>添加</button>
    </div>}
  </Dialog>
}

export { Appearance } from './appearance'

export function formatBytes(value:bigint) {
  const size=Number(value)
  if(size<1024)return size+' B'
  if(size<1024**2)return (size/1024).toFixed(1)+' KB'
  if(size<1024**3)return (size/1024**2).toFixed(1)+' MB'
  return (size/1024**3).toFixed(1)+' GB'
}

function useStorageUsage(revision: number, report?: Report) {
  const [usage, setUsage] = useState<GetUsageResponse>()
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void api.getUsage({}, {signal}).then(result => {
      if (!signal.aborted) setUsage(result)
    }).catch(reason => {
      if (!signal.aborted) {
        setUsage(undefined)
        report?.(reason)
      }
    })
    return () => controller.abort()
  }, [revision, report])
  if (!usage) return
  const {storageBytes, storageQuota, storageDisabled} = usage
  const quota = storageDisabled ? '不可用' : storageQuota ? formatBytes(storageQuota) : '不限'
  return {storageBytes, storageQuota, storageDisabled, used: formatBytes(storageBytes), quota}
}

export function LibraryStorageUsage({revision}: {revision: number}) {
  const usage = useStorageUsage(revision)
  return usage && <span className="library-storage-usage" role="status" aria-label="存储用量">
    {usage.storageDisabled ? '已用 ' + usage.used + ' · 存储已关闭' : usage.used + ' / ' + usage.quota}
  </span>
}

export function Storage({ openFiles,report }: {openFiles:()=>void;report:Report}) {
  const usage = useStorageUsage(0, report)
  return <div className="storage-content">
    <SettingsGroup title="存储用量">
      <SettingRow label="已使用">
        <span className="storage-amount">{usage?.used ?? '—'}</span>
      </SettingRow>
      <SettingRow label="存储配额">
        <span className="storage-amount">{usage?.quota ?? '—'}</span>
      </SettingRow>
      {!!usage?.storageQuota && !usage.storageDisabled && <progress aria-label="存储使用率"
        value={Number(usage.storageBytes > usage.storageQuota ? usage.storageQuota : usage.storageBytes)} max={Number(usage.storageQuota)} />}
      <SettingRow label="文件">
        <button type="button" className="chip" aria-label="打开文件" onClick={openFiles}>打开</button>
      </SettingRow>
    </SettingsGroup>
  </div>
}
