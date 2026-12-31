import { locale, t } from '../../../../web/src/shared/i18n'
import { DOMParser } from '@xmldom/xmldom'
import { Unzip, UnzipInflate, unzipSync } from 'fflate'
import { getLimits } from '../../../../web/src/shared/api/limits'
import { DisplayError } from '../../../../web/src/shared/errors/errors'

export type OfficeFormat = 'docx' | 'pptx' | 'xlsx'

// Excel worksheet coordinates are defined by the file format.
const maxSheetRows = 1_048_576
const maxSheetColumns = 16_384
const supportedSheetPart = /^(?:\[content_types\]\.xml|_rels\/\.rels|docprops\/(?:app|core)\.xml|xl\/(?:_rels\/workbook\.xml\.rels|workbook\.xml|sharedstrings\.xml|styles\.xml|calcchain\.xml|theme\/theme\d+\.xml|worksheets\/sheet\d+\.xml))$/i
const protectedPart = /^(?:_xmlsignatures\/|(?:word|ppt|xl)\/(?:vba|activex\/|embeddings\/))/i
const mainPart: Record<OfficeFormat, string> = {docx: 'word/document.xml', pptx: 'ppt/presentation.xml', xlsx: 'xl/workbook.xml'}

function inspectZip(data: ArrayBuffer, readXML: (name: string, source: string) => void) {
  const bytes = new Uint8Array(data)
  const {office_bytes: maxArchiveSize} = getLimits()
  if (bytes.length < 22) throw new Error('Invalid Office archive')
  if (bytes.length > maxArchiveSize) throw new DisplayError(() => t('documents.previewLimit', { limit: maxArchiveSize.toLocaleString(locale()) }))
  const directory = new Map<string, number>()
  const normalized = new Set<string>()
  unzipSync(bytes, {filter: ({name, originalSize}) => {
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
      if (length > declaredSize) throw new Error('Invalid Office archive entry size')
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

function mergedRange(ref: string) {
  const [start, end = start, extra] = ref.split(':')
  if (extra) throw new Error('Invalid Excel cell range')
  const first = cellPosition(start)
  const last = cellPosition(end)
  if (first.column > last.column || first.row > last.row) throw new Error('Invalid Excel cell range')
  return {first, last}
}

function inspectSheet(xml: string) {
  // Avoid constructing a second DOM containing every cell before ExcelJS loads a sheet.
  const parts = parseXML(xml.replace(/<sheetData(?:\s[^>]*)?>[\s\S]*?<\/sheetData>/, '<sheetData/>'))
  for (const column of Array.from(parts.getElementsByTagNameNS('*', 'col'))) {
    if (Number(column.getAttribute('max')) > maxSheetColumns) throw new Error('Invalid Excel column')
  }
  const merges = Array.from(parts.getElementsByTagNameNS('*', 'mergeCell'), merge => mergedRange(merge.getAttribute('ref') ?? ''))
  const readOnly = /<(?:\w+:)?f\s[^>]*\bt=["'](?:array|dataTable)["']/.test(xml) ||
    ['sheetProtection', 'controls', 'drawing', 'legacyDrawing', 'oleObjects', 'tableParts', 'extLst',
    'conditionalFormatting', 'filterColumn', 'customSheetViews'].some(tag => parts.getElementsByTagNameNS('*', tag).length > 0)
  return {readOnly, merges}
}

export function inspectOfficeFile(data: ArrayBuffer, kind: OfficeFormat) {
  let readOnly = false
  const sheets: {name: string; id: number; relation: string}[] = []
  const paths = new Map<string, string>()
  const merges = new Map<string, ReturnType<typeof mergedRange>[]>()
  const parts = inspectZip(data, (name, xml) => {
    if (/\.rels$/i.test(name)) {
      const relationships = parseXML(xml).getElementsByTagNameNS('*', 'Relationship')
      for (const relation of Array.from(relationships)) {
        if (kind === 'xlsx' && name === 'xl/_rels/workbook.xml.rels' && relation.getAttribute('Type')?.endsWith('/worksheet')) {
          const target = relation.getAttribute('Target') ?? ''
          paths.set(relation.getAttribute('Id') ?? '', target.startsWith('/xl/') ? target.slice(1) : 'xl/' + target)
        }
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
      const sheet = inspectSheet(xml)
      if (sheet.readOnly) readOnly = true
      merges.set(name, sheet.merges)
    }
    if (kind === 'xlsx' && name === mainPart.xlsx) {
      for (const sheet of Array.from(parseXML(xml).getElementsByTagNameNS('*', 'sheet'))) {
        if (['hidden', 'veryHidden'].includes(sheet.getAttribute('state') ?? '')) continue
        sheets.push({name: sheet.getAttribute('name') ?? '', id: Number(sheet.getAttribute('sheetId')),
          relation: sheet.getAttribute('r:id') ?? ''})
      }
    }
    if (kind === 'xlsx' && name === mainPart.xlsx && /\b(?:workbookProtection|externalReferences|pivotCaches|extLst)\b/.test(xml)) readOnly = true
  })
  if (!parts.has(mainPart[kind])) throw new Error('Office file is missing required contents')
  for (const name of parts) {
    if (name.endsWith('/')) continue
    if (protectedPart.test(name) || (kind === 'xlsx' && !supportedSheetPart.test(name))) readOnly = true
  }
  const worksheets = sheets.map(({name, id, relation}) => {
    const path = paths.get(relation)
    if (!path || !parts.has(path)) throw new DisplayError(() => t('documents.sheetError', { name }))
    return {name, id, path, merges: merges.get(path) ?? []}
  })
  return {readOnly, worksheets}
}
