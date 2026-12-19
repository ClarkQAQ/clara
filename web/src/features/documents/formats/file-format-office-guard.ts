import { DOMParser } from '@xmldom/xmldom'
import { Unzip, UnzipInflate, unzipSync } from 'fflate'

export type OfficeFormat = 'docx' | 'pptx' | 'xlsx'

const maxArchiveSize = 24 * 1024 * 1024
const maxExpansion = 64 * 1024 * 1024
const maxXMLSize = 8 * 1024 * 1024
const maxEntries = 4_096
const maxSheetCells = 200_000
const maxSheetRows = 20_000
const maxSheetColumns = 256
const supportedSheetPart = /^(?:\[content_types\]\.xml|_rels\/\.rels|docprops\/(?:app|core)\.xml|xl\/(?:_rels\/workbook\.xml\.rels|workbook\.xml|sharedstrings\.xml|styles\.xml|calcchain\.xml|theme\/theme\d+\.xml|worksheets\/sheet\d+\.xml))$/i
const protectedPart = /^(?:_xmlsignatures\/|(?:word|ppt|xl)\/(?:vba|activex\/|embeddings\/))/i
const mainPart: Record<OfficeFormat, string> = {docx: 'word/document.xml', pptx: 'ppt/presentation.xml', xlsx: 'xl/workbook.xml'}

function inspectZip(data: ArrayBuffer, readXML: (name: string, source: string) => void) {
  const bytes = new Uint8Array(data)
  if (bytes.length > maxArchiveSize || bytes.length < 22) throw new Error('Office file exceeds preview limits')
  const directory = new Map<string, number>()
  const normalized = new Set<string>()
  let declared = 0
  unzipSync(bytes, {filter: ({name, originalSize, size}) => {
    declared += Math.max(originalSize, size)
    if (declared > maxExpansion || directory.size >= maxEntries) throw new Error('Office file exceeds preview limits')
    const folded = name.toLowerCase()
    if (!name || /[\\\x00]/.test(name) || normalized.has(folded) ||
      folded.replace(/\/$/, '').split('/').some(part => ['', '.', '..', '__proto__', 'constructor', 'prototype'].includes(part))) {
      throw new Error('Invalid Office file archive directory')
    }
    directory.set(name, originalSize)
    normalized.add(folded)
    return false
  }})

  const entries = new Set<string>()
  let expanded = 0
  // Bound the actual expansion before the editor receives these bytes, including mismatched ZIP headers.
  const zip = new Unzip(file => {
    const declaredSize = directory.get(file.name)
    if (declaredSize === undefined || entries.has(file.name)) throw new Error('Invalid Office file archive directory')
    entries.add(file.name)
    const isXML = /\.(?:xml|rels)$/i.test(file.name)
    let decoder: TextDecoder | undefined
    let prefix: number | undefined
    let length = 0
    let xml = ''
    file.ondata = (error, chunk, final) => {
      if (error) throw error
      length += chunk.length
      expanded += chunk.length
      if (expanded > maxExpansion || length > declaredSize || (isXML && length > maxXMLSize)) {
        throw new Error('Office file exceeds preview limits')
      }
      if (isXML) {
        if (!decoder && prefix !== undefined) {
          const joined = new Uint8Array(chunk.length + 1)
          joined[0] = prefix
          joined.set(chunk, 1)
          chunk = joined
          prefix = undefined
        }
        if (!decoder && !final && chunk.length < 2) {
          prefix = chunk[0]
          return
        }
        const encoding = (chunk[0] === 0xff && chunk[1] === 0xfe) || (chunk[0] === 0x3c && chunk[1] === 0) ? 'utf-16le' :
          (chunk[0] === 0xfe && chunk[1] === 0xff) || (chunk[0] === 0 && chunk[1] === 0x3c) ? 'utf-16be' : 'utf-8'
        decoder ??= new TextDecoder(encoding, {fatal: true})
        xml += decoder.decode(chunk, {stream: !final})
      }
      if (!final) return
      if (length !== declaredSize) throw new Error('Invalid Office file archive directory')
      if (decoder) {
        if (/<!\s*(?:DOCTYPE|ENTITY)\b/i.test(xml)) throw new Error('Office file contains an unsupported XML declaration')
        readXML(file.name, xml)
      }
    }
    file.start()
  })
  zip.register(UnzipInflate)
  for (let offset = 0; offset < bytes.length; offset += 16_384) {
    const end = Math.min(bytes.length, offset + 16_384)
    zip.push(bytes.subarray(offset, end), end === bytes.length)
  }
  if (entries.size !== directory.size || !entries.has('[Content_Types].xml')) throw new Error('Invalid Office file archive directory')
  return entries
}

function parseXML(xml: string) {
  return new DOMParser({onError: level => {
    if (level !== 'warning') throw new Error('Invalid Office file contents')
  }}).parseFromString(xml, 'application/xml')
}

