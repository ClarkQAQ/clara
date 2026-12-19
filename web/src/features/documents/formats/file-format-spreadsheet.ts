import ExcelJS, { type Cell, type CellValue, type Worksheet } from 'exceljs'
import { DisplayError } from '../../../shared/errors/errors'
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
  if (/[\x00-\x08\x0b\x0c\x0e-\x1f\ud800-\udfff\ufffe\uffff]/u.test(text)) throw new DisplayError('单元格包含无效字符')
  if (text.length > 32_767) throw new DisplayError('单元格文字超出 Excel 限制')
  return text
}

export function isEditableCell(sheet: Worksheet, row: number, column: number) {
  const cell = sheet.findRow(row)?.findCell(column)
  return !cell || editableTypes.has(cell.type)
}

export function spreadsheetCellText(sheet: Worksheet, row: number, column: number) {
  const cell = sheet.findRow(row)?.findCell(column)
  if (!cell || cell.type === ExcelJS.ValueType.Merge) return ''
  if (cell.type === ExcelJS.ValueType.Formula && cell.result === undefined && cell.formula) return '=' + cell.formula
  return cell.text
}

export async function readSpreadsheet(data: ArrayBuffer) {
  const inspected = inspectOfficeFile(data, 'xlsx')
  const workbook = new ExcelJS.Workbook()
  await workbook.xlsx.load(data)
  const sheets = workbook.worksheets.filter(sheet => sheet.state === 'visible')
  if (sheets.length === 0) throw new Error('Excel file has no worksheets to preview')
  const readOnly = inspected.readOnly || workbook.worksheets.some(({model}) => 'sheetProtection' in model && !!model.sheetProtection)
  return {sheets, readOnly, async save(changes: Iterable<SpreadsheetChange>) {
    if (readOnly) throw new DisplayError('此工作簿只能预览')
    // Load a fresh workbook for each save so retries and canceled edits share the original baseline.
    const target = new ExcelJS.Workbook()
    await target.xlsx.load(data)
    for (const {sheet: id, row, column, text} of changes) {
      const sheet = target.getWorksheet(id)
      if (!sheet || sheet.state !== 'visible' || !Number.isInteger(row) || !Number.isInteger(column) ||
        row < 1 || column < 1 || row > Math.max(1, sheet.rowCount) || column > Math.max(1, sheet.columnCount) ||
        !isEditableCell(sheet, row, column)) throw new DisplayError('无法保存此单元格')
      const cell = sheet.getCell(row, column)
      cell.value = cellValue(cell, text)
    }
    target.calcProperties.fullCalcOnLoad = true
    const bytes = await target.xlsx.writeBuffer()
    return new Blob([new Uint8Array(bytes)], {type: spreadsheetMIME})
  }}
}

export type Spreadsheet = Awaited<ReturnType<typeof readSpreadsheet>>
