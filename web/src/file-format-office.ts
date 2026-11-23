import { DOMParser, XMLSerializer, type Document, type Element } from '@xmldom/xmldom'
import { diffChars } from 'diff'
import { unzipSync, zipSync, type Unzipped } from 'fflate'

const encoder = new TextEncoder()
const decoder = new TextDecoder('utf-8', {fatal: true})
const serializer = new XMLSerializer()
const maxZipBytes = 64 * 1024 * 1024
const maxXMLBytes = 12 * 1024 * 1024
const maxZipEntries = 4_096
const maxOfficeCells = 200_000
const xmlNamespace = 'http://www.w3.org/XML/1998/namespace'

type Package = {entries: Unzipped; locked: boolean}

function openPackage(data: ArrayBuffer): Package {
  const names = new Set<string>()
  let total = 0
  const entries = unzipSync(new Uint8Array(data), {filter: entry => {
    const {name, size, originalSize} = entry
    total += Math.max(size, originalSize)
    if (total > maxZipBytes || names.size >= maxZipEntries) throw new Error('Office 文件超出预览范围')
    if (name.startsWith('/') || name.includes('\\') || names.has(name) ||
      name.split('/').some(segment => ['.', '..', '__proto__', 'prototype', 'constructor'].includes(segment))) {
      throw new Error('Office 文件目录无效')
    }
    names.add(name)
    return true
  }})
  return {entries, locked: [...names].some(name => name.startsWith('_xmlsignatures/'))}
}

function openXML(pkg: Package, name: string) {
  const bytes = pkg.entries[name]
  if (!bytes?.length) throw new Error('Office 文件缺少必要内容')
  if (bytes.length > maxXMLBytes) throw new Error('Office 文件超出预览范围')
  const content = decoder.decode(bytes)
  if (/<!\s*(?:DOCTYPE|ENTITY)\b/i.test(content)) throw new Error('Office 文件包含不受支持的 XML 声明')
  return new DOMParser({onError: level => {
    if (level !== 'warning') throw new Error('Office 文件内容无效')
  }}).parseFromString(content, 'application/xml')
}

function savePackage(pkg: Package, updates: ReadonlyMap<string, Document>, mime: string) {
  const entries = {...pkg.entries}
  for (const [name, doc] of updates) entries[name] = encoder.encode(serializer.serializeToString(doc))
  return new Blob([zipSync(entries, {level: 1})], {type: mime})
}

function elements(parent: Element, name?: string): Element[] {
  return Array.from(parent.children).filter(element => element.namespaceURI === parent.namespaceURI &&
    (name === undefined || element.localName === name))
}

function child(parent: Element, name: string) {
  return elements(parent, name)[0]
}

function root(doc: Document, name: string) {
  const element = doc.documentElement
  if (!element || element.localName !== name) throw new Error('Office 文件内容无效')
  return element
}

function wordAttribute(element: Element | undefined, name: string) {
  return element ? element.getAttributeNS(element.namespaceURI, name) ?? element.getAttribute(name) : undefined
}

function appendXML(doc: Document, parent: Element, name: string, next?: Element) {
  const element = doc.createElementNS(parent.namespaceURI, parent.prefix ? `${parent.prefix}:${name}` : name)
  parent.insertBefore(element, next ?? null)
  return element
}

function preserveSpace(element: Element, text: string) {
  if (/^\s|\s$/.test(text)) element.setAttributeNS(xmlNamespace, 'xml:space', 'preserve')
  else element.removeAttributeNS(xmlNamespace, 'space')
  element.textContent = text
}

function safeXMLText(text: string) {
  if (/[\x00-\x08\x0b\x0c\x0e-\x1f\ud800-\udfff\ufffe\uffff]/u.test(text)) throw new Error('输入包含无效字符')
  return text
}

export type WordRun = {text: string; bold: boolean; italic: boolean}
export type WordBlock =
  | {kind: 'paragraph'; index: number; level?: number; runs: WordRun[]; editable: boolean}
  | {kind: 'table'; rows: WordBlock[][][]}

