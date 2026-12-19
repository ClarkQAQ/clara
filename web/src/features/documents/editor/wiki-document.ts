import { checkWikiDocument, tableAlignments, wikiSchema } from './wiki-schema'
import { tex } from '@mdit/plugin-tex'
import footnote from 'markdown-it-footnote'
import MarkdownIt from 'markdown-it'
import type { Schema, Node } from 'prosemirror-model'
import { MarkdownParser, MarkdownSerializer, defaultMarkdownSerializer } from 'prosemirror-markdown'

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

function tableAlignment(style: string | null) {
  return /^text-align:\s*(left|center|right)\s*;?$/.exec(style ?? '')?.[1] ?? null
}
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
  bullet_list: {block: 'bullet_list', getAttrs: (_token, tokens, i) => ({tight: tokens[i+2]?.hidden ?? true})},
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
