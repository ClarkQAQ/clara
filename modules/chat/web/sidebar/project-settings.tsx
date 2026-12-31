import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import {
  Book, Brain, Briefcase, ChartNoAxesColumn, ChevronLeft, Code, Coins, Dumbbell, FlaskConical, Flower2,
  Gift, Globe, GraduationCap, Heart, Languages, Medal, Music, Notebook, Palette, PawPrint,
  Pencil, PenTool, Plane, Popcorn, Puzzle, Scale, Scissors, Search, Stethoscope, Terminal, Wrench,
} from 'lucide-react'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { FloatingOptions } from '../../../../web/src/shared/ui/dropdown'
import { MarkdownSettingsEditor } from '@clara/settings/web/global-instructions'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { FolderIcon, FolderOpenIcon } from '../../../../web/src/shared/ui/openai-icons'
import { api } from '../../../../web/src/shared/api/api'
import type { SidebarGroup } from '../../../../web/src/rpc/cloud/v1/preferences_pb'
import type { File as WorkspaceFile } from '../../../../web/src/rpc/cloud/v1/workspace_pb'

const icons = {
  folder: ['chat.icon.folder', FolderIcon],
  coins: ['chat.icon.money', Coins],
  book: ['chat.icon.books', Book],
  graduation: ['chat.icon.study', GraduationCap],
  pencil: ['chat.icon.writing', Pencil],
  'pen-tool': ['chat.icon.design', PenTool],
  code: ['chat.html.code', Code],
  terminal: ['chat.icon.terminal', Terminal],
  music: ['chat.icon.music', Music],
  popcorn: ['chat.icon.movie', Popcorn],
  scissors: ['chat.icon.craft', Scissors],
  palette: ['chat.icon.art', Palette],
  stethoscope: ['chat.icon.health', Stethoscope],
  puzzle: ['chat.icon.puzzle', Puzzle],
  flower: ['chat.icon.flower', Flower2],
  briefcase: ['chat.icon.briefcase', Briefcase],
  chart: ['chat.icon.chart', ChartNoAxesColumn],
  medal: ['chat.icon.medal', Medal],
  dumbbell: ['chat.icon.fitness', Dumbbell],
  notebook: ['chat.icon.notes', Notebook],
  scale: ['chat.icon.scales', Scale],
  globe: ['chat.icon.globe', Globe],
  plane: ['chat.icon.travel', Plane],
  languages: ['chat.icon.language', Languages],
  wrench: ['chat.context.tools', Wrench],
  paw: ['chat.icon.pet', PawPrint],
  flask: ['chat.icon.experiment', FlaskConical],
  brain: ['chat.context.reasoning', Brain],
  heart: ['chat.icon.heart', Heart],
  gift: ['chat.icon.gift', Gift],
} as const

const colors = [
  ['', 'chat.context.default'], ['#f2716b', 'chat.color.red'], ['#fa905d', 'chat.color.orange'], ['#f9d45d', 'chat.color.yellow'],
  ['#62c67b', 'chat.color.green'], ['#4e99f6', 'chat.color.blue'], ['#a47cf1', 'chat.color.purple'], ['#eb93bd', 'chat.color.pink'],
] as const

export function ProjectIcon({ project, className, expanded = false }: {
  project: Pick<SidebarGroup, 'icon' | 'color'>
  className?: string
  expanded?: boolean
}) {
  const icon = icons[project.icon as keyof typeof icons]?.[1] ?? FolderIcon
  const Icon = expanded && icon === FolderIcon ? FolderOpenIcon : icon
  return <Icon className={className} style={project.color ? { color: project.color } : undefined} aria-hidden="true" />
}

export type ProjectSettings = Pick<SidebarGroup, 'title' | 'icon' | 'color' | 'folderEntryId'>