export type WordFile = {blocks: WordBlock[]; save: (changes: ReadonlyMap<number, string>) => Blob}

const wordPath = 'word/document.xml'
const wordMime = 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'
const safeParagraphElements = new Set(['pPr', 'r', 'proofErr', 'bookmarkStart', 'bookmarkEnd'])
type WordParagraph = {paragraph: Element; texts: Element[]}

function wordRuns(paragraph: Element) {
  const runs = Array.from(paragraph.getElementsByTagNameNS(paragraph.namespaceURI, 'r'))
  return runs.map(run => {
    const properties = child(run, 'rPr')
    const text = elements(run).map(element => {
      switch (element.localName) {
        case 't': return element.textContent ?? ''
        case 'tab': return '\t'
        case 'br':
        case 'cr': return '\n'
        case 'drawing':
        case 'pict': return '[图片]'
        default: return ''
      }
    }).join('')
    const hasProperty = (name: string) => {
      const property = properties && child(properties, name)
      return !!property && !['0', 'false', 'off'].includes(wordAttribute(property, 'val') ?? '')
    }
    return {text, bold: hasProperty('b'), italic: hasProperty('i')}
  })
}

function walkWord(body: Element, locked: boolean, index: {value: number}, editable?: Map<number, WordParagraph>, depth = 0): WordBlock[] {
  if (depth > 32) throw new Error('Word 表格嵌套过深')
  const blocks: WordBlock[] = []
  for (const element of elements(body)) {
    if (element.localName === 'tbl') {
      const rows = elements(element, 'tr').map(row => elements(row, 'tc').map(cell => walkWord(cell, locked, index, editable, depth + 1)))
      blocks.push({kind: 'table', rows})
    } else if (element.localName === 'p') {
      const id = index.value++
      const children = Array.from(element.children)
      const canEdit = !locked && children.every(node => node.namespaceURI === element.namespaceURI &&
        safeParagraphElements.has(node.localName ?? '') && (node.localName !== 'r' ||
          Array.from(node.children).every(part => part.namespaceURI === element.namespaceURI && ['rPr', 't'].includes(part.localName ?? ''))))
      if (canEdit) editable?.set(id, {paragraph: element, texts: elements(element, 'r').flatMap(run => elements(run, 't'))})
      const props = child(element, 'pPr')
      const style = wordAttribute(props && child(props, 'pStyle'), 'val')
      const heading = /^heading\s*([1-6])$/i.exec(style ?? '')
      blocks.push({kind: 'paragraph', index: id, level: heading ? Number(heading[1]) : undefined,
        runs: wordRuns(element), editable: canEdit})
    }
  }
  return blocks
}

function updateWordText(nodes: Element[], draft: string) {
  const text = safeXMLText(draft)
  if (nodes.length === 1) {
    preserveSpace(nodes[0], text)
    return
  }
  const original = nodes.map(node => node.textContent ?? '')
  const diff = diffChars(original.join(''), text, {timeout: 150})
  if (!diff) throw new Error('段落改动过大，无法保留原有格式')
  const owners = original.flatMap((value, index) => Array.from(value, () => index))
  const result = original.map(() => '')
  let position = 0
  let replacedAt: number | undefined
  for (const part of diff) {
    if (part.removed) {
      replacedAt = position
      position += part.count
    } else if (part.added) {
      const owner = owners[replacedAt ?? position] ?? owners[owners.length - 1] ?? 0
      result[owner] += part.value
      replacedAt = undefined
    } else {
      for (const char of part.value) result[owners[position++]] += char
      replacedAt = undefined
    }
  }
  nodes.forEach((node, index) => preserveSpace(node, result[index]))
}

