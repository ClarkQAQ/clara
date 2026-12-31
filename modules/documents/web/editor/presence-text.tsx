import { Fragment } from 'react'
import type { KnowledgePagePresence } from '../../../../web/src/rpc/cloud/v1/pages_pb'
import { cursorColor, selectionColor } from './text-cursor'

export function PresenceText({text, cursors}: {text:string; cursors:KnowledgePagePresence[]}) {
  const cuts = new Set([0,text.length])
  for (const person of cursors) {
    if (person.anchor <= text.length) cuts.add(person.anchor)
    if (person.head <= text.length) cuts.add(person.head)
  }
  const parts = [...cuts].sort((a,b) => a-b)
  return parts.map((start,i) => {
    const end = parts[i+1]
    const selected = cursors.find(person => Math.min(person.head,person.anchor) <= start && start < Math.max(person.head,person.anchor))
    const content = text.slice(start,end)
    return <Fragment key={start}>
      {cursors.filter(person => person.head === start).map(person => {
        const color = cursorColor(person)
        return <span key={person.clientId} className="wiki-remote-cursor" style={{color}}>
          <span style={{backgroundColor:color}}>{person.name}</span>
        </span>
      })}
      {selected ? <span style={{backgroundColor:selectionColor(selected)}}>{content}</span> : content}
    </Fragment>
  })
}
