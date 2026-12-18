import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { renderToStaticMarkup } from 'react-dom/server'
import { EventSchema, GetTimelineResponseSchema, TurnMode, TurnSchema, type Event } from './src/rpc/cloud/v1/conversations_pb'
import { taskRounds } from './src/task-transcript'

const {TurnProcess, ContextOperationStatus, TimelineControls, planCandidateId, PlanCompletion, PlanPrompt} = await (async () => {
  // The browser RPC client resolves its base URL at import time.
  const location = Object.getOwnPropertyDescriptor(globalThis, 'location')
  Object.defineProperty(globalThis, 'location', {value: new URL('http://localhost'), configurable: true})
  try { return await import('./src/agent-timeline') }
  finally {
    if (location) Object.defineProperty(globalThis, 'location', location)
    else Reflect.deleteProperty(globalThis, 'location')
  }
})()

test('only the latest completed plan reply can be converted, independently of regeneration', () => {
  const turn = {id: 'latest', mode: TurnMode.PLAN, state: 'completed'}
  const reply = {id: 'reply', turnId: turn.id, role: 'assistant', text: '# 网页方案\n- 支持触屏'}
  const timeline = {
    planMode: true, turns: [turn, {...turn, id: 'previous'}],
    messages: [{...reply, id: 'older', turnId: 'previous'}, reply],
  }
  expect(planCandidateId(create(GetTimelineResponseSchema, timeline))).toBe('reply')
  for (const change of [
    {planMode: false}, {pendingPlan: {id: 'pending'}}, {turns: []}, {messages: []},
    {messages: [...timeline.messages, {role: 'user', text: '修改方案'}]},
    {turns: [{...turn, id: 'newer'}, ...timeline.turns]},
    ...['queued', 'running', 'stopping', 'failed', 'stopped', 'interrupted'].map(state => ({turns: [{...turn, state}]})),
    ...[TurnMode.EXECUTION, TurnMode.UNSPECIFIED].map(mode => ({turns: [{...turn, mode}]})),
    ...[{role: 'user'}, {text: '  \n'}, {turnId: ''}, {attachment: {name: 'a.txt'}}, {proposal: {markdown: reply.text}}]
      .map(fields => ({messages: [{...reply, ...fields}]})),
  ]) {
    expect(planCandidateId(create(GetTimelineResponseSchema, {...timeline, ...change}))).toBeUndefined()
  }
})

test('a converted reply offers the usual approval actions before execution', () => {
  const timeline = create(GetTimelineResponseSchema, {
    planMode: true, turns: [{id: 't', mode: TurnMode.PLAN, state: 'completed'}],
    messages: [{id: 'reply', turnId: 't', role: 'assistant', text: '正文', proposal: {markdown: '正文'}}],
    pendingPlan: {id: 'reply', state: 'pending'},
  })
  expect(planCandidateId(timeline)).toBeUndefined()
  const html = renderToStaticMarkup(<PlanPrompt pendingId={timeline.pendingPlan?.id} enabled={timeline.planMode}
    approve={() => {}} revise={() => {}} discard={() => {}} resume={() => {}} />)
  expect(html.match(/是，实施此计划|修改方案|跳过/g)).toEqual(['是，实施此计划', '修改方案', '跳过'])
})

test('only plan approval and recovery stay in the composer', () => {
  function prompt(state: string, pendingId?: string, enabled = true) {
    return renderToStaticMarkup(<PlanPrompt approved={{id: 'plan', state, summary: '执行摘要'}} pendingId={pendingId} enabled={enabled}
      approve={() => {}} revise={() => {}} discard={() => {}} resume={() => {}} />)
  }
  for (const state of ['running', 'completed', 'discarded']) expect(prompt(state)).toBe('')
  expect(prompt('running', 'next')).toContain('是，实施此计划')
  expect(prompt('paused', 'next', false)).toMatch(/class="plan-approve"[^>]*disabled/)
  expect(prompt('completed', 'next')).not.toContain('执行摘要')
  for (const [state, title] of [['paused', '计划已暂停'], ['blocked', '计划受阻']]) {
    const html = prompt(state)
    expect(html).toContain(title)
    expect(html).toContain('执行摘要')
    expect(html).toContain('继续实施')
    expect(prompt(state, undefined, false)).not.toContain('disabled')
    expect(html).toContain('放弃计划')
  }
  const completion = renderToStaticMarkup(<PlanCompletion />)
  expect(completion).toContain('计划已完成')
  expect(completion).not.toMatch(/plan-prompt|button/)
})

