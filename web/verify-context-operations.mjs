import assert from 'node:assert/strict'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

const seed = '上下文验证 SLOW_COMPACTION_TEST'
const recent = '保留在上下文中的最新一轮'
const pending = '压缩期间发送的第一条消息'
const alternate = '压缩期间用 Alt 发送的第二条消息'

async function until(check, message) {
  for (let attempt = 0; attempt < 150; attempt++) {
    const value = await check()
    if (value) return value
    await delay(60)
  }
  assert.fail(message)
}

export async function verifyContextOperations(browser, {base, name, mobile, viewport, results, rpc}) {
  const request = async (method, payload, token) => {
    const response = await rpc(method, payload, token)
    if (!response.ok) assert.fail(`${method}: ${response.status} ${await response.text()}`)
    return response.json()
  }
  const {token} = await request('Register', {email: `${name}@context-operation.test`, password: 'context-operation-test-password'})
  const context = await browser.newContext({viewport, hasTouch: mobile, colorScheme: 'dark'})
  await context.addInitScript(token => localStorage.setItem('clara-session', token), token)
  const page = await context.newPage()
  page.setDefaultTimeout(9000)
  const button = label => page.getByRole('button', {name: label, exact: true})
  const input = page.getByRole('textbox', {name: '发送消息', exact: true})
  const operation = (action, state) => page.locator(`.context-operation[data-action="${action}"][data-state="${state}"]`)
  const timeline = page.locator('.timeline')
  const visibleMessage = text => timeline.locator('.message').getByText(text, {exact: true})
  const chatURL = id => `${base}/#chat=${encodeURIComponent(id)}`
  const openMenu = async label => {
    await button('聊天选项').click()
    await button(label).click()
  }

  try {
    const {conversation} = await request('CreateConversation', {title: '普通上下文测试'}, token)
    const {presentation} = await request('GetClara', {}, token)
    for (const [chat, resident] of [[conversation, false], [presentation, true]]) {
      const id = chat.id
      const read = () => request(resident ? 'GetClaraTimeline' : 'GetTimeline', {id}, token)
      const send = (text, requestId) => request(resident ? 'SendClaraMessage' : 'SendMessage', {id, text, requestId}, token)
      const seedTurn = async (text, requestId) => {
        await send(text, requestId)
        return until(async () => {
          const snapshot = await read()
          return snapshot.messages?.some(message => message.text === `Clara 演示回复：${text}`)
            && !snapshot.turns?.some(turn => turn.state === 'queued' || turn.state === 'running') && snapshot
        }, `没有收到 ${text} 的回复`)
      }
      await seedTurn(seed, 'seed')
      const before = await seedTurn(recent, 'recent')

      if (resident) {
        if (mobile) await button('展开导航').click()
        await button('Clara').click()
      } else {
        await page.goto(chatURL(id))
      }
      await visibleMessage(recent).waitFor()
      await openMenu('压缩上下文')
      const running = operation('compress', 'running')
      await running.getByText('正在压缩上下文 · 可能需要几分钟', {exact: true}).waitFor()
      await running.getByText(/^已处理 \d+ 秒$/).waitFor()
      const active = await until(async () => (await read()).contextOperations?.find(item => item.state === 'running'), '服务端未登记压缩操作')
      assert.equal(active.action, 'compress')
      assert.equal(active.afterMessageSequence, before.messages.at(-1).sequence)
      assert(BigInt(active.startedAt) > 0n)

      const submission = async (text, alt = false) => {
        await input.fill(text)
        await button('排队发送').waitFor()
        const method = resident ? 'SendClaraMessage' : 'SendMessage'
        const response = page.waitForResponse(`**/clara.v1.CloudService/${method}`)
        if (alt) await input.press('Alt+Enter')
        else await button('排队发送').click()
        const result = await response
        assert.equal(result.request().postDataJSON().mode, 'queue')
        const receipt = await result.json()
        assert.equal(receipt.status, 'queued')
        return receipt.messageId
      }
      const first = await submission(pending)
      const queueRow = page.locator('.queue-item').filter({hasText: pending})
      await queueRow.waitFor()
      assert(await queueRow.getByRole('button', {name: '引导', exact: true}).isDisabled())
      assert(await queueRow.getByRole('button', {name: '删除排队消息', exact: true}).isEnabled())
      await queueRow.getByRole('button', {name: '排队消息选项', exact: true}).click()
      assert(await queueRow.getByRole('menuitem', {name: '编辑消息', exact: true}).isEnabled())
      await page.keyboard.press('Escape')

      await page.reload()
      await running.waitFor()
      await queueRow.waitFor()
      const second = await submission(alternate, true)
      const during = await read()
      assert.deepEqual(during.queue.messages.map(message => message.id), [first, second])
      assert(!during.messages.some(message => [first, second].includes(message.id)))
      await page.screenshot({path: join(results, `${name}-${resident ? 'clara' : 'ordinary'}-context-running.png`)})

      const done = operation('compress', 'completed')
      await done.getByText('上下文已压缩', {exact: true}).waitFor()
      assert.equal(await done.locator('.turn-time').count(), 0)
      await visibleMessage(alternate).waitFor()
      await visibleMessage(`Clara 演示回复：${alternate}`).waitFor()
      const after = await read()
      assert.deepEqual(after.messages.filter(message => [first, second].includes(message.id)).map(message => message.id), [first, second])
      assert.equal(after.contextOperations[0].id, active.id)
      assert.equal(after.contextOperations[0].state, 'completed')
      assert(BigInt(after.contextOperations[0].finishedAt) >= BigInt(active.startedAt))
      const order = await visibleMessage(pending).evaluate((message) => {
        const row = message.closest('.message')
        const status = row.closest('.timeline').querySelector('.context-operation[data-state="completed"]')
        return !!(status.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING)
          && row.previousElementSibling?.matches('.time')
      })
      assert(order, '完成行和时间分隔应出现在出队消息之前')
      await visibleMessage(seed).waitFor()
      await page.screenshot({path: join(results, `${name}-${resident ? 'clara' : 'ordinary'}-context-completed.png`)})

      await until(async () => !(await read()).turns.some(turn => turn.state === 'queued' || turn.state === 'running'), '队列未清空')
      await openMenu('折叠上下文')
      await operation('fold', 'completed').getByText('上下文已折叠', {exact: true}).waitFor()
      await page.reload()
      await operation('fold', 'completed').waitFor()
      await done.waitFor()
      await visibleMessage(seed).waitFor()

      if (name !== 'chromium-desktop') continue
      const terminal = resident ? 'failed' : 'stopped'
      await seedTurn(resident ? `${seed} FAIL_COMPACTION_TEST` : seed + ' 停止验证', terminal + '-seed')
      await seedTurn(recent + ' 第二次', terminal + '-recent')
      await openMenu('压缩上下文')
      await running.waitFor()
      const waiting = await submission('等待手动继续的消息')
      const stopMethod = resident ? 'StopClaraRun' : 'StopTurn'
      await request(stopMethod, {id, contextOperationId: active.id}, token)
      assert((await read()).contextOperations.some(item => item.state === 'running'), '旧停止请求不应停止新的操作')
      if (!resident) await button('停止压缩').click()
      await operation('compress', terminal).waitFor()
      const paused = await read()
      assert.equal(paused.queue.paused, true)
      assert.equal(paused.queue.messages[0].id, waiting)
      assert(!paused.messages.some(message => message.id === waiting))
      await page.locator('.composer-queue').getByRole('button', {name: '继续', exact: true}).click()
      await visibleMessage('Clara 演示回复：等待手动继续的消息').waitFor()
    }
  } finally {
    await context.close()
  }
}
