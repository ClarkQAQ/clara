import { t } from '../../../../web/src/shared/i18n'
import ExcelJS, { type Cell, type CellValue, type Worksheet } from 'exceljs'
import { unzipSync, zipSync } from 'fflate'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { inspectOfficeFile } from './file-format-office-guard'

const spreadsheetMIME = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
const editableTypes = new Set([ExcelJS.ValueType.Null, ExcelJS.ValueType.Number, ExcelJS.ValueType.String,
  ExcelJS.ValueType.SharedString, ExcelJS.ValueType.Boolean])

export type SpreadsheetChange = {sheet: number; row: number; column: number; text: string}

function cellValue(cell: Cell | undefined, text: string): CellValue {
  if (text === '') return null
  const prior = cell?.value
  if (typeof prior === 'boolean' && /^(TRUE|FALSE)$/i.test(text)) return text.toUpperCase() === 'TRUE'
  if ((typeof prior === 'number' || prior == null) && /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:e[+-]?\d+)?$/i.test(text) &&
    Number.isFinite(Number(text))) return Number(text)
  if (/[\x00-\x08\x0b\x0c\x0e-\x1f\ud800-\udfff\ufffe\uffff]/u.test(text)) throw new DisplayError(() => t('documents.invalidCell'))
  if (text.length > 32_767) throw new DisplayError(() => t('documents.cellLength'))
  return text
}

function isEditableCell(sheet: Worksheet, row: number, column: number) {
  const cell = sheet.findRow(row)?.findCell(column)
  return !cell || editableTypes.has(cell.type)
}

function spreadsheetCellText(sheet: Worksheet, row: number, column: number) {
  const cell = sheet.findRow(row)?.findCell(column)
  if (!cell || cell.type === ExcelJS.ValueType.Merge) return ''
  if (cell.type === ExcelJS.ValueType.Formula && cell.result === undefined && cell.formula) return '=' + cell.formula
  return cell.text
}

export async function readSpreadsheet(data: ArrayBuffer) {
  const {readOnly, worksheets: sheets} = inspectOfficeFile(data, 'xlsx')
  if (sheets.length === 0) throw new Error('Excel file has no worksheets to preview')
  // ExcelJS expands merges and validation ranges into per-cell objects. Resolve
  // merged children only for visible cells and leave validations in the original.
  const merged = new Map(sheets.map(sheet => [sheet.id, sheet.merges]))
  function covered(sheet: Worksheet, row: number, column: number) {
    return merged.get(sheet.id)?.some(({first, last}) => first.row <= row && row <= last.row &&
      first.column <= column && column <= last.column && (row !== first.row || column !== first.column))
  }
  async function load(index: number) {
    const {path, id} = sheets[index]
    const workbook = new ExcelJS.Workbook()
    // ExcelJS loads every worksheet in the supplied archive. Keep only the active sheet
    // in the preview copy and use the untouched original for all edits.
    const subset = unzipSync(new Uint8Array(data), {filter: ({name}) =>
      !name.startsWith('xl/worksheets/') || name === path || name === path.replace('/worksheets/', '/worksheets/_rels/') + '.rels'})
    const bytes = zipSync(subset, {level: 0})
    await workbook.xlsx.load(bytes.buffer as ArrayBuffer, {ignoreNodes: ['dataValidations', 'mergeCells']})
    const sheet = workbook.getWorksheet(id)
    if (!sheet) throw new Error('Unable to read worksheet')
    return sheet
  }
  async function save(changes: Iterable<SpreadsheetChange>) {
    if (readOnly) throw new DisplayError(() => t('documents.readOnlyWorkbook'))
    // Load a fresh workbook for each save so retries and canceled edits share the original baseline.
    const target = new ExcelJS.Workbook()
    await target.xlsx.load(data)
    for (const {sheet: id, row, column, text} of changes) {
      const sheet = target.getWorksheet(id)
      if (!sheet || sheet.state !== 'visible' || !Number.isInteger(row) || !Number.isInteger(column) ||
        row < 1 || column < 1 || row > Math.max(1, sheet.rowCount) || column > Math.max(1, sheet.columnCount) ||
        !isEditableCell(sheet, row, column)) throw new DisplayError(() => t('documents.saveCellError'))
      const cell = sheet.getCell(row, column)
      cell.value = cellValue(cell, text)
    }
    target.calcProperties.fullCalcOnLoad = true
    const bytes = await target.xlsx.writeBuffer()
    return new Blob([new Uint8Array(bytes)], {type: spreadsheetMIME})
  }
  return {sheets, readOnly, load, save,
    editable(sheet: Worksheet, row: number, column: number) {
      return !covered(sheet, row, column) && isEditableCell(sheet, row, column)
    },
    text(sheet: Worksheet, row: number, column: number) {
      return covered(sheet, row, column) ? '' : spreadsheetCellText(sheet, row, column)
    },
  }
}

export type Spreadsheet = Awaited<ReturnType<typeof readSpreadsheet>>
