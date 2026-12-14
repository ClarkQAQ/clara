import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { renderToStaticMarkup } from 'react-dom/server'
import { EventSchema, TurnSchema, type Event } from './src/rpc/cloud/v1/conversations_pb'
import { taskRounds } from './src/task-transcript'

const {TurnProcess, ContextOperationStatus, TimelineControls} = await (async () => {
  // The browser RPC client resolves its base URL at import time.
  const location = Object.getOwnPropertyDescriptor(globalThis, 'location')
  Object.defineProperty(globalThis, 'location', {value: new URL('http://localhost'), configurable: true})
  try { return await import('./src/agent-timeline') }
  finally {
    if (location) Object.defineProperty(globalThis, 'location', location)
    else Reflect.deleteProperty(globalThis, 'location')
  }
})()

test('the persistent timer stays at the bottom independently of the jump button', () => {
  const startedAt = BigInt(Date.now() - 3_725_000)
  for (const away of [false, true]) {
    const html = renderToStaticMarkup(<TimelineControls away={away} activity="working" runtimeMode="persistent"
      startedAt={startedAt} onJump={() => {}} />)
    expect(html).toContain('role="timer"')
    expect(html).toContain('1 小时 2 分钟 5 秒')
    expect(html.includes('aria-label="返回最新消息"')).toBe(away)
    expect(html.includes('data-working="true"')).toBe(away)
  }
})

test('only working turns animate the jump button while persistent waits keep counting', () => {
  const startedAt = Date.now() - 25_000
  for (const runtimeMode of ['', 'ultra', 'persistent']) {
    for (const [activity, label] of [['working', '运行中'], ['sleeping', '休眠中'], ['question', '等待回答'], [undefined, '']] as const) {
      const html = renderToStaticMarkup(<TimelineControls away activity={activity} runtimeMode={runtimeMode}
        startedAt={startedAt} onJump={() => {}} />)
      expect(html).toContain(`data-working="${activity === 'working'}"`)
      if (activity && runtimeMode === 'persistent') {
        expect(html).toContain(label)
        expect(html).toContain('25 秒')
      } else expect(html).not.toContain('role="timer"')
    }
  }
  const personal = renderToStaticMarkup(<TimelineControls away activity="working" runtimeMode="persistent" personal onJump={() => {}} />)
  expect(personal).toContain('aria-label="回到底部"')
  expect(personal).not.toContain('role="timer"')
  expect(renderToStaticMarkup(<TimelineControls away={false} runtimeMode="persistent" onJump={() => {}} />)).toBe('')
})

test('older devices can report persistent work without inventing an elapsed time', () => {
  const html = renderToStaticMarkup(<TimelineControls away={false} activity="working" runtimeMode="persistent" onJump={() => {}} />)
  expect(html).toContain('运行中')
  expect(html).not.toContain('秒')
})

function event(sequence: number, kind: string, text = '') {
  return create(EventSchema, {sequence: BigInt(sequence), kind, text})
}
function call(id: number, name: string, status = 'running') {
  const sequence = BigInt(id)
  return create(EventSchema, {kind: 'tool.call', sequence, tool: {callSequence: sequence, name, status}})
}
function result(id: number, call: number, status = 'completed') {
  return create(EventSchema, {kind: 'tool.result', sequence: BigInt(id), tool: {callSequence: BigInt(call), status}})
}
function team(id: number, kind: string) {
  return event(id, 'team', JSON.stringify({id: 'worker', name: 'Worker', kind}))
}
function render(events: Event[], state = 'running', pendingQuestions = new Set<bigint>(), contextOperationRunning = false) {
  return renderToStaticMarkup(<TurnProcess turn={create(TurnSchema, {id: 'turn', state})} events={events}
    pendingQuestions={pendingQuestions} contextOperationRunning={contextOperationRunning} conversation="chat"
    report={() => {}} epoch={0} animateInitial={false} onReveal={() => {}} />)
}
function status(html: string) {
  return [...html.matchAll(/class="thinking-status" role="status">([^<]*)</g)].map(match => match[1])
}

test('turn recovery follows attachments, final reply and message actions exactly once', () => {
  for (const files of [false, true]) {
    for (const final of [false, true]) {
      const html = renderToStaticMarkup(<TurnProcess turn={create(TurnSchema, {id: 't', state: 'stopped', continueSequence: 5n})}
        events={[event(1, 'progress', 'started')]} conversation="chat" pendingQuestions={new Set()}
        report={() => {}} epoch={0} animateInitial={false} onReveal={() => {}}
        outputs={files ? [<article key="file">附件</article>] : undefined}
        finalText={final ? '最后一段' : undefined}
        renderFinal={final ? () => <article>最后一段<footer>复制</footer></article> : undefined}
        action={<button>继续</button>} />)
      expect(html.match(/已停止|附件|最后一段|复制|继续/g)).toEqual([
        '已停止', ...(files ? ['附件'] : []), ...(final ? ['最后一段', '复制'] : []), '继续',
      ])
    }
  }
})

