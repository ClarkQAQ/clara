import { Schema, type Node, type NodeSpec } from 'prosemirror-model'
import { tableNodes } from 'prosemirror-tables'

export function safeWikiURL(value: string) {
  if (!value || /[\u0000-\u0020\u007F\\]/.test(value) || value.startsWith('//')) return false
  const scheme = /^[a-z][a-z0-9+.-]*:/i.exec(value)?.[0]
  return !scheme || /^(https?:|mailto:)$/i.test(scheme)
}

const tables = tableNodes({
  cellContent: 'paragraph', tableGroup: 'block',
  cellAttributes: {
    align: {
      default: null,
      getFromDOM: el => el.getAttribute('data-align'),
      setDOMAttr: (value, attrs) => { if (value) attrs['data-align'] = value },
    },
  },
})
export const tableAlignments = new Map([['left', ':---'], ['center', ':---:'], ['right', '---:']])
const listItem: NodeSpec = {
  content: 'paragraph block*', defining: true, attrs: {checked: {default: null}},
  parseDOM: [{tag: 'li', getAttrs: el => ({
    checked: el.hasAttribute('data-task') ? el.getAttribute('data-task') === 'true' : null,
  })}],
  toDOM: node => ['li', node.attrs.checked === null ? {} : {'data-task': String(node.attrs.checked)}, 0],
}

export const wikiSchema = new Schema({
  nodes: {
    doc: {content: 'block+'},
    paragraph: {content: 'inline*', group: 'block', parseDOM: [{tag: 'p'}], toDOM: () => ['p', 0]},
    blockquote: {content: 'block+', group: 'block', defining: true, parseDOM: [{tag: 'blockquote'}], toDOM: () => ['blockquote', 0]},
    horizontal_rule: {group: 'block', parseDOM: [{tag: 'hr'}], toDOM: () => ['hr']},
    heading: {
      attrs: {level: {default: 1}}, content: 'inline*', group: 'block', defining: true,
      parseDOM: [1, 2, 3, 4, 5, 6].map(level => ({tag: 'h'+level, attrs: {level}})),
      toDOM: node => ['h'+node.attrs.level, 0],
    },
    code_block: {
      content: 'text*', marks: '', group: 'block', code: true, defining: true, attrs: {params: {default: ''}},
      parseDOM: [{tag: 'pre', preserveWhitespace: 'full', getAttrs: el => ({params: el.getAttribute('data-language') || ''})}],
      toDOM: node => ['pre', {'data-language': node.attrs.params}, ['code', 0]],
    },
    ordered_list: {
      content: 'list_item+', group: 'block', attrs: {order: {default: 1}, tight: {default: true}},
      parseDOM: [{tag: 'ol', getAttrs: el => ({order: Number(el.getAttribute('start') || '1')})}],
      toDOM: node => ['ol', {start: node.attrs.order === 1 ? undefined : node.attrs.order}, 0],
    },
    bullet_list: {
      content: 'list_item+', group: 'block', attrs: {tight: {default: true}},
      parseDOM: [{tag: 'ul'}], toDOM: () => ['ul', 0],
    },
    list_item: listItem,
    ...tables,
    text: {group: 'inline'},
    image: {
      inline: true, group: 'inline', draggable: true, attrs: {src: {}, alt: {default: ''}, title: {default: null}},
      parseDOM: [{tag: 'img[src]', getAttrs: el => {
        const src = el.getAttribute('src') || ''
        return safeWikiURL(src) && !src.startsWith('mailto:') ? {src, alt: el.getAttribute('alt') || '', title: el.getAttribute('title')} : false
      }}],
      toDOM: node => ['img', {src: node.attrs.src, alt: node.attrs.alt, title: node.attrs.title}],
    },
    math_inline: {
      inline: true, group: 'inline', attrs: {latex: {}},
      toDOM: node => ['span', {'data-math': node.attrs.latex}, '$' + node.attrs.latex + '$'],
      parseDOM: [{tag: 'span[data-math]', getAttrs: el => ({latex: el.dataset.math})}],
    },
    math_block: {
      group: 'block', attrs: {latex: {}},
      toDOM: node => ['div', {'data-math': node.attrs.latex}, '$$\n' + node.attrs.latex + '\n$$'],
      parseDOM: [{tag: 'div[data-math]', getAttrs: el => ({latex: el.dataset.math})}],
    },
    footnote_ref: {
      inline: true, group: 'inline', attrs: {label: {}},
      toDOM: node => ['sup', {'data-footnote-ref': node.attrs.label}, '[^' + node.attrs.label + ']'],
      parseDOM: [{tag: 'sup[data-footnote-ref]', getAttrs: el => ({label: el.dataset.footnoteRef})}],
    },
    footnote: {
      group: 'block', content: 'block+', defining: true, attrs: {label: {}},
      toDOM: node => ['aside', {'data-footnote': node.attrs.label}, 0],
      parseDOM: [{tag: 'aside[data-footnote]', getAttrs: el => ({label: el.dataset.footnote})}],
    },
    hard_break: {inline: true, group: 'inline', selectable: false, parseDOM: [{tag: 'br'}], toDOM: () => ['br']},
  },
  marks: {
    link: {
      attrs: {href: {}, title: {default: null}}, inclusive: false,
      parseDOM: [{tag: 'a[href]', getAttrs: el => {
        const href = el.getAttribute('href') || ''
        return safeWikiURL(href) ? {href, title: el.getAttribute('title')} : false
      }}],
      toDOM: mark => ['a', {href: mark.attrs.href, title: mark.attrs.title, rel: 'noopener noreferrer'}, 0],
    },
    em: {parseDOM: [{tag: 'i'}, {tag: 'em'}, {style: 'font-style=italic'}], toDOM: () => ['em', 0]},
    strong: {parseDOM: [{tag: 'strong'}, {tag: 'b'}, {style: 'font-weight=bold'}], toDOM: () => ['strong', 0]},
    strike: {parseDOM: [{tag: 's'}, {tag: 'del'}, {style: 'text-decoration=line-through'}], toDOM: () => ['s', 0]},
    code: {code: true, parseDOM: [{tag: 'code'}], toDOM: () => ['code', 0]},
  },
})

