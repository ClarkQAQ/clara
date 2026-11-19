import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer as httpServer } from 'node:http'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { chromium, firefox } from 'playwright'
import { controlWorkspaceConnection, interruptTimelineOnReload } from './verify-conversation-activity.mjs'

const root = fileURLToPath(new URL('..', import.meta.url))
const dir = await mkdtemp(join(tmpdir(), 'clara-replies-'))
const prefix = '## 流式标题\n\n前缀 👨'
const emoji = '👨‍👩‍👧‍👦'
const full = prefix + '‍👩‍👧‍👦\n\n' + '中文 **正文**。'.repeat(200) + '\n\n最终标记'
const summary = '原生上游摘要'
const upstream = httpServer(async (request, response) => {
  const chunks = []
  for await (const chunk of request) chunks.push(chunk)
  const payload = JSON.parse(Buffer.concat(chunks))
  const input = payload.input?.findLast?.(item => item.role === 'user')
  const prompt = JSON.stringify(input ?? '')
  const answer = prompt.includes('无摘要') ? '普通完整回复' : full
  const emit = (type, fields) => {
    if (!response.destroyed) response.write('data: ' + JSON.stringify({type, ...fields}) + '\n\n')
  }
  response.writeHead(200, {'Content-Type': 'text/event-stream'})
  emit('response.created', {response: {id: 'resp_fixture', object: 'response', status: 'in_progress', output: []}})
  await delay(550)
  const residentCall = 'call_resident_reply'
  const residentSent = payload.input?.some(item => item.type === 'function_call_output' && item.call_id === residentCall)
  if (prompt.includes('主 Agent 无摘要') || residentSent) {
    const output = []
    if (!residentSent) {
      const call = {id: 'fc_resident_reply', type: 'function_call', call_id: residentCall, name: 'message_send',
        status: 'completed', arguments: JSON.stringify({channel: 'web', text: '普通完整回复'})}
      emit('response.output_item.added', {item: {...call, status: 'in_progress', arguments: ''}, output_index: 0})
      emit('response.output_item.done', {item: call, output_index: 0})
      output.push(call)
    }
    emit('response.completed', {response: {id: 'resp_fixture', object: 'response', status: 'completed', output,
      usage: {input_tokens: 5, output_tokens: 10, total_tokens: 15}}})
    response.end()
    return
  }
  if (prompt.includes('正文')) {
    const text = '正文思考内容'
    const reason = {id: 'rs_content', type: 'reasoning', status: 'completed',
      summary: prompt.includes('替换') ? [{type: 'summary_text', text: summary}] : [],
      content: [{type: 'reasoning_text', text}]}
    if (!prompt.includes('结束帧')) {
      emit('response.output_item.added', {item: {...reason, status: 'in_progress', content: [], summary: []}, output_index: 0})
      if (prompt.includes('替换')) {
        emit('response.reasoning_summary_text.delta', {item_id: reason.id, summary_index: 0, delta: summary})
        await delay(1500)
      }
      const delta = {item_id: reason.id, content_index: 0, sequence_number: 10, delta: '正文思考'}
      emit('response.reasoning_text.delta', delta)
      emit('response.reasoning_text.delta', delta)
      await delay(prompt.includes('重连') || prompt.includes('停止') ? 3000 : 1500)
      emit('response.reasoning_text.delta', {...delta, sequence_number: 11, delta: '内容'})
      await delay(250)
      emit('response.reasoning_text.done', {item_id: reason.id, content_index: 0, text})
      emit('response.output_item.done', {item: reason, output_index: 0})
    }
    const message = {id: 'msg_content', type: 'message', role: 'assistant', status: 'completed',
      content: [{type: 'output_text', text: '思考验证完成', annotations: []}]}
    emit('response.output_item.added', {item: {...message, content: []}, output_index: 1})
    emit('response.output_text.delta', {item_id: message.id, delta: '思考验证完成'})
    emit('response.output_item.done', {item: message, output_index: 1})
    emit('response.completed', {response: {id: 'resp_content', object: 'response', status: 'completed',
      output: [reason, message], usage: {input_tokens: 5, output_tokens: 10, total_tokens: 15}}})
    response.end()
    return
  }
  const reason = {id: 'rs_fixture', type: 'reasoning', status: 'completed', summary: [{type: 'summary_text', text: summary}]}
  if (!prompt.includes('结束帧') && !prompt.includes('无摘要')) {
    const fragmented = prompt.includes('分块') || prompt.includes('摘要停止')
    emit('response.output_item.added', {item: {...reason, status: 'in_progress', summary: []}, output_index: 0})
    const delta = {item_id: reason.id, summary_index: 0, sequence_number: 1, delta: fragmented ? '原生' : summary}
    emit('response.reasoning_summary_text.delta', delta)
    emit('response.reasoning_summary_text.delta', delta)
    if (fragmented) {
      await delay(prompt.includes('重连') || prompt.includes('摘要停止') ? 2600 : 750)
      emit('response.reasoning_summary_text.delta', {...delta, sequence_number: 2, delta: '上游摘要'})
      await delay(1000)
    }
    emit('response.output_item.done', {item: reason, output_index: 0})
    if (fragmented) await delay(550)
  }
  const message = {id: 'msg_fixture', type: 'message', role: 'assistant', status: 'completed',
    content: [{type: 'output_text', text: answer, annotations: []}]}
  emit('response.output_item.added', {item: {...message, status: 'in_progress', content: []}, output_index: 1})
  if (prompt.includes('分块') || prompt.includes('停止')) {
    emit('response.output_text.delta', {item_id: message.id, delta: prefix})
    await delay(prompt.includes('重连') ? 2600 : prompt.includes('停止') ? 1600 : 900)
    emit('response.output_text.delta', {item_id: message.id, delta: answer.slice(prefix.length)})
    await delay(350)
  } else {
    emit('response.output_text.delta', {item_id: message.id, delta: answer})
  }
  emit('response.output_item.done', {item: message, output_index: 1})
  emit('response.completed', {response: {id: 'resp_fixture', object: 'response', status: 'completed',
    output: prompt.includes('无摘要') ? [message] : [reason, message],
    usage: {input_tokens: 5, output_tokens: 10, total_tokens: 15}}})
  response.end()
})
await new Promise(resolve => upstream.listen(0, '127.0.0.1', resolve))
const port = await new Promise(resolve => {
  const listener = createServer().listen(0, '127.0.0.1', () => {
    const port = listener.address().port
    listener.close(() => resolve(port))
  })
})
const base = 'http://127.0.0.1:' + port
const binary = process.env.CLARA_TEST_BINARY
const app = spawn(binary || 'go', binary ? ['server'] : ['run', '.', 'server'], {
  cwd: root, detached: true, stdio: ['ignore', 'ignore', 'inherit'],
  env: {...process.env, LISTEN: '127.0.0.1:' + port, DATA_ROOT: dir, DATABASE_URL: '', WEB_ROOT: resolve(root, 'web/dist'),
    ACCOUNT_REGISTRATION: 'true', MODEL_DEMO: 'false', MODEL: 'reply-fixture', MODEL_PROTOCOL: 'responses',
    MODEL_ENDPOINT: 'http://127.0.0.1:' + upstream.address().port + '/v1', MODEL_API_KEY: 'fixture',
    SECRETS_CONFIG_KEY: Buffer.alloc(32).toString('base64')},
})

