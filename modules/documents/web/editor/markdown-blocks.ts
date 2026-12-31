import { t } from '../../../../web/src/shared/i18n'
import { Extension, Mark, Node as TiptapNode, type Editor } from '@tiptap/core'
import { DragHandlePlugin, normalizeNestedOptions } from '@tiptap/extension-drag-handle'
import { Suggestion, type SuggestionProps } from '@tiptap/suggestion'
import { gapCursor } from '@tiptap/pm/gapcursor'
import { dropCursor } from '@tiptap/pm/dropcursor'
import { Plugin, Selection, type Command } from 'prosemirror-state'
import type { EditorView } from 'prosemirror-view'
import { wikiSchema } from './wiki-schema'
import { markdownCommands, markdownEditorPlugins } from './wiki-editor-commands'
import { highlightPlugin, type MarkdownEmbed } from './markdown-nodes'

export type InsertAction = MarkdownEmbed['type'] | 'link' | 'image' | 'reference'
type BlockItem = {label: string; keywords: string; run: () => void}

export function execute(view: EditorView, command: Command) {
  if (!view.editable) return
  command(view.state, view.dispatch, view)
  view.focus()
}

export function blockItems(view: EditorView, insert: (action: InsertAction) => void, wiki: boolean) {
  const {textCommands, tableCommands, blockCommands} = markdownCommands(view.state.schema)
  const blocks: BlockItem[] = []
  for (const {label,keywords,command} of [...textCommands, ...tableCommands, ...blockCommands]) {
    if (keywords) blocks.push({label, keywords, run:() => execute(view, command)})
  }
  function add(label: string, keywords: string, action: InsertAction) {
    blocks.push({label, keywords, run:() => insert(action)})
  }
  add(t('documents.inlineMath'),'math inline latex','math_inline')
  add(t('documents.mathBlock'),'math block latex equation','math_block')
  add(t('documents.diagram'),t('documents.diagramSearch'),'mermaid')
  add(t('documents.footnote'),'footnote','footnote')
  add(t('documents.insertLink'),'link','link')
  add(t('documents.imageLink'),'image','image')
  if (wiki) add(t('documents.reference'),'reference wiki','reference')
  return blocks
}

function slashMenu(editor: Editor, container: HTMLElement, items: (view: EditorView) => BlockItem[]) {
  return Suggestion<BlockItem>({
    editor, char:'/', startOfLine:true, container, placement:'bottom-start',
    allow:({state}) => !state.selection.$from.parent.type.spec.code,
    items:({query}) => items(editor.view).filter(({label, keywords}) =>
      (label + ' ' + keywords).toLowerCase().includes(query.toLowerCase())),
    command:({editor, range, props:item}) => {
      if (!editor.isEditable) return
      editor.commands.deleteRange(range)
      item.run()
    },
    render() {
      let unmount: (() => void) | undefined
      let index = 0
      const popup = document.createElement('div')
      popup.className = 'md-slash-menu'
      popup.setAttribute('role','listbox')
      popup.setAttribute('aria-label',t('documents.insertBlock'))
      function select(next: number) {
        popup.children[index]?.setAttribute('aria-selected','false')
        index = next
        popup.children[index]?.setAttribute('aria-selected','true')
      }
      function update(props: SuggestionProps<BlockItem>) {
        popup.replaceChildren()
        popup.hidden = !props.items.length
        for (const [i, item] of props.items.entries()) {
          const option = document.createElement('button')
          option.type = 'button'
          option.textContent = item.label
          option.setAttribute('role','option')
          option.onpointermove = () => select(i)
          option.onmousedown = event => event.preventDefault()
          option.onclick = () => props.command(item)
          popup.append(option)
        }
        select(0)
        popup.scrollTop = 0
      }
      return {
        onStart(props) {update(props); unmount = props.mount(popup)},
        onUpdate:update,
        onExit() {unmount?.()},
        onKeyDown({event, view}) {
          const length = popup.children.length
          if (view.composing || event.isComposing || event.keyCode === 229 || !length) return false
          if (event.key === 'Enter') (popup.children[index] as HTMLElement).click()
          else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            select((index + (event.key === 'ArrowUp' ? -1 : 1) + length) % length)
            popup.children[index].scrollIntoView({block:'nearest'})
          } else return false
          return true
        },
      }
    },
  })
}