export function checkWikiDocument(doc: Node) {
  if (doc.type !== doc.type.schema.topNodeType) throw new Error('invalid document')
  doc.check()
  doc.descendants((node, _pos, parent) => {
    switch (node.type.name) {
      case 'math_inline':
      case 'math_block':
        if (typeof node.attrs.latex !== 'string') throw new Error('invalid formula')
        break
      case 'footnote':
      case 'footnote_ref':
        if (typeof node.attrs.label !== 'string' || !/^[^\]\s]+$/.test(node.attrs.label)) throw new Error('invalid footnote')
        break
      case 'heading':
        if (!Number.isInteger(node.attrs.level) || node.attrs.level < 1 || node.attrs.level > 6) throw new Error('invalid heading')
        break
      case 'list_item':
        if (node.attrs.checked !== null && typeof node.attrs.checked !== 'boolean') throw new Error('invalid task')
        break
      case 'ordered_list':
        if (!Number.isInteger(node.attrs.order) || node.attrs.order < 1 || node.attrs.order > 999999999) throw new Error('invalid ordered list')
        break
      case 'code_block':
        if (typeof node.attrs.params !== 'string' || /[\r\n`]/.test(node.attrs.params)) throw new Error('invalid code language')
        break
      case 'image':
        if (typeof node.attrs.src !== 'string' || !safeWikiURL(node.attrs.src) || node.attrs.src.startsWith('mailto:')) throw new Error('invalid image source')
        if (typeof node.attrs.alt !== 'string' || node.attrs.title !== null && typeof node.attrs.title !== 'string') throw new Error('invalid image')
        break
      case 'table':
        if (!node.firstChild || node.firstChild.childCount > 30 || node.childCount > 250) throw new Error('invalid table')
        break
      case 'table_row':
        if (node.childCount !== parent?.firstChild?.childCount) throw new Error('uneven table')
        break
      case 'table_header':
      case 'table_cell':
        if (node.attrs.colspan !== 1 || node.attrs.rowspan !== 1 || node.attrs.colwidth !== null || node.firstChild?.children.some(child => child.type.name === 'hard_break')) throw new Error('invalid table cell')
        if (node.attrs.align !== null && !tableAlignments.has(node.attrs.align)) throw new Error('invalid table alignment')
        break
    }
    for (const mark of node.marks) {
      if (mark.type.name === 'link' &&
          (typeof mark.attrs.href !== 'string' || !safeWikiURL(mark.attrs.href) || mark.attrs.title !== null && typeof mark.attrs.title !== 'string')) {
        throw new Error('invalid link')
      }
    }
  })
}
