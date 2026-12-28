import { useContext, useState } from 'react'
import { SessionToolGroups } from './tool-groups'
import { OpenTerminal } from './terminals/terminal-context'
import { rich, t } from '../../shared/i18n'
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
import { TerminalIcon, ArchiveIcon, ClockIcon, ComposeIcon, DotsIcon, FolderIcon, PauseIcon, SettingsSliderIcon, TrashIcon } from '../../shared/ui/openai-icons'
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
  const [toolsOpen, setToolsOpen] = useState(false)
  const openTerminal = useContext(OpenTerminal)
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
      {toolsOpen && <SessionToolGroups key={conversation.id} chat={conversation} close={() => setToolsOpen(false)} report={report} />}
      <div className="menu-anchor chat-options">
        <IconButton ref={chatOptions} label={t('chat.menu.title')} onClick={() => {
          if (conversation.clara) setPanel(false)
          setMenu(!menu)
        }}><DotsIcon /></IconButton>
        {menu && <div className="popup">
          <button className="nav-row" disabled={conversation.locked} onClick={() => {
            setMenu(false)
            chatOptions.current?.focus({preventScroll: true})
            setToolsOpen(true)
          }}><SettingsSliderIcon />{t('settings.toolGroups')}</button>
          {openTerminal && <button className="nav-row" onClick={() => {setMenu(false); openTerminal()}}>
            <TerminalIcon />{t('chat.terminal.title')}
          </button>}
          <button className="nav-row" disabled={conversation.locked} onClick={() => {
            setMenu(false)
            if (conversation.clara) {
              chatOptions.current?.focus({preventScroll: true})
              setCustomize(true)
            } else setRename(true)
          }}><ComposeIcon />{t('chat.menu.rename')}</button>
          {!conversation.clara && <button className="nav-row" disabled={locking || !!running || forceQueue} onClick={() => void toggleLock()}>
            {conversation.locked ? <LockOpen /> : <Lock />}{conversation.locked ? t('chat.menu.unlock') : t('chat.menu.lock')}
          </button>}
          {conversation.clara && <>
            {conversation.paused ? <button className="nav-row" onClick={() => void control(ClaraAction.RESTART).catch(report)}><RotateCcw />{t('chat.menu.restart')}</button> :
              <button className="nav-row" onClick={() => void control(ClaraAction.PAUSE).catch(report)}><PauseIcon />{t('common.pause')}</button>}
            <button className="nav-row" disabled={!!running || forceQueue || !!queue?.messages.length} onClick={() => confirmFromMenu({
              title: t('chat.menu.reset'),
              description: t('chat.menu.resetWarning', { title: conversation.title }),
              label: t('chat.menu.reset'),
              danger: true,
              run: () => control(ClaraAction.RESET),
            })}><RotateCcw />{t('chat.menu.reset')}</button>
            <button type="button" className="nav-row danger" disabled={!canEditChat || !!running || forceQueue || !!queue?.messages.length}
              onClick={() => confirmFromMenu({
                title: t('chat.menu.clear'),
                description: t('chat.menu.clearWarning', { title: conversation.title }),
                label: t('chat.menu.clear'),
                danger: true,
                run: () => control(ClaraAction.CLEAR_MESSAGES),
              })}><TrashIcon />{t('chat.menu.clear')}</button>
          </>}
          {!conversation.clara && <><button className="nav-row" disabled={conversation.locked} onClick={() => void archive()}><ArchiveIcon />{conversation.archived ? t('chat.menu.restore') : t('chat.menu.archive')}</button>
            <button className="nav-row danger" disabled={conversation.locked} onClick={() => confirmFromMenu(deleteConversation(conversation, goHome))}><TrashIcon />{t('chat.menu.delete')}</button></>}
          <button type="button" className="nav-row" aria-haspopup="dialog" onClick={() => {
            chatOptions.current?.focus()
            openContext()
          }}><ListTree aria-hidden="true" />{inspectContext.name}</button>
        </div>}
      </div>
      {conversation.clara && <IconButton ref={activityButton} label={t('chat.menu.activity')} aria-expanded={panel === 'activity'} aria-controls="agent-activity" onClick={() => {setPanel(panel === 'activity' ? false : 'activity');setMenu(false)}}><ClockIcon /></IconButton>}
      {conversation.clara && <IconButton ref={personalAgentDetails} label={t('chat.menu.details', { title: conversation.title })} aria-expanded={panel === true} aria-controls="clara-details" onClick={() => {setPanel(panel !== true);setMenu(false)}}><SettingsSliderIcon /></IconButton>}
      {panel === 'activity' && <aside id="agent-activity" className="clara-panel tick-activity" aria-label={t('chat.menu.activity')}>
        <AgentTickPage />
      </aside>}
      {panel === true && <aside id="clara-details" className="clara-panel" aria-label={t('chat.menu.profile', { title: conversation.title })}>
        <div className="clara-panel-content">
          <div className="clara-profile">
            <button className="profile-avatar" aria-label={t('chat.menu.customize', { title: conversation.title })} onClick={()=>setCustomize(true)}>
              <ClaraAvatar size="large" path={conversation.avatarPath} color={conversation.color} name={conversation.title} /><span><SquarePen /></span>
            </button>
            <div><strong>{conversation.title}</strong><div className="subtle">{residentStatus || (messages.length?t('chat.menu.lastActive', { time: formatAccountTime(messages.at(-1)!.createdAt, timezone, { month: 'numeric', day: 'numeric', ...clockTime }) }):t('chat.menu.noHistory'))}</div></div>
          </div>
          <div className="profile-channels">
            {channelPlatforms.map(({id,label,icon:Icon}) => <button key={id} onClick={()=>{setPanel(false);setContactPlatform(id)}} aria-label={t('chat.menu.link', { channel: label })}>
              <Icon /><span>{label}</span>{channels.some(channel=>channel.platform===id && channel.enabled) && <i aria-label={t('chat.menu.connected')} />}
            </button>)}
          </div>
          <div className="device-local"><span className="workspace-symbol"><FolderIcon /></span><div>{rich('chat.menu.workspace', { name: conversation.title, status: <div className="subtle">{t('chat.menu.sandbox')}</div> })}</div></div>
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
    {!viewPlans && contactPlatform && <Dialog title={t('chat.menu.linkChannel')} className="contact-dialog" close={()=>{setContactPlatform(undefined);setPanel(true)}}>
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
    }}><h2>{t('chat.menu.rename')}</h2><input name="title" defaultValue={conversation.title} autoFocus maxLength={120} required /><button className="primary">{t('common.save')}</button></form></div>}
  </>
}
