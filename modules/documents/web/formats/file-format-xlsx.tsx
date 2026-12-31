import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useMemo, useState, type CSSProperties } from 'react'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import type { Cell, Worksheet } from 'exceljs'
import { DataGrid, renderTextEditor as GridTextEditor, type Column, type RowsChangeData } from 'react-data-grid'
import { readSpreadsheet, type Spreadsheet, type SpreadsheetChange } from './file-format-spreadsheet'
import { sheetColumnLabel } from './file-format-text'
import type { OfficeContentProps } from './file-format-content'
import 'react-data-grid/lib/styles.css'

type GridRow = {index: number; [column: string]: number | string}

function spreadsheetColor(argb: string | undefined) {
  return typeof argb === 'string' && /^[a-f\d]{8}$/i.test(argb) ? '#' + argb.slice(2) : undefined
}

function cellStyle(cell: Cell | undefined): CSSProperties | undefined {
  if (!cell) return
  const {alignment, fill, font} = cell
  const horizontal = alignment?.horizontal
  const textAlign = horizontal && ['left', 'center', 'right', 'justify'].includes(horizontal) ?
    horizontal as CSSProperties['textAlign'] : undefined
  return {textAlign, color: spreadsheetColor(font?.color?.argb), fontWeight: font?.bold ? 700 : undefined,
    fontStyle: font?.italic ? 'italic' : undefined,
    backgroundColor: fill?.type === 'pattern' && fill.pattern === 'solid' ? spreadsheetColor(fill.fgColor?.argb) : undefined}
}

function SpreadsheetGrid({file, editable, onDraft}: {file: Spreadsheet; editable: boolean; onDraft: OfficeContentProps['onDraft']}) {
  const [index, setIndex] = useState(0)
  const [changes, setChanges] = useState(new Map<string, SpreadsheetChange>())
  const [page, setPage] = useState<{index: number; sheet?: Worksheet}>()
  useEffect(() => {
    let active = true
    void file.load(index).then(sheet => {
      if (active) setPage({index, sheet})
    }).catch(() => {
      if (active) setPage({index})
    })
    return () => {active = false}
  }, [file, index])
  return <div className="file-format-spreadsheet">
    {file.sheets.length > 1 && <select className="file-format-sheet" aria-label={t('documents.sheet')} value={index}
      onChange={event => setIndex(Number(event.currentTarget.value))}>
      {file.sheets.map((item, number) => <option key={item.id} value={number}>{item.name}</option>)}
    </select>}
    {page?.index !== index ? <p role="status">{t('documents.loadingSheet')}</p> : !page.sheet ? <p role="status">{t('documents.sheetPreviewError')}</p> :
      <SheetGrid key={index} sheet={page.sheet} {...{file, editable, onDraft, changes, setChanges}} />}
  </div>
}

function SheetGrid({sheet, file, editable, onDraft, changes, setChanges}: {
  sheet: Worksheet; file: Spreadsheet; editable: boolean; onDraft: OfficeContentProps['onDraft']
  changes: Map<string, SpreadsheetChange>; setChanges: (changes: Map<string, SpreadsheetChange>) => void
}) {
  const mayEdit = editable && !file.readOnly
  const rows = useMemo<GridRow[]>(() => Array.from({length: Math.max(1, sheet.rowCount)}, (_, row) => ({index: row + 1})), [sheet])

  const columns = useMemo<Column<GridRow>[]>(() => [
    {key: 'index', name: '', width: Math.max(52, 22 + String(sheet.rowCount).length * 10), frozen: true, renderCell: ({row}) => row.index, cellClass: 'file-format-spreadsheet-index'},
    ...Array.from({length: Math.max(1, sheet.columnCount)}, (_, offset): Column<GridRow> => {
      const column = offset + 1
      const key = String(column)
      function cellText(row: number) {
        return changes.get(`${sheet.id}:${row}:${column}`)?.text ?? file.text(sheet, row, column)
      }
      return {key, name: sheetColumnLabel(offset), width: 124, resizable: true,
        editable: row => mayEdit && file.editable(sheet, row.index, column),
        renderCell: ({row}) => {
          const cell = sheet.findRow(row.index)?.findCell(column)
          return <span className="file-format-spreadsheet-value" style={cellStyle(cell)}
            title={cell?.formula ? '=' + cell.formula : undefined}>{cellText(row.index)}</span>
        },
        renderEditCell: props => <GridTextEditor {...props} row={{...props.row, [key]: props.row[key] ?? cellText(props.row.index)}} />,
      }
    }),
  ], [changes, file, mayEdit, sheet])

  function changeRows(updated: GridRow[], {indexes, column}: RowsChangeData<GridRow>) {
    const next = new Map(changes)
    const columnIndex = Number(column.key)
    for (const rowIndex of indexes) {
      const row = updated[rowIndex]
      const value = row?.[column.key]
      if (typeof value !== 'string' || !file.editable(sheet, row.index, columnIndex)) continue
      const key = `${sheet.id}:${row.index}:${columnIndex}`
      if (value === file.text(sheet, row.index, columnIndex)) next.delete(key)
      else next.set(key, {sheet: sheet.id, row: row.index, column: columnIndex, text: value})
    }
    setChanges(next)
    onDraft(next.size ? () => file.save(next.values()) : undefined)
  }

  return <DataGrid className="file-format-spreadsheet-grid" aria-label={sheet.name} columns={columns} rows={rows}
    getRowKey={row => row.index} onRowsChange={mayEdit ? changeRows : undefined} />
}

export default function XLSXContent({data, editable, onDraft, onEditableData}: OfficeContentProps) {
  const [loaded, setLoaded] = useState<{data: ArrayBuffer; file?: Spreadsheet; failure?: DisplayError}>()
  useEffect(() => {
    let active = true
    void readSpreadsheet(data).then(file => {
      if (!active) return
      setLoaded({data, file})
      onEditableData?.(file.readOnly ? undefined : data)
    }).catch(error => {
      if (!active) return
      setLoaded({data, failure: error instanceof DisplayError ? error : new DisplayError(() => t('documents.workbookError'))})
      onEditableData?.(undefined)
    })
    return () => {active = false}
  }, [data, onEditableData])
  if (loaded?.data !== data) return <p role="status">{t('documents.loadingWorkbook')}</p>
  if (!loaded.file) return <p role="status">{loaded.failure?.message}</p>
  return <SpreadsheetGrid key={loaded.file.sheets[0].id} file={loaded.file} editable={editable} onDraft={onDraft} />
}
