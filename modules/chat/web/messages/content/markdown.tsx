import { t } from '../../../../../web/src/shared/i18n'
import { createContext, useContext, useState, type ComponentProps } from 'react'
import type { Element, Root, Text } from 'hast'
import ReactMarkdown, { defaultUrlTransform, type ExtraProps } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { TurnFileLink, turnFileHref, type TurnFile } from '../../timeline/agent-turn-files'
import { useErrorReporter } from '../../../../../web/src/shared/errors/error-provider'
import { DisplayError } from '../../../../../web/src/shared/errors/errors'
import { MarkdownCheckbox } from '../../../../../web/src/shared/ui/checkbox'
import { DiffLines } from './diff-code'
import { fileTarget, markdownFileTarget, useOpenFileLink } from './file-link'
import { replyFadeDuration, type ReplyReveal } from '../reply-playback'
import { replyBlock, type ReplyPhase } from '../reply-blocks'
import { ReplyControls } from '../reply-controls'
import { GeneratingCard, HTMLCard, SourceFallback } from './html-card'
import InlineUI from './inline-ui'
import './markdown.css'

function replyChunk(value: string, at: number, start: number): Element {
  return {
    type: 'element', tagName: 'span',
    properties: {className: ['reply-reveal'], dataReplyReveal: at, dataReplyStart: start},
    children: [{type: 'text', value}],
  }
}

function markReplyChunks(text: string, reveals: ReplyReveal[]) {
  return () => (root: Root) => {
    function walk(parent: Root | Element) {
      for (let i = 0; i < parent.children.length; i++) {
        const node = parent.children[i]
        if (node.type === 'element' && node.tagName !== 'code') walk(node)
        if (node.type !== 'text' || !node.value.trim()) continue
        const start = node.position?.start.offset
        const end = node.position?.end.offset
        if (start === undefined || end === undefined || end <= reveals[0].from) continue
        // Escapes and Markdown entities may occupy a different number of source characters.
        if (text.slice(start, end) !== node.value) {
          const batch = reveals.find(reveal => start >= reveal.from && end <= reveal.to)
          if (batch) parent.children.splice(i, 1, replyChunk(node.value, batch.at, start))
          continue
        }
        const parts: Array<Text | Element> = []
        let cursor = start
        for (const reveal of reveals) {
          const from = Math.max(start, reveal.from)
          const to = Math.min(end, reveal.to)
          if (from >= to) continue
          if (cursor < from) parts.push({type: 'text', value: text.slice(cursor, from)})
          parts.push(replyChunk(text.slice(from, to), reveal.at, from))
          cursor = to
        }
        if (!parts.length) continue
        if (cursor < end) parts.push({type: 'text', value: text.slice(cursor, end)})
        parent.children.splice(i, 1, ...parts)
        i += parts.length - 1
      }
    }
    walk(root)
  }
}

function RevealedChunk({at, ...props}: ComponentProps<'span'> & {at: number}) {
  const [delay] = useState(() => Math.max(-replyFadeDuration, at - performance.now()))
  return <span {...props} style={{animationDelay: delay + 'ms'}} />
}

const FileReferences = createContext<{
  links: Map<string, TurnFile>
  open: ReturnType<typeof useOpenFileLink>
  report: (error: unknown) => void
} | undefined>(undefined)
const Reply = createContext<{text: string; phase: ReplyPhase; report: (error: unknown) => void} | undefined>(undefined)