export function markdownExtensions(handle: HTMLElement, container: HTMLElement, items: (view: EditorView) => BlockItem[], plugins: Plugin[]) {
  return [
    ...Object.keys(wikiSchema.nodes).map(name => TiptapNode.create({name, topNode:name === 'doc'})),
    ...Object.keys(wikiSchema.marks).map(name => Mark.create({name})),
    Extension.create({
      name:'markdown', priority:1000,
      extendNodeSchema:extension => wikiSchema.nodes[extension.name].spec,
      extendMarkSchema:extension => wikiSchema.marks[extension.name].spec,
      addProseMirrorPlugins() {
        const editor = this.editor
        const drag = DragHandlePlugin({
          editor, element:handle, nestedOptions:normalizeNestedOptions(false), computePositionConfig:{placement:'left-start'},
          onNodeChange:({pos}) => {handle.dataset.pos = String(pos)},
        })
        return [...plugins, slashMenu(editor, container, items), drag.plugin, gapCursor(), dropCursor({color:'var(--accent)', width:2}),
          highlightPlugin(), ...markdownEditorPlugins(editor.schema)]
      },
    }),
  ]
}

export function selectBlock(view: EditorView, pos: number) {
  const {doc,tr} = view.state
  view.dispatch(tr.setSelection(Selection.near(doc.resolve(pos + 1))))
}

export function changeBlock(view: EditorView, pos: number, action: 'up' | 'down' | 'duplicate' | 'delete' | 'add') {
  if (!view.editable || pos < 0 || pos >= view.state.doc.content.size) return
  const {tr, doc, schema} = view.state
  const $pos = doc.resolve(pos)
  const node = $pos.nodeAfter
  if (!node || $pos.depth) return
  const end = pos + node.nodeSize
  let start = pos
  if (action === 'add' || action === 'duplicate') {
    start = end
    tr.insert(end, action === 'add' ? schema.nodes.paragraph.create() : node)
  } else if (action === 'delete') tr.delete(pos, end)
  else {
    const sibling = action === 'up' ? $pos.nodeBefore : doc.resolve(end).nodeAfter
    if (!sibling) return
    start += (action === 'up' ? -1 : 1) * sibling.nodeSize
    tr.delete(pos,end).insert(start,node)
  }
  view.dispatch(tr.setSelection(Selection.near(tr.doc.resolve(Math.min(start + 1, tr.doc.content.size)))).scrollIntoView())
  view.focus()
}

export function alignColumn(align: string): Command {
  return (state, dispatch) => {
    const {$from} = state.selection
    for (let d = $from.depth; d > 0; d--) {
      const table = $from.node(d)
      if (table.type.spec.tableRole !== 'table') continue
      const index = $from.index(d + 1)
      const tr = state.tr
      table.forEach((row, offset) => {
        const cell = row.child(index)
        let pos = $from.start(d) + offset + 1
        for (let i = 0; i < index; i++) pos += row.child(i).nodeSize
        tr.setNodeMarkup(pos, undefined, {...cell.attrs, align})
      })
      dispatch?.(tr)
      return true
    }
    return false
  }
}

export function applyEmbed(view: EditorView, embed: MarkdownEmbed, value: string) {
  if (!view.editable) return false
  const {tr, schema, doc} = view.state
  const {type, node, position} = embed
  const pos = position?.()
  if (node && (pos === undefined || !doc.nodeAt(pos)?.eq(node))) return false
  if (type === 'language') {
    tr.setNodeMarkup(pos!, undefined, {params:value})
  } else if (type === 'footnote') {
    const labels = new Set<string>()
    doc.descendants(n => {if (n.type.name === 'footnote' || n.type.name === 'footnote_ref') labels.add(n.attrs.label)})
    let i = 1
    while (labels.has(String(i))) i++
    const label = String(i)
    tr.replaceSelectionWith(schema.node('footnote_ref', {label}))
    tr.insert(tr.doc.content.size, schema.node('footnote', {label}, schema.node('paragraph', null, schema.text(value))))
  } else {
    const content = type === 'mermaid' ? schema.node('code_block', {params:'mermaid'}, schema.text(value))
      : schema.node(type, {latex:value}, undefined, node?.marks)
    if (node && pos !== undefined) tr.replaceWith(pos,pos + node.nodeSize,content)
    else tr.replaceSelectionWith(content)
  }
  view.dispatch(tr.scrollIntoView())
  view.focus()
  return true
}