function cellPosition(ref: string) {
  const match = /^\$?([A-Z]{1,3})\$?([1-9]\d{0,6})$/i.exec(ref)
  if (!match) throw new Error('Invalid Excel cell address')
  let column = 0
  for (const letter of match[1].toUpperCase()) column = column * 26 + letter.charCodeAt(0) - 64
  const row = Number(match[2])
  if (row > maxSheetRows || column > maxSheetColumns) throw new Error('Excel sheet exceeds preview limits')
  return {column, row}
}

function rangeSize(ref: string) {
  const [start, end = start, extra] = ref.split(':')
  if (extra) throw new Error('Invalid Excel cell range')
  const first = cellPosition(start)
  const last = cellPosition(end)
  if (first.column > last.column || first.row > last.row) throw new Error('Invalid Excel cell range')
  return (last.column - first.column + 1) * (last.row - first.row + 1)
}

function inspectSheet(xml: string) {
  const document = parseXML(xml)
  let cells = 0
  let readOnly = false
  const addCells = (count: number) => {
    cells += count
    if (cells > maxSheetCells) throw new Error('Excel sheet exceeds preview limits')
  }
  for (const cell of Array.from(document.getElementsByTagNameNS('*', 'c'))) {
    const address = cell.getAttribute('r')
    if (address) cellPosition(address)
    addCells(1)
  }
  for (const row of Array.from(document.getElementsByTagNameNS('*', 'row'))) {
    if (Number(row.getAttribute('r')) > maxSheetRows) throw new Error('Excel sheet exceeds preview limits')
  }
  for (const column of Array.from(document.getElementsByTagNameNS('*', 'col'))) {
    if (Number(column.getAttribute('max')) > maxSheetColumns) throw new Error('Excel sheet exceeds preview limits')
  }
  for (const merge of Array.from(document.getElementsByTagNameNS('*', 'mergeCell'))) {
    addCells(rangeSize(merge.getAttribute('ref') ?? ''))
  }
  for (const validation of Array.from(document.getElementsByTagNameNS('*', 'dataValidation'))) {
    for (const range of (validation.getAttribute('sqref') ?? '').trim().split(/\s+/)) addCells(rangeSize(range))
  }
  for (const formula of Array.from(document.getElementsByTagNameNS('*', 'f'))) {
    if (['array', 'dataTable'].includes(formula.getAttribute('t') ?? '')) readOnly = true
  }
  for (const tag of ['sheetProtection', 'controls', 'drawing', 'legacyDrawing', 'oleObjects', 'tableParts', 'extLst',
    'conditionalFormatting', 'filterColumn', 'customSheetViews']) {
    if (document.getElementsByTagNameNS('*', tag).length) readOnly = true
  }
  return {cells, readOnly}
}

export function inspectOfficeFile(data: ArrayBuffer, kind: OfficeFormat) {
  let readOnly = false
  let sheets = 0
  let cells = 0
  const parts = inspectZip(data, (name, xml) => {
    if (/\.rels$/i.test(name)) {
      const relationships = parseXML(xml).getElementsByTagNameNS('*', 'Relationship')
      for (const relation of Array.from(relationships)) {
        if (relation.getAttribute('TargetMode')?.toLowerCase() !== 'external') continue
        if (kind === 'xlsx') readOnly = true
        else if (!relation.getAttribute('Type')?.endsWith('/hyperlink')) throw new Error('File references an external resource')
      }
    }
    if (kind === 'docx' && name === 'word/settings.xml' && /\b(?:documentProtection|writeProtection)\b/.test(xml)) {
      const settings = parseXML(xml)
      if (settings.getElementsByTagNameNS('*', 'writeProtection').length) readOnly = true
      for (const protection of Array.from(settings.getElementsByTagNameNS('*', 'documentProtection'))) {
        const enforcement = protection.getAttributeNS(protection.namespaceURI, 'enforcement') ?? protection.getAttribute('enforcement')
        if (['1', 'true', 'on'].includes(enforcement ?? '')) readOnly = true
      }
    }
    if (kind === 'pptx' && name === mainPart.pptx && /\bmodifyVerifier\b/.test(xml)) readOnly = true
    if (kind === 'xlsx' && /^xl\/worksheets\/[^/]+\.xml$/i.test(name)) {
      const result = inspectSheet(xml)
      sheets++
      cells += result.cells
      if (cells > maxSheetCells || sheets > 64) throw new Error('Excel sheet exceeds preview limits')
      readOnly ||= result.readOnly
    }
    if (kind === 'xlsx' && name === mainPart.xlsx && /\b(?:workbookProtection|externalReferences|pivotCaches|extLst)\b/.test(xml)) readOnly = true
  })
  if (!parts.has(mainPart[kind])) throw new Error('Office file is missing required contents')
  for (const name of parts) {
    if (name.endsWith('/')) continue
    if (protectedPart.test(name) || (kind === 'xlsx' && !supportedSheetPart.test(name))) readOnly = true
  }
  return {readOnly}
}
