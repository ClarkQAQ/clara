import { parentOf, manifest, type Member, type SkillFileAction } from './use-skill-file'
import { nameOf } from './asset-format'
import { useRef, useState } from 'react'
import { ChevronDown, ChevronRight, File as FileIcon, FilePlus, Folder, MoreHorizontal, Upload } from 'lucide-react'

export function SkillFileTree({files, directory, selection, writable, activate, setDirectory, setOp, addFiles}: {
  files: Member[]
  directory: string
  selection: string
  writable: boolean
  activate: (path: string) => void
  setDirectory: (dir: string) => void
  setOp: (action: SkillFileAction) => void
  addFiles: (files: File[]) => void
}) {
  const [folded, setFolded] = useState<string[]>([])
  const upload = useRef<HTMLInputElement>(null)
  function tree(dir: string): React.ReactNode {
    const children = files
      .filter((f) => parentOf(f.path) === dir)
      .sort((a, b) =>
        a.path === manifest
          ? -1
          : b.path === manifest
            ? 1
            : Number(b.directory) - Number(a.directory) || a.path.localeCompare(b.path)
      )
    return children.map((f) => (
      <li key={f.path}>
        <div className="skill-file-row" data-active={(f.directory ? directory : selection) === f.path}>
          <button
            onClick={() => {
              if (f.directory) {
                setDirectory(f.path)
                setFolded((prev) => (prev.includes(f.path) ? prev.filter((p) => p !== f.path) : [...prev, f.path]))
              } else activate(f.path)
            }}
          >
            {f.directory ? (
              <>
                {folded.includes(f.path) ? <ChevronRight /> : <ChevronDown />}
                <Folder />
              </>
            ) : (
              <FileIcon />
            )}
            {nameOf(f.path)}
          </button>
          {writable && f.path !== manifest && (
            <button
              className="icon"
              aria-label={f.path + ' 的操作'}
              onClick={() => setOp({ type: 'actions', path: f.path })}
            >
              <MoreHorizontal />
            </button>
          )}
        </div>
        {f.directory && !folded.includes(f.path) && <ul>{tree(f.path)}</ul>}
      </li>
    ))
  }
  return (
    <aside>
      <header>
        <button className="plain" onClick={() => setDirectory('')}>
          文件
        </button>
        <div>
          {writable && (
            <>
              <button
                className="chip skill-tree-action"
                aria-label="新建文本文件"
                title="新建文本文件"
                onClick={() => setOp({ type: 'create', path: '' })}
              >
                <FilePlus />
                <span>新建</span>
              </button>
              <button className="chip skill-tree-action" aria-label="上传文件" onClick={() => upload.current?.click()}>
                <Upload />
                <span>上传</span>
              </button>
            </>
          )}
          <input
            type="file"
            hidden
            multiple
            ref={upload}
            onChange={(e) => {
              addFiles(Array.from(e.target.files || []))
              e.target.value = ''
            }}
          />
        </div>
      </header>
      <ul>{tree('')}</ul>
    </aside>
  )
}
