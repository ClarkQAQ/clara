import { File } from 'lucide-react'
import type { ConversationContextMessage, ConversationContextPart } from '../../../rpc/cloud/v1/conversations_pb'
import { roles, toolStates } from './metrics'
import { Disclosure, DetailBody } from './sections'

export function ContextMessage({message}: {message: ConversationContextMessage}) {
  return <li className="context-message">
    <div className="context-message-heading">
      <span><code>#{message.index.toString()}</code> {roles[message.role] || message.role || '消息'}{message.kind === 'handoff' && ' · 历史摘要'}</span>
      <small>{message.parts.length} 个片段</small>
    </div>
    {message.parts.map((part, index) => <ContextPart key={index} part={part} />)}
    {message.truncated && <p className="context-note">此消息部分片段已截断。</p>}
  </li>
}

function ContextPart({part}: {part: ConversationContextPart}) {
  if (part.kind === 'file') return <p className="context-file"><File aria-hidden="true" />
    <span>{part.filename || '附件'}{part.mediaType ? ' · ' + part.mediaType : ''}</span>
  </p>
  if (part.kind === 'reasoning' || part.kind === 'tool_call' || part.kind === 'tool_result') {
    const label = part.kind === 'tool_call' ? '工具调用' : part.kind === 'tool_result' ? '工具结果' : '思考'
    const shortId = part.callId.length > 16 ? part.callId.slice(0, 8) + '…' + part.callId.slice(-5) : part.callId
    return <Disclosure kind={part.kind} label={<>
      {label}
      {part.toolName && <code>{part.toolName}</code>}
      {shortId && <small className="context-call-id"><code>{shortId}</code></small>}
    </>}
      meta={toolStates[part.status] || part.status}>
      {part.callId && <p className="context-note">调用 ID <code>{part.callId}</code></p>}
      {part.mediaType && <p className="context-note">媒体类型 <code>{part.mediaType}</code></p>}
      <DetailBody text={part.text} truncated={part.truncated} />
      {!part.text && !part.truncated && !part.mediaType && <p className="context-note">没有已记录的内容。</p>}
    </Disclosure>
  }
  return <>{part.text && <p className="context-text">{part.text}</p>}{part.truncated && <p className="context-note">此片段已截断。</p>}</>
}
