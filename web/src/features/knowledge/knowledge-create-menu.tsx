import { useState } from 'react'
import { ChevronDownIcon, FileIcon, FolderIcon, PlusIcon, StackIcon, UploadIcon } from '../../shared/ui/openai-icons'
import { SidebarMenu } from '../../shared/ui/sidebar-menu'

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
      {primary ? <>创建 <ChevronDownIcon /></> : <><PlusIcon />创建</>}
    </button>
    {anchor && <SidebarMenu anchor={anchor} close={() => setAnchor(undefined)} label="创建内容" items={[
      {id:'page', label:'页面', icon:<FileIcon />, action:() => pick('page')},
      {id:'folder', label:'文件夹', icon:<FolderIcon />, separated:true, action:() => pick('folder')},
      {id:'space', label:'资料空间', icon:<StackIcon />, action:() => pick('space')},
      {id:'upload', label:'上传文件', icon:<UploadIcon />, separated:true, action:() => pick('upload')},
    ]} />}
  </>
}
