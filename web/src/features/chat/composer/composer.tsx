import { t, type PlainTag } from '../../../shared/i18n'
import React, { useEffect, useMemo, useRef, useState } from 'react'
import { List, Brain, Mic, Play, X, Reply, Lightbulb, LoaderCircle } from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { useLimits } from '../../../shared/api/limits'
import { api } from '../../../shared/api/api'
import { Dialog } from '../../../shared/ui/dialog'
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
import { transferFiles } from '../../../shared/lib/transfer-files'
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

function pickComposerTip(compact: boolean, temporary: boolean) {
  const tips: PlainTag[] = [
    'chat.composer.tip.commands', 'chat.composer.tip.skills', 'chat.composer.tip.pages', 'chat.composer.tip.files',
  ]
  if (!temporary) tips.push('chat.composer.tip.chats')
  if (!compact) {
    tips.push('chat.composer.tip.model', 'chat.composer.tip.resume', 'chat.composer.tip.attach')
    if (window.matchMedia('(pointer: coarse)').matches) tips.push('chat.composer.tip.touchNewline')
    else tips.push('chat.composer.tip.newline', 'chat.composer.tip.drop', 'chat.composer.tip.paste')
  }
  return tips[Math.floor(Math.random() * tips.length)]
}

function planModeCommand(plan: ComposerPlanMode & {enabled: boolean}): ComposerCommand {
  return {
    id: 'plan-mode', name: plan.enabled ? (plan.canPause ? t('chat.composer.pausePlan') : t('chat.composer.disablePlanMode')) : t('chat.composer.enablePlanMode'),
    icon: Lightbulb, aliases: plan.enabled ? ['/agent'] : ['/plan'], disabled: plan.disabled, run: () => plan.toggle(!plan.enabled),
  }
}

