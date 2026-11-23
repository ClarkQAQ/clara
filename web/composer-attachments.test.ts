import { expect, test } from 'bun:test'
import { composerAttachmentName, composerUploadBatch, transferFiles } from './src/composer-attachments'

function transfer(files: File[], items: Pick<DataTransferItem, 'kind' | 'getAsFile'>[] = []) {
  return {files, items} as unknown as Pick<DataTransfer, 'files' | 'items'>
}

test('prefers the file list so pasted items are attached only once', () => {
  const first = new File([], '\u8BB0\u5F55.txt')
  const second = new File([], '\u622A\u56FE.png')
  expect(transferFiles(transfer([first, second], [{kind: 'file', getAsFile: () => first}]))).toEqual([first, second])
})

test('uses only readable file items when the file list is empty', () => {
  const file = new File([], '\u8BB0\u5F55.txt')
  const text = {kind: 'string', getAsFile: () => { throw new Error('Plain text should not become an attachment') }}
  expect(transferFiles(transfer([], [text, {kind: 'file', getAsFile: () => null}, {kind: 'file', getAsFile: () => file}]))).toEqual([file])
  expect(transferFiles(transfer([], [text]))).toEqual([])
})

test('adds screenshot extensions and preserves filenames and existing extensions', () => {
  expect(composerAttachmentName({name: '', type: 'image/png'})).toBe('\u56FE\u7247.png')
  expect(composerAttachmentName({name: '\u622A\u56FE', type: 'image/jpeg'})).toBe('\u622A\u56FE.jpg')
  expect(composerAttachmentName({name: '\u622A\u56FE.', type: 'image/gif'})).toBe('\u622A\u56FE.gif')
  expect(composerAttachmentName({name: '\u622A\u56FE', type: 'image/webp'})).toBe('\u622A\u56FE.webp')
  expect(composerAttachmentName({name: '\u622A\u56FE.JPEG', type: 'image/jpeg'})).toBe('\u622A\u56FE.JPEG')
  expect(composerAttachmentName({name: '\u622A\u56FE.PNG.', type: 'image/png'})).toBe('\u622A\u56FE.PNG')
  expect(composerAttachmentName({name: '\u9879\u76EE \u8BF4\u660E.v2.pdf', type: 'application/pdf'})).toBe('\u9879\u76EE \u8BF4\u660E.v2.pdf')
  expect(composerAttachmentName({name: ' \u8BB0\u5F55.txt ', type: 'text/plain'})).toBe(' \u8BB0\u5F55.txt ')
})

test('attachment filenames remain valid path segments', () => {
  expect(composerAttachmentName({name: '..\\\u56E2\u961F/\u62A5\0\u544A.txt', type: ''})).toBe('.._\u56E2\u961F_\u62A5_\u544A.txt')
  expect(composerAttachmentName({name: '   ', type: ''})).toBe('\u9644\u4EF6')
  expect(composerAttachmentName({name: '.', type: ''})).toBe('\u9644\u4EF6')
  expect(composerAttachmentName({name: '..', type: 'image/webp'})).toBe('\u56FE\u7247.webp')
})

test('respects the remaining attachment limit and selection order', () => {
  const files = [new File([], '1.txt'), new File([], '2.txt'), new File([], '3.txt')]
  expect(composerUploadBatch(files, 0)).toEqual({accepted: files, skipped: 0})
  expect(composerUploadBatch(files, 8)).toEqual({accepted: files.slice(0, 2), skipped: 1})
  expect(composerUploadBatch(files, 10)).toEqual({accepted: [], skipped: 3})
  expect(composerUploadBatch(files, 11)).toEqual({accepted: [], skipped: 3})
})
