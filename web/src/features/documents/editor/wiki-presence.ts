import { Plugin, PluginKey } from 'prosemirror-state'
import { Decoration, DecorationSet } from 'prosemirror-view'
import type { KnowledgePagePresence } from '../../../rpc/cloud/v1/knowledge_spaces_pb'

const colors = ['#e05b9a', '#6a75d8', '#378a74', '#c77b35', '#657bcb']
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
          if (person.revision !== BigInt(getVersionFromMeta(transaction)) || person.head < 1 || person.head >= transaction.doc.content.size) continue
          const color = colors[Array.from(person.clientId).reduce((total, ch) => total + ch.charCodeAt(0), 0) % colors.length]
          decorations.push(Decoration.widget(person.head, () => {
            const mark = document.createElement('span')
            mark.className = 'wiki-remote-cursor'
            mark.style.color = color
            mark.setAttribute('aria-hidden', 'true')
            const name = document.createElement('span')
            name.textContent = person.name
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

function getVersionFromMeta(transaction: {getMeta: (key: string) => unknown}) {
  return transaction.getMeta('wiki-presence-revision') as number
}
