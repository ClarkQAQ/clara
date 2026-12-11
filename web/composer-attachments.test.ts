import { expect, test } from 'bun:test'
import { composerAttachmentKind, composerAttachmentName, composerLibraryBatch, desktopComposerAttachmentBatch, transferFiles } from './src/composer-attachments'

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
  expect(composerAttachmentName({name: '\u622A\u56FE', type: 'image/bmp'})).toBe('\u622A\u56FE.bmp')
  expect(composerAttachmentName({name: '\u622A\u56FE', type: 'image/tiff'})).toBe('\u622A\u56FE.tiff')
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

test('classifies uploaded content and library files without MIME metadata', () => {
  expect(composerAttachmentKind('clipboard', 'image/webp')).toBe('image')
  expect(composerAttachmentKind('photo.AVIF')).toBe('image')
  expect(composerAttachmentKind('logo.svg', 'image/svg+xml')).toBeUndefined()
  expect(composerAttachmentKind('sound.wav')).toBe('audio')
  expect(composerAttachmentKind('movie.webm')).toBe('video')
  expect(composerAttachmentKind('page.html', 'text/plain')).toBe('web')
  expect(composerAttachmentKind('config.json', 'application/json')).toBe('code')
  expect(composerAttachmentKind('readme.md')).toBe('markdown')
  expect(composerAttachmentKind('archive.zip')).toBeUndefined()
})

test('respects the remaining Desktop attachment limit and selection order', () => {
  const files = [new File([], '1.txt'), new File([], '2.txt'), new File([], '3.txt')]
  expect(desktopComposerAttachmentBatch(files, 0)).toEqual({accepted: files, skipped: 0})
  expect(desktopComposerAttachmentBatch(files, 8)).toEqual({accepted: files.slice(0, 2), skipped: 1})
  expect(desktopComposerAttachmentBatch(files, 10)).toEqual({accepted: [], skipped: 3})
  expect(desktopComposerAttachmentBatch(files, 11)).toEqual({accepted: [], skipped: 3})
})

test('adds all new library files in selection order regardless of the attachment count', () => {
  const attachments = Array.from({length: 10}, (_, index) => ({path: `/existing/${index}.txt`}))
  const extraFiles = Array.from({length: 11}, (_, index) => ({path: `/extra/${index}.txt`, name: `${index}.txt`}))
  const files = ['/existing/0.txt', '/second/report.txt', '/first/report.txt', '/second/report.txt']
    .map(path => ({path, name: path.slice(path.lastIndexOf('/') + 1)}))
  expect(composerLibraryBatch([...files, ...extraFiles], attachments)).toEqual([
    {path: '/second/report.txt', name: 'report.txt'},
    {path: '/first/report.txt', name: 'report.txt'},
    ...extraFiles,
  ])
})

test('preserves folder attachments by library ID in a mixed selection', () => {
  const folder = {path: '/mnt/files/libfile_6r4gzcb060hjssvs1vyak7f3q5/photos.png', name: 'photos.png', directory: true}
  const image = {path: '/mnt/files/libfile_01h2xcejqtf2nbrexx3vqjhp41/photos.png', name: 'photos.png'}
  expect(composerLibraryBatch([folder, image, folder], [])).toEqual([folder, image])
  expect(composerLibraryBatch([folder, image], [folder])).toEqual([image])
})