function MarkdownPre({node, ...props}: ComponentProps<'pre'> & ExtraProps) {
  const reply = useContext(Reply)
  const controls = useContext(ReplyControls)
  const fallback = <pre className="markdown-code" {...props} />
  const start = node?.position?.start.offset
  const end = node?.position?.end.offset
  if (!reply || !controls || start === undefined || end === undefined) return fallback
  const block = replyBlock(reply.text.slice(start, end))
  if (!block) return fallback
  const prefix = reply.text.slice(reply.text.lastIndexOf('\n', start - 1) + 1, start)
  if (!/^ {0,3}$/.test(prefix)) return fallback
  const {source, language, title, closed} = block
  const ui = language === 'clara-ui'
  if (reply.phase === 'streaming') {
    return language === 'html' ? fallback : <GeneratingCard source={source} title={title} ui={ui} />
  }
  const raw = <SourceFallback source={source} report={reply.report}>{fallback}</SourceFallback>
  if (reply.phase === 'partial' || !closed || !source.trim()) return raw
  if (ui) return <InlineUI source={source} onAppend={controls.draft?.append} fallback={raw} />
  return <HTMLCard key={source} source={source} title={title} manual={language === 'html'}
    live={reply.phase === 'live'} report={reply.report} />
}

function MarkdownLink({ href, children, node: _, ...props }: ComponentProps<'a'> & ExtraProps) {
  const references = useContext(FileReferences)
  if (references && href?.startsWith('attachment:')) {
    const file = references.links.get(href)
    if (!file) return <button type="button" className="turn-file-link"
      onClick={() => references.report(new DisplayError(() => t('chat.attachment.notFound')))}>{children}</button>
    return <TurnFileLink file={file} open={source => references.open(source, fileTarget(file.path))}>{children}</TurnFileLink>
  }
  const target = href ? markdownFileTarget(href) : undefined
  if (!target || !references) return <a href={href || undefined} {...props}>{children}</a>
  const id = target.query.id
  return <a href={id ? '/?file=' + id : href || undefined} {...props} onClick={event => {
    if (event.defaultPrevented || event.button !== 0 ||
        event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return
    event.preventDefault()
    references.open(event.currentTarget, target)
  }}>{children}</a>
}

const components: ComponentProps<typeof ReactMarkdown>['components'] = {
  a: MarkdownLink,
  pre: MarkdownPre,
  input: MarkdownCheckbox,
  table: ({node: _, ...props}) => <div className="markdown-table"><table {...props} /></div>,
  th: ({node: _, children, ...props}) => <th {...props}><div>{children}</div></th>,
  td: ({node: _, children, ...props}) => <td {...props}><div>{children}</div></td>,
  code: ({className, children, node: _, ...props}) =>
    <code className={className} {...props}>{/language-(diff|patch)(?:\s|$)/.test(className ?? '') ? <DiffLines text={String(children)} /> : children}</code>,
  span: ({node, ...props}: ComponentProps<'span'> & ExtraProps) => {
    const at = node?.properties.dataReplyReveal
    return typeof at === 'number'
      ? <RevealedChunk key={String(node?.properties.dataReplyStart) + ':' + at} at={at} {...props} />
      : <span {...props} />
  },
}

export default function Markdown({ text, reveals, files, report, reply }: {
  text: string; reveals?: ReplyReveal[]; files?: readonly TurnFile[]; report?: (error: unknown) => void
  reply?: ReplyPhase
}) {
  const defaultReport = useErrorReporter()
  const reportFileError = report ?? defaultReport
  const open = useOpenFileLink(reportFileError)
  const links = new Map<string, TurnFile>()
  for (const file of files ?? []) links.set(turnFileHref(file), file)
  return <FileReferences.Provider value={{ links, open, report: reportFileError }}>
    <Reply value={reply && report ? {text, phase: reply, report} : undefined}>
      <div className="chat-markdown">
        <ReactMarkdown remarkPlugins={[remarkGfm]} rehypePlugins={reveals?.length ? [markReplyChunks(text, reveals)] : undefined}
          components={components} urlTransform={(url, attr, node) => {
            if (attr === 'href' && node.tagName === 'a') {
              if (url.startsWith('attachment:')) return url
              if (/^local:\/\/\/(?:mnt|files|shared)\//.test(url)) return url.slice('local://'.length)
            }
            return defaultUrlTransform(url)
          }}>{text}</ReactMarkdown>
      </div>
    </Reply>
  </FileReferences.Provider>
}
