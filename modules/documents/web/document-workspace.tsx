import type { ReactNode, Ref } from 'react'
import { KnowledgeTopbar } from '@clara/knowledge/web/knowledge-topbar'
import '../../../web/src/shared/ui/workspace-page.css'
import './document-workspace.css'

export function DocumentWorkspace({title, toolbar, actions, children, local = false, busy = false}: {
  title: ReactNode
  toolbar?: Ref<HTMLDivElement>
  actions: ReactNode
  children: ReactNode
  local?: boolean
  busy?: boolean
}) {
  const header = <>
    <div className="wiki-topbar-leading">
      {title}
      {toolbar && <div className="wiki-page-toolbar" ref={toolbar} inert={busy} />}
    </div>
    <div className="wiki-topbar-actions">{actions}</div>
  </>
  return <>
    {local ? <header className="document-topbar"><div className="wiki-topbar">{header}</div></header> :
      <KnowledgeTopbar>{header}</KnowledgeTopbar>}
    {children}
  </>
}
