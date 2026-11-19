import { useState } from 'react'
import { ChevronDown, FileText, Folder, Layers, Plus, Upload } from 'lucide-react'
import { SidebarMenu } from './sidebar-menu'

export type KnowledgeCreateAction = 'page' | 'folder' | 'space' | 'upload'

export function KnowledgeCreateMenu({create, primary = false}: {
  create: (action: KnowledgeCreateAction) => void
  primary?: boolean
}) {
  const [anchor, setAnchor] = useState<HTMLButtonElement>()
  function pick(action: KnowledgeCreateAction) {
    setAnchor(undefined)
    create(action)
  }

  return <>
    <button type="button" className={primary ? 'primary inline' : 'nav-row wiki-sidebar-create'} aria-haspopup="menu"
      aria-expanded={!!anchor} onClick={event => setAnchor(anchor ? undefined : event.currentTarget)}>
      {primary ? <>创建 <ChevronDown /></> : <><Plus />创建</>}
    </button>
    {anchor && <SidebarMenu anchor={anchor} close={() => setAnchor(undefined)} label="创建内容" items={[
      {id:'page', label:'页面', icon:<FileText />, action:() => pick('page')},
      {id:'folder', label:'文件夹', icon:<Folder />, separated:true, action:() => pick('folder')},
      {id:'space', label:'资料空间', icon:<Layers />, action:() => pick('space')},
      {id:'upload', label:'上传文件', icon:<Upload />, separated:true, action:() => pick('upload')},
    ]} />}
  </>
}
