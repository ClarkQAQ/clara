import { deleteSelection } from 'prosemirror-commands'
import { closeHistory, history, redo, undo } from 'prosemirror-history'
import { keymap } from 'prosemirror-keymap'
import { Fragment, Schema, Slice } from 'prosemirror-model'
import { EditorState, TextSelection, type Transaction } from 'prosemirror-state'
import type { ComposerSearchPriority } from '../actions/composer-menu'
import { inlineLabel, inlineText, isInlinePart, textParts, type InlinePart } from './composer-content'

export type ComposerSearch = {priority: ComposerSearchPriority; query: string}
export type ComposerRange = {from: number; to: number}

const schema = new Schema({
  nodes: {
    doc: {content: '(text | reference)*', whitespace: 'pre'},
    text: {},
    reference: {
      inline: true, atom: true, selectable: false, attrs: {part: {}},
      leafText: node => inlineLabel(node.attrs.part),
      toDOM: node => ['span', inlineLabel(node.attrs.part)],
    },
  },
})

export function composerFragment(parts: readonly InlinePart[]) {
  const nodes = []
  for (const part of parts) {
    if (part.case !== 'text') nodes.push(schema.nodes.reference.create({part}))
    else if (part.value) nodes.push(schema.text(part.value))
  }
  return Fragment.fromArray(nodes)
}

export function composerParts(content: Fragment): InlinePart[] {
  const parts: InlinePart[] = []
  content.forEach(node => parts.push(node.isText ? {case: 'text', value: node.text!} : node.attrs.part))
  return parts
}

export function composerState(content: Fragment, selection?: ComposerRange) {
  const doc = schema.topNodeType.create(null, content)
  const from = Math.min(selection?.from ?? content.size, content.size)
  const to = Math.min(selection?.to ?? content.size, content.size)
  return EditorState.create({
    doc, selection: TextSelection.create(doc, from, to),
    plugins: [history(), keymap({
      'Mod-z': undo, 'Mod-y': redo, 'Mod-Shift-z': redo,
      Backspace: deleteSelection, Delete: deleteSelection,
    })],
  })
}

export function separateEdit(state: EditorState, transaction: Transaction) {
  const next = state.apply(closeHistory(transaction))
  return next.apply(closeHistory(next.tr))
}

export function insertParts(state: EditorState, parts: readonly InlinePart[], range?: ComposerRange) {
  const slice = new Slice(composerFragment(parts), 0, 0)
  const transaction = state.tr
  if (range) transaction.setSelection(TextSelection.create(state.doc, range.from, range.to))
  return separateEdit(state, transaction.replaceSelection(slice).scrollIntoView())
}

export function startSearch(state: EditorState, from: number, to: number, text: string, knowledge: boolean) {
  let priority: ComposerSearchPriority
  if (text === '$') priority = 'skills'
  else if (text === '/' && !state.doc.content.size) priority = 'commands'
  else if (knowledge && text === '@' && (!from || /\s/.test(state.doc.textBetween(from - 1, from, '', '\uFFFC')))) priority = 'default'
  else return
  // A browser selection change can arrive after the corresponding text input.
  const original = state.apply(state.tr.setSelection(TextSelection.create(state.doc, from, to)))
  return {original, priority, trigger: text}
}

// Search edits are temporary. Never discard a change made outside the original selection.
export function searchQuery(original: EditorState, state: EditorState, trigger: string) {
  const {from, to} = original.selection
  const before = original.doc.content
  const after = state.doc.content
  if (before.eq(after) && !trigger) return original.selection.eq(state.selection) ? '' : undefined
  const end = after.size - (before.size - to)
  if (end < from || state.selection.from < from || state.selection.to > end ||
      !before.cut(0, from).eq(after.cut(0, from)) || !before.cut(to).eq(after.cut(end))) return
  const content = after.cut(from, end)
  if (!content.size && !trigger) return ''
  if (content.childCount !== 1 || !content.firstChild?.isText) return
  const text = content.firstChild.text!
  if (text.startsWith(trigger) && !text.includes('\n')) return text.slice(trigger.length)
}

export const composerClipboard = 'application/x-clara-inline-parts'

export function clipboardParts(clipboard: Pick<DataTransfer, 'getData'>, references: boolean, chatReferences = true): InlinePart[] {
  const text = clipboard.getData('text/plain')
  const data = references && clipboard.getData(composerClipboard)
  if (data) {
    try {
      const parts = JSON.parse(data)
      if (Array.isArray(parts) && parts.every(isInlinePart) && inlineText(parts) === text) {
        return chatReferences ? parts : parts.map(part => part.case === 'chat' ? {case: 'text', value: part.value.title} : part)
      }
    } catch { /* Use the plain text supplied by the clipboard. */ }
  }
  return textParts(text.replace(/\r\n?/g, '\n'))
}