test('a failed turn keeps its partial reply and error above the recovery action', () => {
  const html = renderToStaticMarkup(<TurnProcess turn={create(TurnSchema, {id: 't', state: 'failed'})}
    events={[event(1, 'model.partial', '未完成内容')]} conversation="chat" pendingQuestions={new Set()}
    report={() => {}} epoch={0} animateInitial={false} onReveal={() => {}}
    notices={<p>连接中断</p>} action={<button>重新生成回复</button>} />)
  expect(html.match(/未完成内容|连接中断|重新生成回复/g)).toEqual(['未完成内容', '连接中断', '重新生成回复'])
})

test('a hidden wait remains visible through child activity, replay, timeout and a second wait', () => {
  const events = [
    event(1, 'model.start'), event(2, 'reasoning.text', 'plan'), event(3, 'model.end'), event(4, 'progress', 'first'),
    call(5, 'spawn_agent'), team(6, 'started'), result(7, 5), event(8, 'step'), event(9, 'model.start'),
    event(10, 'model.end'), call(11, 'wait_agent'), team(12, 'completed'), result(13, 11), event(14, 'step'),
    event(15, 'model.start'), event(16, 'reasoning.text', 'check'), event(17, 'model.end'), event(18, 'progress', 'again'),
    call(19, 'followup_task'), team(20, 'followup'), result(21, 19), event(22, 'step'),
    event(23, 'model.start'), event(24, 'model.end'), call(25, 'wait_agent'), team(26, 'tool'), team(27, 'result'),
  ]
  const replay = render(structuredClone(events))
  expect(replay).toContain('协作中')
  expect(replay).not.toContain('wait_agent')
  expect(status(replay)).toEqual(['正在等待子代理'])
  events.push(result(28, 25, 'failed'))
  expect(render(events)).toContain('wait_agent')
  expect(status(render(events))).toEqual(['正在思考'])
  events.push(event(29, 'step'), event(30, 'model.start'), event(31, 'model.end'), call(32, 'list_agents'))
  expect(status(render(events))).toEqual(['正在执行'])
  events.push(result(33, 32), event(34, 'step'), event(35, 'model.start'), event(36, 'model.end'),
    call(37, 'wait_agent'), team(38, 'completed'))
  expect(status(render(events))).toEqual(['正在等待子代理'])
  events.push(result(39, 37), event(40, 'step'), event(41, 'model.start'))
  expect(status(render(events))).toEqual(['正在思考'])
  for (const state of ['queued', 'stopping', 'completed', 'failed', 'stopped', 'interrupted']) {
    expect(status(render(events, state))).toEqual([])
  }
})

test('parallel calls resolve by sequence and a new model step or resume drops stale calls', () => {
  const events = [call(1,'read'), call(2,'wait_agent'), call(3,'wait_agent'), result(4,3), team(5,'message')]
  expect(status(render(events))).toEqual(['正在等待子代理'])
  events.push(result(6,2,'failed'))
  expect(status(render(events))).toEqual(['正在执行'])
  for (const boundary of ['step', 'model.start', 'resume']) {
    expect(status(render([...events, event(7, boundary), call(8,'read','completed')]))).toEqual(['正在思考'])
  }
  events.push(result(7,1), call(8,'subagent_task'))
  expect(status(render(events))).toEqual(['正在等待子代理'])
})

test('an automatic join is distinct from background collaboration and ends on resume', () => {
  const events = [team(1, 'started'), event(2, 'model.start')]
  expect(status(render(events))).toEqual(['正在思考'])
  events.push(event(3, 'task.wait'), team(4, 'message'))
  expect(status(render(events))).toEqual(['正在等待子代理'])
  for (const kind of ['task.wait_end', 'resume', 'model.start']) {
    expect(status(render([...events, event(5, kind)]))).toEqual(['正在思考'])
  }
  expect(status(render(events, 'stopped'))).toEqual([])
})