export function readWordFile(data: ArrayBuffer): WordFile {
  const pkg = openPackage(data)
  const doc = openXML(pkg, wordPath)
  const body = child(root(doc, 'document'), 'body')
  if (!body) throw new Error('Word 文件缺少正文')
  const settings = pkg.entries['word/settings.xml'] ? root(openXML(pkg, 'word/settings.xml'), 'settings') : undefined
  const protection = settings && child(settings, 'documentProtection')
  const locked = pkg.locked || !!protection && ['1', 'true', 'on'].includes(wordAttribute(protection, 'enforcement') ?? '')
  const blocks = walkWord(body, locked, {value: 0})
  return {blocks, save(changes) {
    // Reopen the original so a failed upload or retry cannot mutate the edit baseline.
    const target = openXML(pkg, wordPath)
    const targetBody = child(root(target, 'document'), 'body')!
    const targetRuns = new Map<number, WordParagraph>()
    walkWord(targetBody, locked, {value: 0}, targetRuns)
    for (const [index, value] of changes) {
      const item = targetRuns.get(index)
      if (!item || /[\r\n\t]/.test(value)) throw new Error('无法保存此 Word 段落')
      const {paragraph, texts} = item
      if (texts.length === 0) {
        const run = child(paragraph, 'r') ?? appendXML(target, paragraph, 'r')
        texts.push(appendXML(target, run, 't'))
      }
      updateWordText(texts, value)
    }
    return savePackage(pkg, new Map([[wordPath, target]]), wordMime)
  }}
}

export type SheetCell = {text: string; editable: boolean; formula?: string}
type CellPosition = {row: number; column: number}
type LockedRange = {from: CellPosition; to: CellPosition; allowFirst: boolean}
export type Sheet = {name: string; rows: number; columns: number; locked: boolean;
  cells: ReadonlyMap<string, SheetCell>; lockedRanges: LockedRange[]}
export type Spreadsheet = {sheets: Sheet[]; save: (changes: ReadonlyMap<number, ReadonlyMap<string, string>>) => Blob}

const bookPath = 'xl/workbook.xml'
const sheetMime = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
const maxRows = 1_048_576
const maxColumns = 16_384

export function sheetColumnLabel(column: number) {
  let label = ''
  for (let index = column + 1; index > 0; index = Math.floor((index - 1) / 26)) {
    label = String.fromCharCode(65 + (index - 1) % 26) + label
  }
  return label
}

function cellCoordinates(ref: string) {
  const address = /^([A-Z]{1,3})([1-9]\d{0,6})$/.exec(ref)
  if (!address) throw new Error('Excel 文件包含无效单元格地址')
  const row = Number(address[2]) - 1
  let column = 0
  for (const char of address[1]) column = column * 26 + char.charCodeAt(0) - 64
  if (row >= maxRows || column > maxColumns) throw new Error('Excel 文件包含无效单元格地址')
  return {row, column: column - 1}
}

function lockedRange(ref: string, allowFirst: boolean): LockedRange {
  const [first, last = first] = ref.split(':')
  const from = cellCoordinates(first)
  const to = cellCoordinates(last)
  if (to.row < from.row || to.column < from.column) throw new Error('Excel 文件包含无效范围')
  return {from, to, allowFirst}
}

export function readSheetCell(sheet: Sheet, row: number, column: number): SheetCell {
  const cell = sheet.cells.get(`${row}:${column}`)
  const editable = !sheet.locked && cell?.editable !== false && !sheet.lockedRanges.some(({from, to, allowFirst}) => (
    row >= from.row && row <= to.row && column >= from.column && column <= to.column &&
    !(allowFirst && row === from.row && column === from.column)
  ))
  return {...cell, text: cell?.text ?? '', editable}
}

