import { useDeferredValue, useEffect, useId, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type Ref } from 'react'
import { BookOpen, Paperclip, Sparkles } from 'lucide-react'
import { api } from './api'
import type { Skill } from './rpc/clara/v1/workspace_pb'

export type ComposerActionsHandle = { keyDown: (event: KeyboardEvent<HTMLTextAreaElement>) => boolean }
type Action = { id: string; name: string; description: string; skill?: Skill; run: () => void }

export function ComposerActions({ ref, query, upload, files, pick, close, input, uploadsDisabled, workspaceAccess = true }: {
  ref: Ref<ComposerActionsHandle>; query: string; upload: () => void; files: () => void
  pick: (skill: Skill) => void; close: () => void; input: HTMLTextAreaElement | null; uploadsDisabled: boolean; workspaceAccess?: boolean
}) {
  const id = useId()
  const scroller = useRef<HTMLDivElement>(null)
  const [skills, setSkills] = useState<Skill[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState(false)
  const [retry, setRetry] = useState(0)
  const [active, setActive] = useState(0)
  const [scroll, setScroll] = useState(0)
  const [height, setHeight] = useState(360)
  const [rowHeight, setRowHeight] = useState(40)
  const [placement, setPlacement] = useState({above: false, space: 360})
  const search = useDeferredValue(query)

  useEffect(() => {
    const controller = new AbortController()
    setSkills([])
    setLoading(workspaceAccess)
    setError(false)
    if (!workspaceAccess) return
    let queued: Skill[] = []
    let timer: ReturnType<typeof setTimeout> | undefined
    const flush = () => {
      clearTimeout(timer)
      timer = undefined
      if (!queued.length || controller.signal.aborted) return
      const batch = queued
      queued = []
      setSkills(previous => [...previous, ...batch])
    }
    void (async () => {
      try {
        for await (const batch of api.listSkills({}, {signal: controller.signal})) {
          if (controller.signal.aborted) return
          queued.push(...batch.skills)
          timer ??= setTimeout(flush, 50)
        }
      } catch {
        if (!controller.signal.aborted) setError(true)
      } finally {
        flush()
        if (!controller.signal.aborted) setLoading(false)
      }
    })()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [retry, workspaceAccess])

  const items = useMemo(() => {
    const fixed: Action[] = uploadsDisabled ? [] : [
      {id: 'upload', name: '添加照片和文件', description: '从计算机上传', run: upload},
    ]
    if (workspaceAccess && !uploadsDisabled) fixed.push({id: 'files', name: '从资料空间添加', description: '浏览并搜索你的文件', run: files})
    const all = workspaceAccess
      ? [...fixed, ...skills.map(skill => ({id: skill.path, name: skill.name, description: skill.description, skill, run: () => pick(skill)}))]
      : fixed
    const term = search.trim().toLocaleLowerCase()
    return term ? all.filter(item => (item.name + ' ' + item.description).toLocaleLowerCase().includes(term)) : all
  }, [search, skills, uploadsDisabled, upload, files, pick, workspaceAccess])

  useLayoutEffect(() => {
    const element = scroller.current
    const composer = element?.closest('form')
    if (!element || !composer) return
    const measure = () => {
      const bounds = composer.getBoundingClientRect()
      const viewport = window.visualViewport
      const top = viewport?.offsetTop ?? 0
      const bottom = top + (viewport?.height ?? window.innerHeight)
      const above = Math.max(0, bounds.top - top - 12)
      const below = Math.max(0, bottom - bounds.bottom - 12)
      const showAbove = below < 240 && above > below
      setPlacement({above: showAbove, space: Math.min(380, showAbove ? above : below)})
      setRowHeight(Math.max(40, parseFloat(getComputedStyle(element).fontSize) * 2.8))
      setHeight(element.clientHeight)
    }
    const observer = new ResizeObserver(measure)
    observer.observe(composer)
    observer.observe(element)
    window.addEventListener('resize', measure)
    window.visualViewport?.addEventListener('resize', measure)
    window.visualViewport?.addEventListener('scroll', measure)
    measure()
    return () => {
      observer.disconnect()
      window.removeEventListener('resize', measure)
      window.visualViewport?.removeEventListener('resize', measure)
      window.visualViewport?.removeEventListener('scroll', measure)
    }
  }, [])

  useLayoutEffect(() => {
    setActive(0)
    setScroll(0)
    if (scroller.current) scroller.current.scrollTop = 0
  }, [search])

  const first = Math.max(0, Math.floor(scroll / rowHeight) - 3)
  const last = Math.min(items.length, Math.ceil((scroll + height) / rowHeight) + 3)
  useEffect(() => {
    if (!input) return
    input.setAttribute('aria-controls', id)
    input.setAttribute('aria-autocomplete', 'list')
    if (active >= first && active < last) input.setAttribute('aria-activedescendant', id + '-' + active)
    else input.removeAttribute('aria-activedescendant')
    return () => {
      input.removeAttribute('aria-controls')
      input.removeAttribute('aria-autocomplete')
      input.removeAttribute('aria-activedescendant')
    }
  }, [input, id, active, first, last])

  useImperativeHandle(ref, () => ({keyDown(event) {
    if (event.nativeEvent.isComposing) return false
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      close()
      return true
    }
    if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault()
      if (search === query) items[active]?.run()
      return true
    }
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return false
    event.preventDefault()
    const next = Math.max(0, Math.min(items.length - 1, active + (event.key === 'ArrowDown' ? 1 : -1)))
    setActive(next)
    const element = scroller.current
    if (element) {
      const top = next * rowHeight
      if (top < element.scrollTop) element.scrollTop = top
      else if (top + rowHeight > element.scrollTop + element.clientHeight) element.scrollTop = top + rowHeight - element.clientHeight
    }
    return true
  }}))

  return <div className="composer-actions" data-above={placement.above} id={id} role="listbox" aria-label="添加内容" aria-busy={loading || search !== query}
    style={{maxHeight: placement.space}}>
    <div ref={scroller} className="composer-action-scroll" onScroll={event => setScroll(event.currentTarget.scrollTop)}>
      <div className="composer-action-list" style={{height: items.length * rowHeight}}>
        {items.slice(first, last).map((item, offset) => {
          const index = first + offset
          return <button type="button" key={item.id} id={id + '-' + index} className="composer-action" role="option" aria-selected={index === active}
            aria-label={item.name} title={item.description} style={{top: index * rowHeight, height: rowHeight}}
            onPointerMove={() => setActive(index)} onMouseDown={event => event.preventDefault()} onClick={item.run}>
            {item.skill ? <Sparkles /> : item.id === 'upload' ? <Paperclip /> : <BookOpen />}
            <span className="composer-action-name">{item.name}</span><span className="composer-action-description">{item.description}</span>
          </button>
        })}
      </div>
      {loading && <p className="composer-action-status" role="status">正在加载技能…</p>}
      {error && <p className="composer-action-status" role="status">技能加载失败 <button type="button" onClick={() => setRetry(value => value + 1)}>重试</button></p>}
      {!loading && !error && !items.length && <p className="composer-action-status" role="status">没有匹配的操作或技能</p>}
    </div>
  </div>
}
