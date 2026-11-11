import { useId, useLayoutEffect, useRef, useState } from 'react'
import {
  Book, Brain, Briefcase, ChartNoAxesColumn, Code, Coins, Dumbbell, FlaskConical, Flower2, Folder,
  Gift, Globe, GraduationCap, Heart, Languages, Lightbulb, Medal, Music, Notebook, Palette, PawPrint,
  Pencil, PenTool, Plane, Popcorn, Puzzle, Scale, Scissors, Search, Stethoscope, Terminal, Wrench,
} from 'lucide-react'
import { FloatingOptions } from './dropdown'
import { Dialog } from './workspace'
import type { SidebarGroup } from './rpc/clara/v1/preferences_pb'

const icons = {
  folder: ['文件夹', Folder],
  coins: ['金钱', Coins],
  book: ['图书', Book],
  graduation: ['学习', GraduationCap],
  pencil: ['写作', Pencil],
  'pen-tool': ['设计', PenTool],
  code: ['代码', Code],
  terminal: ['终端', Terminal],
  music: ['音乐', Music],
  popcorn: ['电影', Popcorn],
  scissors: ['手工', Scissors],
  palette: ['艺术', Palette],
  stethoscope: ['医疗', Stethoscope],
  puzzle: ['拼图', Puzzle],
  flower: ['花卉', Flower2],
  briefcase: ['公文包', Briefcase],
  chart: ['图表', ChartNoAxesColumn],
  medal: ['奖牌', Medal],
  dumbbell: ['健身', Dumbbell],
  notebook: ['笔记', Notebook],
  scale: ['天平', Scale],
  globe: ['地球', Globe],
  plane: ['旅行', Plane],
  languages: ['语言', Languages],
  wrench: ['工具', Wrench],
  paw: ['宠物', PawPrint],
  flask: ['实验', FlaskConical],
  brain: ['思考', Brain],
  heart: ['爱心', Heart],
  gift: ['礼物', Gift],
} as const

const colors = [
  ['', '默认'], ['#f2716b', '红色'], ['#fa905d', '橙色'], ['#f9d45d', '黄色'],
  ['#62c67b', '绿色'], ['#4e99f6', '蓝色'], ['#a47cf1', '紫色'], ['#eb93bd', '粉色'],
] as const

export function ProjectIcon({ project, className }: {
  project: Pick<SidebarGroup, 'icon' | 'color'>
  className?: string
}) {
  const Icon = icons[project.icon as keyof typeof icons]?.[1] ?? Folder
  return <Icon className={className} style={project.color ? { color: project.color } : undefined} aria-hidden="true" />
}

export type ProjectSettings = Pick<SidebarGroup, 'title' | 'icon' | 'color' | 'memoryMode' | 'instructions' | 'workspaceAccess'>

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
    memoryMode: project?.memoryMode || 'default',
    instructions: project?.instructions ?? '',
    workspaceAccess: project?.workspaceAccess ?? true,
  }))
  const [showIcons, setShowIcons] = useState(false)
  const [query, setQuery] = useState('')
  const group = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const search = useRef<HTMLInputElement>(null)
  const pickerId = useId()
  const needle = query.trim().toLowerCase()
  const options = Object.entries(icons).filter(([id, [label]]) => id.includes(needle) || label.includes(needle))
  useLayoutEffect(() => {
    if (showIcons) search.current?.focus()
  }, [showIcons])

  return <Dialog title={project ? '项目设置' : '创建项目'} className="project-settings-dialog" close={() => {
    if (showIcons) setShowIcons(false)
    else if (!busy) close()
  }}>
    <form className="project-settings-form" onSubmit={event => {
      event.preventDefault()
      const title = value.title.trim()
      if (title && !busy) void save({ ...value, title }).catch(report)
    }}>
      <div className="project-settings-field">
        <label htmlFor={pickerId + '-title'}>项目名称</label>
        <div className="project-name-control" ref={group}>
          <button type="button" aria-label="选择项目图标和颜色" aria-expanded={showIcons} aria-controls={pickerId}
            ref={trigger} disabled={busy} onClick={() => { setQuery(''); setShowIcons(!showIcons) }}>
            <ProjectIcon project={value} />
          </button>
          <input id={pickerId + '-title'} autoFocus placeholder="为项目命名" maxLength={80} required value={value.title} disabled={busy}
            onChange={event => setValue({ ...value, title: event.target.value })} />
        </div>
        {showIcons && <FloatingOptions anchor={trigger} root={group} close={() => setShowIcons(false)}
          id={pickerId} label="项目图标和颜色" minWidth={350}>
          <div className="project-icon-picker" onKeyDown={event => {
            if (event.key !== 'Escape') return
            event.preventDefault()
            event.stopPropagation()
            setShowIcons(false)
            trigger.current?.focus()
          }}>
            <label className="project-icon-search"><Search aria-hidden="true" />
              <input ref={search} aria-label="搜索图标" placeholder="搜索图标" value={query} onChange={event => setQuery(event.target.value)} />
            </label>
            <div className="project-color-options" role="group" aria-label="项目颜色">
              {colors.map(([color, label]) => <button key={color} type="button" aria-label={label} title={label}
                aria-pressed={value.color === color} style={{ backgroundColor: color || 'var(--foreground)' }}
                onClick={() => setValue({ ...value, color })} />)}
            </div>
            <div className="dropdown-items project-icon-options" role="group" aria-label="项目图标">
              {options.map(([id, [label, Icon]]) => <button key={id} type="button" aria-label={label} title={label}
                aria-pressed={value.icon === id} onClick={() => {
                  setValue({ ...value, icon: id })
                  setShowIcons(false)
                  trigger.current?.focus()
                }}><Icon aria-hidden="true" /></button>)}
              {!options.length && <p className="subtle">没有匹配的图标</p>}
            </div>
          </div>
        </FloatingOptions>}
      </div>
      {project ? <>
        <label className="project-settings-field">项目说明
          <textarea rows={3} maxLength={12000} disabled={busy} placeholder="在此项目中遵循的指令" value={value.instructions}
            onChange={event => setValue({ ...value, instructions: event.target.value })} />
        </label>
        <div className="project-settings-field">
          <label htmlFor={pickerId + '-memory'}>记忆</label>
          <input id={pickerId + '-memory'} readOnly value={value.memoryMode === 'project' ? '仅项目' : '默认'} />
        </div>
        <label className="project-settings-field">资料空间访问权限
          <select value={value.workspaceAccess ? 'enabled' : 'disabled'} disabled={busy}
            onChange={event => setValue({ ...value, workspaceAccess: event.target.value === 'enabled' })}>
            <option value="enabled">已启用</option>
            <option value="disabled">已停用</option>
          </select>
        </label>
      </> : <p className="project-settings-tip"><Lightbulb aria-hidden="true" />
        项目可将相关聊天集中保存，并为这些聊天设置项目说明。
      </p>}
      <div className="project-settings-actions">
        {project ? <button type="button" className="chip danger" disabled={busy} onClick={remove}>删除项目</button> :
          <select aria-label="记忆模式" disabled={busy} value={value.memoryMode}
            onChange={event => setValue({ ...value, memoryMode: event.target.value })}>
            <option value="default">默认记忆</option>
            <option value="project">仅项目记忆</option>
          </select>}
        <button className="primary" disabled={busy || !value.title.trim()}>{project ? '保存' : '创建项目'}</button>
      </div>
    </form>
  </Dialog>
}
