import {tex} from '@mdit/plugin-tex'
import footnote from 'markdown-it-footnote'
import MarkdownIt from 'markdown-it'
import {Schema, type Node, type NodeSpec} from 'prosemirror-model'
import {MarkdownParser, MarkdownSerializer, defaultMarkdownSerializer} from 'prosemirror-markdown'
import {tableNodes} from 'prosemirror-tables'

export const maxWikiMarkdownBytes = 256 * 1024

export function updateWikiSource(markdown: string, input: string) {
  if (!markdown.includes('\r')) return input
  // Textareas expose every line break as LF. Map the edit back to the stored source.
  const normalized = markdown.replace(/\r\n?/g, '\n')
  if (normalized === input) return markdown
  let start = 0
  while (start < Math.min(normalized.length, input.length) && normalized[start] === input[start]) start++
  let oldEnd = normalized.length
  let newEnd = input.length
  while (oldEnd > start && newEnd > start && normalized[oldEnd - 1] === input[newEnd - 1]) {
    oldEnd--
    newEnd--
  }
  function sourceOffset(offset: number) {
    for (const match of markdown.matchAll(/\r\n/g)) {
      if (match.index >= offset) break
      offset++
    }
    return offset
  }
  const lineBreak = /\r\n|\r|\n/.exec(markdown)?.[0] ?? '\n'
  return markdown.slice(0, sourceOffset(start)) + input.slice(start,newEnd).replaceAll('\n',lineBreak) + markdown.slice(sourceOffset(oldEnd))
}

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
const tableAlignments = new Map([['left', ':---'], ['center', ':---:'], ['right', '---:']])
function tableAlignment(style: string | null) {
  return /^text-align:\s*(left|center|right)\s*;?$/.exec(style ?? '')?.[1] ?? null
}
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

const tokenizer = new MarkdownIt({html: false})
  .use(tex, {render: (latex: string) => latex})
  .use(footnote)
  // Keep definitions in source order, including unreferenced definitions.
  .disable(['footnote_tail', 'footnote_inline'])
tokenizer.core.ruler.before('inline', 'wiki_cell_paragraphs', state => {
  const tokens = []
  for (const token of state.tokens) {
    if (token.type === 'th_close' || token.type === 'td_close') tokens.push(new state.Token('paragraph_close', 'p', -1))
    tokens.push(token)
    if (token.type === 'th_open' || token.type === 'td_open') tokens.push(new state.Token('paragraph_open', 'p', 1))
  }
  state.tokens = tokens
})
tokenizer.core.ruler.after('inline', 'wiki_tasks', state => {
  for (let i = 0; i < state.tokens.length - 2; i++) {
    const item = state.tokens[i]
    const contents = state.tokens[i+2]
    if (item.type !== 'list_item_open' || state.tokens[i+1].type !== 'paragraph_open' || contents.type !== 'inline') continue
    const first = contents.children?.[0]
    if (first?.type !== 'text' || !contents.content.startsWith('[')) continue
    const match = /^\[([ xX])\][ \t]+/.exec(first.content)
    if (match) {
      item.meta = {checked: match[1] !== ' '}
      first.content = first.content.slice(match[0].length)
    }
  }
})

const parser = new MarkdownParser(wikiSchema, tokenizer, {
  math_inline: {node: 'math_inline', getAttrs: token => ({latex: token.content})},
  math_block: {node: 'math_block', getAttrs: token => ({latex: token.content.replace(/\n$/, '')})},
  footnote_ref: {node: 'footnote_ref', getAttrs: token => ({label: token.meta.label})},
  footnote_reference: {block: 'footnote', getAttrs: token => ({label: token.meta.label})},
  blockquote: {block: 'blockquote'},
  paragraph: {block: 'paragraph'},
  list_item: {block: 'list_item', getAttrs: token => ({checked: token.meta?.checked ?? null})},
  bullet_list: {block: 'bullet_list', getAttrs: (token, tokens, i) => ({tight: tokens[i+2]?.hidden ?? true})},
  ordered_list: {block: 'ordered_list', getAttrs: (token, tokens, i) => ({
    order: Number(token.attrGet('start') || '1'), tight: tokens[i+2]?.hidden ?? true,
  })},
  heading: {block: 'heading', getAttrs: token => ({level: Number(token.tag.slice(1))})},
  code_block: {block: 'code_block', noCloseToken: true},
  fence: {block: 'code_block', getAttrs: token => ({params: token.info.trim()}), noCloseToken: true},
  hr: {node: 'horizontal_rule'},
  image: {node: 'image', getAttrs: token => ({
    src: token.attrGet('src'), title: token.attrGet('title'),
    alt: tokenizer.renderer.renderInlineAsText(token.children ?? [], tokenizer.options, undefined),
  })},
  hardbreak: {node: 'hard_break'},
  em: {mark: 'em'}, strong: {mark: 'strong'}, s: {mark: 'strike'},
  link: {mark: 'link', getAttrs: token => ({href: token.attrGet('href'), title: token.attrGet('title')})},
  code_inline: {mark: 'code', noCloseToken: true},
  table: {block: 'table'}, thead: {ignore: true}, tbody: {ignore: true}, tr: {block: 'table_row'},
  th: {block: 'table_header', getAttrs: token => ({align: tableAlignment(token.attrGet('style'))})},
  td: {block: 'table_cell', getAttrs: token => ({align: tableAlignment(token.attrGet('style'))})},
})

