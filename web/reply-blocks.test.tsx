import { expect, test } from 'bun:test'
import { create } from '@bufbuild/protobuf'
import { renderToStaticMarkup } from 'react-dom/server'
import { ChatMessageSchema } from './src/rpc/cloud/v1/conversations_pb'
import { ReplyControls, replyBlock, type ReplyPhase } from './src/reply-blocks'
import { highlight } from './src/markdown-highlight'

const {Markdown, highlightedHTML, HTMLCard, HTMLFileViewer, collectTurnFiles, FileAttachment} = await (async () => {
  const location = Object.getOwnPropertyDescriptor(globalThis, 'location')
  Object.defineProperty(globalThis, 'location', {value: new URL('http://localhost'), configurable: true})
  try {
    const {default: Markdown} = await import('./src/markdown')
    const {highlightedHTML, HTMLCard, HTMLFileViewer} = await import('./src/html-card')
    const {collectTurnFiles} = await import('./src/agent-turn-files')
    const {FileAttachment} = await import('./src/file-preview')
    return {Markdown, highlightedHTML, HTMLCard, HTMLFileViewer, collectTurnFiles, FileAttachment}
  } finally {
    if (location) Object.defineProperty(globalThis, 'location', location)
    else Reflect.deleteProperty(globalThis, 'location')
  }
})()

const interactive = '```clara-html 示例\n<button>测试</button>\n```'
const plain = '```html\n<button>测试</button>\n```'
const metric = '~~~clara-ui\n{"type":"metric","label":"新增","value":23}\n~~~'

function render(text: string, phase?: ReplyPhase, cloud = true) {
  const controls = {draft: null, expand: () => {}}
  return renderToStaticMarkup(<ReplyControls value={cloud ? controls : undefined}>
    <Markdown text={text} reply={phase} report={() => {}} />
  </ReplyControls>)
}

test('fences must close with the matching character and length, preserving source bytes', () => {
  expect(replyBlock('~~~~CLARA-HTML  预览\r\n<h1>Hi</h1>\r\n~~~~~')).toEqual({
    language: 'clara-html', source: '<h1>Hi</h1>\r\n', closed: true, title: '预览',
  })
  for (const ending of ['~~~', '````', '~~~~ more', '']) {
    expect(replyBlock('~~~~clara-ui\n{}\n' + ending)?.closed).toBe(false)
  }
  expect(replyBlock('```html-example\nHello\n```')).toBeUndefined()
})

test('only Cloud assistant replies enable interactive Markdown', () => {
  for (const html of [render(interactive), render(interactive, 'history', false),
    render('````md\n' + interactive + '\n````', 'history'), render('    ' + interactive.replaceAll('\n', '\n    '), 'history'),
    render('- ' + interactive.replaceAll('\n', '\n  '), 'history')]) {
    expect(html).toContain('&lt;button&gt;')
    expect(html).not.toContain('iframe')
  }
})

test('streaming keeps scripts inert even after a complete block until the reply is final', () => {
  for (const text of [interactive.slice(0, -2), interactive]) {
    const html = render(text, 'streaming')
    expect(html).toContain('正在生成')
    expect(html).toContain('&lt;button&gt;')
    expect(html).not.toContain('iframe')
  }
  expect(render(metric, 'streaming')).toContain('ui-skeleton')
  expect(render(plain, 'streaming')).not.toContain('运行')
})

test('mixed replies preserve text, components and manual HTML examples in order', () => {
  const html = render(['**摘要**', metric, interactive, plain, '结尾'].join('\n\n'), 'history')
  expect(html).toMatch(/<strong>摘要<\/strong>.*新增.*<strong>23<\/strong>.*<iframe title="示例".*运行.*结尾/s)
  expect(html.match(/<iframe/g)).toHaveLength(1)
  expect(html).not.toContain('正在生成')
  expect(html).not.toContain('data-reveal')
  expect(render(plain, 'live')).not.toContain('iframe')
})

test('invalid and interrupted content remains copyable without running any code', () => {
  for (const html of [render(interactive.slice(0, -3), 'live'), render(interactive, 'partial'),
    render('~~~clara-ui\n{"bad": true}\n~~~', 'history')]) {
    expect(html).toContain('复制源码')
    expect(html).not.toContain('iframe')
    expect(html).not.toContain('正在生成')
  }
})

test('highlighting preserves text, whitespace and trailing newlines outside highlighted spans', () => {
  const source = '<h1>标题</h1>\n  <p>中文 &amp; English</p>\n<script>let n = 2</script>\n'
  const html = renderToStaticMarkup(<code>{highlightedHTML(source, highlight)}</code>)
  expect(html).toContain('hljs-name')
  expect(html.replace(/<\/?span[^>]*>/g, '')).toBe(renderToStaticMarkup(<code>{source}</code>))
})

test('HTML links target their own displayed assistant attachment even when filenames match', () => {
  const messages = ['assistant', 'assistant', 'user', 'assistant'].map((role, index) =>
    create(ChatMessageSchema, {id: 'chat:file_' + index, role, attachment: {name: 'result.htm', path: '/mnt/files/' + index + '/result.htm'}}))
  const timeline = new Map(messages.slice(0, 3).map(message => [message.id, message]))
  const files = collectTurnFiles(messages, timeline)
  expect(files.map(file => file.canvasId)).toEqual(['chat:file_0', 'chat:file_1', undefined, undefined])
  expect(files[1].attachmentId).toBe('file_1')
  const renderFile = (file: typeof files[number]) => renderToStaticMarkup(
    <ReplyControls value={{draft: null, expand: () => {}}}>
      <FileAttachment file={file} canvasId={file.canvasId} report={() => {}} />
    </ReplyControls>)
  const pending = renderFile(files[0])
  expect(pending).toContain('正在加载')
  expect(pending).toContain('下载 result.htm')
  expect(pending).not.toContain('iframe')
  expect(renderFile(files[2])).toContain('message-file-card')
})

test('an attached page and a library preview use the same player without duplicate file actions', () => {
  const source = '<button>example</button>'
  const title = 'report.html'
  const report = () => {}
  const chat = renderToStaticMarkup(<ReplyControls value={{draft: null, expand: report}}>
    <HTMLCard title={title} source={source} report={report}
      attachment={{id: 'report', open: report, download: <button>下载原件</button>}} />
  </ReplyControls>)
  const library = renderToStaticMarkup(<HTMLFileViewer source={source} title={title} toolbar={null} close={report} report={report} />)
  for (const view of [chat, library]) expect(view).toContain('<iframe title="report.html" sandbox="allow-scripts"')
  expect(chat).toContain('下载原件')
  expect(chat).not.toContain('下载 HTML')
  expect(chat).toContain('放大查看')
  expect(library).not.toContain('<header')
  expect(library).not.toContain('放大查看')
})
