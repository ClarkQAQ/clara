import assert from 'node:assert/strict'

export async function verifyTemporaryChat(page, { base, mobile, rpc, token, shot }) {
  const button = name => page.getByRole('button', { name, exact: true })
  const activate = target => mobile ? target.tap() : target.click()
  const toggle = button('临时聊天')
  const save = button('保存聊天')
  const label = page.locator('.temporary-label')
  const title = page.locator('.topbar-title')
  const input = page.getByRole('textbox', { name: '发送消息', exact: true })
  const tooltip = page.locator('.control-tooltip:popover-open')

  async function begin(text) {
    await activate(toggle)
    assert.equal(await toggle.getAttribute('aria-pressed'), 'true')
    await page.getByRole('heading', { name: '临时聊天', exact: true }).waitFor()
    await input.fill(text)
    const created = page.waitForResponse(response => response.ok() && response.url().endsWith('/CreateConversation'))
    await activate(button('发送消息'))
    const { conversation } = await (await created).json()
    assert.equal(conversation.temporary, true)
    await save.waitFor()
    await label.waitFor()
    await page.locator('.timeline .message.mine').getByText(text, { exact: true }).waitFor()
    assert.equal(new URL(page.url()).hash, '')
    return conversation.id
  }

  async function checkRemoved(id) {
    for (let attempt = 0; attempt < 30; attempt++) {
      const response = await rpc('GetTimeline', { id }, token)
      if (response.status === 404) return
      await new Promise(resolve => setTimeout(resolve, 100))
    }
    assert.fail('离开后仍能读取临时聊天')
  }

  async function goHome() {
    if (mobile) await activate(button('展开导航'))
    await activate(page.getByRole('navigation', { name: '主导航' }).getByRole('button', { name: '主页', exact: true }))
    await toggle.waitFor()
  }

  await page.goto(base)
  await toggle.waitFor()
  assert.equal(await page.locator('.topbar').getByRole('button', { name: '搜索聊天', exact: true }).count(), 0)
  if (!mobile) {
    await page.bringToFront()
    const viewport = page.viewportSize()
    await page.mouse.move(viewport.width / 2, viewport.height / 2)
    await toggle.hover()
    await tooltip.getByText('临时聊天', { exact: true }).waitFor()
    const box = await tooltip.boundingBox()
    assert(box.x >= 0 && box.y >= 0 && box.x + box.width <= viewport.width && box.y + box.height <= viewport.height)
    await page.keyboard.press('Escape')
    await tooltip.waitFor({ state: 'hidden' })
    await page.keyboard.press('Tab')
    await toggle.focus()
    await tooltip.waitFor()
  }

  await activate(toggle)
  await page.getByRole('heading', { name: '临时聊天', exact: true }).waitFor()
  await tooltip.waitFor({ state: 'hidden' })
  await shot('temporary-home')
  await activate(toggle)
  assert.equal(await toggle.getAttribute('aria-pressed'), 'false')

  const prompt = '临时保存流程 TIMELINE_LIVE_TEST'
  const savedId = await begin(prompt)
  const list = await (await rpc('ListConversations', {}, token)).json()
  assert(!list.conversations?.some(item => item.id === savedId))
  const results = await (await rpc('SearchMessages', { term: '临时保存流程' }, token)).json()
  assert(!results.hits?.some(item => item.conversationId === savedId))
  await button('停止回复').waitFor()
  await input.fill('保存时仍在编辑的草稿')
  const saving = page.waitForResponse(response => response.ok() && response.url().endsWith('/SaveTemporaryConversation'))
  await activate(save)
  const { conversation: saved } = await (await saving).json()
  assert.equal(saved.id, savedId)
  assert(!saved.temporary)
  await label.waitFor({ state: 'hidden' })
  assert.equal(new URLSearchParams(new URL(page.url()).hash.slice(1)).get('chat'), savedId)
  assert.equal(await input.inputValue(), '保存时仍在编辑的草稿')
  await page.getByText('Clara 演示回复：' + prompt, { exact: true }).waitFor()
  await button('评价回复').waitFor()
  await title.getByText('演示 · ' + prompt, { exact: true }).waitFor()

  await goHome()
  const abandoned = await begin('离开时丢弃 TIMELINE_LIVE_TEST')
  await goHome()
  await checkRemoved(abandoned)

  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.waitForFunction(() => document.documentElement.dataset.reducedMotion === 'true')
  const refreshPrompt = '临时刷新 FAIL_TITLE_SHIMMER_TEST'
  const reloaded = await begin(refreshPrompt)
  await page.getByText('Clara 演示回复：' + refreshPrompt, { exact: true }).waitFor()
  assert.equal(await button('评价回复').count(), 0)
  const pendingTitle = title.and(page.locator('[data-title-pending="true"]'))
  await pendingTitle.getByText(refreshPrompt, { exact: true }).waitFor()
  assert.equal(await pendingTitle.evaluate(element => getComputedStyle(element).animationName), 'none')
  await pendingTitle.waitFor({ state: 'detached' })
  await title.getByText(refreshPrompt, { exact: true }).waitFor()
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  await shot('temporary-chat')
  await page.reload()
  await toggle.waitFor()
  assert.equal(await toggle.getAttribute('aria-pressed'), 'false')
  assert.equal(new URL(page.url()).hash, '')
  await checkRemoved(reloaded)
  const history = await (await rpc('ListConversations', {}, token)).json()
  assert(history.conversations.some(item => item.id === savedId))

  await page.route('**/clara.v1.CloudService/GetTimeline', route => route.fulfill({
    status: 404, json: { code: 'not_found', message: '聊天已不存在' },
  }), { times: 1 })
  await activate(toggle)
  await input.fill('验证已回收的临时聊天')
  const expired = page.waitForResponse(response => response.ok() && response.url().endsWith('/CreateConversation'))
  await activate(button('发送消息'))
  const { conversation: expiredChat } = await (await expired).json()
  await page.getByRole('alert').getByText('临时聊天已结束', { exact: true }).waitFor()
  await toggle.waitFor()
  assert.equal(await toggle.getAttribute('aria-pressed'), 'false')
  await checkRemoved(expiredChat.id)
}
