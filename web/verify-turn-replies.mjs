import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { setTimeout as delay } from 'node:timers/promises'

export async function verifyTurnReplies(browser, {base, name, mobile, viewport, rpc}) {
  async function request(method, payload, token) {
    const response = await rpc(method, payload, token)
    if (!response.ok) assert.fail(`${method}: ${response.status} ${await response.text()}`)
    return response.json()
  }

  const {token} = await request('Register', {email: `${name}@turn-replies.test`, password: 'turn-replies-test-password'})
  const {conversation: {id}} = await request('CreateConversation', {title: '回复操作验证'}, token)
  const context = await browser.newContext({viewport, hasTouch: mobile, acceptDownloads: true, timezoneId: 'Asia/Shanghai'})
  await context.addInitScript(token => localStorage.setItem('clara-session', token), token)
  const chatURL = chat => `${base}/#chat=${encodeURIComponent(chat)}`
  const snapshot = chat => request('GetTimeline', {id: chat}, token)
  const send = (text, chat = id) => request('SendMessage', {id: chat, text}, token)
  const button = (root, label) => root.getByRole('button', {name: label, exact: true})
  const row = (page, message) => page.locator(`[data-timeline-message="${message.id}"]`)
  const more = (page, message) => button(row(page, message), '消息更多操作')
  const latestAssistant = value => value.messages?.findLast(message => message.role === 'assistant')
  async function waitFor(chat, predicate) {
    let value
    for (let i = 0; i < 140; i++) {
      value = await snapshot(chat)
      if (predicate(value)) return value
      await delay(50)
    }
    assert.fail(`会话 ${chat} 未到达预期状态，轮次 ${JSON.stringify(value?.turns)}，待回答 ${JSON.stringify(value?.pendingQuestions)}`)
  }
  const completed = (chat, turn) => waitFor(chat, value => value.retryTurnId === turn && value.turns.some(item => item.id === turn && item.state === 'completed'))

  async function regenerate(page, trigger) {
    const result = page.waitForResponse(response => response.url().endsWith('/RegenerateReply'))
    await trigger.click()
    const response = await result
    assert(response.ok(), await response.text())
    return response.json()
  }

  try {
    const page = await context.newPage()
    const other = await context.newPage()
    for (const tab of [page, other]) tab.setDefaultTimeout(8000)
    const first = await send('较早的用户消息')
    const firstReply = latestAssistant(await completed(id, first.turnId))
    const files = await send('TURN_FILES_TEST')
    const before = await completed(id, files.turnId)
    const oldReply = latestAssistant(before)
    await page.goto(chatURL(id))
    await other.goto(chatURL(id))
    await row(other, oldReply).waitFor()

    const downloads = page.getByRole('region', {name: '本轮发送的文件', exact: true})
    await downloads.waitFor()
    assert.equal(await downloads.count(), 1)
    for (const [filename, content] of [['turn-first.txt', 'first'], ['turn-second.txt', 'second']]) {
      const download = page.waitForEvent('download')
      await button(downloads, `下载 ${filename}`).click()
      const saved = await download
      assert.equal(saved.suggestedFilename(), filename)
      assert.equal(await readFile(await saved.path(), 'utf8'), content)
    }
    const inlineDownload = page.waitForEvent('download')
    await button(row(page, oldReply), '下载 turn-second.txt').and(page.locator('.turn-file-link')).click()
    assert.equal((await inlineDownload).suggestedFilename(), 'turn-second.txt')
    const process = page.getByRole('region', {name: '执行过程', exact: true}).last()
    await process.getByRole('button', {name: /^用时/}).click()
    await button(process, '下载 turn-first.txt').waitFor()

    await more(page, firstReply).click()
    const retry = button(page, '重新生成回复')
    assert.equal(await retry.count(), 0, '更早的回复没有重新生成入口')
    await page.keyboard.press('Escape')
    await more(page, oldReply).click()
    const timestamp = page.locator('.message-menu time')
    await timestamp.waitFor()
    const expectedTime = await timestamp.evaluate(node => {
      const date = new Date(node.dateTime)
      const part = number => String(number).padStart(2, '0')
      return `${date.getFullYear()}-${part(date.getMonth() + 1)}-${part(date.getDate())} ${part(date.getHours())}:${part(date.getMinutes())}:${part(date.getSeconds())}`
    })
    assert.equal(await timestamp.textContent(), expectedTime)
    assert.match(expectedTime, /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/)

    const rerun = await regenerate(page, retry)
    const replaced = await completed(id, rerun.turnId)
    const newReply = latestAssistant(replaced)
    assert.notEqual(newReply.id, oldReply.id)
    assert(BigInt(replaced.timelineRevision) > BigInt(before.timelineRevision ?? 0))
    assert(replaced.messages.some(message => message.id === files.messageId && message.turnId === rerun.turnId))
    assert(replaced.messages.some(message => message.id === firstReply.id))
    assert.equal(replaced.messages.filter(message => message.role === 'attachment').length, 2)
    assert(!replaced.messages.some(message => message.turnId === files.turnId))
    await row(other, oldReply).waitFor({state: 'detached'})
    await row(other, newReply).waitFor()
    await page.reload()
    await row(page, newReply).waitFor()
    await downloads.waitFor()
    assert.equal(await row(page, oldReply).count(), 0)

    const {conversation: branch} = await request('BranchConversation', {id, messageId: newReply.id}, token)
    const inherited = await snapshot(branch.id)
    const inheritedReply = latestAssistant(inherited)
    assert.equal(inherited.retryMessageId, inheritedReply.id)
    const branchPage = await context.newPage()
    branchPage.setDefaultTimeout(8000)
    await branchPage.goto(chatURL(branch.id))
    await button(row(branchPage, inheritedReply), '下载 turn-second.txt').and(branchPage.locator('.turn-file-link')).waitFor()
    await more(branchPage, inheritedReply).click()
    const branchRun = await regenerate(branchPage, button(branchPage, '重新生成回复'))
    const updatedBranch = await completed(branch.id, branchRun.turnId)
    assert(!updatedBranch.messages.some(message => message.id === inheritedReply.id))
    assert((await snapshot(id)).messages.some(message => message.id === newReply.id))
    await branchPage.close()

    const failed = await send('FAIL_RUN_TEST')
    await waitFor(id, value => value.retryTurnId === failed.turnId && value.turns.some(turn => turn.id === failed.turnId && turn.state === 'failed'))
    const retryButton = button(page.locator('.timeline'), '重试')
    const repeatedFailure = await regenerate(page, retryButton)
    const afterFailure = await waitFor(id, value => value.retryTurnId === repeatedFailure.turnId && value.turns.some(turn => turn.id === repeatedFailure.turnId && turn.state === 'failed'))
    assert(afterFailure.messages.some(message => message.id === failed.messageId && message.turnId === repeatedFailure.turnId))

    const {conversation: stoppedChat} = await request('CreateConversation', {title: '停止后重试验证'}, token)
    await request('SetPlanMode', {id: stoppedChat.id, enabled: true}, token)
    const stopped = await send('QUESTION_UI_TEST SYNC', stoppedChat.id)
    await waitFor(stoppedChat.id, value => value.pendingQuestions?.some(event => event.turnId === stopped.turnId))
    await request('StopTurn', {id: stoppedChat.id, turnId: stopped.turnId}, token)
    await waitFor(stoppedChat.id, value => value.retryTurnId === stopped.turnId && value.turns.some(turn => turn.id === stopped.turnId && turn.state === 'stopped'))
    const stoppedPage = await context.newPage()
    stoppedPage.setDefaultTimeout(8000)
    await stoppedPage.goto(chatURL(stoppedChat.id))
    await stoppedPage.locator('.timeline').getByText(/已停止/).waitFor()
    const repeatedStop = await regenerate(stoppedPage, button(stoppedPage.locator('.timeline'), '重试'))
    const afterStop = await waitFor(stoppedChat.id, value => value.pendingQuestions?.some(event => event.turnId === repeatedStop.turnId))
    assert(afterStop.messages.some(message => message.id === stopped.messageId && message.turnId === repeatedStop.turnId))
    await request('StopTurn', {id: stoppedChat.id, turnId: repeatedStop.turnId}, token)

    const {conversation: fileOnlyChat} = await request('CreateConversation', {title: '仅发送文件验证'}, token)
    const fileOnly = await send('TURN_FILES_TEST ONLY', fileOnlyChat.id)
    const fileOnlyBefore = await completed(fileOnlyChat.id, fileOnly.turnId)
    assert.equal(latestAssistant(fileOnlyBefore), undefined)
    const fileOnlyPage = await context.newPage()
    fileOnlyPage.setDefaultTimeout(8000)
    await fileOnlyPage.goto(chatURL(fileOnlyChat.id))
    const fileSummary = fileOnlyPage.locator('.theirs').filter({has: fileOnlyPage.locator('.turn-files')})
    await button(fileSummary, '消息更多操作').click()
    const fileOnlyRun = await regenerate(fileOnlyPage, button(fileOnlyPage, '重新生成回复'))
    const fileOnlyAfter = await completed(fileOnlyChat.id, fileOnlyRun.turnId)
    assert.equal(latestAssistant(fileOnlyAfter), undefined)
    assert.equal(fileOnlyAfter.messages.filter(message => message.role === 'attachment').length, 2)
  } finally {
    await context.close()
  }
}
