import { expect, test } from 'bun:test'
import { strToU8, unzipSync, zipSync } from 'fflate'
import ExcelJS from 'exceljs'
import { inspectOfficeFile } from './src/file-format-office-guard'
import { isEditableCell, readSpreadsheet, spreadsheetCellText } from './src/file-format-spreadsheet'
import { readDelimitedFile, readTextFile, tableCellKey } from './src/file-format-text'

const utf8 = new TextEncoder()
const contentTypes = '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>'

function archive(entries: Record<string, string | Uint8Array>) {
  return new Blob([zipSync(Object.fromEntries(Object.entries({'[Content_Types].xml': contentTypes, ...entries})
    .map(([name, data]) => [name, typeof data === 'string' ? strToU8(data) : data])))]).arrayBuffer()
}

test('text editing retains the UTF-8 BOM and Windows line endings', async () => {
  const file = readTextFile(utf8.encode('\uFEFF\u6807\u9898\r\n\u6B63\u6587').buffer, true)
  expect(file.text).toBe('\u6807\u9898\n\u6B63\u6587')
  const saved = file.save('\u6807\u9898\n\u65B0\u6B63\u6587')
  expect(saved.type).toBe('text/markdown')
  expect(new TextDecoder('utf-8', {ignoreBOM: true}).decode(await saved.arrayBuffer())).toBe('\uFEFF\u6807\u9898\r\n\u65B0\u6B63\u6587')
  expect(readTextFile(new ArrayBuffer(0), false).save('').size).toBe(0)
  expect(() => readTextFile(new Uint8Array([0xc0, 0xff]).buffer, false)).toThrow()
})

test('CSV edits round-trip BOM, multiline quoted fields, escaped quotes and ragged rows', async () => {
  const source = '\uFEFF\u7F16\u53F7,\u8BF4\u660E,\u540D\u79F0\r\n001,"\u4E00\u884C\r\n\u4E24\u884C",\u8BA1\u5212\r\n002\r\n'
  const file = readDelimitedFile(utf8.encode(source).buffer, ',')
  expect(file.rows).toEqual([['\u7F16\u53F7', '\u8BF4\u660E', '\u540D\u79F0'], ['001', '\u4E00\u884C\r\n\u4E24\u884C', '\u8BA1\u5212'], ['002']])
  const body = await file.save(new Map([[tableCellKey(2, 2), '\u6211\u8BF4"\u4F60\u597D",\u518D\u89C1']])).arrayBuffer()
  expect(new TextDecoder('utf-8', {ignoreBOM: true}).decode(body)).toBe(
    '\uFEFF\u7F16\u53F7,\u8BF4\u660E,\u540D\u79F0\r\n001,"\u4E00\u884C\r\n\u4E24\u884C",\u8BA1\u5212\r\n002,,"\u6211\u8BF4""\u4F60\u597D"",\u518D\u89C1"\r\n',
  )
  expect(readDelimitedFile(body, ',').rows[2]).toEqual(['002', '', '\u6211\u8BF4"\u4F60\u597D",\u518D\u89C1'])
  expect(() => readDelimitedFile(utf8.encode('\u672A\u95ED\u5408,"\u6587\u5B57').buffer, ',')).toThrow('Unterminated quoted table field')
})

test('TSV maintains the tab separator and preserves a field containing tabs', async () => {
  const file = readDelimitedFile(utf8.encode('\u4E00\t\u4E8C\n\u4E09\t\u56DB').buffer, '\t')
  const result = file.save(new Map([[tableCellKey(0, 1), '\u542B\t\u5236\u8868\u7B26']]))
  expect(result.type).toBe('text/tab-separated-values')
  expect(await result.text()).toBe('\u4E00\t"\u542B\t\u5236\u8868\u7B26"\n\u4E09\t\u56DB')
})


async function workbookFixture() {
  const workbook = new ExcelJS.Workbook()
  const sheet = workbook.addWorksheet('\u5E93\u5B58')
  sheet.getCell('A1').value = 5
  sheet.getCell('A1').font = {bold: true, color: {argb: 'FF127335'}}
  sheet.getCell('B1').value = {formula: 'SUM(A1,5)', result: 10}
  sheet.mergeCells('A3:B3')
  sheet.getCell('A3').value = '\u5408\u5E76\u5355\u5143\u683C'
  workbook.addWorksheet('\u7A7A\u8868')
  workbook.addWorksheet('\u9690\u85CF', {state: 'veryHidden'}).getCell('A1').value = '\u4FDD\u7559'
  return workbook.xlsx.writeBuffer()
}

