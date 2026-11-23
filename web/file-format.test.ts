import { expect, test } from 'bun:test'
import { strFromU8, strToU8, unzipSync, zipSync } from 'fflate'
import { readSheetCell, readSpreadsheet, readWordFile } from './src/file-format-office'
import { readDelimitedFile, readTextFile, tableCellKey } from './src/file-format-text'

const utf8 = new TextEncoder()
const wordNS = 'http://schemas.openxmlformats.org/wordprocessingml/2006/main'
const sheetNS = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main'
const officeRelationships = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
const zipRelationships = 'http://schemas.openxmlformats.org/package/2006/relationships'

function archive(entries: Record<string, string>) {
  return new Blob([zipSync(Object.fromEntries(Object.entries(entries).map(([name, data]) => [name, strToU8(data)])))]).arrayBuffer()
}

async function unzipText(blob: Blob, path: string) {
  return strFromU8(unzipSync(new Uint8Array(await blob.arrayBuffer()))[path])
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

test('Word edits keep unchanged Unicode text in its original styled run and preserve other parts', async () => {
  const name = 'word/document.xml'
  const input = await archive({[name]: `<w:document xmlns:w="${wordNS}"><w:body><w:p>
    <w:r><w:rPr><w:b/></w:rPr><w:t>甲😀乙</w:t></w:r><w:r><w:t>丙丁</w:t></w:r></w:p>
    <w:p><w:r><w:br/><w:t>另一个段落</w:t></w:r></w:p><w:p/>
  </w:body></w:document>`, 'word/styles.xml': '<styles unchanged="1"/>', 'word/media/fixture.bin': '保留'})
  const file = readWordFile(input)
  expect(file.blocks[0]).toMatchObject({editable: true, runs: [{text: '甲😀乙', bold: true}, {text: '丙丁', bold: false}]})
  expect(file.blocks[1]).toMatchObject({editable: false})
  expect(() => file.save(new Map([[1, '覆盖']]))).toThrow('无法保存此 Word 段落')
  const changed = file.save(new Map([[0, '新甲😀乙丙丁'], [2, ' 空白段落 ']]))
  const saved = await unzipText(changed, name)
  expect(saved).toContain('<w:rPr><w:b/></w:rPr><w:t>新甲😀乙</w:t>')
  expect(saved).toContain('<w:t>丙丁</w:t>')
  expect(saved).toContain('<w:t xml:space="preserve"> 空白段落 </w:t>')
  expect(await unzipText(changed, 'word/styles.xml')).toBe('<styles unchanged="1"/>')
  expect(await unzipText(changed, 'word/media/fixture.bin')).toBe('保留')
  expect(await unzipText(file.save(new Map([[0, '甲😀乙丙戊']])), name)).toContain('<w:t>甲😀乙</w:t>')
})

test('Excel value edits preserve formulas, hidden sheets, rich strings and untouched workbook parts', async () => {
  const hidden = `<worksheet xmlns="${sheetNS}"><sheetData><row r="1"><c r="A1"><v>99</v></c></row></sheetData></worksheet>`
  const strings = `<sst xmlns="${sheetNS}"><si><t>普通</t></si><si><r><t>富</t></r><r><t>文本</t></r></si></sst>`
  const input = await archive({
    'xl/workbook.xml': `<workbook xmlns="${sheetNS}" xmlns:r="${officeRelationships}"><sheets>
      <sheet name="第一页" sheetId="1" r:id="r1"/><sheet name="隐藏" sheetId="2" state="hidden" r:id="r2"/>
      </sheets><calcPr calcId="10" fullCalcOnLoad="0"/></workbook>`,
    'xl/_rels/workbook.xml.rels': `<Relationships xmlns="${zipRelationships}">
      <Relationship Id="r1" Type="${officeRelationships}/worksheet" Target="worksheets/sheet1.xml"/>
      <Relationship Id="r2" Type="${officeRelationships}/worksheet" Target="/xl/worksheets/sheet2.xml"/>
      <Relationship Id="r3" Type="${officeRelationships}/sharedStrings" Target="sharedStrings.xml"/>
      </Relationships>`,
    'xl/sharedStrings.xml': strings,
    'xl/worksheets/sheet1.xml': `<worksheet xmlns="${sheetNS}"><sheetData>
      <row r="1"><c r="A1" s="4" t="s"><v>0</v></c><c r="B1"><f>SUM(C1)</f><v>5</v></c>
      <c r="C1"><v>5</v></c><c r="D1" t="s"><v>1</v></c><c r="E1"><f t="array" ref="E1:E3">A1:A3</f><v>1</v></c></row>
      <row r="2"><c r="A2" t="inlineStr"><is><t>合并</t></is></c><c r="E2"><v>2</v></c></row>
      </sheetData><mergeCells><mergeCell ref="A2:B2"/></mergeCells></worksheet>`,
    'xl/worksheets/sheet2.xml': hidden,
  })
  const file = readSpreadsheet(input)
  expect(file.sheets.map(sheet => sheet.name)).toEqual(['第一页'])
  expect(readSheetCell(file.sheets[0], 0, 1)).toEqual({text: '5', formula: 'SUM(C1)', editable: false})
  expect(readSheetCell(file.sheets[0], 0, 3)).toMatchObject({text: '富文本', editable: false})
  expect(readSheetCell(file.sheets[0], 1, 0).editable).toBe(true)
  expect(readSheetCell(file.sheets[0], 1, 1).editable).toBe(false)
  expect(readSheetCell(file.sheets[0], 1, 4).editable).toBe(false)
  expect(readSheetCell(file.sheets[0], 2, 4).editable).toBe(false)
  expect(() => file.save(new Map([[0, new Map([['2:4', '99']])]]))).toThrow('无法保存此单元格')

  const updated = file.save(new Map([[0, new Map([['0:0', ' 新值 '], ['0:2', '42'], ['2:0', '编号001']])]]))
  const sheet = await unzipText(updated, 'xl/worksheets/sheet1.xml')
  expect(sheet).toContain('<c r="A1" s="4" t="inlineStr"><is><t xml:space="preserve"> 新值 </t></is></c>')
  expect(sheet).toContain('<c r="C1"><v>42</v></c>')
  expect(sheet).toContain('<f>SUM(C1)</f><v>5</v>')
  expect(sheet).toContain('<f t="array" ref="E1:E3">A1:A3</f>')
  expect(await unzipText(updated, 'xl/workbook.xml')).toContain('fullCalcOnLoad="1"')
  expect(await unzipText(updated, 'xl/worksheets/sheet2.xml')).toBe(hidden)
  expect(await unzipText(updated, 'xl/sharedStrings.xml')).toBe(strings)
  const saved = readSpreadsheet(await updated.arrayBuffer()).sheets[0]
  expect(readSheetCell(saved, 2, 0).text).toBe('编号001')
})

test('Office parsing refuses unsafe archives and XML declarations', async () => {
  const traversal = await archive({'../word/document.xml': '<root/>'})
  expect(() => readWordFile(traversal)).toThrow('Office 文件目录无效')
  const entity = await archive({'word/document.xml': '<!DOCTYPE x [<!ENTITY a "content">]><document/>'})
  expect(() => readWordFile(entity)).toThrow('不受支持的 XML 声明')
})

test('Word documents with editing protection or digital signatures stay readable and cannot be saved', async () => {
  const document = `<w:document xmlns:w="${wordNS}"><w:body><w:p><w:r><w:t>只读内容</w:t></w:r></w:p></w:body></w:document>`
  const restrictions: Record<string, string>[] = [
    {'word/settings.xml': `<w:settings xmlns:w="${wordNS}"><w:documentProtection w:enforcement="1" w:edit="readOnly"/></w:settings>`},
    {'_xmlsignatures/sig1.xml': '<Signature/>'},
  ]
  for (const entries of restrictions) {
    const file = readWordFile(await archive({'word/document.xml': document, ...entries}))
    expect(file.blocks[0]).toMatchObject({editable: false, runs: [{text: '只读内容'}]})
    expect(() => file.save(new Map([[0, '修改']]))).toThrow('无法保存此 Word 段落')
  }
})