export function ProjectSettingsDialog({ project, close, save, remove, report, busy }: {
  project?: SidebarGroup
  close: () => void
  save: (value: ProjectSettings) => Promise<void>
  remove: () => void
  report: (error: unknown) => void
  busy: boolean
}) {
  const [value, setValue] = useState<ProjectSettings>(() => ({
    title: project?.title ?? '',
    icon: project?.icon || 'folder',
    color: project?.color ?? '',
    folderEntryId: project?.folderEntryId,
  }))
  const [showIcons, setShowIcons] = useState(false)
  const [folderPath, setFolderPath] = useState(project?.folderPath ?? '')
  const [showFolders, setShowFolders] = useState(false)
  const [query, setQuery] = useState('')
  const group = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const search = useRef<HTMLInputElement>(null)
  const pickerId = useId()
  const needle = query.trim().toLowerCase()
  const options = Object.entries(icons).filter(([id, [label]]) => id.includes(needle) || t(label).toLowerCase().includes(needle))
  useLayoutEffect(() => {
    if (showIcons) search.current?.focus()
  }, [showIcons])

  return <Dialog title={project ? t('chat.project.settings') : t('chat.project.create')} className="project-settings-dialog" close={() => {
    if (showIcons) setShowIcons(false)
    else if (!busy) close()
  }}>
    <form className="project-settings-form" onSubmit={event => {
      event.preventDefault()
      const title = value.title.trim()
      if (title && value.folderEntryId && !busy) void save({ ...value, title }).catch(report)
    }}>
      <div className="project-settings-field">
        <label htmlFor={pickerId + '-title'}>{t('chat.project.name')}</label>
        <div className="project-name-control" ref={group}>
          <button type="button" aria-label={t('chat.project.chooseIcon')} aria-expanded={showIcons} aria-controls={pickerId}
            ref={trigger} disabled={busy} onClick={() => { setQuery(''); setShowIcons(!showIcons) }}>
            <ProjectIcon project={value} />
          </button>
          <input id={pickerId + '-title'} autoFocus placeholder={t('chat.project.placeholder')} maxLength={80} required value={value.title} disabled={busy}
            onChange={event => setValue({ ...value, title: event.target.value })} />
        </div>
        {showIcons && <FloatingOptions anchor={trigger} root={group} close={() => setShowIcons(false)}
          id={pickerId} label={t('chat.project.iconAndColor')} minWidth={350}>
          <div className="project-icon-picker" onKeyDown={event => {
            if (event.key !== 'Escape') return
            event.preventDefault()
            event.stopPropagation()
            setShowIcons(false)
            trigger.current?.focus()
          }}>
            <label className="project-icon-search"><Search aria-hidden="true" />
              <input ref={search} aria-label={t('chat.project.searchIcons')} placeholder={t('chat.project.searchIcons')} value={query} onChange={event => setQuery(event.target.value)} />
            </label>
            <div className="project-color-options" role="group" aria-label={t('chat.project.color')}>
              {colors.map(([color, label]) => <button key={color} type="button" aria-label={t(label)} title={t(label)}
                aria-pressed={value.color === color} style={{ backgroundColor: color || 'var(--foreground)' }}
                onClick={() => setValue({ ...value, color })} />)}
            </div>
            <div className="dropdown-items project-icon-options" role="group" aria-label={t('chat.project.icon')}>
              {options.map(([id, [label, Icon]]) => <button key={id} type="button" aria-label={t(label)} title={t(label)}
                aria-pressed={value.icon === id} onClick={() => {
                  setValue({ ...value, icon: id })
                  setShowIcons(false)
                  trigger.current?.focus()
                }}><Icon aria-hidden="true" /></button>)}
              {!options.length && <p className="subtle">{t('chat.project.noIcons')}</p>}
            </div>
          </div>
        </FloatingOptions>}
      </div>
      <div className="project-settings-field">
        <span id={pickerId + '-folder'}>{t('chat.project.folder')}</span>
        <button type="button" className="chip" aria-describedby={pickerId + '-folder'} disabled={busy}
          onClick={() => setShowFolders(true)}><FolderIcon aria-hidden="true" />{folderPath || t('chat.project.chooseFolder')}</button>
      </div>
      <div className="project-settings-actions">
        {project && <button type="button" className="chip danger" disabled={busy} onClick={event => {
          event.currentTarget.focus({preventScroll: true})
          remove()
        }}>{t('chat.project.delete')}</button>}
        <button className="primary" disabled={busy || !value.title.trim() || !value.folderEntryId}>{project ? t('chat.project.save') : t('chat.project.create')}</button>
      </div>
    </form>
    {project && <MarkdownSettingsEditor key={project.id} resource="project-instructions" project={project.id}
      title={t('chat.project.rules')}
      placeholder={t('chat.project.rulesHint')} saveLabel={t('chat.project.saveRules')} disabled={busy} />}
    {showFolders && <ProjectFolderPicker close={() => setShowFolders(false)} report={report} pick={folder => {
      setFolderPath(folder.path)
      setValue({ ...value, folderEntryId: folder.entryId })
      setShowFolders(false)
    }} />}
  </Dialog>
}