const marks = {...defaultMarkdownSerializer.marks, strike: {open: '~~', close: '~~', mixable: true, expelEnclosingWhitespace: true}}
const inlineSerializer = new MarkdownSerializer({
  ...defaultMarkdownSerializer.nodes,
  math_inline(state, node) { state.write('$' + node.attrs.latex + '$') },
  footnote_ref(state, node) { state.write('[^' + node.attrs.label + ']') },
}, marks)
const serializer = new MarkdownSerializer({
  ...inlineSerializer.nodes,
  math_block(state, node) {
    state.write('$$\n')
    state.text(node.attrs.latex, false)
    state.write('\n$$')
    state.closeBlock(node)
  },
  footnote(state, node) {
    state.wrapBlock('    ', '[^' + node.attrs.label + ']: ', node, () => state.renderContent(node))
  },
  list_item(state, node) {
    if (node.attrs.checked !== null) state.write(node.attrs.checked ? '[x] ' : '[ ] ')
    state.renderContent(node)
  },
  table(state, node) {
    node.forEach((row, _offset, index) => {
      const cells: string[] = []
      const columns: string[] = []
      row.forEach(cell => {
        const text = inlineSerializer.serialize(cell.type.schema.node('doc', null, cell.firstChild!))
        cells.push(text.trim().replace(/(?<!\\)\|/g, '\\|'))
        columns.push(tableAlignments.get(cell.attrs.align) ?? '---')
      })
      state.write('| '+cells.join(' | ')+' |')
      state.ensureNewLine()
      if (index === 0) {
        state.write('| '+columns.join(' | ')+' |')
        state.ensureNewLine()
      }
    })
    state.closeBlock(node)
  },
}, marks)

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

export function wikiMarkdownTokens(markdown: string) {
  const context = {references: {}}
  const tokens = tokenizer.parse(markdown, context)
  // Footnote definitions have no source map of their own.
  const notes = []
  let lines: string[] | undefined
  for (const token of tokens) {
    if (token.type === 'footnote_reference_open') notes.push(token)
    if (token.type === 'footnote_reference_close') {
      const note = notes.pop()
      if (note?.map && note.meta && !note.level) {
        lines ??= markdown.split('\n')
        const label = '[^' + note.meta.label + ']:'
        let start = note.map[0]
        if (!lines[start]?.trimStart().startsWith(label)) {
          while (start > 0 && !lines[start - 1].trim()) start--
          if (start && lines[start - 1].trim() === label) note.map[0] = start - 1
        }
      }
    }
    if (token.map) for (const note of notes) {
      if (!note.map) note.map = [...token.map]
      else note.map[1] = Math.max(note.map[1], token.map[1])
    }
  }
  return {tokens, references: Object.keys(context.references).length > 0}
}

export function parseWikiMarkdown(markdown: string, schema: Schema = wikiSchema): Node {
  const reader = schema === wikiSchema ? parser : new MarkdownParser(schema, tokenizer, parser.tokens)
  const doc = reader.parse(markdown)
  checkWikiDocument(doc)
  return doc
}

export function serializeWikiMarkdown(doc: Node, listMarkers?: ReadonlyMap<Node, string>): string {
  checkWikiDocument(doc)
  const fileSerializer = listMarkers?.size ? new MarkdownSerializer({
    ...serializer.nodes,
    bullet_list(state, node) {
      state.renderList(node, '  ', () => (listMarkers.get(node) ?? '*') + ' ')
    },
    ordered_list(state, node, parent, index) {
      const marker = listMarkers.get(node)
      if (!marker || marker === '.') {
        serializer.nodes.ordered_list(state, node, parent, index)
        return
      }
      const start = Number(node.attrs.order)
      const width = String(start + node.childCount - 1).length
      state.renderList(node, ' '.repeat(width + 2), index => String(start + index).padStart(width) + marker + ' ')
    },
  }, marks) : serializer
  return fileSerializer.serialize(doc, {tightLists: true})
}