export function Composer(props: ComposerProps) {
  const {
    personal = false, onSend, busy, placeholder, stop, stopLabel = t('chat.composer.stop'), stopping = false, sleeping = false,
    allowFollowups = !!stop, forceQueue = false, catalog, choice, changeModel, refreshCatalog, report, plan,
    planPrompt, commands = [], openChatSearch, conversationId, queue, setQueue, project, filePath,
    knowledgeContext, knowledgePending = false, suspended = false, docked = false,
    planIconOnly = false, onInputActivity, pageActive = true, visible = true, contextUsageRevision,
    draft: composerDraft, draftActions, promptSuggestion,
  } = props
  const content = React.useSyncExternalStore(composerDraft.subscribe, composerDraft.getSnapshot)
  const {parts, attachments, quote, knowledgeContext: restoredKnowledgeContext} = content
  const value = useMemo(() => inlineText(parts), [parts])
  const {message_bytes} = useLimits()
  const tooLong = useMemo(() => new TextEncoder().encode(value).length > message_bytes, [value, message_bytes])
  const [deviceError, setDeviceError] = useState<{parts: InlinePart[]; reason: unknown}>()
  const {appearance, composer: composerPreference, ready: preferencesReady}=usePreferences()
  const modes = runtimeModes(composerPreference, personal)
  const [sending, setSending] = useState(false)
  const [dismissedTurn, setDismissedTurn] = useState<string>()
  const [attachmentPreviewPath, setAttachmentPreviewPath] = useState<string>()
  const projectFolder = project?.folderPath ?? ''
  const projectReady = !project || !!projectFolder
  const sendLock = useRef(false)
  const [altHeld, setAltHeld] = useState(false)
  const uploadRequest = useRef<ComposerUploadRequest | null>(null)
  const [draggingFiles, setDraggingFiles] = useState(false)
  const environment = React.useContext(ComposerEnvironment)
  const [tip] = useState(() => pickComposerTip(!!props.compact, environment.temporary))
  const dictationActive = environment.asr && environment.visible && pageActive && !suspended
  const previewedAttachment = attachmentPreviewPath && pageActive
    ? attachments.find(file => file.path === attachmentPreviewPath) : undefined

  const controls = useComposerInput(props, projectReady)
  const {
    input, composing, uploader, actionSearch, setActionSearch, addMenu, actions, modelPicker, composer,
    filePicker, setFilePicker, pickedParts, closeActions, dismissActions, pickKnowledge,
  } = controls
  const {
    acting, actionLock, confirmation, setConfirmation,
    queueAction, queueSchedulingBlocked, reclaimDrafts,
  } = useComposerQueue(props, input, sendLock, uploadRequest)
  const {uploading, pendingUploads, addLibraryFiles, removeAttachment, addFiles, retryUpload} =
    useComposerUploads(props, controls, attachments, () => canEditAttachments, uploadRequest, sendLock, actionLock)
  const editAllowed = pageActive && !suspended && !sending && !acting && !confirmation && projectReady
  const {dictation, dictating, canDictate, startDictation} = useComposerSpeech(props, controls, dictationActive,
    editAllowed && !addMenu && !uploading && !busy && !stopping && !previewedAttachment, sendLock, actionLock, send)
  const folded = props.compact === 'empty' && !dictating && !parts.length && !attachments.length && !quote && !uploading && projectReady
  const compact = props.compact === true || folded
  const draftLocked = sending || acting || dictating
  const canClaim = pageActive && visible && !suspended && !stopping && !sending && !uploading && !dictating
  const reclaim = React.useEffectEvent(reclaimDrafts)
  useEffect(() => {
    if (canClaim && props.timelineRevision !== undefined) reclaim()
  }, [canClaim, queue?.version, props.connectionEpoch, props.timelineRevision])
  const canEditAttachments = editAllowed && !dictating
  React.useImperativeHandle<DraftActions | null, DraftActions | null>(draftActions, () => canEditAttachments ? {
    append(text: string) {
      input.current?.append(text)
    },
  } : null, [canEditAttachments, composerDraft])
  const canAddAttachments = canEditAttachments && !uploading
  const inputActivity = useInputActivity(onInputActivity, visible && !suspended && !addMenu && !sending && !acting)
  useComposerLayout(composer, input, compact && !dictating, suspended)
  useEffect(() => {
    if (attachmentPreviewPath && !previewedAttachment) setAttachmentPreviewPath(undefined)
  }, [attachmentPreviewPath, previewedAttachment])

  const hasContent = !!value.trim() || attachments.length > 0
  usePwaUpdateGuard({
    dirty: !composerDraft.empty,
    busy: draftLocked || uploading,
    autoBlocked: addMenu || draggingFiles,
  })
  const blockedProjectInput = !!projectFolder && attachments.some(file =>
    !file.path.startsWith(projectFolder + '/') && !file.path.startsWith('/files/'))
  const queuePaused = !!queue?.paused && !!queue.messages.length
  const followup = allowFollowups || queuePaused
  const draft = useMemo(() => ({
    ...(parts.some(part => part.case !== 'text') ? {composerContent: composerContent(parts)} : {}),
    replyTo: quote?.question ? undefined : quote?.id,
    withdrawnMessageId: quote?.question ? quote.id : undefined,
    knowledgeContext: restoredKnowledgeContext ?? knowledgeContext,
  }), [value, parts, quote, restoredKnowledgeContext, knowledgeContext?.pageId])
  const paths = useMemo(() => attachments.map(file => file.path), [attachments])
  const draftKey = JSON.stringify([choice, project?.id, filePath])
  const retryContextQueue = composerDraft.retry?.draftKey === draftKey && composerDraft.retry.contextQueue
  const queueOnly = forceQueue || retryContextQueue
  const sendReady = !stopping && !suspended && !busy && !knowledgePending && !uploading && projectReady && !blockedProjectInput &&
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
  const suggestion = promptSuggestion && promptSuggestion.turnId !== dismissedTurn && composerPreference.promptSuggestions !== false &&
    visible && editAllowed && sendReady && !dictating && !followup && !addMenu && !attachments.length && !quote
    ? promptSuggestion : undefined
  const predicting = suggestion?.pending && !parts.length
  const inputPlaceholder = actionSearch
    ? actionSearch.priority === 'skills' ? t('chat.composer.searchSkills')
      : actionSearch.priority === 'default' ? (docked ? placeholder : t('chat.composer.searchAll')) : t('chat.composer.searchActions')
    : wakeOnSend ? t('chat.composer.wake') : docked ? placeholder : t(tip)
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
      if (promptSuggestion) setDismissedTurn(promptSuggestion.turnId)
      composerDraft.clear(content)
      setConfirmation(undefined)
    } catch (reason) {
      if (errorReason(reason) === 'device_reference_unavailable') {
        setDeviceError({parts, reason})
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
  const compactPlanButton = docked || planIconOnly || folded
  const planButton = planCommand && <TooltipButton className="composer-plan-mode" data-icon-only={compactPlanButton || undefined}
    label={t('chat.composer.planMode')} tooltip={planCommand.name} aria-pressed={planEnabled} disabled={planCommand.disabled}
    onClick={() => {dismissActions();input.current?.focus();planCommand.run()}}>
    <Lightbulb aria-hidden="true" fill={planEnabled ? 'currentColor' : 'none'} />{!compactPlanButton && t('chat.composer.plan')}
  </TooltipButton>
  const menuCommands: ComposerCommand[] = []
  if (planCommand && (actionSearch?.priority === 'commands' || actionSearch?.query)) menuCommands.push(planCommand)
  menuCommands.push(...commands,
    {id: 'model', name: t('chat.composer.selectModel'), icon: Brain, aliases: [t('chat.composer.modelHint'), '/model'], run: () => modelPicker.current?.open()},
    {id: 'search-chat', name: t('chat.composer.searchChats'), icon: SearchIcon, aliases: [t('chat.composer.searchChatsHint'), '/resume'], run: openChatSearch},
  )
  if (stop) menuCommands.push({id: 'stop', name: stopLabel, icon: StopIcon, aliases: [t('chat.composer.cancelAction'), '/cancel'], disabled: stopping || acting || sending, run: stopReply})
  if ((followup || queueOnly) && hasContent) menuCommands.push({
    id: 'queue-draft', name: t('chat.composer.queueDraft'), icon: List, aliases: [t('chat.composer.queueDraftHint'), '/follow'],
    disabled: !canSend || sending || acting, run: () => void send(false, undefined, 'queue'),
  })
  if (queuePaused) menuCommands.push({id: 'resume-queue', name: t('chat.composer.resumeQueue'), icon: Play, aliases: [t('chat.composer.resumeQueueHint')],
    disabled: queueSchedulingBlocked, run: () => queueAction('resume'),
  })
  const buttonLabel = stopping ? t('chat.activity.stopping')
    : hasContent ? currentSendMode === 'queue' ? t('chat.composer.queueSend') : t('chat.send')
    : stop ? stopLabel : queuePaused ? t('chat.composer.resumeQueue') : t('chat.send')
  const sendShortcut = !stopping && hasContent && followup && !queueOnly
  return <>
  {previewedAttachment && <OpenFilePreview key={previewedAttachment.path} file={previewedAttachment}
    close={() => setAttachmentPreviewPath(undefined)} report={report} />}
  {!suspended && <>{planPrompt}
  {!!queue?.messages.length && <ComposerQueue queue={queue} report={report} busy={draftLocked} withdrawalBlocked={uploading} schedulingBlocked={queueSchedulingBlocked} action={queueAction} />}
  {conversationId && <span className="composer-stop-status" role="status">{stopping ? buttonLabel : ''}</span>}
  <form ref={composer} className="composer" data-compact={compact && !dictating} data-folded={folded || undefined} data-dictating={dictating || undefined}
    data-actions-open={addMenu} data-file-drag={draggingFiles && canAddAttachments}
    onKeyDownCapture={event => {
      if (event.key !== 'Escape' || event.defaultPrevented || event.repeat || event.altKey || event.metaKey || event.ctrlKey || event.shiftKey) return
      if (!stop || !composerDraft.empty || uploading || dictating || addMenu || composing.current || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return
      if (!event.currentTarget.contains(event.target as Node) || event.currentTarget.querySelector('[aria-expanded="true"]')) return
      event.preventDefault()
      event.stopPropagation()
      stopReply()
    }}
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
      <IconButton label={t('chat.composer.unquote')} disabled={draftLocked} onClick={() => composerDraft.clearQuote()}><X /></IconButton></div>}
    <ComposerAttachmentList attachments={attachments} pendingUploads={pendingUploads} draftLocked={draftLocked}
      removeAttachment={removeAttachment} retryUpload={retryUpload} uploading={uploading} setAttachmentPreviewPath={setAttachmentPreviewPath} />
    {!projectReady && <p className="subtle" role="status">{t('chat.composer.chooseFolder')}</p>}
    {blockedProjectInput && <p className="subtle" role="status">{t('chat.composer.outsideFolder')}</p>}
    {tooLong && <p className="composer-device-error" role="status">{t('common.messageTooLong', { limit: message_bytes })}</p>}
    {deviceError?.parts === parts && <p className="composer-device-error" role="alert">{errorMessage(deviceError.reason)}</p>}
    <ComposerEditor ref={input} parts={parts} onChange={parts => composerDraft.edit({parts})}
      suggestion={suggestion?.pending ? undefined : suggestion?.text} predicting={predicting}
      onDismissSuggestion={() => setDismissedTurn(promptSuggestion?.turnId)}
      label={placeholder} invalid={tooLong} placeholder={predicting ? t('chat.composer.predicting') : inputPlaceholder}
      hidden={dictating && !value} readOnly={draftLocked}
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
        <div className="add-anchor"><IconButton label={t('chat.composer.add')} disabled={sending || acting} aria-expanded={addMenu} aria-haspopup="listbox" onClick={()=>{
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
        {preferencesReady && composerPreference.showContextUsage !== false && pageActive && visible && !suspended &&
          <ComposerContextUsage conversation={conversationId} choice={choice} revision={contextUsageRevision}
            homeLimit={conversationId ? undefined : catalog?.models.find(item => item.alias === (choice.alias || catalog.defaultAlias))?.contextWindow}
            onPin={() => {modelPicker.current?.close();dismissActions()}} />}
        {compactPlanButton && planButton}
        <ModelPicker key={`${modes.swarm}-${modes.persistent}`} modes={modes} ref={modelPicker} catalog={catalog} choice={choice} change={changeModel} refresh={refreshCatalog}
          iconOnly={docked || (compact && environment.mobile && environment.asr)}
          onTriggerOpen={() => dismissActions()} />
        {environment.asr && <TooltipButton className="icon composer-mic" label={t('chat.composer.dictate')} shortcut="Ctrl + Shift + D"
          aria-keyshortcuts="Control+Shift+D" side="above" disabled={!canDictate} onClick={startDictation}><Mic /></TooltipButton>}
      </div>
      <TooltipButton className="send" label={buttonLabel} side="above"
        data-stopping={stopping || undefined}
        data-sync-pending={!stopping && hasContent && knowledgePending ? true : undefined}
        tooltip={sendShortcut ? t('chat.composer.switch', { action: buttonLabel, mode: currentSendMode === 'queue' ? t('chat.composer.steer') : t('chat.composer.queue') }) : buttonLabel}
        shortcut={sendShortcut ? 'Alt' : stop && composerDraft.empty ? 'Esc' : undefined}
        disabled={stopping || addMenu || sending || acting || (hasContent ? !canSend : !stop && (!queuePaused || queueSchedulingBlocked))}
        onClick={event => {if(hasContent)void send(event.altKey);else if(stop)void stopReply();else if(queuePaused)queueAction('resume')}}>
        {stopping ? <LoaderCircle size={18} aria-hidden="true" /> : !hasContent && stop ? <StopIcon /> : !hasContent && queuePaused ? <Play size={20} fill="currentColor" /> : <ArrowUpIcon />}
      </TooltipButton>
    </div>}
    {actionSearch && pageActive && <ComposerActions ref={actions} docked={docked} priority={actionSearch.priority} commands={menuCommands} query={actionSearch.query}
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
  {confirmation && !queueSchedulingBlocked && <Dialog title={t('chat.composer.confirm')} close={() => {if(!sending)setConfirmation(undefined)}} className="send-confirmation">
    <p>{t('chat.composer.clearWarning', { count: confirmation.count })}</p>
    <footer><button type="button" className="chip danger" disabled={sending} onClick={() => void send(false,'clear')}>{t('chat.composer.clearQueue')}</button><button type="button" className="primary" disabled={sending} onClick={() => void send(false,'keep')}>{t('chat.send')}</button></footer>
  </Dialog>}
  {filePicker && projectReady && (projectFolder
    ? <FilePicker key={projectFolder} root={projectFolder} includeFolders close={() => setFilePicker(false)} pick={addLibraryFiles} />
    : <LibraryFilePicker close={() => setFilePicker(false)} pick={selection => {
      addLibraryFiles(selection.attachments)
      pickedParts.current = selection.parts
    }} />)}
  </>}
  </>
}
