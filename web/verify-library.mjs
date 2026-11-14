import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { zipFixture } from './zip-fixture.mjs'

const icon = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jPrsAAAAASUVORK5CYII=', 'base64')
const replacement = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGN4ZmMDAANqAV9VKL3+AAAAAElFTkSuQmCC', 'base64')
const stickerFile = (name, buffer = icon) => ({name, mimeType:'image/png', buffer})
const skillZip = description => ({name:'writing.zip', mimeType:'application/zip', buffer:zipFixture({
  'writing/SKILL.md': `---\nname: writing\ndescription: ${description}\n---\nWriting notes.`,
  'writing/references/style.md': 'Use simple words.',
})})

export async function verifyLibrary(browser, {base, name, mobile, viewport, results, rpc}) {
  const registered = await rpc('Register', {email:`${name}@library.test`, password:'library-test-password'})
  assert(registered.ok, await registered.clone().text())
  const {token} = await registered.json()
  const headers = {authorization:'Bearer ' + token}
  const context = await browser.newContext({viewport, hasTouch:mobile, colorScheme:'dark', acceptDownloads:true})
  const page = await context.newPage()
  page.setDefaultTimeout(8000)
  try {
    await page.addInitScript(token => localStorage.setItem('clara-session', token), token)
    await page.goto(base)
    await page.locator('.home-greeting h1').waitFor()
    const button = label => page.getByRole('button', {name:label, exact:true})
    const heading = label => page.getByRole('heading', {name:label, exact:true})
    const dialog = label => page.getByRole('dialog', {name:label, exact:true})
    async function drawer() {
      if (mobile) await button('展开导航').tap()
    }
    async function sidebar(area, label) {
      await drawer()
      await page.getByRole('complementary', {name:area + '导航'}).getByRole('button', {name:label, exact:true}).click()
      await heading(label).waitFor()
    }
    async function navigate(area) {
      await drawer()
      await page.getByRole('navigation', {name:'主导航'}).getByRole('button', {name:area, exact:true}).click()
    }
    async function confirm(label, action = label) {
      await dialog(label).getByRole('button', {name:action, exact:true}).click()
      await dialog(label).waitFor({state:'hidden'})
    }
    async function downloaded(label, filename) {
      const pending = page.waitForEvent('download')
      await button(label).click()
      const file = await pending
      assert.equal(file.suggestedFilename(), filename)
      return readFile(await file.path())
    }

    await navigate('设置')
    await sidebar('设置', '个性化')
    const rules = page.getByRole('textbox', {name:'全局 AGENTS.md'})
    await rules.fill('请用清楚的中文回答。')
    await button('保存').click()
    await page.getByText('已保存', {exact:true}).waitFor()
    await sidebar('设置', '常规')
    await sidebar('设置', '个性化')
    await rules.waitFor()
    assert.equal(await rules.inputValue(), '请用清楚的中文回答。')
    await rules.fill('')
    await button('保存').click()
    await page.getByText('已保存', {exact:true}).waitFor()
    assert.equal(await rules.inputValue(), '')
    const customRules = await fetch(base + '/library/instructions', {headers})
    assert(customRules.ok)
    assert.equal(await customRules.text(), '')

    await navigate('资料空间')
    await sidebar('资料空间', '技能')
    await page.getByLabel('技能 ZIP', {exact:true}).setInputFiles(skillZip('初始说明'))
    await page.getByText('初始说明', {exact:true}).waitFor()
    await page.getByLabel('技能 ZIP', {exact:true}).setInputFiles(skillZip('覆盖后的说明'))
    await dialog('覆盖同名技能').getByText('writing', {exact:true}).waitFor()
    await confirm('覆盖同名技能', '覆盖技能')
    await page.getByText('覆盖后的说明', {exact:true}).waitFor()
    await page.getByRole('checkbox', {name:'选择技能 writing'}).check()
    const archive = await downloaded('下载所选 ZIP', 'writing.zip')
    assert(archive.includes(Buffer.from('writing/SKILL.md')))
    assert(archive.includes(Buffer.from('writing/references/style.md')))
    await page.screenshot({path:join(results, name + '-library-skills.png')})
    await sidebar('资料空间', '贴纸')
    const stickers = page.getByLabel('贴纸文件', {exact:true})
    await stickers.setInputFiles([stickerFile('cat.png'), stickerFile('dog.png')])
    await page.getByText('已上传 2 张', {exact:true}).waitFor()
    await page.getByText('dog.png', {exact:true}).waitFor()
    await stickers.setInputFiles([stickerFile('cat.png', replacement), stickerFile('dog.png', replacement), stickerFile('bird.png')])
    const duplicate = dialog('覆盖同名贴纸')
    await duplicate.getByText(/cat\.png/).waitFor()
    await duplicate.getByRole('button', {name:'跳过此贴纸'}).click()
    await duplicate.getByText(/dog\.png/).waitFor()
    await confirm('覆盖同名贴纸', '覆盖贴纸')
    await page.getByText('已上传 1 张，已覆盖 1 张，已跳过 1 张', {exact:true}).waitFor()
    await page.getByText('bird.png', {exact:true}).waitFor()
    await page.getByText('cat.png', {exact:true}).click()
    const sticker = dialog('cat.png').getByRole('img', {name:'cat.png'})
    await sticker.waitFor()
    await page.waitForFunction(() => document.querySelector('.sticker-preview img')?.naturalWidth === 1)
    await dialog('cat.png').getByRole('button', {name:'关闭', exact:true}).click()
    assert.deepEqual(await downloaded('下载贴纸 cat.png', 'cat.png'), icon)
    assert.deepEqual(await downloaded('下载贴纸 dog.png', 'dog.png'), replacement)
    await button('重命名 cat.png').click()
    await dialog('重命名贴纸').getByRole('textbox', {name:'名称'}).fill('clara.png')
    await confirm('重命名贴纸', '保存')
    await button('删除贴纸 clara.png').click()
    await confirm('永久删除贴纸', '永久删除')
    await button('删除贴纸 clara.png').waitFor({state:'hidden'})

    await sidebar('资料空间', '技能')
    await page.getByText('覆盖后的说明', {exact:true}).waitFor()
    await button('删除技能 writing').click()
    await confirm('永久删除技能', '永久删除')
    await heading('暂无技能').waitFor()

    await sidebar('资料空间', '全部')
    const library = page.locator('.library-page')
    const file = {name:'notes.txt', mimeType:'text/plain', buffer:Buffer.from('Notes to restore')}
    await library.locator('input[type=file]').setInputFiles(file)
    await button('文件选项 notes.txt').click()
    await button('移到回收站').click()
    await button('notes.txt').waitFor({state:'hidden'})
    await page.getByRole('textbox', {name:'搜索资料空间'}).fill('writing')
    await heading('没有匹配的文件').waitFor()
    await sidebar('资料空间', '回收站')
    await page.getByText(/保留 7 天/).waitFor()
    await button('恢复 notes.txt').waitFor()
    assert.equal(await page.getByRole('list', {name:'回收站项目'}).getByRole('listitem').count(), 1)
    await page.screenshot({path:join(results, name + '-library-trash.png')})
    await sidebar('资料空间', '全部')
    await library.locator('input[type=file]').setInputFiles({...file, buffer:Buffer.from('New notes')})
    await button('notes.txt').waitFor()
    await sidebar('资料空间', '回收站')
    await button('恢复 notes.txt').click()
    await page.getByRole('alert').getByText(/原位置已有同名项目/).waitFor()
    await button('恢复 notes.txt').waitFor()
    await button('关闭错误').click()
    await sidebar('资料空间', '全部')
    await button('文件选项 notes.txt').click()
    await button('移动或重命名').click()
    await dialog('移动或重命名').getByLabel('目标路径').fill('/new-notes.txt')
    await confirm('移动或重命名', '保存')
    await sidebar('资料空间', '回收站')
    await button('恢复 notes.txt').click()
    await button('恢复 notes.txt').waitFor({state:'hidden'})
    await sidebar('资料空间', '全部')
    await button('notes.txt').waitFor()
    await library.locator('input[type=file]').setInputFiles({...file, name:'discard.txt'})
    await button('文件选项 discard.txt').click()
    await button('移到回收站').click()
    await button('discard.txt').waitFor({state:'hidden'})
    await sidebar('资料空间', '回收站')
    await button('永久删除 discard.txt').waitFor()
    await button('清空回收站').click()
    await confirm('清空回收站')
    await heading('回收站为空').waitFor()
    await sidebar('资料空间', '全部')
    await button('notes.txt').waitFor()
    for (const path of ['/AGENTS.md', '/.agents/skills/writing/SKILL.md', '/.agents/stickers/clara.png']) {
      const response = await fetch(base + '/files?path=' + encodeURIComponent(path), {headers})
      assert(!response.ok, `普通文件接口不应返回特殊资源 ${path}`)
    }
  } finally {
    await context.close()
  }
}
