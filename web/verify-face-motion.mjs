import assert from 'node:assert/strict'
import { mkdir, rename, writeFile } from 'node:fs/promises'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium, firefox } from 'playwright'
import { createServer } from 'vite'

const web = dirname(fileURLToPath(import.meta.url))
const results = process.env.CLARA_TEST_RESULTS || resolve(web, '../test-results')
const expressions = ['gentle', 'happy', 'shy', 'surprised', 'wink', 'concerned', 'love', 'affirm', 'curious', 'refuse']
const states = {
  idle: 'gentle', queued: 'queued', thinking: 'thinking', working: 'focused', organizing: 'organizing',
  waiting: 'attentive', paused: 'paused', connecting: 'connecting', error: 'error',
}
const reports = []
await mkdir(results, {recursive: true})
const server = await createServer({root: web, logLevel: 'error', server: {host: '127.0.0.1', port: 0}})

async function verifyMotion(browser, name, url) {
  const context = await browser.newContext({viewport: {width: 1080, height: 1800}})
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  page.setDefaultTimeout(8000)
  const face = page.locator('.preview-face')
  const patch = value => page.evaluate(value => window.__facePreview.set(value), value)
  const express = (expression, duration = 4000) => page.evaluate(({expression, duration}) => window.__facePreview.express(expression, duration), {expression, duration})
  const pose = value => face.locator(`:scope[data-expression="${value}"]`).waitFor()
  const signature = () => face.locator('svg').innerHTML()
  const advance = milliseconds => page.clock.runFor(milliseconds)
  const head = () => face.locator('.clara-face-body').evaluate(body => {
    const transforms = body.transform.baseVal
    return {x: transforms.getItem(0).matrix.e - 64, roll: transforms.getItem(1).angle}
  })
  const gaze = () => face.locator('.clara-face-gaze').evaluate(node => node.transform.baseVal.getItem(0).matrix.e)
  const upright = {x: 0, roll: 0}

  try {
    await page.clock.install()
    await page.goto(url)
    await page.waitForFunction(() => !!window.__facePreview)
    await face.waitFor()
    await advance(300)
    assert.deepEqual(await page.locator('.mood-grid').first().locator('.clara-face').evaluateAll(nodes => nodes.map(node => node.dataset.expression)), expressions)
    const ids = await page.locator('.clara-face [id]').evaluateAll(nodes => nodes.map(node => node.id))
    assert.equal(new Set(ids).size, ids.length, '多个头像的 SVG ID 独立')
    if (name === 'chromium') await page.locator('#face-gallery').screenshot({path: join(results, 'clara-face-preview.png')})

    for (const expression of expressions) {
      await express(expression)
      await pose(expression)
      await advance(800)
      await face.screenshot({path: join(results, `${name}-face-motion-${expression}.png`)})
    }
    await advance(4100)
    await pose('gentle')

    await face.focus()
    await page.keyboard.press('Enter')
    await pose('happy')
    await advance(1000)
    const settledHappy = await signature()
    await page.keyboard.press('Space')
    await advance(130)
    assert.notEqual(await signature(), settledHappy, '同一种开心被再次激活时重新播放动作')
    await advance(1900)
    await pose('gentle')

    const stage = page.locator('.stage')
    for (const dark of [true, false]) {
      await page.getByRole('checkbox', {name: '深色背景'}).setChecked(dark)
      const theme = dark ? 'dark' : 'light'
      for (const [selector, size] of [['.stage-toolbar', 32], ['.stage-resident', 51]]) {
        const sample = page.locator(`${selector} .clara-face`)
        assert.equal((await sample.boundingBox()).width, size)
      }
      await patch({size: 32, expression: undefined})
      await pose('gentle')
      const bounds = await face.boundingBox()
      const clip = await face.locator('clipPath').innerHTML()
      await express('happy')
      await pose('happy')
      await advance(330)
      const peak = await head()
      assert(peak.roll >= 3 && peak.x > 1, `开心弹起时向右偏：${JSON.stringify(peak)}`)
      assert.deepEqual(await face.boundingBox(), bounds, '弹起时点击区域固定')
      assert.equal(await face.locator('clipPath').innerHTML(), clip, '圆形裁切固定')
      if (name === 'chromium') await stage.screenshot({path: join(results, `clara-face-${theme}-happy-peak.png`)})
      await advance(820)
      assert.deepEqual(await head(), upright, '开心的停留姿势回正')
      for (const side of ['left', 'right']) {
        const box = await face.locator(`.clara-face-eye-${side}`).boundingBox()
        assert(box.height > 5, `32px 开心停留时应睁开${side}眼`)
      }
      assert.equal(await face.locator('.clara-face-mouth').getAttribute('opacity'), '1.000')
      if (name === 'chromium') await stage.screenshot({path: join(results, `clara-face-${theme}-happy-hold.png`)})
    }
    await patch({size: 72})

    await patch({expression: undefined})
    await pose('gentle')
    await advance(240)
    assert.deepEqual(await head(), upright, '空闲时保持正向')
    await express('curious')
    await pose('curious')
    await advance(90)
    assert(await gaze() > .3, '好奇先移动视线')
    assert.deepEqual(await head(), upright, '视线先于头部起动')
    await advance(305)
    const peek = await head()
    assert(peek.roll > 5 && peek.x > 4, `好奇时整张脸侧探：${JSON.stringify(peek)}`)
    const eyeWidths = await face.locator('.clara-face-gaze > path').evaluateAll(eyes => eyes.map(eye => eye.getBBox().width))
    assert(eyeWidths[0] < eyeWidths[1] * .9, '侧探时远侧眼略窄')
    if (name === 'chromium') await stage.screenshot({path: join(results, 'clara-face-curious-peak.png')})
    await advance(660)
    assert.deepEqual(await head(), upright, '侧探结束后回正')

    await express('refuse')
    await pose('refuse')
    await advance(230)
    assert((await head()).x < -5, '拒绝时先向左摆头')
    await advance(310)
    assert((await head()).x > 5, '拒绝时再向右摆头')
    await advance(340)
    assert.deepEqual(await head(), upright, '摆头结束后回正')

    await express('curious', 1300)
    await pose('curious')
    await advance(380)
    await express('shy', 4000)
    await pose('shy')
    await advance(1600)
    await pose('shy')
    assert.deepEqual(await head(), upright, '中途打断不会留下旧的头部变换')
    await patch({state: 'working'})
    await advance(2500)
    await pose('focused')

    for (const [state, expression] of Object.entries(states)) {
      await patch({state, expression: undefined, inputActive: true})
      await pose(state === 'idle' ? 'input' : expression)
      await advance(350)
      if (state === 'paused') assert.equal(await face.getAttribute('data-animation'), 'idle', '暂停姿态稳定后停止动画帧')
    }
    await patch({state: 'idle', inputActive: true, expression: undefined})
    await pose('input')
    await express('curious')
    await pose('curious')
    await advance(4100)
    await pose('input')
    await patch({inputActive: false})
    await pose('gentle')

    await page.clock.fastForward(61_000)
    await face.locator(':scope[data-sleeping="true"]').waitFor()
    await pose('sleepy')
    await page.keyboard.press('Escape')
    await face.locator(':scope[data-sleeping="false"]').waitFor()
    await pose('gentle')
    await patch({state: 'working'})
    await page.clock.fastForward(61_000)
    assert.equal(await face.getAttribute('data-sleeping'), 'false', '工作中不进入睡眠')
    await pose('focused')
    await patch({state: 'waiting'})
    await express('happy')
    await pose('attentive')

    await patch({state: 'idle', expression: undefined})
    await express('curious')
    await pose('curious')
    await advance(380)
    await patch({visible: false})
    await face.locator(':scope[data-motion="paused"]').waitFor()
    await pose('gentle')
    await advance(100)
    assert.deepEqual(await head(), upright, '隐藏时清除头部变换')
    const hidden = await signature()
    await advance(1000)
    assert.equal(await signature(), hidden, '隐藏后 SVG 属性停止变化')
    await patch({visible: true})
    await pose('gentle')
    await advance(400)
    assert.deepEqual(await head(), upright, '恢复显示不重播旧动作')

    await patch({reducedMotion: true})
    await face.locator(':scope[data-motion="reduced"]').waitFor()
    await express('curious')
    await pose('curious')
    await advance(100)
    const reduced = await signature()
    await advance(1000)
    assert.equal(await signature(), reduced, '减少动态时保持静态目标表情')
    assert.deepEqual(await head(), upright, '减少动态时保持正向')
    assert.equal(await face.evaluate(node => node.getAnimations({subtree: true}).filter(animation => animation.playState === 'running').length), 0)

    await patch({state: 'working', expression: undefined, reducedMotion: false})
    await pose('focused')
    await advance(700)
    await page.clock.pauseAt(new Date(await page.evaluate(() => Date.now() + 100)))
    const beforePointer = await signature()
    await page.mouse.move(8, 8)
    await page.mouse.move(1000, 600)
    assert.equal(await signature(), beforePointer, '鼠标移动不控制头像')
    await advance(1000)
    assert.deepEqual(await head(), upright, '工作时不因指针移动侧探')

    await face.evaluate(node => {node.style.position = 'fixed'; node.style.top = '-1000px'})
    await face.locator(':scope[data-motion="paused"]').waitFor()
    await advance(100)
    const offscreen = await signature()
    await advance(1000)
    assert.equal(await signature(), offscreen, '离屏后 SVG 属性停止变化')
    await face.evaluate(node => {node.style.position = ''; node.style.top = ''})
    await face.locator(':scope[data-motion="full"]').waitFor()

    await patch({mounted: false})
    await face.waitFor({state: 'detached'})
    await advance(5000)
    await patch({mounted: true, state: 'idle', expression: undefined})
    await face.waitFor()
    await pose('gentle')
    assert.deepEqual(errors, [], '动作检查不产生浏览器异常')
    const report = {browser: name, expressions, realSizes: [32, 51], openSmile: true, headPeek: true, headShake: true,
      repeat: true, interruption: true, inputPriority: true,
      sleepWake: true, hiddenCleanup: true, reducedMotion: true, noPointerFollow: true, offscreenCleanup: true, errors}
    reports.push(report)
    console.log(`${name}: Face motion passed`)
  } finally {
    await context.close()
  }
}

