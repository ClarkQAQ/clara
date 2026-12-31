import { rich, t } from '../../../../web/src/shared/i18n'
import { File } from 'lucide-react'
import type { ConversationContextMessage, ConversationContextPart } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { roles, toolStates } from './metrics'
import { Disclosure, DetailBody } from './sections'

export function ContextMessage({message}: {message: ConversationContextMessage}) {
  return <li className="context-message">
    <div className="context-message-heading">
      <span><code>#{message.index.toString()}</code> {roles[message.role] || message.role || t('chat.context.message')}{message.kind === 'handoff' && t('chat.context.summary')}</span>
      <small>{t('chat.context.parts', { count: message.parts.length })}</small>
    </div>
    {message.parts.map((part, index) => <ContextPart key={index} part={part} />)}
    {message.truncated && <p className="context-note">{t('chat.context.partsTruncated')}</p>}
  </li>
}

function ContextPart({part}: {part: ConversationContextPart}) {
  if (part.kind === 'file') return <p className="context-file"><File aria-hidden="true" />
    <span>{part.filename || t('chat.composer.attachments')}{part.mediaType ? ' · ' + part.mediaType : ''}</span>
  </p>
  if (part.kind === 'reasoning' || part.kind === 'tool_call' || part.kind === 'tool_result') {
    const label = part.kind === 'tool_call' ? t('chat.context.call') : part.kind === 'tool_result' ? t('chat.context.result') : t('chat.context.reasoning')
    const shortId = part.callId.length > 16 ? part.callId.slice(0, 8) + '…' + part.callId.slice(-5) : part.callId
    return <Disclosure kind={part.kind} label={<>
      {label}
      {part.toolName && <code>{part.toolName}</code>}
      {shortId && <small className="context-call-id"><code>{shortId}</code></small>}
    </>}
      meta={toolStates[part.status] || part.status}>
      {part.callId && <p className="context-note">{rich('chat.context.callId', { id: <code>{part.callId}</code> })}</p>}
      {part.mediaType && <p className="context-note">{rich('chat.context.mediaType', { type: <code>{part.mediaType}</code> })}</p>}
      <DetailBody text={part.text} truncated={part.truncated} />
      {!part.text && !part.truncated && !part.mediaType && <p className="context-note">{t('chat.context.empty')}</p>}
    </Disclosure>
  }
  return <>{part.text && <p className="context-text">{part.text}</p>}{part.truncated && <p className="context-note">{t('chat.context.partTruncated')}</p>}</>
}
