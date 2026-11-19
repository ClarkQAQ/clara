import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdir, mkdtemp, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium, firefox } from 'playwright'

const root = fileURLToPath(new URL('..', import.meta.url))
const data = await mkdtemp(join(tmpdir(), 'clara-questions-'))
const results = join(root, 'test-results', 'questions')
await mkdir(results, {recursive: true})
const port = await new Promise(resolve => {
  const socket = createServer().listen(0, '127.0.0.1', () => {
    const {port} = socket.address()
    socket.close(() => resolve(port))
  })
})
const base = `http://127.0.0.1:${port}`
const binary = process.env.CLARA_TEST_BINARY
const server = spawn(binary || 'go', binary ? ['server'] : ['run', '.', 'server'], {
  cwd: root, detached: true, stdio: ['ignore', 'ignore', 'inherit'],
  env: {...process.env, LISTEN: `127.0.0.1:${port}`, DATA_ROOT: data, DATABASE_URL: '', WEB_ROOT: join(root, 'web/dist'), ACCOUNT_REGISTRATION: 'true', MODEL_DEMO: 'true', SECRETS_CONFIG_KEY: Buffer.alloc(32).toString('base64')},
})

async function rpc(method, body, token) {
  const headers = {'content-type': 'application/json', 'connect-protocol-version': '1'}
  if (token) headers.authorization = `Bearer ${token}`
  const response = await fetch(`${base}/api/rpc/clara.v1.CloudService/${method}`, {method: 'POST', headers, body: JSON.stringify(body)})
  assert(response.ok, await response.clone().text())
  return response.json()
}

async function until(check) {
  for (let i = 0; i < 120; i++) {
    const result = await check()
    if (result) return result
    await new Promise(resolve => setTimeout(resolve, 150))
  }
  assert.fail('等待问题状态超时')
}

