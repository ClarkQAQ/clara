import {expect, test} from 'bun:test'
import {createElement} from 'react'
import {renderToStaticMarkup} from 'react-dom/server'
import {FileMediaTitle} from './src/file-media-title'
import {filePreviewKind, fileTypeLabel, isHTMLFile, mediaPreviewHint} from './src/file-preview-types'
import {mediaTime, waveformPeaks} from './src/file-waveform'

test('only chat audio and video titles provide a file preview action', () => {
  for (const name of ['voice.wav', 'clip.webm']) {
    const props = {name, video: name.endsWith('.webm')}
    const chat = renderToStaticMarkup(createElement(FileMediaTitle, {...props, onPreview() {}}))
    expect(chat).toContain('<button type="button"')
    expect(chat).toContain(`aria-label="预览 ${name}"`)
    expect(chat).not.toContain('aria-hidden="true"')
    const viewer = renderToStaticMarkup(createElement(FileMediaTitle, props))
    expect(viewer).not.toContain('<button')
    expect(viewer).toContain(name)
  }
})

test('selects a preview based on the response MIME type', () => {
  expect(filePreviewKind('image/png')).toBe('image')
  expect(filePreviewKind('audio/ogg')).toBe('audio')
  expect(filePreviewKind('video/mp4')).toBe('video')
  expect(filePreviewKind('text/markdown')).toBe('markdown')
  expect(filePreviewKind('Text/X-Markdown; charset=utf-8')).toBe('markdown')
  expect(filePreviewKind('text/csv; charset=utf-8')).toBe('csv')
  expect(filePreviewKind('Text/Tab-Separated-Values')).toBe('tsv')
  expect(filePreviewKind('application/vnd.openxmlformats-officedocument.presentationml.presentation')).toBe('pptx')
  expect(filePreviewKind('image/svg+xml')).toBeUndefined()
  expect(filePreviewKind('application/octet-stream')).toBeUndefined()
  expect(fileTypeLabel('archive.tar.gz', 'application/octet-stream')).toBe('GZ')
})

test('uses the plain text preview for other text MIME types', () => {
  expect(filePreviewKind('text/plain')).toBe('text')
  expect(filePreviewKind(' Text/HTML ; charset=UTF-8 ')).toBe('text')
  expect(filePreviewKind('text/javascript')).toBe('text')
  expect(fileTypeLabel('source.html', 'text/html')).toBe('HTML')
})

test('HTML previews use file metadata before the grant and honor the granted content type', () => {
  const file = {path: '/draft', name: 'draft'}
  const html = {...file, name: 'draft.HTmL'}
  const byMime = {...file, mime: ' Text/HTML ; charset=UTF-8 '}
  expect(isHTMLFile(html)).toBe(true)
  expect(isHTMLFile({...file, name: 'draft.HTM'})).toBe(true)
  expect(isHTMLFile(byMime)).toBe(true)
  expect(isHTMLFile({...file, name: 'draft.html.txt'})).toBe(false)
  expect(isHTMLFile(file, 'text/html;charset=utf-8')).toBe(true)
  expect(isHTMLFile(html, ' Text/Plain ; charset=UTF-8')).toBe(true)
  expect(isHTMLFile(byMime, 'text/plain')).toBe(true)
  expect(isHTMLFile(file, 'text/plain')).toBe(false)
  for (const grant of ['', 'application/octet-stream', 'image/png', 'text/javascript', 'text/markdown']) {
    expect(isHTMLFile(html, grant)).toBe(false)
    expect(isHTMLFile(byMime, grant)).toBe(false)
  }
  expect(isHTMLFile({...html, directory: true})).toBe(false)
  expect(isHTMLFile({...html, directory: true}, 'text/html')).toBe(false)
})

test('predicts the media preview layout before a grant arrives', () => {
  expect(mediaPreviewHint('voice.M4A')).toBe('audio')
  expect(mediaPreviewHint('clip.mp4', 'application/octet-stream')).toBe('video')
  expect(mediaPreviewHint('clip.mp4', 'audio/mp4')).toBe('audio')
  expect(mediaPreviewHint('photo.JPEG')).toBe('image')
  expect(mediaPreviewHint('shape.svg', 'image/svg+xml')).toBeUndefined()
  expect(mediaPreviewHint('notes.md', 'text/markdown')).toBeUndefined()
})

test('audio waveform uses absolute peaks across channels and preserves silence', () => {
  const samples = [new Float32Array([0.1, 0, -0.25, 0]), new Float32Array([0, -1, 0.3, 0])]
  const peaks = waveformPeaks({length: 4, numberOfChannels: 2, getChannelData: channel => samples[channel]}, 4)
  expect(peaks[0]).toBeCloseTo(0.1)
  expect(peaks[1]).toBe(1)
  expect(peaks[2]).toBeCloseTo(0.3)
  expect(peaks[3]).toBe(0)
  expect(mediaTime(61.7)).toBe('01:01')
  expect(mediaTime(3661)).toBe('1:01:01')
  expect(mediaTime(Infinity)).toBe('00:00')
})
