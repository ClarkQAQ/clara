import { RotateCcw, SquarePen, Lock, LockOpen, ListTree } from 'lucide-react'
import { api } from '../../shared/api/api'
import { ConfirmAction, Dialog } from '../../shared/ui/dialog'
import { type ChatMessage, type MessageQueue, ClaraAction } from '../../rpc/cloud/v1/conversations_pb'
import { clockTime, formatAccountTime } from '../../shared/lib/account-time'
import { ChannelBindings, channelPlatforms } from '../settings/integrations'
import { AgentTickPage } from '../personal-agent/activity/agent-tick'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { ClaraAvatar } from '../personal-agent/clara-avatar'
import { PersonalAgentCustomize } from '../personal-agent/personal-agent-customize'
import type { ComposerCommand } from './composer/actions/composer-actions'
import { ConversationContext } from './context/conversation-context'
import { ArchiveIcon, ClockIcon, ComposeIcon, DotsIcon, FolderIcon, PauseIcon, SettingsSliderIcon, TrashIcon } from '../../shared/ui/openai-icons'
import { AgentConnections } from '../connections/agent-connections'
import { IconButton } from '../../shared/ui/icon-button'
import type { useChatCommands } from './use-chat-commands'
import type { useChatMenu } from './use-chat-menu'
import type { ChatProps } from './chat-props'

export function ChatMenu({chat, actions, options, residentStatus, messages, queue, inspectContext}: {
  chat: ChatProps
  actions: ReturnType<typeof useChatCommands>
  options: ReturnType<typeof useChatMenu>
  residentStatus: string
  messages: ChatMessage[]
  queue?: MessageQueue
  inspectContext: ComposerCommand
}) {
  const {conversation, goHome, report} = chat
  const {running, forceQueue, canEditChat} = actions
  const {
    panel, setPanel, activityButton, personalAgentDetails, menu, setMenu, chatOptions, confirmFromMenu,
    openContext, setContactPlatform, channels, setRename, setCustomize,
    locking, toggleLock, control, archive, deleteConversation,
  } = options
  const {timezone} = usePreferences()

  return (
    <div className="floating-actions">
      <div className="menu-anchor chat-options">
        <IconButton ref={chatOptions} label="聊天选项" onClick={() => {
          if (conversation.clara) setPanel(false)
          setMenu(!menu)
        }}><DotsIcon /></IconButton>
        {menu && <div className="popup">
          <button className="nav-row" disabled={conversation.locked} onClick={() => {
            setMenu(false)
            if (conversation.clara) {
              chatOptions.current?.focus({preventScroll: true})
              setCustomize(true)
            } else setRename(true)
          }}><ComposeIcon />重命名</button>
          {!conversation.clara && <button className="nav-row" disabled={locking || !!running || forceQueue} onClick={() => void toggleLock()}>
            {conversation.locked ? <LockOpen /> : <Lock />}{conversation.locked ? '解锁聊天' : '锁定聊天'}
          </button>}
          {conversation.clara && <>
            {conversation.paused ? <button className="nav-row" onClick={() => void control(ClaraAction.RESTART).catch(report)}><RotateCcw />重启</button> :
              <button className="nav-row" onClick={() => void control(ClaraAction.PAUSE).catch(report)}><PauseIcon />暂停</button>}
            <button className="nav-row" disabled={!!running || forceQueue || !!queue?.messages.length} onClick={() => confirmFromMenu({
              title: '重置上下文',
              description: `这会重置 ${conversation.title} 的模型上下文。聊天记录仍可查看。`,
              label: '重置上下文',
              danger: true,
              run: () => control(ClaraAction.RESET),
            })}><RotateCcw />重置上下文</button>
            <button type="button" className="nav-row danger" disabled={!canEditChat || !!running || forceQueue || !!queue?.messages.length}
              onClick={() => confirmFromMenu({
                title: '清空消息',
                description: `将永久删除 ${conversation.title} 的聊天消息并清空上下文。`,
                label: '清空消息',
                danger: true,
                run: () => control(ClaraAction.CLEAR_MESSAGES),
              })}><TrashIcon />清空消息</button>
          </>}
          {!conversation.clara && <><button className="nav-row" disabled={conversation.locked} onClick={() => void archive()}><ArchiveIcon />{conversation.archived ? '恢复' : '归档'}</button>
            <button className="nav-row danger" disabled={conversation.locked} onClick={() => confirmFromMenu(deleteConversation(conversation, goHome))}><TrashIcon />永久删除</button></>}
          <button type="button" className="nav-row" aria-haspopup="dialog" onClick={() => {
            chatOptions.current?.focus()
            openContext()
          }}><ListTree aria-hidden="true" />{inspectContext.name}</button>
        </div>}
      </div>
      {conversation.clara && <IconButton ref={activityButton} label="个人 Agent 活动" aria-expanded={panel === 'activity'} aria-controls="agent-activity" onClick={() => {setPanel(panel === 'activity' ? false : 'activity');setMenu(false)}}><ClockIcon /></IconButton>}
      {conversation.clara && <IconButton ref={personalAgentDetails} label={`${conversation.title} 详情`} aria-expanded={panel === true} aria-controls="clara-details" onClick={() => {setPanel(panel !== true);setMenu(false)}}><SettingsSliderIcon /></IconButton>}
      {panel === 'activity' && <aside id="agent-activity" className="clara-panel tick-activity" aria-label="个人 Agent 活动">
        <AgentTickPage />
      </aside>}
      {panel === true && <aside id="clara-details" className="clara-panel" aria-label={`${conversation.title} 资料`}>
        <div className="clara-panel-content">
          <div className="clara-profile">
            <button className="profile-avatar" aria-label={`定制 ${conversation.title}`} onClick={()=>setCustomize(true)}>
              <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title} /><span><SquarePen /></span>
            </button>
            <div><strong>{conversation.title}</strong><div className="subtle">{residentStatus || (messages.length?'上次活跃：'+formatAccountTime(messages.at(-1)!.createdAt, timezone, { month: 'numeric', day: 'numeric', ...clockTime }):'暂无聊天记录')}</div></div>
          </div>
          <div className="profile-channels">
            {channelPlatforms.map(({id,label,icon:Icon}) => <button key={id} onClick={()=>{setPanel(false);setContactPlatform(id)}} aria-label={'绑定 '+label}>
              <Icon /><span>{label}</span>{channels.some(channel=>channel.platform===id && channel.enabled) && <i aria-label="已连接" />}
            </button>)}
          </div>
          <div className="device-local"><span className="workspace-symbol"><FolderIcon /></span><div>{conversation.title} 的工作空间<div className="subtle">账号沙盒 · 已就绪</div></div></div>
          <AgentConnections />
        </div>
      </aside>}
    </div>
  )
}

