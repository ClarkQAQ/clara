import { expect, test } from 'bun:test'
import { composerAttachmentName, composerUploadBatch, transferFiles } from './src/composer-attachments'

function transfer(files: File[], items: Pick<DataTransferItem, 'kind' | 'getAsFile'>[] = []) {
  return {files, items} as unknown as Pick<DataTransfer, 'files' | 'items'>
}

test('使用文件列表，避免同一个粘贴项被添加两次', () => {
  const first = new File([], '记录.txt')
  const second = new File([], '截图.png')
  expect(transferFiles(transfer([first, second], [{kind: 'file', getAsFile: () => first}]))).toEqual([first, second])
})

test('文件列表为空时只提取可读取的文件项', () => {
  const file = new File([], '记录.txt')
  const text = {kind: 'string', getAsFile: () => { throw new Error('普通文本不应转成附件') }}
  expect(transferFiles(transfer([], [text, {kind: 'file', getAsFile: () => null}, {kind: 'file', getAsFile: () => file}]))).toEqual([file])
  expect(transferFiles(transfer([], [text]))).toEqual([])
})

test('为截图补充图片后缀，保留用户文件名和已有后缀', () => {
  expect(composerAttachmentName({name: '', type: 'image/png'})).toBe('图片.png')
  expect(composerAttachmentName({name: '截图', type: 'image/jpeg'})).toBe('截图.jpg')
  expect(composerAttachmentName({name: '截图.', type: 'image/gif'})).toBe('截图.gif')
  expect(composerAttachmentName({name: '截图', type: 'image/webp'})).toBe('截图.webp')
  expect(composerAttachmentName({name: '截图.JPEG', type: 'image/jpeg'})).toBe('截图.JPEG')
  expect(composerAttachmentName({name: '截图.PNG.', type: 'image/png'})).toBe('截图.PNG')
  expect(composerAttachmentName({name: '项目 说明.v2.pdf', type: 'application/pdf'})).toBe('项目 说明.v2.pdf')
  expect(composerAttachmentName({name: ' 记录.txt ', type: 'text/plain'})).toBe(' 记录.txt ')
})

test('附件名保持为一个有效路径段', () => {
  expect(composerAttachmentName({name: '..\\团队/报\0告.txt', type: ''})).toBe('.._团队_报_告.txt')
  expect(composerAttachmentName({name: '   ', type: ''})).toBe('附件')
  expect(composerAttachmentName({name: '.', type: ''})).toBe('附件')
  expect(composerAttachmentName({name: '..', type: 'image/webp'})).toBe('图片.webp')
})

test('按已有附件数分配剩余名额，并保持选择顺序', () => {
  const files = [new File([], '1.txt'), new File([], '2.txt'), new File([], '3.txt')]
  expect(composerUploadBatch(files, 0)).toEqual({accepted: files, skipped: 0})
  expect(composerUploadBatch(files, 8)).toEqual({accepted: files.slice(0, 2), skipped: 1})
  expect(composerUploadBatch(files, 10)).toEqual({accepted: [], skipped: 3})
  expect(composerUploadBatch(files, 11)).toEqual({accepted: [], skipped: 3})
})
