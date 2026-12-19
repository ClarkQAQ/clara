import { Bold, Code as CodeIcon, Heading1, Heading2, Heading3, Italic, List, ListChecks, ListOrdered, Minus, Plus, Quote, Redo2, Table2, Type, Undo2, type LucideIcon } from 'lucide-react'
import { baseKeymap, setBlockType, toggleMark, wrapIn } from 'prosemirror-commands'
import { history, redo, undo } from 'prosemirror-history'
import { inputRules, textblockTypeInputRule, wrappingInputRule } from 'prosemirror-inputrules'
import { keymap } from 'prosemirror-keymap'
import type { Node, Schema } from 'prosemirror-model'
import { liftListItem, sinkListItem, splitListItem, wrapInList } from 'prosemirror-schema-list'
import type { Command } from 'prosemirror-state'
import { goToNextCell, addColumnAfter, addRowAfter, deleteColumn, deleteRow, deleteTable, tableEditing } from 'prosemirror-tables'
import type { EditorView, NodeView } from 'prosemirror-view'
import { checkboxClassName } from '../../../shared/ui/checkbox'
import { serializeWikiMarkdown } from './wiki-document'
import { formatWikiSource, insertWikiSourceBlock, type SourceEdit, type SourceFormatCommand, type SourceRange } from './wiki-source-format'
import type { findWikiSourceTable, SourceTableCommand } from './wiki-source-table'

export const markdownEditorModes = [['render','渲染'],['source','原文']] as const

type SourceTable = ReturnType<typeof findWikiSourceTable>
type SourceEditCommand = (range: SourceRange, table: SourceTable) => SourceEdit | undefined
export type EditorCommand = {label: string; keywords?: string; icon: LucideIcon; command: Command; source: SourceEditCommand | 'undo' | 'redo'}

