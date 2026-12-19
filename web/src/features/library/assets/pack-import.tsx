import { useEffect, useRef, useState } from 'react'
import { Dialog } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { uploadLibraryZip, type PackKind, type SkillConflict } from '../library-api'

export function useLibraryZip(entryId: string, done: (replaced: boolean) => void) {
  const report = useErrorReporter()
  const [working, setWorking] = useState(false)
  const [conflict, setConflict] = useState<{file: File; value: SkillConflict}>()
  const active = useRef<AbortController>(undefined)
  useEffect(() => () => active.current?.abort(), [])

  async function upload(file: File, revision?: string) {
    if (active.current) return
    const controller = new AbortController()
    active.current = controller
    setWorking(true)
    try {
      const value = await uploadLibraryZip(entryId, file, revision, controller.signal)
      if (controller.signal.aborted) return
      if (value) setConflict({file, value})
      else {
        setConflict(undefined)
        done(!!revision)
      }
    } catch (reason) {
      if (!controller.signal.aborted) report(reason)
    } finally {
      active.current = undefined
      if (!controller.signal.aborted) setWorking(false)
    }
  }

  return {working, conflict, upload, dismiss:() => setConflict(undefined)}
}

export function ZipConflictDialog({kind, zip}: {kind: PackKind; zip: ReturnType<typeof useLibraryZip>}) {
  if (!zip.conflict) return null
  const {file, value} = zip.conflict
  const label = kind === 'skill_pack' ? '技能' : '贴纸'
  const conflicts = value.conflicts.length > 0
  return <Dialog title={conflicts ? '覆盖同名' + label : '列表已更新'} close={zip.dismiss} closeDisabled={zip.working}>
    <div className="dialog-confirmation-content">
      {conflicts ? <>
        <p>以下内容已存在。覆盖后将使用 ZIP 中的版本，旧版本无法恢复。</p>
        <ul className="library-conflicts">{value.conflicts.map(id => <li key={id}>{id}</li>)}</ul>
      </> : <p>内容已在其他位置更新。确认后将继续导入。</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={zip.working} onClick={zip.dismiss}>取消</button>
        <button type="button" className="primary" disabled={zip.working} onClick={() => void zip.upload(file, value.revision)}>
          {zip.working ? '处理中…' : conflicts ? '覆盖' + label : '继续导入'}
        </button>
      </div>
    </div>
  </Dialog>
}
