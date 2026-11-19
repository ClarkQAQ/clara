import { useEffect, useId, useRef, useState, type RefObject } from 'react'
import { Grip, Minus, Plus } from 'lucide-react'
import { PageAgent } from './knowledge-agent'
import { useKnowledgeDockPosition } from './knowledge-dock-position'
import type { PageKey } from './knowledge-api'
import { SidebarMenu } from './sidebar-menu'

function isEditorTarget(root: HTMLElement | null, target: EventTarget | null) {
  return target instanceof Element && root?.contains(target) && !!target.closest('.wiki-editor-mount .wiki-prose')
}

export function KnowledgeAgentDock({page, accountId, editorRoot, writable, dirty, onRevoked}: {
  page: PageKey
  accountId: string
  editorRoot: RefObject<HTMLDivElement | null>
  writable: boolean
  dirty: boolean
  onRevoked: () => void
}) {
  const [active, setActive] = useState(false)
  const [expanded, setExpanded] = useState(false)
  const [positionMenu, setPositionMenu] = useState<HTMLButtonElement>()
  const threadId = useId()
  const toggle = useRef<HTMLButtonElement>(null)
  const {workspaceRef, dockRef, anchor, positions, selectPosition, dragging, positionStyle, handleProps, consumeDragClick} =
    useKnowledgeDockPosition(accountId)
  const toggleLabel = expanded ? '折叠页面 Agent' : '展开页面 Agent'

  useEffect(() => {
    if (dragging) setPositionMenu(undefined)
  }, [dragging])

  useEffect(() => {
    const editor = editorRoot.current
    if (!editor) return
    function foldOnEdit(event: Event) {
      if (isEditorTarget(editor, event.target)) setExpanded(false)
    }
    editor.addEventListener('focusin', foldOnEdit)
    editor.addEventListener('pointerdown', foldOnEdit, true)
    return () => {
      editor.removeEventListener('focusin', foldOnEdit)
      editor.removeEventListener('pointerdown', foldOnEdit, true)
    }
  }, [editorRoot])

  return <div className="wiki-agent-layer" ref={workspaceRef}>
    <aside ref={dockRef} className="wiki-agent-dock" aria-label="页面 Agent" data-anchor={anchor}
      data-expanded={expanded} data-dragging={dragging} style={positionStyle}
      onKeyDown={event => {
        if (event.key !== 'Escape' || !expanded || dragging || positionMenu || event.defaultPrevented) return
        event.preventDefault()
        event.stopPropagation()
        setExpanded(false)
        toggle.current?.focus({preventScroll:true})
      }}>
      <div className="wiki-agent-header">
        <button type="button" className="wiki-agent-toggle" ref={toggle} aria-label={toggleLabel}
          aria-controls={threadId} aria-expanded={expanded} onClick={() => {
            if (!expanded) setActive(true)
            setExpanded(!expanded)
          }}>
          {expanded ? <Minus aria-hidden="true" /> : <Plus aria-hidden="true" />}
          <span>Clara <span className="wiki-agent-context">· 当前页</span></span>
        </button>
        <button type="button" className="icon wiki-agent-grip" aria-label="移动页面 Agent" title="移动页面 Agent"
          aria-haspopup="menu" aria-expanded={!!positionMenu} {...handleProps} onClick={event => {
            if (!consumeDragClick(event.detail)) setPositionMenu(positionMenu ? undefined : event.currentTarget)
          }}><Grip aria-hidden="true" /></button>
      </div>
      <PageAgent page={page} writable={writable} dirty={dirty} onRevoked={onRevoked} active={active} expanded={expanded}
        threadId={threadId} onActivate={() => setActive(true)} onActivity={() => {
          if (!isEditorTarget(editorRoot.current, document.activeElement)) setExpanded(true)
        }} />
    </aside>
    {positionMenu && !dragging && <SidebarMenu anchor={positionMenu} label="页面 Agent 停靠位置" close={() => setPositionMenu(undefined)}
      items={positions.map(({id,label}) => ({
        id, label, checked:anchor === id, action:() => {
          selectPosition(id)
          setPositionMenu(undefined)
          positionMenu.focus({preventScroll:true})
        },
      }))} />}
  </div>
}
