import { SkillItems } from './skill-items'
import { StickerItems } from './sticker-items'
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { checkLibraryResponse, downloadPack, packLabel, packRequest, type PackKind, type ResourcePack } from '../library-api'
import { LibraryPacks, PackHistory, PackNameDialog } from './library-packs'
import { ArrowLeftIcon, DownloadIcon, EditIcon, HistoryIcon, TrashIcon, UsersIcon } from '../../../shared/ui/openai-icons'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { RowActions } from '../../../shared/ui/forms/table'
import { roleLabel } from '../../sharing/share-target'
import { StorageShareDialog } from '../../sharing/storage-members'
import { useStorageWatch } from '../../sharing/storage-sharing-data'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { WorkspacePageHeader } from '../../../shared/ui/workspace-page'
import './library-assets.css'

export function LibraryPackDetails({pack, close, standalone = false}: {pack: ResourcePack; close: (deleted?: boolean) => void; standalone?: boolean}) {
  const report = useErrorReporter()
  const entryId = pack.entryId
  const [version, setVersion] = useState(0)
  const [modal, setModal] = useState<'rename' | 'share' | 'history' | 'delete'>()
  const [exporting, setExporting] = useState(false)
  const back = useRef<HTMLButtonElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  useLayoutEffect(() => (standalone ? heading.current : back.current)?.focus(), [standalone])
  const metadata = usePanel(async signal => {
    const response = checkLibraryResponse(await packRequest(entryId, '', undefined, {signal}))
    return await response.json() as ResourcePack
  }, entryId)
  const refresh = metadata.refresh
  const changed = useCallback(async (quiet: boolean) => {
    setVersion(value => value + 1)
    await refresh(quiet)
  }, [refresh])
  useStorageWatch(entryId, changed)
  const current = metadata.data ?? pack
  const owner = current.role === 'owner'
  const label = packLabel[current.kind]
  const Items = current.kind === 'skill_pack' ? SkillItems : StickerItems
  const access = !owner && [current.ownerName, roleLabel[current.role]].filter(Boolean).join(' · ')

  async function exportPack() {
    setExporting(true)
    try { await downloadPack(current) }
    catch (reason) { report(reason) }
    finally { setExporting(false) }
  }

  const actions = metadata.data && !metadata.error && <div className="library-actions library-pack-actions">
    <TooltipButton type="button" className="icon" label="下载包 ZIP" disabled={exporting} onClick={() => void exportPack()}><DownloadIcon /></TooltipButton>
    <TooltipButton type="button" className="icon" label="变更历史" onClick={() => setModal('history')}><HistoryIcon /></TooltipButton>
    {owner && <>
      <TooltipButton type="button" className="icon" label={'分享' + label} onClick={() => setModal('share')}><UsersIcon /></TooltipButton>
      <RowActions label={label + '操作'} items={[
        {id:'rename', label:'重命名', icon:<EditIcon />, action:() => setModal('rename')},
        {id:'delete', label:'永久删除', icon:<TrashIcon />, danger:true, action:() => setModal('delete')},
      ]} />
    </>}
  </div>
  return <>
    {standalone ? <>
      <WorkspacePageHeader heading={<h1 ref={heading} tabIndex={-1}>{current.name}</h1>} actions={actions} />
      {access && <p className="subtle library-shared-description">{access}</p>}
    </> : <div className="library-managed-toolbar library-pack-toolbar">
      <TooltipButton ref={back} type="button" className="icon" label={'返回' + label + '列表'} onClick={() => close()}><ArrowLeftIcon /></TooltipButton>
      <div className="library-managed-name"><strong>{current.name}</strong>{access && <small>{access}</small>}</div>
      {actions}
    </div>}
    {metadata.data && !metadata.error ? <Items key={entryId + ':' + current.role} pack={current} version={version} /> :
      <PanelStatus {...metadata} refresh={() => void changed(false)} />}
    {!metadata.error && modal === 'history' && <PackHistory entryId={entryId} version={version} close={() => setModal(undefined)} />}
    {!metadata.error && owner && modal === 'share' && <StorageShareDialog target={current} close={() => setModal(undefined)} />}
    {!metadata.error && owner && modal === 'rename' && <PackNameDialog kind={current.kind} pack={current} close={() => setModal(undefined)} saved={() => void changed(true)} />}
    {!metadata.error && owner && modal === 'delete' && <ConfirmAction close={() => setModal(undefined)} action={{
      title:'永久删除' + label, label:'永久删除', danger:true,
      description:`永久删除「${current.name}」及包内所有内容？共享成员将失去访问权限。`,
      run:async () => {
        checkLibraryResponse(await packRequest(entryId, '', undefined, {method:'DELETE'}))
        close(true)
      },
    }} />}
  </>
}

function ResourceLibrary({kind}: {kind: PackKind}) {
  return <LibraryPacks kind={kind} detail={(pack, close) =>
    <LibraryPackDetails key={pack.entryId + ':' + pack.role} pack={pack} close={close} />} />
}

export function SkillsPage() { return <ResourceLibrary kind="skill_pack" /> }

export function StickersPage() { return <ResourceLibrary kind="sticker_pack" /> }
