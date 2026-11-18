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
  await context.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {writeText: async text => { window.contextClipboard = text }},
    })
  })
  const page = await context.newPage()
  page.setDefaultTimeout(9000)
  const button = label => page.getByRole('button', {name: label, exact: true})
  const input = page.getByRole('textbox', {name: '发送消息', exact: true})
  const operation = (action, state) => page.locator(`.context-operation[data-action="${action}"][data-state="${state}"]`)
  const timeline = page.locator('.timeline')
  const visibleMessage = text => timeline.locator('.message').getByText(text, {exact: true})
  const chatURL = id => `${base}/#chat=${encodeURIComponent(id)}`
  const palette = page.getByRole('listbox', {name: '添加内容'})
  async function findCommand(query, label) {
    await button('添加内容').click()
    await palette.waitFor()
    await input.fill(query)
    await palette.and(page.locator('[aria-busy="false"]')).waitFor()
    const command = palette.getByRole('option', {name: label, exact: true})
    await command.waitFor()
    return command
  }

  async function verifyInspection(id, resident, draft) {
    const readContext = '**/clara.v1.CloudService/GetConversationContext'
    const dialog = page.getByRole('dialog', {name: '上下文', exact: true})
    const opened = page.waitForResponse(readContext)
    await (await findCommand('查看上下文', '查看上下文')).click()
    const response = await opened
    assert(response.ok(), await response.text())
    assert.equal(response.request().postDataJSON().id, id)
    assert.match(response.headers()['cache-control'], /no-store/)
    const snapshot = await response.json()
    assert(snapshot.recentUsage, '应识别最近结束的回合')
    await dialog.getByRole('heading', {name: '最近一轮用量', exact: true}).waitFor()
    await dialog.getByRole('heading', {name: '消息时序', exact: true}).waitFor()
    const shot = resident ? 'clara' : 'ordinary'
    await page.screenshot({path: join(results, `${name}-${shot}-context-inspection.png`)})
    await dialog.getByRole('button', {name: '复制诊断摘要', exact: true}).click()
    await dialog.getByRole('button', {name: '已复制', exact: true}).waitFor()
    const copied = await page.evaluate(() => window.contextClipboard)
    assert.match(copied, /最近一轮用量/)
    assert(!copied.includes(recent) && !copied.includes('printf sandbox'), '诊断摘要不包含消息或工具详情')
    const toolName = resident ? 'message_send' : 'exec_command'
    const call = dialog.locator('details[data-kind="tool_call"]').filter({hasText: toolName}).first()
    await call.waitFor()
    assert.equal(await call.getAttribute('open'), null, '默认折叠工具调用')
    await call.locator('summary').click()
    await call.getByText(resident ? /Clara 演示回复/ : /printf sandbox/).waitFor()
    const result = dialog.locator('details[data-kind="tool_result"]').first()
    await result.waitFor()
    assert.equal(await result.getAttribute('open'), null, '默认折叠工具结果')
    await result.locator('summary').click()
    assert.notEqual(await result.getAttribute('open'), null)
    if (!resident) await result.getByText(/sandbox/).waitFor()

    await page.screenshot({path: join(results, `${name}-${shot}-context-details.png`)})
    const refreshed = page.waitForResponse(readContext)
    await dialog.getByRole('button', {name: '刷新上下文', exact: true}).click()
    const refreshedSnapshot = await (await refreshed).json()
    assert.equal(refreshedSnapshot.version ?? '0', snapshot.version ?? '0')
    await page.keyboard.press('Escape')
    await dialog.waitFor({state: 'hidden'})
    assert.equal(await input.inputValue(), draft)

    await input.fill('')
    await input.press('/')
    await page.keyboard.insertText('context')
    await palette.and(page.locator('[aria-busy="false"]'))
      .getByRole('option', {name: '查看上下文', exact: true, selected: true}).waitFor()
    await input.press('Enter')
    await dialog.getByRole('heading', {name: '消息时序', exact: true}).waitFor()
    await dialog.getByRole('button', {name: '关闭', exact: true}).click()
    assert.equal(await input.inputValue(), '')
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
      if (!resident) await seedTurn('TOOL_TEST', 'context-tool')
      await seedTurn(seed, 'seed')
      const before = await seedTurn(recent, 'recent')

      if (resident) {
        if (mobile) await button('展开导航').click()
        await button('Clara').click()
      } else {
        await page.goto(chatURL(id))
      }
      await visibleMessage(recent).waitFor()
      const contextDraft = '操作上下文时先保留草稿'
      await input.fill(contextDraft)
      await verifyInspection(id, resident, contextDraft)
      await input.fill(contextDraft)
      const compression = page.waitForRequest(resident ? '**/clara.v1.CloudService/RewriteClaraContext' : '**/clara.v1.CloudService/CompressConversation')
      await (await findCommand('/compact', '压缩上下文')).click()
      const compressionArgs = (await compression).postDataJSON()
      assert.equal(compressionArgs.id, id)
      if (resident) assert.equal(compressionArgs.action, 'compress')
      assert.equal(await input.inputValue(), contextDraft)
      const running = operation('compress', 'running')
      await running.getByText('正在压缩上下文 · 可能需要几分钟', {exact: true}).waitFor()
      await running.getByText(/^已处理 \d+ 秒$/).waitFor()
      const active = await until(async () => (await read()).contextOperations?.find(item => item.state === 'running'), '服务端未登记压缩操作')
      assert.equal(active.action, 'compress')
      assert.equal(active.afterMessageSequence, before.messages.at(-1).sequence)
      assert(BigInt(active.startedAt) > 0n)
      const blocked = await findCommand('/fold', '折叠上下文')
      assert(await blocked.isDisabled())
      await input.press('Enter')
      assert(await palette.isVisible())
      await input.press('Escape')
      assert.equal(await input.inputValue(), '/fold')

      const submission = async (text, alt = false) => {
        await input.fill(text)
        await button('排队发送').waitFor()
        const method = resident ? 'SendClaraMessage' : 'SendMessage'
        const response = page.waitForResponse(`**/clara.v1.CloudService/${method}`)
        if (alt) await input.press('Alt+Enter')
        else await (await findCommand('/follow', '排队发送草稿')).click()
        const result = await response
        const sent = result.request().postDataJSON()
        assert.equal(sent.mode, 'queue')
        assert.equal(sent.text, text)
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
      const fold = await findCommand('折叠上下文', '折叠上下文')
      await until(() => fold.isEnabled(), '折叠命令未恢复可用')
      await fold.click()
      await operation('fold', 'completed').getByText('上下文已折叠', {exact: true}).waitFor()
      await page.reload()
      await operation('fold', 'completed').waitFor()
      await done.waitFor()
      await visibleMessage(seed).waitFor()
      const folded = await request('GetConversationContext', {id}, token)
      assert.equal(folded.hasHandoff, true)
      assert(!folded.messages.some(message => message.parts.some(part => part.text?.includes(seed))))

      if (name !== 'chromium-desktop') continue
      const terminal = resident ? 'failed' : 'stopped'
      await seedTurn(resident ? `${seed} FAIL_COMPACTION_TEST` : seed + ' 停止验证', terminal + '-seed')
      await seedTurn(recent + ' 第二次', terminal + '-recent')
      await (await findCommand('/compact', '压缩上下文')).click()
      await running.waitFor()
      const waiting = await submission('等待手动继续的消息')
      const stopMethod = resident ? 'StopClaraRun' : 'StopTurn'
      await request(stopMethod, {id, contextOperationId: active.id}, token)
      assert((await read()).contextOperations.some(item => item.state === 'running'), '旧停止请求不应停止新的操作')
      if (!resident) {
        await input.fill(contextDraft)
        const stop = page.waitForRequest(`**/clara.v1.CloudService/${stopMethod}`)
        await (await findCommand('/cancel', '停止当前操作')).click()
        const stoppedArgs = (await stop).postDataJSON()
        assert.equal(stoppedArgs.id, id)
        assert.notEqual(stoppedArgs.contextOperationId, active.id)
        assert.equal(await input.inputValue(), contextDraft)
      }
      await operation('compress', terminal).waitFor()
      const paused = await read()
      assert.equal(paused.queue.paused, true)
      assert.equal(paused.queue.messages[0].id, waiting)
      assert(!paused.messages.some(message => message.id === waiting))
      await (await findCommand('继续队列', '继续队列')).click()
      await visibleMessage('Clara 演示回复：等待手动继续的消息').waitFor()

      if (!resident) {
        for (let index = 1; index <= 26; index++) {
          await seedTurn('上下文分页消息 ' + index, 'context-page-' + index)
        }
        await (await findCommand('/context', '查看上下文')).click()
        const dialog = page.getByRole('dialog', {name: '上下文', exact: true})
        const loadOlder = dialog.getByRole('button', {name: '加载更早的消息', exact: true})
        await loadOlder.waitFor()
        assert.equal(await dialog.getByText(/上下文分页消息 1$/).count(), 0)
        await seedTurn('上下文分页更新', 'context-page-change')
        const stale = page.waitForResponse(response => response.url().endsWith('/GetConversationContext') && !response.ok())
        await loadOlder.click()
        assert.equal((await (await stale).json()).code, 'failed_precondition')
        await dialog.getByText(/上下文.*已更新|上下文.*已变化|上下文.*已更改/).waitFor()
        await dialog.getByRole('button', {name: '刷新上下文', exact: true}).click()
        await dialog.getByText(/上下文分页更新/).first().waitFor()
        await loadOlder.click()
        await dialog.getByText(/上下文分页消息 1$/).first().waitFor()
        await dialog.getByRole('button', {name: '关闭', exact: true}).click()

        await request('SetConversationLocked', {id, locked: true}, token)
        await page.reload()
        await page.getByText('聊天已锁定', {exact: true}).waitFor()
        await button('聊天选项').click()
        await button('查看上下文').click()
        await dialog.getByRole('heading', {name: '消息时序', exact: true}).waitFor()
        await dialog.getByRole('button', {name: '关闭', exact: true}).click()
      }
    }
  } finally {
    await context.close()
  }
}