async function recordPreview(browser, url) {
  const context = await browser.newContext({viewport: {width: 1080, height: 760}, recordVideo: {dir: results, size: {width: 1080, height: 760}}})
  const page = await context.newPage()
  const video = page.video()
  await page.goto(url)
  await page.waitForFunction(() => !!window.__facePreview)
  await page.evaluate(() => window.__facePreview.set({size: 144}))
  for (const dark of [true, false]) {
    await page.getByRole('checkbox', {name: '深色背景'}).setChecked(dark)
    for (const expression of ['happy', 'curious', 'shy', 'wink', 'refuse']) {
      await page.evaluate(expression => window.__facePreview.express(expression, 1700), expression)
      await page.waitForTimeout(1950)
    }
  }
  await context.close()
  await rename(await video.path(), join(results, 'clara-face-motion.webm'))
}

try {
  await server.listen()
  const url = `http://127.0.0.1:${server.httpServer.address().port}/face-preview.html`
  for (const [name, type] of [['chromium', chromium], ['firefox', firefox]]) {
    const browser = await type.launch()
    try {
      await verifyMotion(browser, name, url)
      if (name === 'chromium' && process.env.CLARA_FACE_VIDEO !== '0') await recordPreview(browser, url)
    } finally {
      await browser.close()
    }
  }
  await writeFile(join(results, 'clara-face-motion-qa.json'), JSON.stringify(reports, null, 2) + '\n')
} finally {
  await server.close()
}
