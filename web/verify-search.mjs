import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdir, mkdtemp, readFile, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { chromium, firefox } from 'playwright'

const root = fileURLToPath(new URL('..', import.meta.url))
const dir = await mkdtemp(join(tmpdir(), 'clara-search-'))
const screenshots = process.env.CLARA_TEST_RESULTS
const port = await new Promise(resolve => {
  const listener = createServer().listen(0, '127.0.0.1', () => {
    const port = listener.address().port
    listener.close(() => resolve(port))
  })
})
const base = `http://127.0.0.1:${port}`
const binary = process.env.CLARA_TEST_BINARY
const server = spawn(binary || 'go', binary ? ['server'] : ['run', '.', 'server'], {
  cwd: root, detached: true, stdio: ['ignore', 'ignore', 'inherit'],
  env: { ...process.env, LISTEN: `127.0.0.1:${port}`, DATA_ROOT: dir, DATABASE_URL: '', WEB_ROOT: join(root, 'web/dist'),
    ACCOUNT_REGISTRATION: 'true', MODEL_DEMO: 'true', SECRETS_CONFIG_KEY: Buffer.alloc(32).toString('base64') },
})

async function rpc(method, body, token) {
  const response = await fetch(`${base}/api/rpc/clara.v1.CloudService/${method}`, {
    method: 'POST', body: JSON.stringify(body),
    headers: { 'Content-Type': 'application/json', 'Connect-Protocol-Version': '1',
      ...(token ? { Authorization: 'Bearer ' + token } : {}) },
  })
  assert(response.ok, `${method}: ${await response.clone().text()}`)
  return response.json()
}

async function until(check) {
  for (let retry = 0; retry < 150; retry++) {
    if (await check()) return
    await delay(100)
  }
  throw new Error('Search condition timed out')
}

