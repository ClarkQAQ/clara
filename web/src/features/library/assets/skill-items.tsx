import { dateTime } from './asset-format'
import { useLibraryZip, ZipConflictDialog } from './pack-import'
import { Empty, Loading } from './asset-list-state'
import { libraryJSON, openLibraryFile, type LibraryNode } from '../library-nodes'
import { useEffect, useRef, useState } from 'react'
import { Sparkles } from 'lucide-react'
import { formatAccountTime, shortDateTime } from '../../../shared/lib/account-time'
import { Checkbox } from '../../../shared/ui/checkbox'
import { ConfirmAction, type ConfirmActionOptions } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import {
  canEditPack, checkLibraryResponse, downloadPack, listManagedSkills, packRequest, type ManagedSkill,
  type ResourcePack,
} from '../library-api'
import { LibrarySearch } from '../browser/library-search'
import { DownloadIcon, TrashIcon, UploadIcon } from '../../../shared/ui/openai-icons'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { TooltipButton } from '../../../shared/ui/tooltip'

export function SkillItems({pack, version}: {pack: ResourcePack; version: number}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [skills, setSkills] = useState<ManagedSkill[]>()
  const [selected, setSelected] = useState<string[]>([])
  const [term, setTerm] = useState('')
  const [loadFailed, setLoadFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [exporting, setExporting] = useState(false)
  const [action, setAction] = useState<ConfirmActionOptions>()
  const [status, setStatus] = useState('')
  const uploadInput = useRef<HTMLInputElement>(null)
  const entryId = pack.entryId
  const writable = canEditPack(pack)
  const zip = useLibraryZip(entryId, replaced => {
    setStatus(replaced ? '技能已覆盖' : '技能已上传')
    refresh()
  })

  function refresh() {
    setLoadFailed(false)
    setAttempt(value => value + 1)
  }

  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    void listManagedSkills(entryId, signal).then(items => {
      if (signal.aborted) return
      setSkills(items)
      setLoadFailed(false)
      setSelected(ids => ids.filter(id => items.some(item => item.id === id)))
    }).catch(reason => {
      if (!signal.aborted) {
        setLoadFailed(true)
        report(reason)
      }
    })
    return () => controller.abort()
  }, [attempt, entryId, report, version])

  async function exportSkills(ids: string[]) {
    setExporting(true)
    try { await downloadPack(pack, ids) }
    catch (reason) { report(reason) }
    finally { setExporting(false) }
  }

  function remove(skill: ManagedSkill) {
    setAction({title:'永久删除技能', description:`永久删除技能「${skill.name || skill.id}」？此操作无法撤销。`, label:'永久删除', danger:true, run:async () => {
      checkLibraryResponse(await packRequest(entryId, 'items', {path:'/' + skill.id, recursive:'1'}, {method:'DELETE'}))
      setSkills(items => items?.filter(item => item.id !== skill.id))
      setSelected(items => items.filter(id => id !== skill.id))
      setStatus('技能已删除')
      refresh()
    }})
  }

  const query = term.trim().toLocaleLowerCase()
  const shown = query ? skills?.filter(skill => [skill.id, skill.name, skill.title, skill.description, ...(skill.tags ?? [])]
    .some(value => value?.toLocaleLowerCase().includes(query))) : skills
  return <>
    <div className="library-managed-toolbar">
      <div className="library-actions library-managed-actions">
        <LibrarySearch label="搜索技能" value={term} change={setTerm} />
        {writable && <button type="button" className="primary inline" disabled={zip.working} onClick={() => uploadInput.current?.click()}><UploadIcon />导入 ZIP</button>}
      </div>
    </div>
    {writable && <p className="subtle library-summary">ZIP 须包含 <code>SKILL.md</code>。</p>}
    {writable && <input type="file" hidden ref={uploadInput} aria-label="技能 ZIP" accept=".zip,application/zip" onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (file) {
        setStatus('')
        void zip.upload(file)
      }
    }} />}
    <div className="library-managed-toolbar">
      <span className="subtle" role="status">{status || (selected.length ? `已选择 ${selected.length} 项` : '')}</span>
      <div className="library-actions">
        <button type="button" className="chip" disabled={!selected.length || exporting} onClick={() => void exportSkills(selected)}><DownloadIcon />下载所选 ZIP</button>
      </div>
    </div>
    {!skills || loadFailed ? <Loading failed={loadFailed} retry={refresh} /> : !shown?.length ?
      <Empty icon={Sparkles} title={query ? '没有匹配的技能' : '暂无技能'} /> :
      <ul className="library-managed-list" aria-label="包内技能">
        {shown.map(skill => <li className="library-managed-row" key={skill.id}>
          <Checkbox aria-label={'选择技能 ' + skill.id} checked={selected.includes(skill.id)} onChange={event => {
            const checked = event.target.checked
            setSelected(ids => checked ? [...ids, skill.id] : ids.filter(id => id !== skill.id))
            setStatus('')
          }} />
          <span className="library-file-icon"><Sparkles /></span>
          <div className="library-managed-name">
            <button className="plain" onClick={()=>void libraryJSON<LibraryNode>('entry',{packId:pack.entryId,relativePath:skill.id}).then(n=>openLibraryFile(n.id)).catch(report)}>{skill.name || skill.id}</button>
            {skill.id !== skill.name && <small>{skill.id}</small>}
            {skill.description && <small>{skill.description}</small>}
            {!skill.valid && <small>缺少有效的 SKILL.md</small>}
            <small><time dateTime={dateTime(skill.modifiedAt)}>{formatAccountTime(skill.modifiedAt, timezone, shortDateTime)}</time></small>
          </div>
          <div className="library-row-actions">
            <TooltipButton type="button" className="icon" label={'下载技能 ' + skill.id} disabled={exporting} onClick={() => void exportSkills([skill.id])}><DownloadIcon /></TooltipButton>
            {writable && <TooltipButton type="button" className="icon" label={'删除技能 ' + skill.id} onClick={() => remove(skill)}><TrashIcon /></TooltipButton>}
          </div>
        </li>)}
      </ul>}
    {writable && <ZipConflictDialog kind="skill_pack" zip={zip} />}
    {writable && action && <ConfirmAction action={action} close={() => setAction(undefined)} />}
  </>
}