try {
  let ready = false
  for (let i = 0; i < 80 && !ready; i++) {
    try { ready = (await fetch(base)).ok } catch {}
    if (!ready) await delay(250)
  }
  assert(ready, 'native fixture server did not start')
  for (const [engine, driver] of [['chromium', chromium], ['firefox', firefox]]) {
    const browser = await driver.launch()
    try {
      for (const mobile of [false, true]) {
        const name = engine + (mobile ? '-mobile' : '-desktop')
        const context = await browser.newContext({hasTouch: mobile, reducedMotion: mobile ? 'reduce' : 'no-preference',
          viewport: mobile ? {width: 390, height: 844} : {width: 1440, height: 900}})
        try {
          const page = await context.newPage()
          page.setDefaultTimeout(8000)
          await controlWorkspaceConnection(page)
          const button = label => page.getByRole('button', {name: label, exact: true})
          const draft = page.locator('[data-streaming-reply]').last()
          const thinking = page.getByRole('status').filter({hasText: '正在思考'})
          const execution = page.getByRole('region', {name: '执行过程'}).last()
          const chatInput = page.getByRole('textbox', {name: '发送消息'})
          const send = async text => {
            await chatInput.fill(text)
            await button('发送消息').click()
          }
          const checkThinking = async (turn, text = summary) => {
            const row = turn.locator('.reasoning-summary summary')
            const content = turn.getByText(text, {exact: true})
            await row.waitFor()
            assert.equal(await turn.locator('.reasoning-summary[open]').count(), 0)
            assert.equal(await content.isVisible(), false)
            await row.click()
            await content.waitFor()
            assert.equal(await content.count(), 1)
            await row.press('Enter')
            await content.waitFor({state: 'hidden'})
          }
          await page.goto(base)
          await button('没有账号？注册').click()
          await page.getByLabel('邮箱').fill(name + '@test.example')
          await page.getByLabel('密码').fill('reply-fixture-password')
          await button('注册').click()
          await page.getByRole('textbox', {name: '交给 Clara'}).fill('验证分块')
          await button('发送消息').click()
          await thinking.waitFor()
          assert.equal(await thinking.evaluate(node => getComputedStyle(node).animationName), mobile ? 'none' : 'thinking-wave')
          const liveSummary = execution.locator('.reasoning-summary')
          const summaryContent = liveSummary.getByLabel('思考内容')
          await summaryContent.getByText(mobile ? '原生' : '原', {exact: true}).waitFor()
          assert.equal(await liveSummary.evaluate(node => node.open), true)
          await liveSummary.locator('summary').click()
          await page.waitForFunction(async expected => {
            const id = new URLSearchParams(location.hash.slice(1)).get('chat')
            const response = await fetch('/api/rpc/clara.v1.CloudService/GetTimeline', {
              method: 'POST',
              headers: {'content-type': 'application/json', 'connect-protocol-version': '1',
                authorization: 'Bearer ' + localStorage.getItem('clara-session')},
              body: JSON.stringify({id}),
            })
            const {process} = await response.json()
            const previews = process?.filter(event => event.kind === 'reasoning.preview')
            return previews?.length === 1 && JSON.parse(previews[0].text).active && JSON.parse(previews[0].text).text === expected
          }, summary, {polling: 100})
          assert.equal(await liveSummary.evaluate(node => node.open), false)
          assert.equal(await thinking.count(), 1)
          await liveSummary.locator('summary').press('Enter')
          if (!mobile) await summaryContent.getByText('原生上游摘', {exact: true}).waitFor()
          await liveSummary.locator('summary').getByText('思考', {exact: true}).waitFor()
          assert.equal(await liveSummary.evaluate(node => node.open), false)
          await draft.getByText('流式标题').waitFor()
          assert.equal(await thinking.count(), 0)
          const firstDraft = await draft.textContent()
          assert(mobile || !firstDraft?.includes('前缀 👨') || firstDraft.includes('前缀 ' + emoji), 'the first chunk must hold an unfinished emoji')
          await page.waitForFunction(() => document.querySelector('.ordinary-message.theirs')?.textContent.includes('最终标记'))
          await draft.waitFor({state: 'hidden'})
          assert.equal(await page.getByText('最终标记', {exact: true}).count(), 1)
          assert.equal(await page.getByText('前缀 ' + emoji, {exact: true}).count(), 1)
          const elapsed = execution.getByRole('button', {name: /^用时/})
          assert.equal(await elapsed.getAttribute('aria-expanded'), 'false')
          await elapsed.click()
          await checkThinking(execution)
          const fold = await execution.locator('.reasoning-summary summary').evaluate(async row => {
            const group = row.parentElement
            const pause = milliseconds => new Promise(resolve => setTimeout(resolve, milliseconds))
            const measure = () => group.getBoundingClientRect().height
            const closed = measure()
            row.click()
            await pause(72)
            const opening = measure()
            await pause(165)
            const open = measure()
            row.click()
            await pause(72)
            const closing = measure()
            await pause(165)
            return {closed, opening, open, closing, settled: measure()}
          })
          assert(fold.open > fold.closed)
          assert.equal(fold.settled, fold.closed)
          if (mobile) {
            assert.equal(fold.opening, fold.open)
            assert.equal(fold.closing, fold.closed)
          } else {
            assert(fold.opening > fold.closed && fold.opening < fold.open, 'fold must grow between frames')
            assert(fold.closing > fold.closed && fold.closing < fold.open, 'fold must shrink between frames')
          }

          await page.evaluate(() => {
            window.sawPartialReply = false
            window.sawFadingText = false
            const observer = new MutationObserver(() => {
              for (const node of document.querySelectorAll('[data-streaming-reply]')) {
                const text = node.textContent
                if (node.querySelector('.reply-reveal')) window.sawFadingText = true
                if (text.includes('中文') && !text.includes('最终标记')) {
                  window.sawPartialReply = true
                }
              }
              if (window.sawPartialReply && window.sawFadingText) observer.disconnect()
            })
            observer.observe(document.querySelector('.chat-content'), {subtree: true, childList: true, characterData: true})
          })
          await send('验证结束帧')
          await thinking.waitFor()
          await page.waitForFunction(() => document.querySelectorAll('.ordinary-message.theirs').length === 2 &&
            [...document.querySelectorAll('.ordinary-message.theirs')].at(-1).textContent.includes('最终标记'))
          await draft.waitFor({state: 'hidden'})
          assert.equal(await page.evaluate(() => window.sawPartialReply), !mobile, 'reduced motion must display received text immediately')
          assert.equal(await page.evaluate(() => window.sawFadingText), !mobile, 'only animated playback should fade newly revealed text')
          await execution.getByRole('button', {name: /^用时/}).click()
          await checkThinking(execution)
          let legacyRead = false
          await page.route('**/GetTimeline', async route => {
            const response = await route.fetch()
            const json = await response.json()
            json.process = json.process?.map(event => {
              if (event.kind !== 'reasoning.text') return event
              legacyRead = true
              return {...event, kind: 'reasoning.summary'}
            })
            await route.fulfill({response, json})
          }, {times: 1})
          await page.reload()
          await page.getByText('最终标记', {exact: true}).last().waitFor()
          assert(legacyRead, 'legacy reasoning events must be tested')
          assert.equal(await draft.count(), 0)
          await execution.getByRole('button', {name: /^用时/}).click()
          await checkThinking(execution)

          await send('验证分块重连')
          await execution.locator('.reasoning-summary[open]').getByText(mobile ? '原生' : '原', {exact: true}).waitFor()
          const reconnect = page.getByText('正在重新连接…', {exact: true})
          await interruptTimelineOnReload(page)
          await page.reload()
          await reconnect.waitFor()
          await reconnect.waitFor({state: 'hidden'})
          await execution.locator('.reasoning-summary[open]').getByText(mobile ? '原生' : '原', {exact: true}).waitFor()
          const timeline = page.locator('.timeline')
          await timeline.evaluate(node => {node.scrollTop = 0})
          await button('返回最新消息').waitFor()
          await page.waitForFunction(() => document.querySelectorAll('.ordinary-message.theirs').length === 3 &&
            [...document.querySelectorAll('.ordinary-message.theirs')].at(-1).textContent.includes('最终标记'))
          assert.equal(await timeline.evaluate(node => node.scrollTop), 0)
          const jump = await timeline.evaluate(async node => {
            document.querySelector('.jump-latest').click()
            const immediate = node.scrollTop
            await new Promise(resolve => setTimeout(resolve, 90))
            const moving = node.scrollTop
            await new Promise(resolve => setTimeout(resolve, 180))
            const target = node.scrollHeight - node.clientHeight
            return {immediate, moving, target, final: node.scrollTop}
          })
          assert(Math.abs(jump.final - jump.target) < 2)
          if (mobile) assert(Math.abs(jump.immediate - jump.target) < 2)
          else assert(jump.immediate < jump.moving && jump.moving < jump.target, 'latest button must animate scroll position')

          await send('验证停止')
          await thinking.waitFor()
          await draft.waitFor()
          if (!mobile) {
            const liveReply = page.locator('.turn-progress[data-streaming-reply]')
            const turnId = await liveReply.getAttribute('data-timeline-turn')
            assert(turnId, '流式回复应关联到同一轮次')
            await page.waitForFunction(turnId => {
              const mark = document.querySelector(`.turn-navigation [data-turn-id="${CSS.escape(turnId)}"]`)
              return mark?.getAttribute('aria-label') === '跳到第 4 轮' && mark.hasAttribute('data-visible')
            }, turnId)
          }
          await button('停止回复').click()
          await execution.getByText(/已停止/).waitFor()
          await draft.waitFor({state: 'hidden'})
          assert.equal(await thinking.count(), 0)

          await send('验证摘要停止')
          await execution.locator('.reasoning-summary[open]').getByText(mobile ? '原生' : '原', {exact: true}).waitFor()
          await button('停止回复').click()
          await execution.getByText(/已停止/).waitFor()
          assert.equal(await execution.locator('.reasoning-summary').count(), 0)

          await send('验证无摘要')
          await page.getByText('普通完整回复', {exact: true}).waitFor()
          assert.equal(await execution.getByRole('button', {name: /^用时/}).count(), 0)
          const layout = await timeline.evaluate(node => ({
            trailingSpace: parseFloat(node.querySelector('.chat-content').style.getPropertyValue('--history-trailing-space')),
            top: getComputedStyle(document.querySelector('.topbar'), '::before').backgroundImage,
            bottom: getComputedStyle(node.parentElement, '::after').backgroundImage,
            composer: getComputedStyle(document.querySelector('.chat-input .composer')).backgroundImage,
          }))
          assert(layout.trailingSpace >= 64 && layout.trailingSpace <= 180)
          assert([layout.top, layout.bottom, layout.composer].every(value => value.includes('linear-gradient')))
          const checkContent = async () => {
            await draft.waitFor({state: 'hidden'})
            await execution.getByRole('button', {name: /^用时/}).click()
            await checkThinking(execution, '正文思考内容')
          }
          const waitContentAnswer = count => page.waitForFunction(expected =>
            [...document.querySelectorAll('.ordinary-message.theirs')].filter(node => node.querySelector('.bubble')?.textContent.trim() === '思考验证完成').length === expected, count)
          await send('验证正文替换摘要')
          await summaryContent.getByText(mobile ? summary : '原生上游摘', {exact: true}).waitFor()
          await summaryContent.getByText(mobile ? '正文思考' : '正文思', {exact: true}).waitFor()
          assert(!(await summaryContent.textContent()).includes(summary), 'content must replace the summary')
          await waitContentAnswer(1)
          await checkContent()
          await page.reload()
          await page.getByText('思考验证完成', {exact: true}).waitFor()
          await checkContent()

          await send('验证正文重连')
          await summaryContent.getByText(mobile ? '正文思考' : '正文思', {exact: true}).waitFor()
          await interruptTimelineOnReload(page)
          await page.reload()
          await reconnect.waitFor()
          await reconnect.waitFor({state: 'hidden'})
          await summaryContent.getByText(mobile ? '正文思考' : '正文思', {exact: true}).waitFor()
          await waitContentAnswer(2)
          await checkContent()

          await send('验证正文停止')
          await summaryContent.getByText(mobile ? '正文思考' : '正文思', {exact: true}).waitFor()
          await button('停止回复').click()
          await execution.getByText(/已停止/).waitFor()
          assert.equal(await execution.locator('.reasoning-summary').count(), 0)

          await send('验证正文结束帧')
          await waitContentAnswer(3)
          await checkContent()
          await button('聊天选项').click()
          await button('进入计划模式').click()
          await page.locator('.composer-plan-mode').waitFor()
          await send('计划模式验证结束帧')
          const plan = page.getByRole('region', {name: '计划过程'}).last()
          await checkThinking(plan)
          assert.equal(await plan.getByRole('button', {name: /^用时/}).count(), 0)

          if (mobile) await button('展开导航').click()
          await button('Clara').click()
          const clara = page.locator('.clara-chat')
          await clara.waitFor()
          await clara.evaluate(node => {
            const observer = new MutationObserver(() => {
              const message = node.querySelector('[data-live-message] .message-content')
              if (!message?.textContent.includes('普通完整回复')) return
              window.claraArrivalAnimation = getComputedStyle(message).animationName
              observer.disconnect()
            })
            observer.observe(node, {subtree: true, childList: true, attributes: true})
          })
          await send('主 Agent 无摘要')
          await clara.getByText('普通完整回复', {exact: true}).waitFor()
          assert.equal(await page.evaluate(() => window.claraArrivalAnimation), mobile ? 'none' : 'reveal-clara-message')
          assert.match(await clara.locator('.timeline-region').evaluate(node => getComputedStyle(node, '::before').backgroundImage), /linear-gradient/)
          await page.reload()
          await clara.getByText('普通完整回复', {exact: true}).waitFor()
          assert.equal(await clara.locator('[data-live-message]').count(), 0)

          if (mobile) await button('展开导航').click()
          await page.locator('.nav-shortcuts').getByRole('button', {name: '新聊天', exact: true}).click()
          await page.getByRole('textbox', {name: '交给 Clara'}).fill('短聊天无摘要')
          await button('发送消息').click()
          await page.getByText('普通完整回复', {exact: true}).waitFor()
          await page.locator('.chat-content').evaluate(content => {
            window.sawShortChatTransition = false
            content.addEventListener('transitionrun', event => {
              if (event.propertyName === 'padding-block-start' || event.propertyName === 'padding-top') {
                window.sawShortChatTransition = true
              }
            })
          })
          await send('短聊天继续无摘要')
          await page.getByText('普通完整回复', {exact: true}).last().waitFor()
          await page.waitForFunction(() => document.querySelectorAll('.ordinary-message.theirs').length === 2)
          assert.equal(await page.evaluate(() => window.sawShortChatTransition), !mobile)
          console.log(name + ': reply playback passed')
        } finally {
          await context.close()
        }
      }
    } finally {
      await browser.close()
    }
  }
} finally {
  try { process.kill(-app.pid, 'SIGTERM') } catch {}
  upstream.closeAllConnections()
  await new Promise(resolve => upstream.close(resolve))
  await rm(dir, {recursive: true, force: true})
}