test('plan execution shares a single timer with persistent mode and preserves wait states', () => {
  for (const runtimeMode of ['', 'ultra', 'persistent']) {
    for (const [activity, label] of [['working', '正在实施计划'], ['sleeping', '休眠中'], ['question', '等待回答']] as const) {
      const html = renderToStaticMarkup(<TimelineControls away={false} planRunning activity={activity}
        runtimeMode={runtimeMode} startedAt={Date.now() - 32_000} onJump={() => {}} />)
      expect(html.match(/role="timer"/g)).toHaveLength(1)
      expect(html).toContain(label)
      expect(html).toContain('32 秒')
      expect(html.includes('lucide-infinity')).toBe(runtimeMode === 'persistent')
      expect(html.includes('lucide-lightbulb')).toBe(runtimeMode !== 'persistent')
    }
  }
  const older = renderToStaticMarkup(<TimelineControls away planRunning activity="working" onJump={() => {}} />)
  expect(older).toContain('aria-label="返回最新消息"')
  expect(older).toContain('正在实施计划')
  expect(older).not.toContain('秒')
  expect(renderToStaticMarkup(<TimelineControls away={false} planRunning onJump={() => {}} />)).toBe('')
  expect(renderToStaticMarkup(<TimelineControls away={false} personal planRunning activity="working" onJump={() => {}} />)).toBe('')
})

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

function renderSteered(events: Event[], state = 'running') {
  const steeringMessages = new Map([
    ['send-b', <article>引导乙</article>],
    ['send-a', <><article>引导甲</article><article>附件甲</article></>],
  ])
  return renderToStaticMarkup(<TurnProcess turn={create(TurnSchema, {id: 'turn', state})} events={events}
    steeringMessages={steeringMessages} conversation="chat" pendingQuestions={new Set()}
    report={() => {}} epoch={0} animateInitial={false} onReveal={() => {}} />)
}

test('steering batches split tool groups in send order without breaking result matching', () => {
  const html = renderSteered([
    event(1, 'progress', '已开始'), call(2, 'read'), event(3, 'steer', 'send-a'), result(4, 2, 'failed'),
    call(5, 'write'), event(6, 'steer', 'send-b'), event(7, 'progress', '已完成'),
  ])
  expect(html.match(/class="tool-group"/g)).toHaveLength(2)
  expect(html.match(/已开始|已调用 read|失败|引导甲|附件甲|已调用 write|引导乙|已完成/g))
    .toEqual(['已开始', '已调用 read', '失败', '引导甲', '附件甲', '已调用 write', '引导乙', '已完成'])
  expect(html).not.toContain('send-')
})

test('steering alone makes a fold available and stays inside it after the turn ends', () => {
  const events = [event(1, 'steer', 'send-a'), event(2, 'steer', 'send-b')]
  expect(renderSteered(events).match(/引导甲|附件甲|引导乙/g)).toEqual(['引导甲', '附件甲', '引导乙'])
  for (const state of ['completed', 'failed', 'stopped', 'interrupted']) {
    const html = renderSteered(events, state)
    expect(html).toContain('aria-expanded="false"')
    expect(html).not.toMatch(/引导甲|附件甲|引导乙/)
  }
})

test('unloaded steering batches render no placeholder and do not split tools', () => {
  const missing = event(2, 'steer', 'missing-key')
  expect(renderSteered([missing])).not.toMatch(/aria-expanded|missing-key|引导/)
  expect(renderSteered([call(1, 'read'), missing, call(3, 'write')]).match(/class="tool-group"/g)).toHaveLength(1)
  expect(render([missing])).not.toMatch(/aria-expanded|missing-key/)
})