export function markdownEditorPlugins({nodes, marks}: Schema) {
  return [history(),
    inputRules({rules:[
      textblockTypeInputRule(/^(#{1,6})\s$/,nodes.heading,match => ({level:match[1].length})),
      textblockTypeInputRule(/^```([a-z0-9_+-]*)\s$/,nodes.code_block,match => ({params:match[1]})),
      wrappingInputRule(/^>\s$/,nodes.blockquote), wrappingInputRule(/^\s*[-*+]\s$/,nodes.bullet_list),
      wrappingInputRule(/^(\d+)\.\s$/,nodes.ordered_list,match => ({order:Number(match[1])})),
    ]}),
    keymap({
      'Mod-b':toggleMark(marks.strong), 'Mod-i':toggleMark(marks.em), 'Mod-z':undo, 'Mod-Shift-z':redo, 'Mod-y':redo,
      'Mod-Shift-s':toggleMark(marks.strike), 'Mod-e':toggleMark(marks.code),
      'Shift-Enter': (state, dispatch) => {
        if (state.selection.$from.parent.type.spec.code) return false
        dispatch?.(state.tr.replaceSelectionWith(nodes.hard_break.create()).scrollIntoView())
        return true
      },
      'Enter':(state, dispatch) => {
        const {$from} = state.selection
        const item = $from.depth > 1 && $from.node(-1)
        const attrs = item && item.type === nodes.list_item && item.attrs.checked !== null ? {checked:false} : undefined
        return splitListItem(nodes.list_item, attrs)(state,dispatch)
      },
      'Tab': (state, dispatch) => goToNextCell(1)(state, dispatch) || sinkListItem(nodes.list_item)(state, dispatch),
      'Shift-Tab': (state, dispatch) => goToNextCell(-1)(state, dispatch) || liftListItem(nodes.list_item)(state, dispatch),
    }),
    keymap(baseKeymap), tableEditing(),
  ]
}

export function readSourceRange(field: HTMLTextAreaElement): SourceRange {
  return {value:field.value, from:field.selectionStart, to:field.selectionEnd}
}

export function applySourceEdit(field: HTMLTextAreaElement, {from,to,text,selectFrom = from + text.length,selectTo = selectFrom}: SourceEdit, onChange: (value: string) => void) {
  field.focus({preventScroll:true})
  if (field.value.slice(from,to) !== text) {
    field.setSelectionRange(from,to)
    // Use the browser's edit command so toolbar edits enter the same undo history as typing.
    if (document.activeElement !== field || !document.execCommand(text ? 'insertText' : 'delete',false,text)) {
      field.setRangeText(text,from,to)
      onChange(field.value)
    }
  }
  field.setSelectionRange(selectFrom,selectTo)
}

function table({nodes}: Schema) {
  const rows = Array.from({length:2}, (_, row) => nodes.table_row.create(null,
    Array.from({length:3}, () => (row ? nodes.table_cell : nodes.table_header).createAndFill()!)))
  return nodes.table.create(null, rows)
}

function insertBlock(content: () => Node): Command {
  return (state, dispatch) => {
    dispatch?.(state.tr.replaceSelectionWith(content()).scrollIntoView())
    return true
  }
}

const task: Command = (state, dispatch) => {
  const {nodes} = state.schema
  const {$from} = state.selection
  for (let depth = $from.depth; depth > 0; depth--) {
    const item = $from.node(depth)
    if (item.type === nodes.list_item) {
      dispatch?.(state.tr.setNodeMarkup($from.before(depth), undefined, {...item.attrs,checked:item.attrs.checked === null ? false : !item.attrs.checked}))
      return true
    }
  }
  return wrapInList(nodes.bullet_list)(state, dispatch && (transaction => {
    const {$from} = transaction.selection
    for (let depth = $from.depth; depth > 0; depth--) {
      const item = $from.node(depth)
      if (item.type === nodes.list_item) {
        transaction.setNodeMarkup($from.before(depth),undefined,{...item.attrs,checked:false})
        break
      }
    }
    dispatch(transaction)
  }))
}

function sourceFormat(command: SourceFormatCommand): SourceEditCommand {
  return range => formatWikiSource(range,command)
}

function sourceTableEdit(command: SourceTableCommand): SourceEditCommand {
  return (_range, current) => current?.edit(command)
}

export function markdownCommands(schema: Schema) {
  const {nodes, marks} = schema
  const textCommands: EditorCommand[] = [
    {label:'粗体',icon:Bold,command:toggleMark(marks.strong),source:sourceFormat('bold')},
    {label:'斜体',icon:Italic,command:toggleMark(marks.em),source:sourceFormat('italic')},
    {label:'一级标题',keywords:'h1 heading1',icon:Heading1,command:setBlockType(nodes.heading,{level:1}),source:sourceFormat('heading1')},
    {label:'二级标题',keywords:'h2 heading2',icon:Heading2,command:setBlockType(nodes.heading,{level:2}),source:sourceFormat('heading')},
    {label:'三级标题',keywords:'h3 heading3',icon:Heading3,command:setBlockType(nodes.heading,{level:3}),source:sourceFormat('heading3')},
    {label:'普通段落',keywords:'text paragraph',icon:Type,command:setBlockType(nodes.paragraph),source:sourceFormat('paragraph')},
    {label:'无序列表',keywords:'bullet list',icon:List,command:wrapInList(nodes.bullet_list),source:sourceFormat('bullet')},
    {label:'有序列表',keywords:'ordered list number',icon:ListOrdered,command:wrapInList(nodes.ordered_list),source:sourceFormat('ordered')},
    {label:'任务清单',keywords:'task checklist todo',icon:ListChecks,command:task,source:sourceFormat('task')},
    {label:'引用',keywords:'quote',icon:Quote,command:wrapIn(nodes.blockquote),source:sourceFormat('quote')},
    {label:'代码块',keywords:'code',icon:CodeIcon,command:setBlockType(nodes.code_block),source:sourceFormat('code')},
  ]
  const tableCommands: EditorCommand[] = [
    {label:'插入表格',keywords:'table',icon:Table2,command:insertBlock(() => table(schema)),
      source:range => insertWikiSourceBlock(range,serializeWikiMarkdown(schema.node('doc',null,table(schema))))},
    {label:'添加表格行',icon:Plus,command:addRowAfter,source:sourceTableEdit('add-row')},
    {label:'添加表格列',icon:Plus,command:addColumnAfter,source:sourceTableEdit('add-column')},
    {label:'删除表格行',icon:Minus,command:deleteRow,source:sourceTableEdit('delete-row')},
    {label:'删除表格列',icon:Minus,command:deleteColumn,source:sourceTableEdit('delete-column')},
    {label:'删除表格',icon:Minus,command:deleteTable,source:sourceTableEdit('delete-table')},
  ]
  const blockCommands: EditorCommand[] = [
    {label:'分隔线',keywords:'divider hr',icon:Minus,command:insertBlock(() => nodes.horizontal_rule.create()),source:sourceFormat('divider')},
    {label:'撤销',icon:Undo2,command:undo,source:'undo'},
    {label:'重做',icon:Redo2,command:redo,source:'redo'},
  ]
  return {textCommands, tableCommands, blockCommands}
}

export function taskNodeView(initial: Node, view: EditorView, getPos: () => number | undefined): NodeView {
  const dom = document.createElement('li')
  const contentDOM = document.createElement('div')
  const checkbox = document.createElement('input')
  checkbox.type = 'checkbox'
  checkbox.className = checkboxClassName
  checkbox.setAttribute('aria-label','完成任务')
  checkbox.contentEditable = 'false'
  checkbox.addEventListener('change', () => {
    const position = getPos()
    const item = position === undefined ? null : view.state.doc.nodeAt(position)
    if (item && view.editable) view.dispatch(view.state.tr.setNodeMarkup(position!, undefined, {...item.attrs,checked:checkbox.checked}))
  })
  dom.append(contentDOM)
  function update(node: Node) {
    const checked = node.attrs.checked as boolean | null
    if (checked === null) {
      checkbox.remove()
      delete dom.dataset.task
    } else {
      dom.dataset.task = String(checked)
      dom.prepend(checkbox)
      checkbox.checked = checked
      checkbox.disabled = !view.editable
    }
    return true
  }
  update(initial)
  return {dom,contentDOM,update,stopEvent:event => event.target === checkbox,ignoreMutation:mutation => mutation.target === checkbox}
}

export function markdownLink(href: string, title: string, image: boolean) {
  const label = title.replace(/[-\\[\]*_~<>`]/g, '\\$&').replace(/[\r\n]+/g, ' ')
  const destination = href.replaceAll('<','%3C').replaceAll('>','%3E')
  return (image ? '!' : '') + '[' + label + '](<' + destination + '>)'
}

export function insertLink(view: EditorView, href: string, title: string) {
  const {state} = view
  const mark = state.schema.marks.link.create({href})
  if (state.selection.empty) view.dispatch(state.tr.replaceSelectionWith(state.schema.text(title || href,[mark]), false).scrollIntoView())
  else view.dispatch(state.tr.addMark(state.selection.from,state.selection.to,mark).scrollIntoView())
  view.focus()
}