function ProjectFolderPicker({close, pick, report}: {
  close: () => void; pick: (folder: WorkspaceFile) => void; report: (error: unknown) => void
}) {
  const [trail, setTrail] = useState<WorkspaceFile[]>([])
  const [folders, setFolders] = useState<WorkspaceFile[]>()
  const [revision, setRevision] = useState(0)
  const [loadFailed, setLoadFailed] = useState(false)
  const [name, setName] = useState<string>()
  const [saving, setSaving] = useState(false)
  const current = trail.at(-1)
  const directory = current?.path ?? '/'
  useEffect(() => {
    const request = new AbortController()
    setFolders(undefined)
    setLoadFailed(false)
    void api.listFiles({path: directory}, {signal: request.signal}).then(({files}) => {
      if (!request.signal.aborted) setFolders(files.filter(file => file.directory && file.entryId && file.path !== '/.agents'))
    }).catch(reason => {
      if (!request.signal.aborted) {
        setLoadFailed(true)
        report(reason)
      }
    })
    return () => request.abort()
  }, [directory, revision, report])

  async function createFolder() {
    const folder = name?.trim()
    if (!folder || folder === '.' || folder === '..' || /[/\\]/.test(folder) || directory === '/' && folder === '.agents') {
      report(new DisplayError(() => t('chat.project.invalidName')))
      return
    }
    setSaving(true)
    try {
      await api.makeDirectory({path: directory.replace(/\/$/, '') + '/' + folder})
      setName(undefined)
      setRevision(value => value + 1)
    } catch (error) {
      report(error)
    } finally {
      setSaving(false)
    }
  }

  return <Dialog title={t('chat.project.selectFolder')} close={close} closeDisabled={saving}>
    <div className="file-picker-path"><button type="button" className="icon" aria-label={t('chat.project.up')} disabled={!current || saving}
      onClick={() => { setTrail(value => value.slice(0, -1)); setName(undefined) }}><ChevronLeft /></button>{directory}</div>
    <div className="file-picker-list">
      {loadFailed && <button type="button" className="chip" onClick={() => setRevision(value => value + 1)}>{t('chat.project.reload')}</button>}
      {!folders && !loadFailed && <p role="status" className="subtle">{t('chat.project.loading')}</p>}
      {folders?.length === 0 && <p className="subtle">{t('chat.project.noFolders')}</p>}
      {folders?.map(folder => <button type="button" className="nav-row" key={folder.entryId} disabled={saving}
        onClick={() => {setTrail(value => [...value, folder]); setName(undefined)}}><FolderIcon aria-hidden="true" />{folder.path.split('/').at(-1)}</button>)}
    </div>
    {name !== undefined && <form className="work-form" onSubmit={event => {event.preventDefault(); void createFolder()}}>
      <input aria-label={t('chat.project.folderName')} value={name} autoFocus required disabled={saving} onChange={event => setName(event.target.value)} />
      <div className="dialog-actions"><button type="button" className="chip" disabled={saving}
        onClick={() => setName(undefined)}>{t('common.cancel')}</button><button className="primary" disabled={saving || !name.trim()}>{t('common.create')}</button></div>
    </form>}
    {name === undefined && <div className="dialog-actions">
      <button type="button" className="chip" onClick={() => setName('')}>{t('chat.project.newFolder')}</button>
      <button type="button" className="primary" disabled={!current || !folders}
        onClick={() => { if (current) pick(current) }}>{t('chat.project.useFolder')}</button>
    </div>}
  </Dialog>
}