test('steering preserves late step progress placement and live previews', () => {
  const events = [
    event(1, 'step'), event(2, 'steer', 'send-a'), call(3, 'read'),
    event(4, 'steer', 'send-b'), event(5, 'step.text', '读取前'),
  ]
  expect(renderSteered(events).match(/引导甲|读取前|已调用 read|引导乙/g)).toEqual(['引导甲', '读取前', '已调用 read', '引导乙'])
  const preview = [event(6, 'model.start'), event(7, 'reasoning.preview', '{"active":true,"text":"思考预览。"}'), event(8, 'steer', 'send-a')]
  expect(renderSteered(preview)).toContain('思考预览')
  const draft = [event(9, 'text.delta', '回复草稿。'), event(10, 'steer', 'send-b')]
  expect(renderSteered(draft)).toContain('回复草稿')
})

test('plan updates render ordered read-only steps without replacing tool details', () => {
  const snapshot = event(2, 'plan', JSON.stringify({explanation: '内部说明', plan: [
    {step: '检查工作区', status: 'completed'},
    {step: '实现 <组件>', status: 'in_progress'},
    {step: '验证布局', status: 'pending'},
  ]}))
  const events = [call(1, 'update_plan'), snapshot, result(3, 1), call(4, 'update_plan'), result(5, 4, 'failed')]
  const html = render(events)
  expect(html).toMatch(/<ol[^>]*aria-label="执行清单"/)
  const steps = [...html.matchAll(/<li[^>]*data-status="([^"]+)"/g)].map(match => match[1])
  expect(steps).toEqual(['completed', 'in_progress', 'pending'])
  expect(html.match(/已调用 update_plan|检查工作区|实现 &lt;组件&gt;|验证布局|失败/g))
    .toEqual(['已调用 update_plan', '检查工作区', '实现 &lt;组件&gt;', '验证布局', '已调用 update_plan', '失败'])
  expect(html).not.toMatch(/更新执行清单|内部说明|checkbox/)
  expect(html).toContain('data-live="true"')
  expect(render(events, 'stopping')).not.toContain('data-live="true"')
})

test('only the latest valid checklist is open on replay and older summaries count their own steps', () => {
  const events = [
    event(1, 'plan', '{"plan":[{"step":"最初任务","status":"pending"}]}'),
    event(2, 'plan', '{"plan":[{"step":"早期任务","status":"completed"},{"step":"后续任务","status":"in_progress"}]}'),
    event(3, 'plan', '{"plan":[{"step":"当前任务","status":"in_progress"}]}'),
    event(4, 'plan', '{"plan":[]}'),
  ]
  const html = render(structuredClone(events))
  expect(html.match(/<button[^>]*aria-expanded="false"/g)).toHaveLength(2)
  expect(html.replace(/<[^>]*>|\s/g, '').match(/执行清单0\/1|执行清单1\/2|当前任务|更新执行清单/g))
    .toEqual(['执行清单0/1', '执行清单1/2', '当前任务', '更新执行清单'])
  expect(html).not.toMatch(/最初任务|早期任务|后续任务/)
  expect(html.match(/data-live="true"/g)).toHaveLength(1)
  expect(render(events, 'completed')).not.toContain('当前任务')
})

test('empty or malformed plan events keep the compact activity fallback', () => {
  for (const text of ['', '{}', '{"plan":null}', '{"plan":[]}', '{"plan":[null]}', '{"plan":[{"step":42}]}',
    '{"plan":[{"step":" ","status":"pending"}]}', '{"plan":[{"step":"测试","status":"bad-data"}]}', '{"plan":"bad-data"}', 'bad-data']) {
    const html = render([event(1, 'plan', text)])
    expect(html).toContain('更新执行清单')
    expect(html).not.toMatch(/aria-label="执行清单"|bad-data/)
  }
})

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
