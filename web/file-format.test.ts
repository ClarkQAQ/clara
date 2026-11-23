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
  const file = readTextFile(utf8.encode('\uFEFF标题\r\n正文').buffer, true)
  expect(file.text).toBe('标题\n正文')
  const saved = file.save('标题\n新正文')
  expect(saved.type).toBe('text/markdown')
  expect(new TextDecoder('utf-8', {ignoreBOM: true}).decode(await saved.arrayBuffer())).toBe('\uFEFF标题\r\n新正文')
  expect(readTextFile(new ArrayBuffer(0), false).save('').size).toBe(0)
  expect(() => readTextFile(new Uint8Array([0xc0, 0xff]).buffer, false)).toThrow()
})

test('CSV edits round-trip BOM, multiline quoted fields, escaped quotes and ragged rows', async () => {
  const source = '\uFEFF编号,说明,名称\r\n001,"一行\r\n两行",计划\r\n002\r\n'
  const file = readDelimitedFile(utf8.encode(source).buffer, ',')
  expect(file.rows).toEqual([['编号', '说明', '名称'], ['001', '一行\r\n两行', '计划'], ['002']])
  const body = await file.save(new Map([[tableCellKey(2, 2), '我说"你好",再见']])).arrayBuffer()
  expect(new TextDecoder('utf-8', {ignoreBOM: true}).decode(body)).toBe(
    '\uFEFF编号,说明,名称\r\n001,"一行\r\n两行",计划\r\n002,,"我说""你好"",再见"\r\n',
  )
  expect(readDelimitedFile(body, ',').rows[2]).toEqual(['002', '', '我说"你好",再见'])
  expect(() => readDelimitedFile(utf8.encode('未闭合,"文字').buffer, ',')).toThrow('引号未闭合')
})

test('TSV maintains the tab separator and preserves a field containing tabs', async () => {
  const file = readDelimitedFile(utf8.encode('一\t二\n三\t四').buffer, '\t')
  const result = file.save(new Map([[tableCellKey(0, 1), '含\t制表符']]))
  expect(result.type).toBe('text/tab-separated-values')
  expect(await result.text()).toBe('一\t"含\t制表符"\n三\t四')
})


async function workbookFixture() {
  const workbook = new ExcelJS.Workbook()
  const sheet = workbook.addWorksheet('库存')
  sheet.getCell('A1').value = 5
  sheet.getCell('A1').font = {bold: true, color: {argb: 'FF127335'}}
  sheet.getCell('B1').value = {formula: 'SUM(A1,5)', result: 10}
  sheet.mergeCells('A3:B3')
  sheet.getCell('A3').value = '合并单元格'
  workbook.addWorksheet('空表')
  workbook.addWorksheet('隐藏', {state: 'veryHidden'}).getCell('A1').value = '保留'
  return workbook.xlsx.writeBuffer()
}

test('ExcelJS preserves formulas, worksheet visibility, blank sheets and cell styling', async () => {
  const input = await workbookFixture()
  const file = await readSpreadsheet(input)
  expect(file.readOnly).toBe(false)
  expect(file.sheets.map(sheet => sheet.name)).toEqual(['库存', '空表'])
  const [sheet] = file.sheets
  expect(spreadsheetCellText(sheet, 1, 2)).toBe('10')
  expect(isEditableCell(sheet, 1, 2)).toBe(false)
  expect(isEditableCell(sheet, 3, 1)).toBe(true)
  expect(isEditableCell(sheet, 3, 2)).toBe(false)
  await expect(file.save([{sheet: sheet.id, row: 1, column: 2, text: '禁止修改'}])).rejects.toThrow('无法保存此单元格')
  const output = await file.save([{sheet: sheet.id, row: 1, column: 1, text: '42'}])
  const workbook = new ExcelJS.Workbook()
  await workbook.xlsx.load(await output.arrayBuffer())
  expect(workbook.getWorksheet('库存')?.getCell('A1')).toMatchObject({value: 42, font: {bold: true, color: {argb: 'FF127335'}}})
  expect(workbook.getWorksheet('库存')?.getCell('B1').value).toMatchObject({formula: 'SUM(A1,5)', result: 10})
  expect(workbook.getWorksheet('隐藏')?.state).toBe('veryHidden')
  expect(workbook.getWorksheet('空表')).toBeDefined()
  expect(spreadsheetCellText(sheet, 1, 1)).toBe('5')
})

test('workbooks with unsupported package parts can be previewed but cannot be overwritten', async () => {
  const initial = unzipSync(new Uint8Array(await workbookFixture()))
  const input = await archive({...initial, 'xl/charts/chart1.xml': '<chart/>'})
  const file = await readSpreadsheet(input)
  expect(file.readOnly).toBe(true)
  expect(spreadsheetCellText(file.sheets[0], 1, 1)).toBe('5')
  await expect(file.save([{sheet: file.sheets[0].id, row: 1, column: 1, text: '42'}])).rejects.toThrow('此工作簿只能预览')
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
  expect(() => inspectOfficeFile(traversal, 'docx')).toThrow('Office 文件目录无效')
  const entity = await archive({'word/document.xml': '<!DOCTYPE x [<!ENTITY a "content">]><document/>'})
  expect(() => inspectOfficeFile(entity, 'docx')).toThrow('不受支持的 XML 声明')
  const limit = await archive({'xl/workbook.xml': '<workbook/>', 'xl/worksheets/sheet1.xml':
    '<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><mergeCells><mergeCell ref="A1:XFD1048576"/></mergeCells></worksheet>'})
  expect(() => inspectOfficeFile(limit, 'xlsx')).toThrow('Excel 表格超出预览范围')
})
