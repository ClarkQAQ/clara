import { MembersDialog } from './space-members'
import { useEffect, useRef, useState } from 'react'
import { ConfirmAction, Dialog } from '../../shared/ui/dialog'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { knowledgeApi } from './knowledge-api'
import { refreshKnowledgeDirectory } from './knowledge-data'
import { knowledgePath } from './knowledge-route'
import { EditIcon, LinkIcon, TrashIcon, UsersIcon } from '../../shared/ui/openai-icons'
import type { KnowledgeSpace } from '../../rpc/cloud/v1/knowledge_spaces_pb'
import { SidebarMenu, type SidebarMenuItem } from '../../shared/ui/sidebar-menu'

export function SpaceForm({space, close, saved}: {
  space?: KnowledgeSpace; close: () => void; saved: (space: KnowledgeSpace) => void
}) {
  const report = useErrorReporter()
  const [name, setName] = useState(space?.name ?? '')
  const [description, setDescription] = useState(space?.description ?? '')
  const [busy, setBusy] = useState(false)
  return <Dialog title={space ? '空间设置' : '创建资料空间'} close={close} closeDisabled={busy}>
    <form className="work-form" onSubmit={async event => {
      event.preventDefault()
      if (busy || !name.trim()) return
      setBusy(true)
      try {
        const values = {name:name.trim(),description:description.trim()}
        const response = space ? await knowledgeApi.updateSpace({spaceId: space.id, ...values, baseMetadataRevision: space.metadataRevision}) : await knowledgeApi.createSpace(values)
        refreshKnowledgeDirectory()
        saved(response)
      } catch (reason) {
        report(reason)
      } finally {
        setBusy(false)
      }
    }}>
      <label>空间名称<input required maxLength={100} value={name} onChange={event => setName(event.target.value)}
        autoFocus disabled={busy} /></label>
      <label>空间说明<textarea rows={3} maxLength={1000} value={description} onChange={event => setDescription(event.target.value)}
        disabled={busy} /></label>
      <div className="dialog-actions">
        <button className="chip" type="button" onClick={close} disabled={busy}>取消</button>
        <button className="primary" disabled={busy || !name.trim()}>{busy ? '正在保存…' : space ? '保存设置' : '创建空间'}</button>
      </div>
    </form>
  </Dialog>
}

type SpaceAction = 'share' | 'settings' | 'remove'
export type SpaceDialog = {space: KnowledgeSpace; action: SpaceAction}

function copySpaceLink(spaceId: string) {
  return navigator.clipboard.writeText(new URL(knowledgePath({spaceId}), location.origin).href)
}

export function useSpaceLinkCopy() {
  const report = useErrorReporter()
  const [copied, setCopied] = useState(false)
  const timer = useRef<number>(undefined)
  useEffect(() => () => window.clearTimeout(timer.current), [])
  async function copy(space: KnowledgeSpace) {
    try {
      await copySpaceLink(space.id)
      setCopied(true)
      window.clearTimeout(timer.current)
      timer.current = window.setTimeout(() => setCopied(false), 2500)
    } catch (reason) {
      report(reason)
    }
  }
  return {copy,copied}
}

export function SpaceActionsMenu({anchor, space, label, close, select, copy, viewTrash, views = []}: {
  anchor: HTMLButtonElement; space: KnowledgeSpace; label: string; close: () => void
  select: (action: SpaceAction) => void; copy: () => void; viewTrash?: () => void
  views?: {id: string; label: string; checked: boolean; action: () => void}[]
}) {
  function pick(run: () => void) {
    close()
    anchor.focus({preventScroll:true})
    run()
  }
  const items: SidebarMenuItem[] = [
    ...views.map(item => ({...item, action:() => pick(item.action)})),
    {id:'share', label:space.role === 'owner' ? '分享空间' : '空间成员', icon:<UsersIcon />, separated:views.length > 0,
      action:() => pick(() => select('share'))},
    {id:'copy', label:'复制访问地址', icon:<LinkIcon />, action:() => pick(copy)},
  ]
  if (space.role === 'owner') {
    items.push({id:'settings', label:'空间设置', icon:<EditIcon />, action:() => pick(() => select('settings'))})
  }
  if (viewTrash && space.role !== 'viewer') {
    items.push({id:'trash', label:'空间回收站', icon:<TrashIcon />, separated:true, action:() => pick(viewTrash)})
  }
  if (space.role === 'owner') {
    items.push({id:'remove', label:'移到回收站', icon:<TrashIcon />, danger:true, separated:true, action:() => pick(() => select('remove'))})
  }
  return <SidebarMenu anchor={anchor} close={close} label={label} items={items} />
}

export function SpaceActionDialog({dialog, close, onRemove}: {
  dialog: SpaceDialog; close: () => void; onRemove: (spaceId: string) => void
}) {
  const {space,action} = dialog
  if (action === 'share') return <MembersDialog space={space} close={close} />
  if (action === 'remove') return <ConfirmAction close={close} action={{
    title:'将空间移到回收站', description:`「${space.name}」移到回收站后，成员将暂时无法访问。`, label:'移到回收站', danger:true,
    run:async () => {
      await knowledgeApi.deleteSpace({spaceId:space.id})
      refreshKnowledgeDirectory()
      onRemove(space.id)
    },
  }} />
  return <SpaceForm space={space} close={close} saved={close} />
}
