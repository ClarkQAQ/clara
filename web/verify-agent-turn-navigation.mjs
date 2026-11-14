import assert from 'node:assert/strict'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'

export async function verifyAgentTurnNavigation(browser, {base, name, mobile, viewport, results, rpc}) {
  async function request(method, payload, token) {
    const response = await rpc(method, payload, token)
    if (!response.ok) assert.fail(`${method}: ${response.status} ${await response.text()}`)
    return response.json()
  }

  const {token} = await request('Register', {email: `${name}@turn-navigation.test`, password: 'turn-navigation-test-password'})
  const {conversation} = await request('CreateConversation', {title: '聊天轮次验证'}, token)
  const context = await browser.newContext({viewport, hasTouch: mobile, colorScheme: 'dark'})
  await context.addInitScript(token => localStorage.setItem('clara-session', token), token)
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  const chatURL = id => `${base}/#chat=${encodeURIComponent(id)}`
  const button = label => page.getByRole('button', {name: label, exact: true})
  const timeline = page.locator('.timeline')
  const rail = page.locator('.turn-navigation')
  const marks = rail.locator('button[data-turn-id]')
  const mark = number => rail.getByRole('button', {name: `跳到第 ${number} 轮`, exact: true})
  const message = ({id}) => timeline.locator(`[data-timeline-message="${id}"]`)

  async function sendTurn(chat, text, resident = false) {
    await request(resident ? 'SendClaraMessage' : 'SendMessage', {id: chat.id, text}, token)
    for (let attempt = 0; attempt < 120; attempt++) {
      const snapshot = await request(resident ? 'GetClaraTimeline' : 'GetTimeline', {id: chat.id}, token)
      const reply = snapshot.messages?.find(item => item.role === 'assistant' && item.text === `Clara 演示回复：${text}`)
      if (reply && !snapshot.turns?.some(turn => turn.state === 'queued' || turn.state === 'running')) return reply
      await delay(50)
    }
    assert.fail(`未收到 ${text.slice(0, 30)} 的回复`)
  }

  async function markIDs() {
    return marks.evaluateAll(items => items.map(item => item.dataset.turnId))
  }

  function waitForHighlights({includes = [], excludes = [], minimum = 0} = {}) {
    const check = ({includes, excludes, minimum, debug}) => {
      const timeline = document.querySelector('.timeline')
      const rect = timeline.getBoundingClientRect()
      const style = getComputedStyle(timeline)
      const top = rect.top + timeline.clientTop + (parseFloat(style.scrollPaddingBlockStart) || 0)
      const bottom = rect.top + timeline.clientTop + timeline.clientHeight - (parseFloat(style.scrollPaddingBlockEnd) || 0)
      const visibleTurns = new Set([...timeline.querySelectorAll('[data-timeline-turn]')].filter(message => {
        if (message.closest('[inert]')) return false
        const content = message.matches('article') ? message.querySelectorAll(':scope > .message-content > .bubble, :scope > .message-files') : [message]
        const clip = message.closest('.timeline-fold-clip')?.getBoundingClientRect()
        return [...content].some(element => {
          const row = element.getBoundingClientRect()
          return row.width > 0 && Math.min(bottom, row.bottom, clip?.bottom ?? bottom) > Math.max(top, row.top, clip?.top ?? top)
        })
      }).map(message => message.dataset.timelineTurn))
      const visibleMarks = [...document.querySelectorAll('.turn-navigation button[data-visible]')].map(item => item.dataset.turnId)
      if (debug) return {visibleTurns: [...visibleTurns], visibleMarks, scrollTop: timeline.scrollTop,
        scrollEnd: timeline.scrollHeight - timeline.clientHeight, includes, excludes, minimum}
      return visibleMarks.length >= minimum && visibleTurns.size === visibleMarks.length && visibleMarks.every(id => visibleTurns.has(id))
        && includes.every(id => visibleMarks.includes(id)) && excludes.every(id => !visibleMarks.includes(id))
    }
    return page.waitForFunction(check, {includes, excludes, minimum}).catch(async error => {
      const actual = await page.evaluate(check, {includes, excludes, minimum, debug: true})
      throw new Error(`轮次高亮未更新 ${JSON.stringify(actual)}`, {cause: error})
    })
  }

  try {
    const first = await sendTurn(conversation, '第一轮问题')
    const second = await sendTurn(conversation, '第二轮问题')
    const paragraphs = Array.from({length: 44}, (_, index) => `长回答的第 ${index + 1} 段`)
    const third = await sendTurn(conversation, ['第三轮问题', ...paragraphs, '第三轮末尾'].join('\n\n'))
    await page.goto(chatURL(conversation.id))
    await message(third).waitFor()
    assert.equal(await rail.count(), 0, '三轮对话不显示导航')

    const fourth = await sendTurn(conversation, '第四轮问题')
    await message(fourth).waitFor()
    if (mobile) {
      assert.equal(await rail.isVisible(), false, '窄视口隐藏轮次导航')
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), viewport.width)
    } else {
      await page.getByRole('navigation', {name: '聊天轮次导航'}).waitFor()
      const turnIDs = [first, second, third, fourth].map(reply => reply.turnId)
      await mark(4).waitFor()
      assert.deepEqual(await markIDs(), turnIDs, '每个问题及其回答共用一个刻度')
      await waitForHighlights({includes: [fourth.turnId], excludes: [first.turnId]})

      await timeline.evaluate(element => {element.scrollTop = 0})
      await waitForHighlights({includes: [first.turnId, second.turnId], minimum: 2})
      await mark(2).hover()
      const preview = page.getByRole('tooltip')
      await preview.getByText('第二轮问题', {exact: true}).waitFor()
      await preview.getByText('Clara 演示回复：第二轮问题', {exact: true}).waitFor()
      await page.screenshot({path: join(results, name + '-agent-turn-navigation.png')})
      await page.keyboard.press('Escape')
      await preview.waitFor({state: 'hidden'})
      await page.mouse.move(viewport.width - 12, 12)

      await message(third).evaluate(row => {
        const timeline = row.closest('.timeline')
        const top = timeline.getBoundingClientRect().top + parseFloat(getComputedStyle(timeline).scrollPaddingBlockStart)
        timeline.scrollTop += row.getBoundingClientRect().top - top + 120
      })
      await waitForHighlights({includes: [third.turnId], excludes: [first.turnId, second.turnId, fourth.turnId]})
      assert(await timeline.locator(`.mine[data-timeline-turn="${third.turnId}"]`).evaluate(row => {
        const timeline = row.closest('.timeline')
        return row.getBoundingClientRect().bottom < timeline.getBoundingClientRect().top
      }), '仅显示回答时，该轮仍高亮')

      await mark(1).press('Enter')
      const highlightedInput = timeline.locator(`.mine[data-timeline-turn="${first.turnId}"][data-turn-target]`)
      await highlightedInput.waitFor()
      await waitForHighlights({includes: [first.turnId, second.turnId], excludes: [fourth.turnId]})
      assert(await mark(1).evaluate(item => document.activeElement === item), '键盘跳转后保留焦点')
      await highlightedInput.waitFor({state: 'detached'})
      await button('返回最新消息').click()
      await waitForHighlights({includes: [fourth.turnId], excludes: [first.turnId]})
      await page.setViewportSize({width: 980, height: viewport.height})
      await rail.waitFor({state: 'hidden'})
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 980)
      await page.setViewportSize(viewport)
      await rail.waitFor()
      await waitForHighlights({includes: [fourth.turnId]})

      const fifth = await sendTurn(conversation, '第五轮问题')
      await message(fifth).waitFor()
      const endpoint = '**/clara.v1.CloudService/GetTimeline'
      await page.route(endpoint, async route => {
        const {id, before} = route.request().postDataJSON()
        if (id !== conversation.id || before) return route.continue()
        const response = await route.fetch()
        const snapshot = await response.json()
        const messages = snapshot.messages.slice(snapshot.messages.findIndex(item => item.id === second.id))
        const ids = new Set(messages.map(item => item.turnId))
        await route.fulfill({response, json: {...snapshot, messages, hasOlder: true,
          turns: snapshot.turns.filter(turn => ids.has(turn.id)),
          process: snapshot.process?.filter(event => ids.has(event.turnId))}})
      })
      await page.reload()
      await mark(4).waitFor()
      assert.deepEqual(await markIDs(), [second.turnId, third.turnId, fourth.turnId, fifth.turnId])
      await mark(1).click()
      await waitForHighlights({includes: [second.turnId], excludes: [fifth.turnId]})
      assert.equal(await timeline.locator('[data-turn-target]').count(), 0, '只载入回答时也能跳转到该轮')
      await timeline.evaluate(element => {element.scrollTop = 0})
      const anchor = await message(second).boundingBox()
      await button('载入更早的消息').click()
      await mark(5).waitFor()
      assert.deepEqual(await markIDs(), [...turnIDs, fifth.turnId], '加载更早消息后按时间排列并合并跨页轮次')
      assert(Math.abs((await message(second).boundingBox()).y - anchor.y) <= 2, '加载更早消息后保留视口锚点')
      await page.unroute(endpoint)

      const longTurnCount = 50
      await page.route(endpoint, async route => {
        const response = await route.fetch()
        const snapshot = await response.json()
        const pair = snapshot.messages.filter(item => item.turnId === fifth.turnId)
        const turn = snapshot.turns.find(item => item.id === fifth.turnId)
        let sequence = BigInt(snapshot.messages.at(-1).sequence)
        for (let number = 6; number <= longTurnCount; number++) {
          const id = `fixture-turn-${number}`
          snapshot.turns.push({...turn, id})
          snapshot.messages.push(...pair.map(item => ({...item, id: `${id}-${item.role}`, turnId: id, sequence: String(++sequence)})))
        }
        await route.fulfill({response, json: snapshot})
      })
      await page.setViewportSize({width: viewport.width, height: 480})
      await page.reload()
      await page.waitForFunction(turnId => {
        const rail = document.querySelector('.turn-navigation')
        const mark = rail?.lastElementChild
        return rail?.scrollTop > 0 && mark?.dataset.turnId === turnId && mark.hasAttribute('data-visible')
          && mark.getBoundingClientRect().bottom <= rail.getBoundingClientRect().bottom + 1
      }, `fixture-turn-${longTurnCount}`)
      const lastMark = mark(longTurnCount)
      await lastMark.click()
      assert(await lastMark.evaluate(item => item === document.activeElement), '鼠标点击后刻度保留焦点')
      await page.mouse.move(viewport.width - 12, 12)
      await timeline.evaluate(element => {element.scrollTop = 0})
      await page.waitForFunction(() => {
        const rail = document.querySelector('.turn-navigation')
        return rail?.scrollTop === 0 && rail.firstElementChild?.hasAttribute('data-visible')
      })
      await page.unroute(endpoint)
      await page.setViewportSize(viewport)
      await page.reload()

      await message(fourth).getByRole('button', {name: '消息更多操作', exact: true}).press('Enter')
      await button('分支到新聊天').click()
      await page.waitForURL(url => url.href !== chatURL(conversation.id))
      await timeline.locator('.branch-origin').waitFor()
      await mark(4).waitFor()
      assert.equal(await marks.count(), 4, '分支中无 turn ID 的继承消息仍按轮配对')
      assert.equal(await mark(5).count(), 0, '分支只显示继承到分支点的轮次')
    }

    const {presentation} = await request('GetClara', {}, token)
    if (mobile) await button('展开导航').tap()
    await button('Clara').press('Enter')
    await page.locator('.clara-chat').waitFor()
    for (let number = 1; number <= 4; number++) {
      const reply = await sendTurn(presentation, `Clara 第 ${number} 轮`, true)
      if (number === 4) await message(reply).waitFor()
    }
    assert.equal(await rail.count(), 0, '常驻 Clara 超过三轮仍不显示导航')
  } finally {
    await context.close()
  }
}