function relationshipPath(target: string) {
  if (!target || /[:?#\\]/.test(target)) throw new Error('Office 文件目录无效')
  const parts = target.startsWith('/') ? [] : ['xl']
  for (const part of target.split('/')) {
    if (part === '' || part === '.') continue
    if (part === '..') {
      if (parts.length === 0) throw new Error('Office 文件目录无效')
      parts.pop()
    } else {
      parts.push(part)
    }
  }
  return parts.join('/')
}

function relationshipID(sheet: Element) {
  return Array.from(sheet.attributes).find(attribute => attribute.localName === 'id' &&
    attribute.namespaceURI?.endsWith('/relationships'))?.value ?? ''
}

function workbookParts(pkg: Package) {
  const workbook = root(openXML(pkg, bookPath), 'workbook')
  const sheets = child(workbook, 'sheets')
  if (!sheets) throw new Error('Excel 文件缺少工作表')
  const relationships = root(openXML(pkg, 'xl/_rels/workbook.xml.rels'), 'Relationships')
  const links = elements(relationships, 'Relationship').filter(link => link.getAttribute('TargetMode') !== 'External')
  const shared = links.find(link => link.getAttribute('Type')?.endsWith('/sharedStrings'))
  const strings = shared ? root(openXML(pkg, relationshipPath(shared.getAttribute('Target') ?? '')), 'sst') : undefined
  const paths = new Map(links.filter(link => link.getAttribute('Type')?.endsWith('/worksheet')).map(link => (
    [link.getAttribute('Id'), relationshipPath(link.getAttribute('Target') ?? '')]
  )))
  const parts = elements(sheets, 'sheet').filter(sheet => !['hidden', 'veryHidden'].includes(sheet.getAttribute('state') ?? ''))
    .flatMap((sheet, index) => {
      const path = paths.get(relationshipID(sheet))
      return path ? [{path, name: sheet.getAttribute('name') || `工作表 ${index + 1}`}] : []
    })
  if (parts.length === 0) throw new Error('Excel 文件缺少可预览的工作表')
  return {parts, strings: strings ? elements(strings, 'si').map(sheetString) : []}
}

function sheetString(element: Element) {
  const parts = elements(element)
  return {text: parts.map(part => part.localName === 't' ? part.textContent ?? '' :
    part.localName === 'r' ? child(part, 't')?.textContent ?? '' : '').join(''),
    simple: parts.length === 1 && parts[0].localName === 't'}
}

function cellText(cell: Element, strings: ReturnType<typeof sheetString>[], locked: boolean): SheetCell {
  const type = cell.getAttribute('t') || 'n'
  const value = child(cell, 'v')?.textContent ?? ''
  const expression = child(cell, 'f')
  const formula = expression?.textContent || (expression ? '公式' : undefined)
  const inline = child(cell, 'is')
  const string = type === 's' && value !== '' ? strings[Number(value)] : inline ? sheetString(inline) : undefined
  const text = string?.text ?? (type === 'b' ? (value === '1' ? 'TRUE' : 'FALSE') : value)
  const valueEditable = ['n', 's', 'inlineStr', 'b', 'str'].includes(type) && (!string || string.simple)
  return {text: text || (formula && formula !== '公式' ? '=' + formula : ''), formula, editable: !locked && !expression && valueEditable}
}

function readSheet(doc: Document, name: string, locked: boolean, strings: ReturnType<typeof sheetString>[]): Sheet {
  const worksheet = root(doc, 'worksheet')
  const data = child(worksheet, 'sheetData')
  const readOnly = locked || !!child(worksheet, 'sheetProtection')
  const cells = new Map<string, SheetCell>()
  const merges = child(worksheet, 'mergeCells')
  const lockedRanges = merges ? elements(merges, 'mergeCell').map(merge => lockedRange(merge.getAttribute('ref') ?? '', true)) : []
  let rows = 1
  let columns = 1
  if (data) {
    for (const rowElement of elements(data, 'row')) {
      for (const cell of elements(rowElement, 'c')) {
        if (cells.size >= maxOfficeCells) throw new Error('Excel 工作表超出预览范围')
        const ref = cell.getAttribute('r')
        if (!ref) throw new Error('Excel 文件缺少单元格地址')
        const {row, column} = cellCoordinates(ref)
        cells.set(`${row}:${column}`, cellText(cell, strings, readOnly))
        const formula = child(cell, 'f')
        const array = formula?.getAttribute('ref')
        if (array && ['array', 'dataTable'].includes(formula?.getAttribute('t') ?? '')) lockedRanges.push(lockedRange(array, false))
        rows = Math.max(rows, row + 1)
        columns = Math.max(columns, column + 1)
      }
    }
  }
  if (lockedRanges.length > 10_000) throw new Error('Excel 工作表超出预览范围')
  for (const range of lockedRanges) {
    rows = Math.max(rows, range.to.row + 1)
    columns = Math.max(columns, range.to.column + 1)
  }
  return {name, rows, columns, locked: readOnly, cells, lockedRanges}
}

function putCell(doc: Document, parent: Element, rowIndex: number, columnIndex: number) {
  const rowNumber = rowIndex + 1
  const rows = elements(parent, 'row')
  let row = rows.find(row => row.getAttribute('r') === String(rowNumber))
  if (!row) {
    row = appendXML(doc, parent, 'row', rows.find(row => Number(row.getAttribute('r')) > rowNumber))
    row.setAttribute('r', String(rowNumber))
  }
  const ref = sheetColumnLabel(columnIndex) + rowNumber
  const cells = elements(row, 'c')
  const current = cells.find(cell => cell.getAttribute('r') === ref)
  if (current) return current
  const next = cells.find(cell => cellCoordinates(cell.getAttribute('r') ?? '').column > columnIndex) ?? child(row, 'extLst')
  const cell = appendXML(doc, row, 'c', next)
  cell.setAttribute('r', ref)
  return cell
}

function setCellValue(doc: Document, cell: Element, text: string) {
  const type = cell.getAttribute('t') || 'n'
  for (const name of ['v', 'is']) {
    const element = child(cell, name)
    if (element) cell.removeChild(element)
  }
  if (text === '') {
    cell.removeAttribute('t')
    return
  }
  const next = child(cell, 'extLst')
  if (type === 'n' && /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:e[+-]?\d+)?$/i.test(text) && Number.isFinite(Number(text))) {
    cell.removeAttribute('t')
    appendXML(doc, cell, 'v', next).textContent = text
  } else if (type === 'b' && /^(TRUE|FALSE)$/i.test(text)) {
    appendXML(doc, cell, 'v', next).textContent = text.toUpperCase() === 'TRUE' ? '1' : '0'
  } else {
    cell.setAttribute('t', 'inlineStr')
    preserveSpace(appendXML(doc, appendXML(doc, cell, 'is', next), 't'), safeXMLText(text))
  }
}

function recalculateWorkbook(pkg: Package) {
  const doc = openXML(pkg, bookPath)
  const workbook = root(doc, 'workbook')
  const following = new Set(['oleSize', 'customWorkbookViews', 'pivotCaches', 'smartTagPr', 'smartTagTypes', 'webPublishing',
    'fileRecoveryPr', 'webPublishObjects', 'extLst'])
  const calculation = child(workbook, 'calcPr') ?? appendXML(doc, workbook, 'calcPr',
    elements(workbook).find(element => following.has(element.localName ?? '')))
  calculation.setAttribute('fullCalcOnLoad', '1')
  return doc
}

export function readSpreadsheet(data: ArrayBuffer): Spreadsheet {
  const pkg = openPackage(data)
  const {parts, strings} = workbookParts(pkg)
  const sheets = parts.map(({path, name}) => readSheet(openXML(pkg, path), name, pkg.locked, strings))
  return {sheets, save(changes) {
    const updates = new Map<string, Document>()
    for (const [index, edited] of changes) {
      if (edited.size === 0) continue
      const sheet = sheets[index]
      if (!sheet || sheet.locked) throw new Error('无法保存此工作表')
      const {path} = parts[index]
      const doc = openXML(pkg, path)
      const worksheet = root(doc, 'worksheet')
      const sheetData = child(worksheet, 'sheetData')
      if (!sheetData) throw new Error('Excel 文件缺少单元格数据')
      for (const [key, text] of edited) {
        const [row, column] = key.split(':').map(Number)
        if (!Number.isInteger(row) || !Number.isInteger(column) || row < 0 || column < 0 ||
          row >= sheet.rows || column >= sheet.columns || !readSheetCell(sheet, row, column).editable) {
          throw new Error('无法保存此单元格')
        }
        setCellValue(doc, putCell(doc, sheetData, row, column), text)
      }
      updates.set(path, doc)
    }
    if (updates.size) updates.set(bookPath, recalculateWorkbook(pkg))
    return savePackage(pkg, updates, sheetMime)
  }}
}