export function ChatDialogs({chat, options}: {chat: ChatProps; options: ReturnType<typeof useChatMenu>}) {
  const {conversation, pageActive, viewPlans, report, choice} = chat
  const {contactPlatform, setContactPlatform, setPanel, setChannels, customize, setCustomize, contextOpen,
    setContextOpen, confirmation, setConfirmation, rename, setRename} = options

  return <>
    {!viewPlans && contactPlatform && <Dialog title="绑定聊天渠道" className="contact-dialog" close={()=>{setContactPlatform(undefined);setPanel(true)}}>
      <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title} />
      <ChannelBindings initialPlatform={contactPlatform} onChannelsChange={setChannels} report={report} />
    </Dialog>}
    {!viewPlans && customize && <PersonalAgentCustomize conversation={conversation} close={()=>setCustomize(false)} report={report} />}
    {pageActive && contextOpen && <ConversationContext id={conversation.id} choice={choice} close={() => setContextOpen(false)} />}
    {pageActive && confirmation && <ConfirmAction action={confirmation} close={() => setConfirmation(undefined)} />}
    {rename && !conversation.locked && <div className="modal-veil" onClick={() => setRename(false)}><form className="modal" onClick={event => event.stopPropagation()} onSubmit={event => {
      event.preventDefault()
      const title = String(new FormData(event.currentTarget).get('title'))
      void api.updateConversation({id:conversation.id,title}).then(() => setRename(false)).catch(report)
    }}><h2>重命名</h2><input name="title" defaultValue={conversation.title} autoFocus maxLength={120} required /><button className="primary">保存</button></form></div>}
  </>
}