try {
  if (screenshots) await mkdir(screenshots, { recursive: true })
  await until(async () => {
    try { return (await fetch(base)).ok } catch { return false }
  })
  const { token } = await rpc('Register', { email: 'search@example.test', password: 'search-testing-password' })
  for (let index = 1; index <= 7; index++) {
    await rpc('CreateConversation', { title: `最近聊天 ${index}` }, token)
  }
  const { conversation } = await rpc('CreateConversation', { title: '正文命中会话' }, token)
  await rpc('SendMessage', { id: conversation.id, text: '前文'.repeat(100) + '全局搜索关键字' + '后文'.repeat(100), requestId: 'search-body' }, token)
  const { conversation: temporary } = await rpc('CreateConversation', { title: '全局搜索临时聊天', temporary: true }, token)
  await rpc('SendMessage', { id: temporary.id, text: '全局搜索临时内容', requestId: 'search-private' }, token)
  const { sidebar } = await rpc('GetSidebar', {}, token)
  await rpc('PutSidebarGroup', { group: { title: '全局搜索项目' }, version: sidebar?.version ?? '0' }, token)

  for (const [name, body] of [
    ['全局搜索图像.png', await readFile(join(root, 'web/public/assets/clara/happy.png'))],
    ['全局搜索文档.md', '# 文档内容'],
  ]) {
    const url = new URL('/api/files', base)
    url.searchParams.set('path', '/nested/' + name)
    const response = await fetch(url, { method: 'PUT', body, headers: { Authorization: 'Bearer ' + token } })
    assert(response.ok, await response.text())
  }
  const hidden = await rpc('SearchMessages', { term: '全局搜索临时内容' }, token)
  assert.equal((hidden.hits ?? []).length, 0)

  for (const [engine, runtime] of [['chromium', chromium], ['firefox', firefox]]) {
    const browser = await runtime.launch()
    try {
      for (const mobile of [false, true]) {
        const context = await browser.newContext({ viewport: mobile ? { width: 390, height: 844 } : { width: 1440, height: 1000 },
          hasTouch: mobile, colorScheme: mobile ? 'light' : 'dark', acceptDownloads: true })
        const page = await context.newPage()
        page.setDefaultTimeout(8000)
        const errors = []
        page.on('pageerror', error => errors.push(error.message))
        await page.addInitScript(token => localStorage.setItem('clara-session', token), token)
        await page.goto(base)
        const button = name => page.getByRole('button', { name, exact: true })
        const open = async () => {
          if (mobile && !(await button('搜索聊天').isVisible())) await button('展开导航').click()
          await button('搜索聊天').click()
        }
        const modal = page.getByRole('dialog', { name: '搜索', exact: true })
        const query = modal.getByRole('combobox', { name: '搜索词' })
        const result = text => modal.getByRole('option').filter({ hasText: text })
        const boundsFit = async dialog => {
          const box = await dialog.boundingBox()
          assert(box && box.x >= 0 && box.y >= 0 && box.x + box.width <= (mobile ? 390 : 1440)
            && box.y + box.height <= (mobile ? 844 : 1000))
        }
        const capture = name => {
          if (screenshots && engine === 'chromium') return page.screenshot({
            path: join(screenshots, `search-${mobile ? 'mobile' : 'desktop'}-${name}.png`),
          })
        }
        await open()
        await modal.getByRole('option').nth(5).waitFor()
        assert.equal(await modal.getByRole('option').count(), 6)
        assert.equal(await result('全局搜索临时聊天').count(), 0)
        assert.equal(await query.evaluate(input => input === document.activeElement), true)
        await boundsFit(modal)
        await capture('recent')
        await query.press('Escape')
        await modal.waitFor({ state: 'hidden' })
        assert.equal(await button('搜索聊天').evaluate(node => node === document.activeElement), true)

        await open()
        await query.fill('全局搜索')
        const matched = result('正文命中会话')
        await matched.getByText(/全局搜索关键字/).waitFor()
        await result('全局搜索图像.png').waitFor()
        await result('全局搜索文档.md').waitFor()
        await result('全局搜索项目').waitFor()
        assert.equal(await matched.count(), 1)
        assert.equal(await result('全局搜索临时聊天').count(), 0)
        await capture('results')
        await button('图像').click()
        const image = modal.getByRole('option', { name: '全局搜索图像.png' })
        await image.locator('img').waitFor()
        await capture('images')
        await query.press('ArrowDown')
        assert.equal(await image.getAttribute('aria-selected'), 'true')
        await query.press('Enter')
        const preview = page.getByRole('dialog', { name: '图像预览' })
        const photo = preview.getByRole('img', { name: '全局搜索图像.png' })
        await photo.waitFor()
        await until(() => photo.evaluate(node => node.complete && node.naturalWidth > 0))
        await page.keyboard.press('Escape')
        await query.waitFor()
        assert.equal(await query.inputValue(), '全局搜索')

        await button('文件').click()
        const downloaded = page.waitForEvent('download')
        await result('全局搜索文档.md').click()
        assert.equal((await downloaded).suggestedFilename(), '全局搜索文档.md')
        await button('清除').click()
        await modal.getByRole('option').nth(5).waitFor()
        await query.fill('最近聊天 1')
        await query.press('ArrowDown')
        await query.press('Enter')
        await modal.waitFor({ state: 'hidden' })
        await page.locator('.topbar-title').getByText('最近聊天 1', { exact: true }).waitFor()

        await open()
        await query.fill('全局搜索项目')
        await result('全局搜索项目').click()
        await modal.waitFor({ state: 'hidden' })
        await page.getByRole('textbox', { name: '在「全局搜索项目」中新建聊天' }).waitFor()
        assert.deepEqual(errors, [])
        await context.close()
        console.log(`${engine}-${mobile ? 'mobile' : 'desktop'} search passed`)
      }
    } finally {
      await browser.close()
    }
  }
} finally {
  try { process.kill(-server.pid, 'SIGTERM') } catch {}
  if (server.exitCode === null && server.signalCode === null) await new Promise(resolve => server.once('exit', resolve))
  await rm(dir, { recursive: true, force: true })
}
