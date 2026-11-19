import assert from 'node:assert/strict'
import {spawn} from 'node:child_process'
import {mkdtemp, mkdir, rm} from 'node:fs/promises'
import {createServer} from 'node:net'
import {tmpdir} from 'node:os'
import {join, resolve} from 'node:path'
import {fileURLToPath} from 'node:url'
import {chromium, firefox} from 'playwright'
import {watchedConversation} from './verify-conversation-activity.mjs'

const root = fileURLToPath(new URL('..', import.meta.url))
const dir = await mkdtemp(join(tmpdir(), 'clara-delegation-'))
const results = resolve(root, 'test-results/delegation')
await mkdir(results, {recursive: true})
const port = await new Promise(resolve => {
  const server = createServer().listen(0, '127.0.0.1', () => {
    const port = server.address().port
    server.close(() => resolve(port))
  })
})
const base = `http://127.0.0.1:${port}`
const binary = process.env.CLARA_TEST_BINARY
const server = spawn(binary || 'go', binary ? ['server'] : ['run', '.', 'server'], {
  cwd: root, detached: true, stdio: ['ignore', 'ignore', 'inherit'],
  env: {...process.env, LISTEN: `127.0.0.1:${port}`, DATA_ROOT: dir, DATABASE_URL: '', WEB_ROOT: join(root, 'web/dist'),
    ACCOUNT_REGISTRATION: 'true', MODEL_DEMO: 'true', MAX_CONCURRENT_TURNS: '2', QUOTA_RUNS_CONCURRENT: '2',
    SECRETS_CONFIG_KEY: Buffer.alloc(32).toString('base64')},
})

async function rpc(method, payload, token) {
  const response = await fetch(`${base}/api/rpc/clara.v1.CloudService/${method}`, {
    method: 'POST', headers: {'content-type': 'application/json', 'connect-protocol-version': '1',
      ...(token ? {authorization: `Bearer ${token}`} : {})}, body: JSON.stringify(payload),
  })
  assert(response.ok, `${method}: ${await response.clone().text()}`)
  return response.json()
}

async function until(check) {
  for (let i = 0; i < 200; i++) {
    const result = await check()
    if (result) return result
    await new Promise(resolve => setTimeout(resolve, 100))
  }
  throw new Error('Delegation condition timed out')
}

