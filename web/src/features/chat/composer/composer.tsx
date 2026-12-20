import React, { useEffect, useMemo, useRef, useState } from 'react'
import { List, Brain, Mic, Play, X, Reply, Lightbulb, LoaderCircle } from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { useLimits } from '../../../shared/api/limits'
import { api } from '../../../shared/api/api'
import { ConfirmAction, Dialog } from '../../../shared/ui/dialog'
import { errorMessage, errorReason } from '../../../shared/errors/errors'
import { usePwaUpdateGuard } from '../../../app/pwa/pwa-context'
import { OpenFilePreview } from '../../documents/file-preview'
import { LibraryFilePicker } from '../../library/library-file-picker'
import { FilePicker } from '../../library/file-picker'
import { ModelPicker } from './models/model-picker'
import { runtimeModes } from './models/reasoning'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { ComposerEditor } from './editor/composer-editor'
import { composerContent, inlineText, skillPart, type InlinePart } from './editor/composer-content'
import { conversationHash } from '../messages/inline-reference'
import { useInputActivity } from './editor/use-input-activity'
import { ComposerActions, type ComposerCommand } from './actions/composer-actions'
import { transferFiles } from './attachments/composer-attachments'
import { ComposerContextUsage } from './composer-context-usage'
import { useComposerLayout } from './composer-layout'
import { DictationBar } from './dictation/composer-dictation'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { ArrowUpIcon, ComposerPlusIcon, SearchIcon, StopIcon } from '../../../shared/ui/openai-icons'
import { ComposerQueue } from './queue/composer-queue'
import type { DraftActions } from '../messages/reply-controls'
import { IconButton } from '../../../shared/ui/icon-button'
import { ComposerEnvironment } from './composer-environment'
import type { ComposerSubmission } from './composer-submission'
import { useComposerInput } from './editor/use-composer-input'
import { useComposerQueue } from './queue/use-composer-queue'
import { type ComposerUploadRequest, useComposerUploads } from './attachments/use-composer-uploads'
import { useComposerSpeech } from './dictation/use-composer-speech'
import { ComposerAttachmentList } from './attachments/composer-attachment-list'
import type { ComposerPlanMode, ComposerProps } from './composer-props'

function planModeCommand(plan: ComposerPlanMode & {enabled: boolean}): ComposerCommand {
  return {
    id: 'plan-mode', name: plan.enabled ? (plan.canPause ? '关闭计划模式并暂停' : '关闭计划模式') : '开启计划模式',
    icon: Lightbulb, aliases: plan.enabled ? ['/agent'] : ['/plan'], disabled: plan.disabled, run: () => plan.toggle(!plan.enabled),
  }
}

