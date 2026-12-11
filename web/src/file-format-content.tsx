import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { MarkdownCheckbox } from './checkbox'
import type { OfficeFormat } from './file-format-office-guard'
import { readDelimitedFile, readTextFile, sheetColumnLabel, tableCellKey, type DelimitedFile } from './file-format-text'
import './file-format-content.css'

const MarkdownEditor = lazy(() => import('./file-format-markdown-editor'))
const PDF = lazy(() => import('./file-format-pdf'))
const officeViews = {
  docx: lazy(() => import('./file-format-docx')),
  pptx: lazy(() => import('./file-format-pptx')),
  xlsx: lazy(() => import('./file-format-xlsx')),
}

function isOfficeFormat(kind: FileFormatKind): kind is OfficeFormat {
  return kind === 'docx' || kind === 'pptx' || kind === 'xlsx'
}

export type FileFormatKind = 'text' | 'markdown' | 'csv' | 'tsv' | OfficeFormat | 'pdf'
type Draft = Blob | (() => Promise<Blob>) | undefined
type OnDraft = (draft: Draft) => void

export type OfficeContentProps = {
  data: ArrayBuffer
  name: string
  editable: boolean
  onDraft: OnDraft
  onEditableData?: (data: ArrayBuffer | undefined) => void
}

function readFile(kind: Exclude<FileFormatKind, 'pdf' | OfficeFormat>, data: ArrayBuffer, rawText: boolean) {
  switch (kind) {
    case 'text':
    case 'markdown': return {kind, file: readTextFile(data, kind === 'markdown')}
    case 'csv':
    case 'tsv': {
      if (!rawText) return {kind, file: readDelimitedFile(data, kind === 'csv' ? ',' : '\t')}
      const file = readTextFile(data, false)
      const mime = kind === 'csv' ? 'text/csv' : 'text/tab-separated-values'
      return {kind: 'text' as const, file: {
        text: file.text,
        save(draft: string) {
          const blob = file.save(draft)
          return blob.slice(0, blob.size, mime)
        },
      }}
    }
  }
}

function MarkdownPreview({text}: {text: string}) {
  if (!text) return <p className="subtle" role="status">空文件</p>
  return <article className="file-format-markdown markdown">
    <ReactMarkdown skipHtml remarkPlugins={[remarkGfm]} components={{
      input: MarkdownCheckbox,
      img: ({alt}) => alt ? <span>{alt}</span> : null,
      a: ({href, children}) => href ? <a href={href} target="_blank" rel="noopener noreferrer">{children}</a> : <span>{children}</span>,
    }}>{text}</ReactMarkdown>
  </article>
}

function TextContent({file, markdown, editable, onDraft, toolbar, focusOnMount}: {
  file: ReturnType<typeof readTextFile>; markdown: boolean; editable: boolean; onDraft: OnDraft; toolbar?: HTMLElement | null
  focusOnMount?: boolean
}) {
  const [draft, setDraft] = useState(file.text)
  function change(text: string) {
    setDraft(text)
    onDraft(text === file.text ? undefined : async () => file.save(text))
  }
  function changeRendered(write?: () => string) {
    if (!write) {
      change(draft)
      return
    }
    onDraft(async () => file.save(write()))
  }
  if (editable) return markdown ?
    <Suspense fallback={<p role="status">正在打开编辑器…</p>}>
      <MarkdownEditor source={draft} change={change} changeRendered={changeRendered} toolbar={toolbar} focusOnMount={focusOnMount}
        preview={text => <MarkdownPreview text={text} />} />
    </Suspense> :
    <div className="file-text-editor-surface">
      <textarea className="file-format-text-editor" aria-label="文本内容" value={draft} spellCheck={false}
        autoCapitalize="off" onChange={event => change(event.currentTarget.value)} />
    </div>
  if (markdown) return <MarkdownPreview text={draft} />
  if (!draft) return <p className="subtle" role="status">空文件</p>
  return <pre className="file-format-text">{draft}</pre>
}

type GridCell = {text: string; editable: boolean; formula?: string}
type GridProps = {rows: number; columns: number; editable: boolean; cell: (row: number, column: number) => GridCell;
  change: (row: number, column: number, value: string) => void}
const pageRows = 40
const pageColumns = 16

