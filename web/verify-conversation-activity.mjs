import assert from 'node:assert/strict'

export async function verifyConversationActivity(page, { mobile, drawer, token, rpc }) {
  const backgroundTitle = '后台回复验证'
  const foregroundTitle = '当前聊天验证'
  const { conversation: background } = await rpc('CreateConversation', { title: backgroundTitle }, token)
  await rpc('CreateConversation', { title: foregroundTitle }, token)
  const button = name => page.getByRole('button', { name, exact: true })
  const row = page.locator('.recent-row').filter({ has: button(backgroundTitle) })
  const badge = label => row.locator('[aria-label="' + label + '"]')
  const notices = page.getByRole('region', { name: '回复提醒' })
  const openNotice = notices.getByRole('button', { name: '打开回复 ' + backgroundTitle })
  const input = page.getByRole('textbox', { name: '发送消息', exact: true })
  const activate = locator => mobile ? locator.tap() : locator.click()
  const firstPoll = () => page.waitForResponse(response =>
    response.ok() && response.url().endsWith('/ListConversationActivity'))

  const destination = new URL('/?verify=activity#chat=' + encodeURIComponent(background.id), page.url()).href
  const loaded = firstPoll()
  await page.goto(destination)
  await loaded
  await page.locator('.topbar-title').getByText(backgroundTitle, { exact: true }).waitFor()
  await input.waitFor()

  async function send(text) {
    await input.fill(text)
    await activate(button('发送消息'))
    await page.locator('.message.mine').getByText(text, { exact: true }).waitFor()
  }
  async function switchToForeground() {
    await drawer()
    await activate(button(foregroundTitle))
    await page.locator('.topbar-title').getByText(foregroundTitle, { exact: true }).waitFor()
  }
  async function assertRead() {
    await page.waitForResponse(async response => {
      if (!response.ok() || !response.url().endsWith('/ListConversationActivity')) return false
      const { activities } = await response.json()
      const item = activities.find(item => item.id === background.id)
      return item?.latestReplySequence && item.latestReplySequence === item.readSequence
    })
    await drawer()
    await badge('有未读回复').waitFor({ state: 'hidden' })
    if (mobile) await button('关闭导航').click()
  }

  const firstReply = '后台第一轮 TIMELINE_LIVE_TEST'
  await send(firstReply)
  await switchToForeground()
  await drawer()
  await row.locator('[aria-label="正在生成"],[aria-label="已排队"]').waitFor()
  if (mobile) await button('关闭导航').click()
  await openNotice.waitFor()
  assert.equal(await openNotice.count(), 1)
  await activate(notices.getByRole('button', { name: '关闭提醒 ' + backgroundTitle }))
  await drawer()
  await badge('有未读回复').waitFor()
  const reloaded = firstPoll()
  await page.reload()
  await reloaded
  await drawer()
  await badge('有未读回复').waitFor()
  assert.equal(await openNotice.count(), 0)
  await activate(button(backgroundTitle))
  await page.getByText('Clara 演示回复：' + firstReply, { exact: true }).waitFor()
  await assertRead()

  const secondReply = '后台第二轮 TIMELINE_LIVE_TEST'
  await send(secondReply)
  await switchToForeground()
  await activate(openNotice)
  await page.getByText('Clara 演示回复：' + secondReply, { exact: true }).waitFor()
  await assertRead()
  assert.equal(await openNotice.count(), 0)

  await input.fill('锁定前的草稿')
  await activate(button('聊天选项'))
  await activate(button('锁定聊天'))
  await page.getByText('聊天已锁定', { exact: true }).waitFor()
  assert.equal(await input.count(), 0)
  assert(await page.getByText('Clara 演示回复：' + secondReply, { exact: true }).isVisible())
  await activate(button('解锁聊天'))
  await input.waitFor()
  assert.equal(await input.inputValue(), '锁定前的草稿')

  const activeReply = '查看中的回复 SLOW_TEST'
  await send(activeReply)
  await page.getByText('Clara 演示回复：' + activeReply, { exact: true }).waitFor()
  await firstPoll()
  assert.equal(await openNotice.count(), 0)
}
