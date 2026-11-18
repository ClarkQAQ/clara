import assert from 'node:assert/strict'
import { join } from 'node:path'

export async function verifyClaraReactions(browser, {base, name, mobile, viewport, results, rpc}) {
  const registration = await rpc('Register', {email: `${name}@clara-reactions.test`, password: 'reaction-test-password'})
  assert(registration.ok, await registration.clone().text())
  const {token} = await registration.json()
  const resident = await rpc('GetClara', {}, token)
  assert(resident.ok, await resident.clone().text())
  const {presentation: {id}} = await resident.json()
  const url = `${base}/#chat=${encodeURIComponent(id)}`
  const context = await browser.newContext({viewport, hasTouch: mobile, colorScheme: 'dark'})
  await context.addInitScript(value => localStorage.setItem('clara-session', value), token)
  const page = await context.newPage()
  page.setDefaultTimeout(8000)

  const prompt = 'CLARA_REACTION_TEST'
  const reply = 'Clara 演示回复：' + prompt
  const message = (tab, text) => tab.locator('.clara-chat article.message').filter({has: tab.getByText(text, {exact: true})})
  const badge = (row, actor) => row.locator(`.clara-reaction-badges [data-actor='${actor}']`)
  const setEmoji = async (row, actor, emoji) => {
    await badge(row, actor).filter({hasText: emoji}).waitFor()
    assert.equal(await badge(row, actor).textContent(), emoji)
  }
  const button = (root, label) => root.getByRole('button', {name: label, exact: true})
  const open = async row => {
    const trigger = button(row, '添加表情')
    if (mobile) await trigger.tap()
    else await trigger.press('Enter')
    await page.getByRole('dialog', {name: '添加表情'}).waitFor()
    return trigger
  }
  const picker = page.getByRole('dialog', {name: '添加表情'})
  const emojiButton = value => picker.locator('.clara-reaction-emoji').filter({hasText: new RegExp(`^${value}$`, 'u')})
  const buttonShape = node => {
    const {width, height} = node.getBoundingClientRect()
    return {width, height, radius: getComputedStyle(node).borderRadius}
  }

  try {
    await page.goto(url)
    await page.getByRole('textbox', {name: '发送消息'}).fill(prompt)
    await button(page, '发送消息').click()
    const sent = message(page, prompt)
    const answer = message(page, reply)
    await answer.waitFor()
    await setEmoji(sent, 'clara', '👍')
    assert.equal(await badge(sent, 'user').count(), 0)

    const other = await context.newPage()
    other.setDefaultTimeout(8000)
    await other.goto(url)
    const mirrored = message(other, prompt)
    await setEmoji(mirrored, 'clara', '👍')
    await page.bringToFront()

    const replyAction = button(sent, '引用回复')
    const circle = {width: 28, height: 28, radius: '50%'}
    if (!mobile) await replyAction.hover()
    assert.deepEqual(await replyAction.evaluate(buttonShape), circle)
    const quickTrigger = await open(sent)
    assert.deepEqual(await quickTrigger.evaluate(buttonShape), circle)
    const smile = await quickTrigger.locator('svg').boundingBox()
    const replyArrow = await replyAction.locator('svg').boundingBox()
    assert(smile && replyArrow)
    assert.equal(smile.width, 15)
    assert.equal(smile.height, 15)
    const offset = mobile
      ? smile.x + smile.width / 2 - (replyArrow.x + replyArrow.width / 2)
      : smile.y + smile.height / 2 - (replyArrow.y + replyArrow.height / 2)
    assert(Math.abs(offset) < 0.5, `Message action icons are off center by ${offset}px`)
    if (mobile) await emojiButton('👍').click()
    else {
      await emojiButton('🩷').press('ArrowRight')
      assert(await emojiButton('👍').evaluate(node => document.activeElement === node))
      await page.keyboard.press('Enter')
    }
    await setEmoji(sent, 'user', '👍')
    await setEmoji(mirrored, 'user', '👍')
    await setEmoji(sent, 'clara', '👍')

    await open(sent)
    await picker.screenshot({path: join(results, `${name}-clara-quick-reactions.png`)})
    await button(picker, '更多表情').click()
    const search = picker.getByRole('searchbox', {name: '搜索表情'})
    await picker.getByRole('heading', {name: '推荐', exact: true}).waitFor()
    await picker.getByRole('heading', {name: '笑脸与情感', exact: true}).waitFor()
    const box = await picker.boundingBox()
    assert(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= viewport.width && box.y + box.height <= viewport.height)
    await page.screenshot({path: join(results, `${name}-clara-reactions.png`)})
    await button(picker, '动物与自然').click()
    await emojiButton('🐱').waitFor()
    await search.fill('火焰')
    await emojiButton('🔥').click()
    await setEmoji(mirrored, 'user', '🔥')
    await setEmoji(mirrored, 'clara', '👍')
    await page.waitForFunction(chat => {
      const recent = JSON.parse(localStorage.getItem(`clara.recent-reactions.${chat}`) ?? '[]')
      return recent[0] === '🔥'
    }, id)

    await page.reload()
    await setEmoji(sent, 'user', '🔥')
    await setEmoji(sent, 'clara', '👍')
    const trigger = await open(sent)
    await button(picker, '更多表情').click()
    await button(picker, '最近使用').click()
    await emojiButton('🔥').waitFor()
    await page.keyboard.press('Escape')
    await picker.waitFor({state: 'hidden'})
    assert(await trigger.evaluate(node => document.activeElement === node))

    await open(sent)
    await button(picker, '更多表情').click()
    await search.fill('火焰')
    await emojiButton('🔥').click()
    await badge(sent, 'user').waitFor({state: 'hidden'})
    await badge(mirrored, 'user').waitFor({state: 'hidden'})
    await setEmoji(sent, 'clara', '👍')

    await open(answer)
    await emojiButton('👍').click()
    await setEmoji(answer, 'user', '👍')
    await button(answer, '移除你的表情 👍').click()
    await badge(answer, 'user').waitFor({state: 'hidden'})
  } finally {
    await context.close()
  }
}