export function Composer(props: ComposerProps) {
  const {
    personal = false, onSend, busy, placeholder, stop, stopLabel = '停止回复', stopping = false, sleeping = false,
    allowFollowups = !!stop, forceQueue = false, catalog, choice, changeModel, refreshCatalog, report, plan,
    planPrompt, commands = [], openChatSearch, conversationId, queue, setQueue, queueReceipt, project, filePath,
    knowledgeContext, knowledgePending = false, suspended = false, questionOpen = false, compact = false, docked = false,
    planIconOnly = false, onInputActivity, pageActive = true, visible = true, contextUsageRevision,
    draft: composerDraft, draftActions,
  } = props
  const content = React.useSyncExternalStore(composerDraft.subscribe, composerDraft.getSnapshot)
  const {parts, attachments, quote, knowledgeContext: restoredKnowledgeContext} = content
  const value = useMemo(() => inlineText(parts), [parts])
  const {message_bytes} = useLimits()
  const tooLong = useMemo(() => new TextEncoder().encode(value).length > message_bytes, [value, message_bytes])
  const [deviceError, setDeviceError] = useState<{parts: InlinePart[]; message: string}>()
  const {appearance, composer: composerPreference, ready: preferencesReady}=usePreferences()
  const modes = runtimeModes(composerPreference, personal)
  const [sending, setSending] = useState(false)
  const [attachmentPreviewPath, setAttachmentPreviewPath] = useState<string>()
  const projectFolder = project?.folderPath ?? ''
  const projectReady = !project || !!projectFolder
  const sendLock = useRef(false)
  const [altHeld, setAltHeld] = useState(false)
  const uploadRequest = useRef<ComposerUploadRequest | null>(null)
  const [draggingFiles, setDraggingFiles] = useState(false)
  const hideComposer = !stopping && questionOpen
  const environment = React.useContext(ComposerEnvironment)
  const dictationActive = environment.asr && environment.visible && pageActive && !hideComposer && !suspended
  const previewedAttachment = attachmentPreviewPath && pageActive
    ? attachments.find(file => file.path === attachmentPreviewPath) : undefined

  const controls = useComposerInput(props, hideComposer, projectReady)
  const {
    input, composing, uploader, actionSearch, setActionSearch, addMenu, actions, modelPicker, composer,
    filePicker, setFilePicker, pickedParts, closeActions, dismissActions, pickKnowledge,
  } = controls
  const {
    acting, actionLock, pendingWithdrawal, setPendingWithdrawal, confirmation, setConfirmation,
    queueAction, updateQueue, queueSchedulingBlocked,
  } = useComposerQueue(props, input, hideComposer, content, sendLock, uploadRequest)
  const {uploading, pendingUploads, addLibraryFiles, removeAttachment, addFiles, retryUpload} =
    useComposerUploads(props, controls, attachments, () => canEditAttachments, uploadRequest, sendLock, actionLock)
  const editAllowed = pageActive && !suspended && !hideComposer && !sending && !acting && !confirmation && !pendingWithdrawal && projectReady
  const {dictation, dictating, canDictate, startDictation} = useComposerSpeech(props, controls, dictationActive,
    editAllowed && !addMenu && !uploading && !busy && !stopping && !previewedAttachment, sendLock, actionLock, send)
  const draftLocked = sending || acting || dictating
  const canEditAttachments = editAllowed && !dictating
  React.useImperativeHandle<DraftActions | null, DraftActions | null>(draftActions, () => canEditAttachments ? {
    append(text: string) {
      input.current?.append(text)
    },
  } : null, [canEditAttachments, composerDraft])
  const canAddAttachments = canEditAttachments && !uploading
  const inputActivity = useInputActivity(onInputActivity, visible && !suspended && !hideComposer && !addMenu && !sending && !acting)
  useComposerLayout(composer, input, compact && !dictating, suspended || hideComposer)
  useEffect(() => {
    if (attachmentPreviewPath && !previewedAttachment) setAttachmentPreviewPath(undefined)
  }, [attachmentPreviewPath, previewedAttachment])

  const hasContent = !!value.trim() || attachments.length > 0
  usePwaUpdateGuard({
    dirty: !composerDraft.empty,
    busy: draftLocked || uploading || !!pendingWithdrawal,
    autoBlocked: addMenu || draggingFiles,
  })
  const blockedProjectInput = !!projectFolder && attachments.some(file =>
    !file.path.startsWith(projectFolder + '/') && !file.path.startsWith('/mnt/files/'))
  const queuePaused = !!queue?.paused && !!queue.messages.length
  const followup = allowFollowups || queuePaused
  const draft = useMemo(() => ({
    ...(parts.some(part => part.case !== 'text') ? {composerContent: composerContent(parts)} : {}),
    replyTo: quote?.question ? undefined : quote?.id,
    withdrawnMessageId: quote?.question ? quote.id : undefined,
    knowledgeContext: restoredKnowledgeContext ?? knowledgeContext,
  }), [value, parts, quote, restoredKnowledgeContext, knowledgeContext?.spaceId, knowledgeContext?.pageId])
  const paths = useMemo(() => attachments.map(file => file.path), [attachments])
  const draftKey = JSON.stringify([choice, project?.id, filePath])
  const retryContextQueue = composerDraft.retry?.draftKey === draftKey && composerDraft.retry.contextQueue
  const queueOnly = forceQueue || retryContextQueue
  const sendReady = !stopping && !suspended && !hideComposer && !busy && !knowledgePending && !uploading && projectReady && !blockedProjectInput &&
    !tooLong && !attachments.some(file => file.failure) && preferencesReady
  const canSend = sendReady && hasContent && !dictating
  function sendMode(invert: boolean) {
    if (queueOnly) return 'queue'
    if (!followup) return 'steer'
    const mode = composerPreference.followupMode || 'steer'
    return invert ? mode === 'steer' ? 'queue' : 'steer' : mode
  }
  const currentSendMode = sendMode(altHeld)
  const wakeOnSend = sleeping && sendReady && !queuePaused && currentSendMode === 'steer'
  const inputPlaceholder = actionSearch
    ? actionSearch.priority === 'skills' ? '搜索技能'
      : actionSearch.priority === 'default' ? (docked ? placeholder : '搜索操作、资料或技能') : '搜索操作和技能'
    : wakeOnSend ? '发送消息唤醒 Clara' : plan?.enabled ? '描述你的任务以生成计划…' : placeholder
  useEffect(() => {
    const key = (event: KeyboardEvent) => setAltHeld(event.altKey)
    const reset = () => setAltHeld(false)
    window.addEventListener('keydown',key)
    window.addEventListener('keyup',key)
    window.addEventListener('blur',reset)
    return () => {window.removeEventListener('keydown',key);window.removeEventListener('keyup',key);window.removeEventListener('blur',reset)}
  }, [])

  function stopReply() {
    if (!stop || stopping || actionLock.current || sendLock.current) return
    void stop()
  }
  async function send(invert = false, resolution?: 'keep' | 'clear', requestedMode?: 'queue') {
    if (!canSend || (addMenu && !requestedMode) || sendLock.current || actionLock.current || uploadRequest.current) return
    const queueAction = queueOnly || requestedMode ? undefined : resolution
    const mode = queueAction ? 'steer' : requestedMode ?? sendMode(invert)
    if (mode === 'steer' && queuePaused && !queueAction) {
      setConfirmation({version:queue!.version,count:queue!.messages.length})
      return
    }
    const queueVersion = queueAction ? confirmation?.version : undefined
    const modeKey = JSON.stringify([mode, queueAction, String(queueVersion ?? '')])
    if (composerDraft.retry?.draftKey !== draftKey || composerDraft.retry.modeKey !== modeKey) {
      composerDraft.retry = {requestId: crypto.randomUUID(), draftKey, modeKey, contextQueue: queueOnly, knowledgeContext: draft.knowledgeContext}
    }
    const submission = composerDraft.retry
    const options: ComposerSubmission = {...draft, knowledgeContext: submission.knowledgeContext, mode, queueAction, queueVersion}
    sendLock.current=true
    inputActivity.clear()
    setDeviceError(undefined)
    setSending(true)
    try {
      await onSend(value, filePath ? [...new Set([...paths,filePath])] : paths, submission.requestId, options)
      composerDraft.clear(content)
      setConfirmation(undefined)
    } catch (reason) {
      if (errorReason(reason) === 'device_reference_unavailable') {
        setDeviceError({parts, message: errorMessage(reason)})
        setConfirmation(undefined)
        return
      }
      report(reason)
      if (ConnectError.from(reason).code === Code.Aborted || ConnectError.from(reason).code === Code.FailedPrecondition) {
        setConfirmation(undefined)
        if (conversationId) void api.getMessageQueue({id:conversationId}).then(result => {if(result.queue)setQueue?.(result.queue)}).catch(() => {})
      }
    } finally {sendLock.current=false;setSending(false)}
  }
  const planEnabled = plan?.enabled ?? (composerPreference.defaultPlanMode !== false)
  const planCommand = plan && planModeCommand({...plan, enabled: planEnabled,
    disabled: plan.disabled || (!plan.canPause && busy) || sending || acting})
  const compactPlanButton = docked || planIconOnly
  const planButton = planCommand && <TooltipButton className="composer-plan-mode" data-icon-only={compactPlanButton || undefined}
    label="计划模式" tooltip={planCommand.name} aria-pressed={planEnabled} disabled={planCommand.disabled}
    onClick={() => {dismissActions();input.current?.focus();planCommand.run()}}>
    <Lightbulb aria-hidden="true" fill={planEnabled ? 'currentColor' : 'none'} />{!compactPlanButton && '计划'}
  </TooltipButton>
  const menuCommands: ComposerCommand[] = []
  if (planCommand && (actionSearch?.priority === 'commands' || actionSearch?.query)) menuCommands.push(planCommand)
  menuCommands.push(...commands,
    {id: 'model', name: '选择模型', icon: Brain, aliases: ['设置模型和推理强度', '/model'], run: () => modelPicker.current?.open()},
    {id: 'search-chat', name: '搜索聊天', icon: SearchIcon, aliases: ['查找并继续已有聊天', '/resume'], run: openChatSearch},
  )
  if (stop) menuCommands.push({id: 'stop', name: stopLabel, icon: StopIcon, aliases: ['停止当前操作', '/cancel'], disabled: stopping || acting || sending, run: stopReply})
  if ((followup || queueOnly) && hasContent) menuCommands.push({
    id: 'queue-draft', name: '排队发送草稿', icon: List, aliases: ['把当前草稿加入消息队列', '/follow'],
    disabled: !canSend || sending || acting, run: () => void send(false, undefined, 'queue'),
  })
  if (queuePaused) menuCommands.push({id: 'resume-queue', name: '继续队列', icon: Play, aliases: ['处理已排队的消息'],
    disabled: queueSchedulingBlocked, run: () => queueAction('resume'),
  })
  const buttonLabel = stopping ? '正在停止'
    : hasContent ? currentSendMode === 'queue' ? '排队发送' : '发送消息'
    : stop ? stopLabel : queuePaused ? '继续队列' : '发送消息'
  const sendShortcut = !stopping && hasContent && followup && !queueOnly
  return <>
  {previewedAttachment && <OpenFilePreview key={previewedAttachment.path} file={previewedAttachment}
    close={() => setAttachmentPreviewPath(undefined)} report={report} />}
  {!suspended && <>{!questionOpen && planPrompt}
  {queue && !hideComposer && <ComposerQueue queue={queue} busy={draftLocked} withdrawalBlocked={uploading} schedulingBlocked={queueSchedulingBlocked} receipt={queueReceipt} action={queueAction} report={report} />}
  {conversationId && <span className="composer-stop-status" role="status">{stopping ? buttonLabel : ''}</span>}
  <form ref={composer} className="composer" data-compact={compact && !dictating} data-dictating={dictating || undefined}
    data-actions-open={addMenu} data-file-drag={draggingFiles && canAddAttachments} hidden={hideComposer}
    onSubmit={event => {event.preventDefault(); void send()}}
    onDragOver={event => {
      if (!event.dataTransfer.types.includes('Files')) return
      event.preventDefault()
      event.dataTransfer.dropEffect = 'copy'
      setDraggingFiles(true)
    }}
    onDragLeave={event => {
      if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return
      setDraggingFiles(false)
    }}
    onDrop={event => {
      setDraggingFiles(false)
      const files = transferFiles(event.dataTransfer)
      if (!files.length && !event.dataTransfer.types.includes('Files')) return
      event.preventDefault()
      void addFiles(files)
    }}>
    {quote && <div className="quote-preview"><Reply /><span>{quote.preview}</span>
      <IconButton label="取消引用" disabled={draftLocked} onClick={() => composerDraft.clearQuote()}><X /></IconButton></div>}
    <ComposerAttachmentList attachments={attachments} pendingUploads={pendingUploads} draftLocked={draftLocked}
      removeAttachment={removeAttachment} retryUpload={retryUpload} uploading={uploading} setAttachmentPreviewPath={setAttachmentPreviewPath} />
    {!projectReady && <p className="subtle" role="status">请在项目设置中选择工作文件夹。</p>}
    {blockedProjectInput && <p className="subtle" role="status">请移除工作文件夹以外的资料库文件。</p>}
    {tooLong && <p className="composer-device-error" role="status">消息超过 {message_bytes} 字节</p>}
    {deviceError?.parts === parts && <p className="composer-device-error" role="alert">{deviceError.message}</p>}
    <ComposerEditor ref={input} parts={parts} onChange={parts => composerDraft.edit({parts})}
      label={placeholder} invalid={tooLong} placeholder={inputPlaceholder} hidden={dictating && !value} readOnly={draftLocked}
      smartPunctuation={appearance.smartPunctuation} knowledgeEnabled chatReferences={!environment.temporary} selectionRef={composerDraft.selection}
      onActivity={() => {if (!addMenu) inputActivity.pulse()}} onBlur={inputActivity.clear}
      onComposing={active => {composing.current = active}}
      onNavigate={() => {composerDraft.restoreFocus = true}}
      onSearch={search => {
        if (search) modelPicker.current?.close()
        setActionSearch(search)
      }}
      onMenuKey={event => actions.current?.keyDown(event) ?? false} onSend={alt => void send(alt)}
      onFiles={(files, hasText) => void addFiles(files, hasText)} />
    {dictating ? <DictationBar dictation={dictation} canSend={sendReady} /> : <div className="composer-tools">
      <div className="composer-start-tools">
        <div className="add-anchor"><IconButton label="添加内容" disabled={sending || acting} aria-expanded={addMenu} aria-haspopup="listbox" onClick={()=>{
          if (addMenu) dismissActions()
          else {
            modelPicker.current?.close()
            input.current?.openMenu()
          }
          input.current?.focus()
        }}><ComposerPlusIcon /></IconButton></div>
        {!compactPlanButton && planButton}
      </div>
      <input type="file" hidden multiple ref={uploader} onChange={event => {
        const files = Array.from(event.currentTarget.files ?? [])
        event.currentTarget.value = ''
        void addFiles(files)
      }} />
      <span className="composer-spacer" />
      <div className="composer-model-tools">
        {preferencesReady && composerPreference.showContextUsage !== false && pageActive && visible && !hideComposer && !suspended &&
          <ComposerContextUsage conversation={conversationId} choice={choice} revision={contextUsageRevision}
            homeLimit={conversationId ? undefined : catalog?.models.find(item => item.alias === (choice.alias || catalog.defaultAlias))?.contextWindow}
            onPin={() => {modelPicker.current?.close();dismissActions()}} />}
        {compactPlanButton && planButton}
        <ModelPicker key={`${modes.ultra}-${modes.persistent}`} modes={modes} ref={modelPicker} catalog={catalog} choice={choice} change={changeModel} refresh={refreshCatalog}
          iconOnly={docked || (compact && environment.mobile && environment.asr)}
          onTriggerOpen={() => dismissActions()} />
        {environment.asr && <TooltipButton className="icon composer-mic" label="听写" shortcut="Ctrl + Shift + D"
          aria-keyshortcuts="Control+Shift+D" side="above" disabled={!canDictate} onClick={startDictation}><Mic /></TooltipButton>}
      </div>
      <TooltipButton className="send" label={buttonLabel} side="above"
        data-stopping={stopping || undefined}
        data-sync-pending={!stopping && hasContent && knowledgePending ? true : undefined}
        tooltip={sendShortcut ? `${buttonLabel} · 切换${currentSendMode === 'queue' ? '引导' : '排队'}` : buttonLabel}
        shortcut={sendShortcut ? 'Alt' : undefined}
        disabled={stopping || addMenu || sending || acting || (hasContent ? !canSend : !stop && (!queuePaused || queueSchedulingBlocked))}
        onClick={event => {if(hasContent)void send(event.altKey);else if(stop)void stopReply();else if(queuePaused)queueAction('resume')}}>
        {stopping ? <LoaderCircle size={18} aria-hidden="true" /> : !hasContent && stop ? <StopIcon /> : !hasContent && queuePaused ? <Play size={20} fill="currentColor" /> : <ArrowUpIcon />}
      </TooltipButton>
    </div>}
    {actionSearch && !hideComposer && pageActive && <ComposerActions ref={actions} docked={docked} priority={actionSearch.priority} commands={menuCommands} query={actionSearch.query}
      input={input.current?.dom ?? null} close={closeActions} dismiss={() => dismissActions()} uploadsDisabled={!canAddAttachments}
      pickKnowledge={pickKnowledge}
      pickFile={file => addLibraryFiles([file])} projectFolder={projectFolder}
      excludeConversationId={conversationId || composerDraft.cloudCreation?.conversation?.id}
      pickDevice={value => input.current?.insert([{case: 'device', value}])}
      pickChat={environment.temporary ? undefined : value => input.current?.insert([{case: 'chat', value}])}
      openChat={environment.temporary ? id => window.open('/' + conversationHash(id), '_blank', 'noopener') : undefined}
      upload={()=>{closeActions();uploader.current?.click()}} files={()=>{closeActions();setFilePicker(true)}}
      pick={skill => input.current?.insert([skillPart(skill)])} />}
  </form>
  {confirmation && !queueSchedulingBlocked && !questionOpen && <Dialog title="发送消息？" close={() => {if(!sending)setConfirmation(undefined)}} className="send-confirmation">
    <p>你即将发送一条消息。要清除之前已排队的 {confirmation.count} 条消息吗？</p>
    <footer><button type="button" className="chip danger" disabled={sending} onClick={() => void send(false,'clear')}>清空队列</button><button type="button" className="primary" disabled={sending} onClick={() => void send(false,'keep')}>发送消息</button></footer>
  </Dialog>}
  {pageActive && !hideComposer && pendingWithdrawal && <ConfirmAction action={{
    title: '替换草稿',
    description: '取回这条排队消息进行编辑会覆盖输入框中的草稿。',
    label: '替换草稿',
    danger: true,
    run: () => updateQueue('withdraw', pendingWithdrawal),
  }} close={() => setPendingWithdrawal(undefined)} />}
  {filePicker && projectReady && !questionOpen && (projectFolder
    ? <FilePicker key={projectFolder} root={projectFolder} includeFolders close={() => setFilePicker(false)} pick={addLibraryFiles} />
    : <LibraryFilePicker close={() => setFilePicker(false)} pick={selection => {
      addLibraryFiles(selection.attachments)
      pickedParts.current = selection.parts
    }} />)}
  </>}
  </>
}