test('live content, retries, blocking questions and context operations own their status', () => {
  const events = [event(1,'model.start'), event(2,'reasoning.preview','{"active":true,"text":"preview"}')]
  expect(status(render(events))).toEqual(['正在思考'])
  expect(status(render([...events, event(3,'task.wait')]))).toEqual(['正在等待子代理'])
  expect(status(render([...events, event(3,'runtime','{"phase":"verifying"}')]))).toEqual(['正在复验'])
  expect(status(render(events,'stopping'))).toEqual([])
  expect(status(render([...events, event(3,'text.delta','answer')]))).toEqual([])
  events.push(event(4,'reasoning.summary','summary'), event(5,'model.end'), event(6,'progress','next'))
  expect(status(render(events))).toEqual(['正在思考'])
  for (const scope of ['main', 'task']) {
    const retry = event(7,'model.retry',JSON.stringify({scope,scope_id:'worker',attempt:1,limit:2}))
    const html = render([...events, retry])
    expect(html).toContain('正在重试')
    expect(status(html)).toEqual([])
  }
  const question = '[{"id":"q","text":"input"}]'
  const pending = new Set([7n])
  expect(status(render([...events,event(7,'question',question)],'running',pending))).toEqual([])
  expect(status(render([...events,event(7,'question.async',question)],'running',pending))).toEqual(['正在思考'])
  expect(status(render(events,'running',pending,true))).toEqual([])
  const operation = {action: 'compress', state: 'running', startedAt: 0n, finishedAt: 0n}
  expect(renderToStaticMarkup(<ContextOperationStatus operation={operation} />)).toContain('class="thinking-status">正在压缩上下文')
  expect(renderToStaticMarkup(<ContextOperationStatus operation={operation} retry="正在重试" />)).not.toContain('thinking-status')
})

test('verification replaces a draft and is not repeated inside the activity group', () => {
  const events = [event(1,'text.delta','draft'),event(2,'model.end'),event(3,'runtime','{"phase":"verifying"}'),team(4,'started')]
  const html = render(events)
  expect(status(html)).toEqual(['正在复验'])
  expect(html.match(/正在复验/g)).toHaveLength(1)
  expect(render(events,'completed')).not.toContain('正在复验')
  events.push(event(5,'runtime','{"phase":"waiting","detail":"check later","wake_at":1000000}'))
  expect(render(events).match(/check later/g)).toHaveLength(1)
  expect(status(render(events))).toEqual(['等待中'])
  events.push(event(6,'runtime','{"phase":"running"}'), event(7,'model.start'))
  expect(status(render(events))).toEqual(['正在思考'])
})

test('child tool execution takes precedence over text retained until the step is confirmed', () => {
  const rows = ['started','delta','tool','message','result','progress','completed'].map((kind,i)=>({
    sequence: BigInt(i+1), text: JSON.stringify({kind, id:'child', name:'Child', text:'content', step:1, round:1, tool:'read',call_id:'call'}),
  }))
  function child(length: number) {
    const [{events,turn}] = taskRounds(rows.slice(0,length),'child',true)
    return status(render(events,turn.state))
  }
  expect(child(1)).toEqual(['正在思考'])
  expect(child(2)).toEqual([])
  expect(child(4)).toEqual(['正在执行'])
  expect(child(6)).toEqual(['正在思考'])
  expect(child(7)).toEqual([])
})

test('child compaction and retry events end independently of retained chat content', () => {
  const rows = ['started', 'context.compact', 'context.compact_end', 'model.retry', 'model.retry_end'].map((kind, i) => ({
    sequence: BigInt(i+1), text: JSON.stringify({kind, id:'child', name:'Child', round:1,
      text:kind==='model.retry' ? '{"attempt":1,"limit":3,"delay_ms":1000}' : ''}),
  }))
  function child(length: number) {
    const [{events,turn}] = taskRounds(rows.slice(0,length),'child',true)
    return render(events,turn.state)
  }
  expect(status(child(2))).toEqual(['正在压缩上下文'])
  expect(status(child(3))).toEqual(['正在思考'])
  expect(child(4)).toContain('正在重试（1/3）')
  expect(status(child(4))).toEqual([])
  expect(status(child(5))).toEqual(['正在思考'])
})

test('document recognition, built-in PDF fallback and speech have distinct tool labels', () => {
  for (const [name, category, active, summary] of [
    ['document_ocr', 'document', '正在识别文档', '识别了文档'],
    ['pdf_read', 'pdf', '正在读取 PDF', '使用了内置 PDF 备用工具'],
    ['speech_generate', 'speech', '正在合成语音', '合成了语音'],
  ]) {
    const tool = call(1, name)
    tool.tool!.category = category
    expect(status(render([tool]))).toEqual([active])
    expect(render([tool, result(2, 1)])).toContain(summary)
  }
})