test('ExcelJS preserves formulas, worksheet visibility, blank sheets and cell styling', async () => {
  const input = await workbookFixture()
  const file = await readSpreadsheet(input)
  expect(file.readOnly).toBe(false)
  expect(file.sheets.map(sheet => sheet.name)).toEqual(['\u5E93\u5B58', '\u7A7A\u8868'])
  const [sheet] = file.sheets
  expect(spreadsheetCellText(sheet, 1, 2)).toBe('10')
  expect(isEditableCell(sheet, 1, 2)).toBe(false)
  expect(isEditableCell(sheet, 3, 1)).toBe(true)
  expect(isEditableCell(sheet, 3, 2)).toBe(false)
  await expect(file.save([{sheet: sheet.id, row: 1, column: 2, text: '\u7981\u6B62\u4FEE\u6539'}])).rejects.toThrow('\u65E0\u6CD5\u4FDD\u5B58\u6B64\u5355\u5143\u683C')
  const output = await file.save([{sheet: sheet.id, row: 1, column: 1, text: '42'}])
  const workbook = new ExcelJS.Workbook()
  await workbook.xlsx.load(await output.arrayBuffer())
  expect(workbook.getWorksheet('\u5E93\u5B58')?.getCell('A1')).toMatchObject({value: 42, font: {bold: true, color: {argb: 'FF127335'}}})
  expect(workbook.getWorksheet('\u5E93\u5B58')?.getCell('B1').value).toMatchObject({formula: 'SUM(A1,5)', result: 10})
  expect(workbook.getWorksheet('\u9690\u85CF')?.state).toBe('veryHidden')
  expect(workbook.getWorksheet('\u7A7A\u8868')).toBeDefined()
  expect(spreadsheetCellText(sheet, 1, 1)).toBe('5')
})

test('workbooks with unsupported package parts can be previewed but cannot be overwritten', async () => {
  const initial = unzipSync(new Uint8Array(await workbookFixture()))
  const input = await archive({...initial, 'xl/charts/chart1.xml': '<chart/>'})
  const file = await readSpreadsheet(input)
  expect(file.readOnly).toBe(true)
  expect(spreadsheetCellText(file.sheets[0], 1, 1)).toBe('5')
  await expect(file.save([{sheet: file.sheets[0].id, row: 1, column: 1, text: '42'}])).rejects.toThrow('\u6B64\u5DE5\u4F5C\u7C3F\u53EA\u80FD\u9884\u89C8')
})

test('signed and write-protected documents stay read-only', async () => {
  const word = '<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"/>'
  const settings = '<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:documentProtection w:enforcement="1"/></w:settings>'
  const docx = await archive({'word/document.xml': word, 'word/settings.xml': settings})
  expect(inspectOfficeFile(docx, 'docx').readOnly).toBe(true)
  const pptx = await archive({'ppt/presentation.xml': '<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"/>',
    '_xmlsignatures/sig1.xml': '<Signature/>'})
  expect(inspectOfficeFile(pptx, 'pptx').readOnly).toBe(true)
  const emptyFolders = await archive({'ppt/presentation.xml': '<presentation/>', 'ppt/embeddings/': '', '_xmlsignatures/': ''})
  expect(inspectOfficeFile(emptyFolders, 'pptx').readOnly).toBe(false)
})

test('Office archive limits reject unsafe entries, entity declarations, and excessive spreadsheet ranges', async () => {
  const traversal = await archive({'../word/document.xml': '<root/>'})
  expect(() => inspectOfficeFile(traversal, 'docx')).toThrow('Invalid Office file archive directory')
  const entity = await archive({'word/document.xml': '<!DOCTYPE x [<!ENTITY a "content">]><document/>'})
  expect(() => inspectOfficeFile(entity, 'docx')).toThrow('unsupported XML declaration')
  const limit = await archive({'xl/workbook.xml': '<workbook/>', 'xl/worksheets/sheet1.xml':
    '<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><mergeCells><mergeCell ref="A1:XFD1048576"/></mergeCells></worksheet>'})
  expect(() => inspectOfficeFile(limit, 'xlsx')).toThrow('Excel sheet exceeds preview limits')
})
