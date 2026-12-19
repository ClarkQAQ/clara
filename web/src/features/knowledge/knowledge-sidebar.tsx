import { KnowledgeLink, DirectoryState } from './knowledge-directory'
import { SpaceActionsMenu, SpaceActionDialog, useSpaceLinkCopy, type SpaceDialog } from './space-actions'
import { useEffect, useState } from 'react'
import { Brain, MessageCircle, Sparkles, Sticker } from 'lucide-react'
import { KnowledgeCreateMenu, type KnowledgeCreateAction } from './knowledge-create-menu'
import { knowledgeDirectoryChanged, useKnowledgeSpaces } from './knowledge-data'
import type { KnowledgeRoute, LibrarySection, NavigateKnowledge } from './knowledge-route'
import { DotsIcon, FileIcon, StackIcon, TrashIcon, UsersIcon } from '../../shared/ui/openai-icons'
import type { KnowledgeSpace } from '../../rpc/cloud/v1/knowledge_spaces_pb'

const librarySections = [
  ['files','文件',FileIcon], ['conversations','对话',MessageCircle], ['skills','技能包',Sparkles], ['stickers','贴纸包',Sticker], ['memory','记忆',Brain],
  ['shared','与我共享',UsersIcon],
] as const

function useSpaceDirectory() {
  const result = useKnowledgeSpaces()
  const refresh = result.refresh
  useEffect(() => {
    const listener = () => void refresh()
    window.addEventListener(knowledgeDirectoryChanged, listener)
    window.addEventListener('focus', listener)
    return () => {
      window.removeEventListener(knowledgeDirectoryChanged, listener)
      window.removeEventListener('focus', listener)
    }
  }, [refresh])
  return result
}

export function KnowledgeSidebar({route, navigate, create, librarySection, openLibrary}: {
  route?: KnowledgeRoute; navigate: NavigateKnowledge; create: (action: KnowledgeCreateAction) => void
  librarySection: LibrarySection; openLibrary: (section: LibrarySection) => void
}) {
  const directory = useSpaceDirectory()
  const [menu, setMenu] = useState<{space: KnowledgeSpace; anchor: HTMLButtonElement}>()
  const [dialog, setDialog] = useState<SpaceDialog>()
  const {copy,copied} = useSpaceLinkCopy()
  const all = !!route && !route.spaceId && !route.view
  return <>
    <div className="nav-shortcuts wiki-sidebar">
      <KnowledgeCreateMenu create={create} />
      <nav aria-label="全部">
        <div className="nav-caption">全部</div>
        {librarySections.map(([section,label,Icon]) => {
          const current = all && section === librarySection
          return <button key={section} type="button" className={'nav-row ' + (current ? 'selected' : '')}
            aria-current={current ? 'page' : undefined} onClick={() => openLibrary(section)}>
            <Icon />{label}
          </button>
        })}
      </nav>
    </div>
    <div className="nav-content wiki-sidebar">
      <div className="nav-caption">资料空间</div>
      {directory.items.filter(item => !item.deletedAt && !item.invited).map(item => {
        const selected = item.id === route?.spaceId
        const open = menu?.space.id === item.id
        return <div key={item.id} className="wiki-sidebar-space-row" data-selected={selected} data-open={open}>
          <KnowledgeLink route={{spaceId:item.id}} navigate={navigate} className="nav-row wiki-sidebar-space-link" current={selected}>
            <StackIcon /><span className="wiki-space-name">{item.name}</span>
            {(item.shared || item.role !== 'owner') && <span className="wiki-sidebar-badge">共享</span>}
          </KnowledgeLink>
          <button type="button" className="icon wiki-sidebar-space-menu" aria-label={'空间操作 ' + item.name}
            aria-haspopup="menu" aria-expanded={open} onClick={event => setMenu(open ? undefined : {space:item,anchor:event.currentTarget})}>
            <DotsIcon />
          </button>
        </div>
      })}
      <DirectoryState state={directory} />
      {copied && <p className="wiki-space-copy-feedback" role="status">访问地址已复制</p>}
    </div>
    {menu && <SpaceActionsMenu anchor={menu.anchor} space={menu.space} label={'空间操作 ' + menu.space.name}
      close={() => setMenu(undefined)} select={action => setDialog({space:menu.space,action})} copy={() => void copy(menu.space)} />}
    {dialog && <SpaceActionDialog dialog={dialog} close={() => setDialog(undefined)} onRemove={spaceId => {
      if (route?.spaceId === spaceId) navigate({})
    }} />}
    <div className="library-sidebar-footer wiki-sidebar">
      <button type="button" className={'nav-row ' + (route?.view === 'trash' ? 'selected' : '')}
        aria-current={route?.view === 'trash' ? 'page' : undefined} onClick={() => navigate({view:'trash'})}>
        <TrashIcon />回收站
      </button>
    </div>
  </>
}
