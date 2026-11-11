import { useState, type ComponentProps } from 'react'
import type { Element, Root, Text } from 'hast'
import ReactMarkdown, { type ExtraProps } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { DiffLines } from './diff-code'
import { replyFadeDuration, type ReplyReveal } from './reply-playback'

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

const components: ComponentProps<typeof ReactMarkdown>['components'] = {
  code: ({className, children, node: _, ...props}) =>
    <code className={className} {...props}>{/language-(diff|patch)(?:\s|$)/.test(className ?? '') ? <DiffLines text={String(children)} /> : children}</code>,
  span: ({node, ...props}: ComponentProps<'span'> & ExtraProps) => {
    const at = node?.properties.dataReplyReveal
    return typeof at === 'number'
      ? <RevealedChunk key={String(node?.properties.dataReplyStart) + ':' + at} at={at} {...props} />
      : <span {...props} />
  },
}

export default function Markdown({text, reveals}: {text: string; reveals?: ReplyReveal[]}) {
  return <ReactMarkdown remarkPlugins={[remarkGfm]} rehypePlugins={reveals?.length ? [markReplyChunks(text, reveals)] : undefined} components={components}>{text}</ReactMarkdown>
}
