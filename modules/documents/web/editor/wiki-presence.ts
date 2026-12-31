import type { Node } from 'prosemirror-model'
import { Plugin, PluginKey } from 'prosemirror-state'
import { Decoration, DecorationSet } from 'prosemirror-view'
import type { KnowledgePagePresence } from '../../../../web/src/rpc/cloud/v1/pages_pb'
import { cursorColor, selectionColor, sourcePosition } from './text-cursor'

type Range = {rich:number; source:number; length:number}
const positions = new WeakMap<Node,{markdown:string; ranges:Range[]}>()

// Only project text spans which can be located in both representations.
// Delimiters, images and unsupported syntax have no reliable visual cursor.
function textRanges(doc:Node, markdown:string) {
  const cached = positions.get(doc)
  if (cached?.markdown === markdown) return cached.ranges
  let offset = 0
  const ranges:Range[] = []
  if (!markdown && doc.content.size === 2) ranges.push({source:0,rich:1,length:0})
  doc.descendants((node,rich) => {
    if (node.type.name === 'image') {
      const src = node.attrs.src as string
      const match = markdown.indexOf('](' + src,offset)
      if (match >= 0) offset = match + src.length + 2
    }
    if (!node.text) return
    const source = markdown.indexOf(node.text,offset)
    if (source < 0) return
    ranges.push({source,rich,length:node.text.length})
    offset = source + node.text.length
    const link = node.marks.find(mark => mark.type.name === 'link')
    if (link && markdown.startsWith('](' + link.attrs.href,offset)) offset += 2 + link.attrs.href.length
  })
  positions.set(doc,{markdown,ranges})
  return ranges
}

function project(ranges:Range[], offset:number, from:'rich'|'source', to:'rich'|'source') {
  let left = 0
  let right = ranges.length
  while (left < right) {
    const mid = (left + right) >>> 1
    const range = ranges[mid]
    if (offset < range[from]) right = mid
    else if (offset > range[from] + range.length) left = mid + 1
    else return offset - range[from] + range[to]
  }
}

export function bodyCursors(viewers:KnowledgePagePresence[], revision:bigint, doc:Node, markdown:string | undefined, source:boolean) {
  const cursors:KnowledgePagePresence[] = []
  const mode = source ? 'source' : 'rich'
  for (const person of viewers) {
    if (person.revision !== revision || person.field !== 'markdown') continue
    if (person.agent && !person.anchor && !person.head) continue
    const from = person.mode === 'source' ? 'source' : 'rich'
    if (mode === from) {
      cursors.push(person)
    } else if (markdown !== undefined) {
      const ranges = textRanges(doc,markdown)
      const anchor = project(ranges,person.anchor,from,mode)
      const head = project(ranges,person.head,from,mode)
      if (anchor !== undefined && head !== undefined) cursors.push({...person,mode,anchor,head})
    }
  }
  if (source && markdown?.includes('\r\n')) {
    return cursors.map(person => ({...person,anchor:sourcePosition(markdown,person.anchor,false),head:sourcePosition(markdown,person.head,false)}))
  }
  return cursors
}

export const presence = new PluginKey<DecorationSet>('wiki-presence')
export function presencePlugin() {
  return new Plugin({
    key:presence,
    state:{
      init: () => DecorationSet.empty,
      apply(transaction, previous) {
        const viewers = transaction.getMeta(presence) as KnowledgePagePresence[] | undefined
        if (!viewers) return previous.map(transaction.mapping, transaction.doc)
        const decorations: Decoration[] = []
        for (const person of viewers) {
          const from = Math.min(person.head,person.anchor)
          const to = Math.max(person.head,person.anchor)
          if (from < 1 || to >= transaction.doc.content.size) continue
          const color = cursorColor(person)
          if (to > from) decorations.push(Decoration.inline(from,to,{style:'background-color:' + selectionColor(person)}))
          decorations.push(Decoration.widget(person.head, () => {
            const mark = document.createElement('span')
            mark.className = 'wiki-remote-cursor'
            mark.style.color = color
            mark.setAttribute('aria-hidden', 'true')
            const name = document.createElement('span')
            name.textContent = person.name
            name.style.backgroundColor = color
            mark.append(name)
            return mark
          }, {key:person.clientId,side:1}))
        }
        return DecorationSet.create(transaction.doc, decorations)
      },
    },
    props:{decorations: state => presence.getState(state)},
  })
}