function PageRange({offset, count, total, columns, onPage}: {
  offset: number; count: number; total: number; columns?: boolean; onPage: (start: number) => void
}) {
  if (total <= count) return null
  const unit = columns ? '列' : '行'
  const first = columns ? sheetColumnLabel(offset) : offset + 1
  const end = Math.min(total, offset + count)
  const last = columns ? sheetColumnLabel(end - 1) : end
  return <div className="file-format-pagination">
    <button type="button" className="icon" aria-label={`上一组${unit}`} disabled={offset === 0}
      onClick={() => onPage(offset - count)}><ChevronLeft aria-hidden="true" /></button>
    <span aria-live="polite">{first}–{last} {unit}</span>
    <button type="button" className="icon" aria-label={`下一组${unit}`} disabled={end >= total}
      onClick={() => onPage(offset + count)}><ChevronRight aria-hidden="true" /></button>
  </div>
}

function DataGrid({rows, columns, editable, cell, change}: GridProps) {
  const [rowOffset, setRowOffset] = useState(0)
  const [columnOffset, setColumnOffset] = useState(0)
  const columnIndexes = Array.from({length: Math.min(columns - columnOffset, pageColumns)}, (_, column) => columnOffset + column)
  const rowIndexes = Array.from({length: Math.min(rows - rowOffset, pageRows)}, (_, row) => rowOffset + row)
  return <>
    <div className="file-format-table-scroll" role="region" aria-label="单元格" tabIndex={0}>
      <table className="file-format-grid">
        <thead><tr><td />{columnIndexes.map(column => <th key={column} scope="col">{sheetColumnLabel(column)}</th>)}</tr></thead>
        <tbody>{rowIndexes.map(row => <tr key={row}>
          <th scope="row">{row + 1}</th>
          {columnIndexes.map(column => {
            const current = cell(row, column)
            return <td key={column} title={current.formula ? '=' + current.formula : undefined}>
              {editable && current.editable ? <textarea rows={1} aria-label={`${sheetColumnLabel(column)}${row + 1}`}
                value={current.text} onChange={event => change(row, column, event.currentTarget.value)} spellCheck={false} /> : current.text}
            </td>
          })}
        </tr>)}</tbody>
      </table>
    </div>
    {(rows > pageRows || columns > pageColumns) && <div className="file-format-grid-pages">
      <PageRange offset={rowOffset} count={pageRows} total={rows} onPage={setRowOffset} />
      <PageRange offset={columnOffset} count={pageColumns} total={columns} onPage={setColumnOffset} columns />
    </div>}
  </>
}

function DelimitedContent({file, editable, onDraft}: {file: DelimitedFile; editable: boolean; onDraft: OnDraft}) {
  const [changes, setChanges] = useState(new Map<string, string>())
  return <DataGrid rows={file.rows.length} columns={file.columns} editable={editable} cell={(row, column) => ({
    text: changes.get(tableCellKey(row, column)) ?? file.rows[row]?.[column] ?? '', editable: true,
  })} change={(row, column, value) => {
    const next = new Map(changes)
    const key = tableCellKey(row, column)
    if (value === (file.rows[row]?.[column] ?? '')) next.delete(key)
    else next.set(key, value)
    setChanges(next)
    onDraft(next.size ? async () => file.save(next) : undefined)
  }} />
}

export function FileFormatContent(props: OfficeContentProps & {
  kind: FileFormatKind
  rawText?: boolean
  toolbar?: HTMLElement | null
  focusOnMount?: boolean
}) {
  const {kind, data, name, editable, onDraft, onEditableData, rawText = false, toolbar, focusOnMount} = props
  const delimited = kind === 'csv' || kind === 'tsv'
  const value = useMemo(() => {
    if (kind === 'pdf' || isOfficeFormat(kind)) return undefined
    try {
      return readFile(kind, data, rawText)
    } catch {
      return undefined
    }
  }, [kind, data, rawText])

  useEffect(() => {
    if (kind === 'pdf' || isOfficeFormat(kind)) return
    onEditableData?.(value ? data : undefined)
  }, [kind, data, value, onEditableData])

  if (isOfficeFormat(kind)) {
    const OfficeView = officeViews[kind]
    return <Suspense fallback={<p role="status">正在加载 Office 预览…</p>}><OfficeView {...props} /></Suspense>
  }
  if (kind === 'pdf') return <Suspense fallback={<p className="subtle" role="status">正在加载 PDF…</p>}>
    <PDF data={data} name={name} />
  </Suspense>
  if (!value) return <p className="subtle" role="status">
    {delimited ? rawText ? '无法读取文本原文' : '无法按表格打开' : '无法预览此文件'}
  </p>
  switch (value.kind) {
    case 'text':
    case 'markdown': return <TextContent key={value.kind} file={value.file} markdown={value.kind === 'markdown'}
      editable={editable} onDraft={onDraft} toolbar={toolbar} focusOnMount={focusOnMount} />
    case 'csv':
    case 'tsv': return <DelimitedContent key={value.kind} file={value.file} editable={editable} onDraft={onDraft} />
  }
}

export default FileFormatContent
