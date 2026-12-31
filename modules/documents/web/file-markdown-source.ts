import type { Node, Schema } from 'prosemirror-model'
import { isMap, isScalar, isSeq, parseDocument } from 'yaml'
import { wikiSchema } from './editor/wiki-schema'
import { parseWikiMarkdown, serializeWikiMarkdown, wikiMarkdownTokens } from './editor/wiki-document'
import { findWikiSourceTable } from './editor/wiki-source-table'

type Block = {from: number; to: number; listMarker?: string}

const leadingMetadata = /^\uFEFF?---[ \t]*\r?\n([\s\S]*?)\r?\n(?:---|\.\.\.)[ \t]*(?:\r?\n|$)/

export function fileMarkdownHeader(source: string) {
  const header = leadingMetadata.exec(source)
  if (!header) return
  const yaml = parseDocument(header[1])
  if (yaml.errors.length || !isMap(yaml.contents)) return
  const title = yaml.get('title') ?? yaml.get('name')
  const description = yaml.get('description')
  const tags = yaml.get('tags')
  const labels = isSeq(tags) ? tags.items.map(item => isScalar(item) ? item.value : undefined) : [tags]
  return {
    prefix:header[0], title:typeof title === 'string' ? title : '',
    description:typeof description === 'string' ? description : '',
    tags:labels.filter((tag): tag is string => typeof tag === 'string' && !!tag.trim()),
  }
}

export function openFileMarkdown(source: string, schema: Schema = wikiSchema) {
  if (fileMarkdownHeader(source)) throw new Error('Markdown contains front matter')
  const {tokens, references} = wikiMarkdownTokens(source)
  if (references) throw new Error('Markdown contains reference definitions')

  const lineOffsets = [0]
  for (const match of source.matchAll(/\n/g)) lineOffsets.push(match.index + 1)
  lineOffsets.push(source.length)

  const blocks: Block[] = []
  for (const token of tokens) {
    if (token.type === 'inline' && token.children?.some(child =>
      child.type === 'text' && /<(?:!--|\/?[a-z][\w-]*(?:\s|\/?>))/i.test(child.content))) {
      throw new Error('Markdown contains inline HTML')
    }
    if (!token.map) continue
    const from = lineOffsets[token.map[0]]
    const to = from + source.slice(from, lineOffsets[token.map[1]]).replace(/(?:\n[ \t]*)+$/, '').length
    if (token.type === 'table_open' && !findWikiSourceTable({value: source.slice(from, to), from: 0, to: to - from})) {
      throw new Error('Markdown contains a table that cannot be represented faithfully')
    }
    if (token.level === 0) {
      const listMarker = token.type === 'bullet_list_open' || token.type === 'ordered_list_open' ? token.markup : undefined
      blocks.push({from, to, listMarker})
    }
  }

  const doc = parseWikiMarkdown(source, schema)
  if (blocks.length !== doc.childCount && (blocks.length || source.trim())) {
    throw new Error('Markdown blocks could not be mapped to the source')
  }
  const indices = new Map(doc.children.map((node, index) => [node, index]))

  function write(next: Node) {
    if (next.eq(doc)) return source
    if (!blocks.length) {
      const text = serializeWikiMarkdown(next)
      return source && text ? text + '\n' + source : text
    }

    // A move breaks the increasing order of source anchors. Keep the original
    // spelling of reused blocks, including the one that was dragged.
    let lastPosition = -1
    const reordered = next.children.some((node, position) => {
      const index = indices.get(node)
      if (index === undefined) return false
      if (index <= lastPosition || (doc.childCount === next.childCount && index !== position)) return true
      lastPosition = index
      return false
    })
    if (reordered) {
      let output = source.slice(0, blocks[0].from)
      for (const [index,node] of next.children.entries()) {
        if (index) {
          const gap = blocks[index] && source.slice(blocks[index - 1].to, blocks[index].from)
          output += gap && gap !== '\n' ? gap : '\n\n'
        }
        const old = indices.get(node)
        output += old === undefined ? serializeWikiMarkdown(schema.node('doc', null, node)).replace(/\n$/, '') :
          source.slice(blocks[old].from, blocks[old].to)
      }
      return output + source.slice(blocks.at(-1)!.to)
    }

    let output = ''
    let offset = 0
    let oldIndex = 0
    let newIndex = 0

    function writeChanged(oldEnd: number, newEnd: number) {
      if (oldEnd === oldIndex && newEnd === newIndex) return
      const nodes = next.children.slice(newIndex, newEnd)
      const markers = new Map<Node, string>()
      if (nodes.length === oldEnd - oldIndex) {
        nodes.forEach((node, index) => {
          const previous = oldIndex + index
          const marker = blocks[previous].listMarker
          if (marker && doc.child(previous).type === node.type) markers.set(node, marker)
        })
      }
      const text = nodes.length ? serializeWikiMarkdown(schema.node('doc', null, nodes), markers) : ''
      if (oldEnd === oldIndex) {
        if (!text) return
        const before = blocks[oldIndex]
        const position = before?.from ?? blocks.at(-1)!.to
        const leading = before && oldIndex && source.slice(blocks[oldIndex - 1].to, position) === '\n' ? '\n' : ''
        output += source.slice(offset, position) + (before ? leading + text + '\n\n' : '\n\n' + text)
        offset = position
        return
      }
      const from = blocks[oldIndex].from
      const to = blocks[oldEnd - 1].to
      const before = source.slice(offset, from)
      // A formerly adjacent pair of blocks may need a blank line after its syntax changes.
      const leading = oldIndex && before === '\n' && text ? '\n' : ''
      const trailing = oldEnd < blocks.length && source.slice(to, blocks[oldEnd].from) === '\n' && text ? '\n' : ''
      output += before + leading + text + trailing
      offset = to
    }

    const anchored = new Map<number, number>()
    let first = 0
    let last = doc.childCount
    let nextLast = next.childCount
    while (first < last && first < nextLast && doc.child(first).eq(next.child(first))) {
      anchored.set(first, first)
      first++
    }
    while (last > first && nextLast > first && doc.child(last - 1).eq(next.child(nextLast - 1))) {
      anchored.set(--nextLast, --last)
    }
    for (let index = 0; index < next.childCount; index++) {
      // ProseMirror reuses the nodes for blocks outside the edited range.
      const unchanged = anchored.get(index) ?? indices.get(next.child(index))
      if (unchanged === undefined || unchanged < oldIndex || (index < nextLast && unchanged >= last)) continue
      writeChanged(unchanged, index)
      oldIndex = unchanged + 1
      newIndex = index + 1
    }
    writeChanged(doc.childCount, next.childCount)
    return output + source.slice(offset)
  }

  return {doc, write}
}