try {
  await until(async () => fetch(base).then(response => response.ok).catch(() => false))
  for (const [engine, runtime] of [['chromium', chromium], ['firefox', firefox]]) {
    const browser = await runtime.launch()
    try {
      for (const [size, viewport] of [['desktop', {width: 1440, height: 900}], ['mobile', {width: 390, height: 844}]]) {
        const name = `${engine}-${size}`
        const {token} = await rpc('Register', {email: `${name}@questions.test`, password: 'question-test-password'}, undefined)
        const {conversation: {id}} = await rpc('CreateConversation', {title: '提问交互验证'}, token)
        const timeline = () => rpc('GetTimeline', {id}, token)
        const send = text => rpc('SendMessage', {id, text, requestId: text}, token)
        const waitTurn = turnId => until(async () => (await timeline()).turns?.some(turn => turn.id === turnId && turn.state === 'completed'))
        const context = await browser.newContext({viewport, hasTouch: size === 'mobile', colorScheme: 'dark'})
        try {
          const page = await context.newPage()
          const errors = []
          page.on('pageerror', error => errors.push(error.message))
          await page.addInitScript(value => localStorage.setItem('clara-session', value), token)
          await page.goto(`${base}/#chat=${id}`)
          const dock = page.locator('.chat-input')
          const composer = dock.getByRole('textbox', {name: '发送消息', exact: true})
          const color = dock.getByRole('form', {name: '你想选哪个颜色？'})
          const preference = dock.getByRole('form', {name: '请描述你的偏好。'})
          await composer.waitFor()
          const asyncRun = await send('QUESTION_UI_TEST ASYNC')
          await waitTurn(asyncRun.turnId)
          await color.waitFor()
          await preference.waitFor()
          assert.deepEqual((await timeline()).pendingQuestions.map(question => question.kind), ['question.async', 'question.async'])
          assert.equal(await color.getByText('沿用默认配色').count(), 1)
          assert.equal(await color.getByText('推荐', {exact: true}).count(), 1)
          assert.equal(await dock.locator('.question-stack > .question-card').count(), 2)
          assert(await composer.isVisible())
          await composer.fill('有待答问题时也能发送普通消息')
          await composer.press('Enter')
          const plain = page.locator('.message.mine .bubble').getByText('有待答问题时也能发送普通消息', {exact: true})
          await plain.waitFor()
          await until(async () => {
            const state = await timeline()
            const message = state.messages.find(message => message.text === '有待答问题时也能发送普通消息')
            return state.turns.some(turn => turn.id === message?.turnId && turn.state === 'completed')
          })
          assert.equal(await dock.locator('.question-stack > .question-card').count(), 2)
          await page.screenshot({path: join(results, `${name}-async.png`)})

          await preference.getByRole('textbox').fill('  喜欢安静的蓝色  ')
          await composer.fill('保留原聊天草稿')
          await rpc('SetPlanMode', {id, enabled: true}, token)
          const syncRun = await send('QUESTION_UI_TEST SYNC')
          const sync = dock.locator('.question-card[data-mode="sync"]')
          await sync.waitFor()
          await page.locator('.turn-time').getByText('等待回答', {exact: true}).waitFor()
          assert(!(await composer.isVisible()))
          assert(!(await dock.locator('.question-stack').isVisible()))
          assert.equal(await sync.getByText('1 / 2').count(), 1)
          await page.screenshot({path: join(results, `${name}-sync.png`)})
          await page.setViewportSize({...viewport, height: 240})
          await sync.getByRole('textbox').scrollIntoViewIfNeeded()
          assert(await sync.evaluate(card => {
            const content = card.firstElementChild
            return content.scrollTop > 0 && card.scrollTop === 0
          }), '低视口下应由问答卡内层滚动到输入框')
          await page.setViewportSize(viewport)
          await sync.getByRole('button', {name: /绿色/}).click()
          await sync.getByRole('heading', {name: '请描述你的偏好。'}).waitFor()
          const response = sync.getByRole('textbox')
          await response.fill('希望先验证移动端')
          assert.deepEqual(await response.evaluate(input => {
            const frame = getComputedStyle(input.parentElement)
            return {focused: input.matches(':focus-visible'), border: frame.borderTopColor, radius: frame.borderTopLeftRadius}
          }), {focused: true, border: 'rgb(99, 197, 238)', radius: '10px'})
          await sync.locator('.rounded-textarea').screenshot({path: join(results, `${name}-answer-focus.png`)})
          await sync.getByRole('button', {name: '上一个问题'}).click()
          assert.equal(await sync.getByRole('button', {name: /绿色/}).getAttribute('aria-pressed'), 'true')
          await sync.getByRole('button', {name: '下一个问题'}).click()
          assert.equal(await sync.getByRole('textbox').inputValue(), '希望先验证移动端')
          await response.press('Enter')
          await waitTurn(syncRun.turnId)
          await sync.waitFor({state: 'detached'})
          await composer.waitFor()
          assert.equal(await composer.inputValue(), '保留原聊天草稿')
          assert.equal(await preference.getByRole('textbox').inputValue(), '  喜欢安静的蓝色  ')
          const syncState = await timeline()
          const syncResult = syncState.process.find(event => event.turnId === syncRun.turnId && event.kind === 'question.answered')
          assert.deepEqual(JSON.parse(syncResult.text).answers, {color: '绿色', preference: '希望先验证移动端'})
          assert.equal(syncState.messages.filter(message => message.role === 'user' && message.turnId === syncRun.turnId).length, 1)

          await preference.getByRole('button', {name: '发送', exact: true}).click()
          await preference.waitFor({state: 'detached'})
          assert(await color.isVisible())
          const answer = page.locator('.message.mine .bubble').filter({hasText: '喜欢安静的蓝色'})
          await answer.locator('blockquote.question-quote').getByText('请描述你的偏好。', {exact: true}).waitFor()
          const answerMessage = (await timeline()).messages.find(message => message.questionQuote === '请描述你的偏好。')
          assert.equal(answerMessage.role, 'user')
          assert.equal(answerMessage.text, '  喜欢安静的蓝色  ')
          assert.equal(await composer.inputValue(), '保留原聊天草稿')
          await page.screenshot({path: join(results, `${name}-quoted-answer.png`)})
          await page.reload()
          await color.waitFor()
          await answer.locator('blockquote.question-quote').waitFor()
          await color.getByRole('button', {name: '跳过', exact: true}).click()
          await color.waitFor({state: 'detached'})
          assert(!(await timeline()).pendingQuestions?.length)

          const groupRun = await send('QUESTION_UI_TEST GROUP')
          await waitTurn(groupRun.turnId)
          await color.getByRole('button', {name: /橙色/}).click()
          await color.getByRole('button', {name: '下一题', exact: true}).click()
          await preference.getByRole('button', {name: '跳过', exact: true}).click()
          assert(await preference.isVisible())
          assert.equal((await timeline()).pendingQuestions.length, 1)
          await preference.getByRole('button', {name: '发送', exact: true}).click()
          await preference.waitFor({state: 'detached'})

          const proposalRun = await send('PLAN_TEST ASK ASYNC')
          await waitTurn(proposalRun.turnId)
          const approval = dock.getByRole('region', {name: '实施此计划？'})
          await approval.waitFor()
          await dock.getByRole('form', {name: '健康检查要返回什么？'}).waitFor()
          assert(await composer.isVisible())
          assert.deepEqual(errors, [])
        } finally {
          await context.close()
        }
        console.log(`${name} question UI passed`)
      }
    } finally {
      await browser.close()
    }
  }
} finally {
  try { process.kill(-server.pid, 'SIGTERM') } catch {}
  if (server.exitCode === null) await new Promise(resolve => server.once('exit', resolve))
  await rm(data, {recursive: true, force: true})
}