try {
  await until(async () => {
    try { return (await fetch(base)).ok } catch { return false }
  })
  for (const [engine, runtime] of [['chromium', chromium], ['firefox', firefox]]) {
    const browser = await runtime.launch()
    try {
      for (const mobile of [false, true]) {
        const name = `${engine}-${mobile ? 'mobile' : 'desktop'}`
        const {token} = await rpc('Register', {email: `${name}@delegation.test`, password: 'delegation-test-password'})
        const profile = {preset: 'clara', accent: 'pink', interfaceSize: 14, contentSize: 15, codeSize: 12, contrast: 60}
        await rpc('UpdateAppearance', {appearance: {mode: mobile ? 'light' : 'dark', shared: profile, light: profile, dark: profile,
          reducedMotion: 'on', diffStyle: 'color'}}, token)
        const {presentation: parent} = await rpc('GetClara', {}, token)
        const context = await browser.newContext({viewport: mobile ? {width: 390, height: 844} : {width: 1440, height: 1000},
          hasTouch: mobile, colorScheme: mobile ? 'light' : 'dark'})
        const page = await context.newPage()
        page.setDefaultTimeout(10000)
        const errors = []
        page.on('pageerror', error => errors.push(error.message))
        await page.addInitScript(token => localStorage.setItem('clara-session', token), token)
        const callbackTime = new Date('2000-01-01T12:00:00Z')
        await page.addInitScript(createdAt => {
          const fetchUpstream = window.fetch.bind(window)
          window.fetch = async (input, options) => {
            const response = await fetchUpstream(input, options)
            const url = input instanceof Request ? input.url : String(input)
            if (!response.ok || !url.endsWith('/GetClaraTimeline')) return response
            const body = await response.json()
            for (const message of body.messages ?? []) {
              if (message.role === 'callback') message.createdAt = createdAt
            }
            return new Response(JSON.stringify(body), {headers: response.headers})
          }
        }, String(callbackTime.getTime()))
        await page.goto(base)
        const button = label => page.getByRole('button', {name: label, exact: true})
        const openParent = async (title = 'Clara') => {
          if (mobile) await button('展开导航').click()
          await page.locator('.nav-shortcuts').getByRole('button', {name: title, exact: true}).press('Enter')
        }
        const assertNoCallbackRows = async () => {
          const body = page.locator('.clara-chat .timeline-body')
          assert.equal(await body.locator('.delegation-card').count(), 0)
          assert.equal(await body.locator(`time.time[datetime="${callbackTime.toISOString()}"]`).count(), 0)
        }
        const watch = page.waitForRequest(request => watchedConversation(request) === parent.id)
        await openParent()
        await watch
        await rpc('SendClaraMessage', {id: parent.id, text: 'DELEGATION_TEST ASK', requestId: 'complete-loop'}, token)
        const event = await until(async () => {
          const timeline = await rpc('GetClaraTimeline', {id: parent.id}, token)
          return timeline.messages?.find(message => message.callback?.status === 'completed')?.callback
        })
        const completed = page.locator('.clara-chat .message.theirs').filter({hasText: `委派结果：${event.title} · completed`})
        await completed.waitFor()
        assert.equal(await completed.locator('blockquote').count(), 0)
        await assertNoCallbackRows()

        const target = event.conversationId
        const waitForTargetIdle = () => until(async () => {
          const {turns} = await rpc('GetTimeline', {id: target}, token)
          return !turns?.some(turn => ['queued', 'running'].includes(turn.state))
        })
        const timeline = await rpc('GetTimeline', {id: target}, token)
        assert(timeline.messages.some(message => message.role === 'clara' && message.source.agentId === parent.id))
        assert(timeline.process.some(event => event.kind === 'question.answered'))
        const customTitle = '星野'
        await rpc('SetConversationPresentation', {id: parent.id, title: customTitle}, token)
        await page.reload()
        await completed.waitFor()
        await assertNoCallbackRows()
        await page.screenshot({path: join(results, `${name}-result.png`)})
        if (mobile) await button('展开导航').click()
        await page.locator('.recent-row').getByRole('button', {name: event.title, exact: true}).click()
        await page.locator('.manager-message .message-label').waitFor()
        assert.equal(await page.locator('.manager-message .message-label').innerText(), '来自 Clara')
        await rpc('SendMessage', {id: target, text: '用户消息', requestId: 'human', role: 'clara', source: {agentId: parent.id}}, token)
        await until(async () => (await rpc('GetTimeline', {id: target}, token)).messages?.some(message => message.role === 'user' && message.text === '用户消息'))
        const human = page.locator('.message.mine').filter({hasText: '用户消息'}).first()
        await human.waitFor()
        const managerColor = await page.locator('.manager-message .bubble').first().evaluate(node => getComputedStyle(node).backgroundColor)
        const humanColor = await human.locator('.bubble').evaluate(node => getComputedStyle(node).backgroundColor)
        assert.notEqual(managerColor, humanColor)
        await waitForTargetIdle()
        const customMessage = '改名后发出的委派消息'
        await rpc('SendClaraMessage', {id: parent.id, text: 'MANAGER_TOOL_TEST ' + JSON.stringify({action: 'send', id: target, text: customMessage}), requestId: 'renamed-dispatch'}, token)
        const customLabel = page.locator('.manager-message').filter({hasText: customMessage}).locator('.message-label')
        assert.equal(await customLabel.innerText(), `来自 ${customTitle}`)
        await page.locator('.manager-message').first().scrollIntoViewIfNeeded()
        await page.screenshot({path: join(results, `${name}-messages.png`)})

        await waitForTargetIdle()
        const waiting = await rpc('SendMessage', {id: target, text: 'QUEUE_HOLD_TEST', requestId: 'waiting'}, token)
        await until(async () => (await rpc('GetTimeline', {id: target}, token)).process?.some(event => event.turnId === waiting.turnId && event.kind === 'question.async'))
        await rpc('SendClaraMessage', {id: parent.id, text: 'MANAGER_TOOL_TEST ' + JSON.stringify({action: 'send', id: target, text: '主 Agent 排队消息'}), requestId: 'queued-dispatch'}, token)
        await until(async () => (await rpc('GetMessageQueue', {id: target}, token)).queue?.messages?.some(message => message.role === 'clara'))
        const queued = page.locator('.manager-queue-item')
        await queued.waitFor()
        await queued.getByRole('button', {name: '排队消息选项'}).click()
        assert.equal(await page.getByRole('menuitem', {name: '编辑消息'}).count(), 0)
        await page.keyboard.press('Escape')
        await page.screenshot({path: join(results, `${name}-queue.png`)})
        await queued.getByRole('button', {name: '删除排队消息'}).click()
        await until(async () => (await rpc('GetClaraTimeline', {id: parent.id}, token)).messages?.some(message => message.callback?.status === 'canceled'))
        await rpc('StopTurn', {id: target, turnId: waiting.turnId}, token)
        await openParent(customTitle)
        await page.locator('.clara-chat').getByText(`委派结果：${event.title} · canceled`, {exact: true}).waitFor()
        await assertNoCallbackRows()
        await rpc('DeleteConversation', {id: target}, token)
        const history = await rpc('GetClaraTimeline', {id: parent.id}, token)
        const snapshots = history.messages.filter(message => message.callback?.conversationId === target)
        assert(snapshots.length > 0 && snapshots.every(message => message.callback.targetDeleted))
        const bounds = await page.evaluate(() => ({width: innerWidth, scroll: document.documentElement.scrollWidth}))
        assert(bounds.scroll <= bounds.width + 1, JSON.stringify(bounds))
        assert.deepEqual(errors, [])
        await context.close()
        console.log(`${name} delegation UI passed`)
      }
    } finally {
      await browser.close()
    }
  }
} finally {
  try { process.kill(-server.pid, 'SIGTERM') } catch {}
  if (server.exitCode === null) await new Promise(resolve => server.once('exit', resolve))
  await rm(dir, {recursive: true, force: true})
}
