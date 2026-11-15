import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtemp, mkdir, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium, firefox } from 'playwright'
import { zipFixture } from './zip-fixture.mjs'

const root = fileURLToPath(new URL('..', import.meta.url))
const dir = await mkdtemp(join(tmpdir(), 'clara-composer-'))
const results = resolve(root, 'test-results/composer')
await mkdir(results, { recursive: true })
const port = await new Promise((resolve) => {
  const s = createServer().listen(0, '127.0.0.1', () => {
    const p = s.address().port
    s.close(() => resolve(p))
  })
})
const base = 'http://127.0.0.1:' + port
const skills = zipFixture(Object.fromEntries(Array.from({length:180}, (_, index) => {
  const number=String(index).padStart(4,'0')
  return [`skill-${number}/SKILL.md`, `---\nname: Skill ${number}\ndescription: 功能说明 token-${number}\n---\n实际技能内容`]
})))
const binary = process.env.CLARA_TEST_BINARY
const server = spawn(binary || 'go', binary ? ['server'] : ['run', '.', 'server'], {
  cwd: root,
  detached: true,
  stdio: ['ignore', 'ignore', 'inherit'],
  env: {
    ...process.env,
    LISTEN: '127.0.0.1:' + port,
    DATA_ROOT: dir,
    WEB_ROOT: join(root, 'web/dist'),
    ACCOUNT_REGISTRATION: 'true',
    MODEL_DEMO: 'true',
    SECRETS_CONFIG_KEY: Buffer.alloc(32).toString('base64'),
  },
})
async function rpc(method, payload, token) {
  const response = await fetch(base + '/rpc/clara.v1.CloudService/' + method, {
    method: 'POST',
    headers: {
      'content-type': 'application/json',
      'connect-protocol-version': '1',
      ...(token ? { authorization: 'Bearer ' + token } : {}),
    },
    body: JSON.stringify(payload),
  })
  assert(response.ok, await response.clone().text())
  const body = await response.json()
  return body.preferences ?? body.sidebar ?? body
}
async function until(check) {
  for (let i = 0; i < 100; i++) {
    if (await check()) return
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error('condition timed out')
}
try {
  await until(async () => {
    try { return (await fetch(base)).ok } catch { return false }
  })
  for (const [engine, runtime] of [['chromium', chromium], ['firefox', firefox]]) {
    const browser = await runtime.launch()
    try {
      for (const mobile of [false, true]) {
        const name = engine + (mobile ? '-mobile' : '-desktop')
        const viewport = mobile ? {width:390,height:844} : {width:1440,height:1000}
        const {token} = await rpc('Register', {email:name+'@composer.test',password:'composer-test-password'})
        const {conversation} = await rpc('CreateConversation', {clara:true,title:'Clara Bot'}, token)
        const response=await fetch(base+'/library/skills?name=fixtures.zip', {
          method:'POST',headers:{authorization:'Bearer '+token,'content-type':'application/zip'},body:skills,
        })
        assert.equal(response.status,204,await response.text())
        const context=await browser.newContext({viewport,hasTouch:mobile,colorScheme:'dark'})
        const page=await context.newPage()
        page.setDefaultTimeout(10000)
        const errors=[]
        page.on('pageerror',error=>errors.push(error.message))
        await page.addInitScript(token=>localStorage.setItem('clara-session',token),token)
        await page.goto(base)
        await page.locator('.home-greeting h1').waitFor()
        assert.equal(await page.locator('.composer-tray').count(),0)
        await page.locator('.home-greeting').getByRole('button',{name:'Clara Bot 的头像'}).waitFor()
        const button=label=>page.getByRole('button',{name:label,exact:true})
        const input=page.getByRole('textbox',{name:'交给 Clara Cloud'})
        const list=page.getByRole('listbox',{name:'添加内容'})
        const open=async()=>{
          await button('添加内容').click()
          await list.waitFor()
        }
        await input.fill('保留我的草稿')
        await open()
        await page.locator('.composer-actions[aria-busy="false"]').waitFor()
        assert.equal(await input.inputValue(),'')
        assert.deepEqual((await list.getByRole('option').allTextContents()).slice(0,2),[
          '添加照片和文件从计算机上传','从资料空间添加浏览并搜索你的文件',
        ])
        assert(await list.getByRole('option').count()<25)
        const panel=await list.boundingBox()
        const composer=await page.locator('.home .composer').boundingBox()
        assert(Math.abs(panel.width-composer.width)<=2)
        assert(panel.x>=0 && panel.x+panel.width<=viewport.width)
        assert(panel.y>=0 && panel.y+panel.height<=viewport.height)
        await page.screenshot({path:join(results,name+'-actions.png')})
        const actionScroll=list.locator('.composer-action-scroll')
        for(let i=0;i<12;i++) await input.press('ArrowDown')
        const activeSkill=list.getByRole('option',{name:'Skill 0010',exact:true,selected:true})
        await activeSkill.waitFor()
        assert.equal(await input.getAttribute('aria-activedescendant'),await activeSkill.getAttribute('id'))
        assert(await actionScroll.evaluate(node=>{
          const bounds=node.getBoundingClientRect()
          const active=node.querySelector('[aria-selected="true"]').getBoundingClientRect()
          return node.scrollTop>0 && active.top>=bounds.top-1 && active.bottom<=bounds.bottom+1
        }))
        await actionScroll.evaluate(node=>node.scrollTop=node.scrollHeight)
        await list.getByRole('option',{name:'Skill 0179',exact:true}).waitFor()
        assert(await list.getByRole('option').count()<25)
        await input.fill('token-0179')
        await list.getByRole('option',{name:'Skill 0179',exact:true}).waitFor()
        assert.equal(await list.getByRole('option').count(),1)
        await page.screenshot({path:join(results,name+'-search.png')})
        await input.press('Escape')
        assert.equal(await input.inputValue(),'保留我的草稿')
        await open()
        await input.fill('nothing-matches-this')
        await page.getByRole('status').getByText('没有匹配的操作或技能').waitFor()
        await input.press('Enter')
        assert(await list.isVisible())
        assert(await button('发送消息').isDisabled())
        await input.fill('Skill 0179')
        await list.getByRole('option',{name:'Skill 0179',exact:true}).waitFor()
        await input.dispatchEvent('keydown',{key:'Enter',isComposing:true})
        assert(await list.isVisible())
        await input.press('Enter')
        await button('移除技能 Skill 0179').waitFor()
        assert.equal(await input.inputValue(),'保留我的草稿')
        const outgoing=page.waitForRequest('**/clara.v1.CloudService/SendMessage')
        const read=page.waitForResponse(response=>response.ok() && response.url().endsWith('/MarkConversationRead'))
        await button('发送消息').click()
        assert.equal((await outgoing).postDataJSON().text,'使用技能「Skill 0179」（/mnt/skills/skill-0179/SKILL.md）。\n\n保留我的草稿')
        await page.getByText(/Clara 演示回复：使用技能/).waitFor()
        await read
        if(mobile)await button('展开导航').click()
        await button('Clara Bot').click()
        const compact=page.locator('.clara-chat .composer')
        const compactInput=page.getByRole('textbox',{name:'发送消息',exact:true})
        await compactInput.waitFor()
        const baseHeight=(await compact.boundingBox()).height
        assert(baseHeight>=46 && baseHeight<=56, 'resident composer should be a short capsule')
        const addBox=await button('添加内容').boundingBox()
        const sendBox=await button('发送消息').boundingBox()
        assert(Math.abs(addBox.y-sendBox.y)<2)
        const wrapText=await compactInput.evaluate(element=>{
          const context=document.createElement('canvas').getContext('2d')
          context.font=getComputedStyle(element).font
          return 'Q'.repeat(Math.ceil(element.clientWidth/context.measureText('Q').width)+2)
        })
        await compactInput.fill('第一行\n第二行\n第三行')
        await until(async()=>await compact.getAttribute('data-expanded')==='true')
        let expandedInput=await compactInput.boundingBox()
        assert((await button('添加内容').boundingBox()).y>=expandedInput.y+expandedInput.height)
        assert(expandedInput.width>(await compact.boundingBox()).width-30)
        await compactInput.fill(wrapText)
        await until(async()=>await compact.getAttribute('data-expanded')==='true')
        await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))))
        assert.equal(await compact.getAttribute('data-expanded'),'true')
        assert(await compactInput.evaluate(element=>element.clientHeight<parseFloat(getComputedStyle(element).lineHeight)*2))
        await page.screenshot({path:join(results,name+'-expanded.png')})
        await compactInput.fill('保留短框草稿')
        await until(async()=>(await compact.boundingBox()).height<=56)
        await button('添加内容').click()
        await compactInput.fill('Skill 0179')
        await list.getByRole('option',{name:'Skill 0179',exact:true}).click()
        assert.equal(await compactInput.inputValue(),'保留短框草稿')
        await button('移除技能 Skill 0179').click()
        await compact.locator('input[type="file"]').setInputFiles({name:'紧凑输入验证.txt',mimeType:'text/plain',buffer:Buffer.from('attachment fixture')})
        await button('移除 紧凑输入验证.txt').waitFor()
        assert((await compact.boundingBox()).height>baseHeight)
        await button('移除 紧凑输入验证.txt').click()
        await button('选择模型').click()
        await page.locator('.model-popover').waitFor()
        await button('选择模型').click()
        await compactInput.fill('矮输入框验证')
        const residentSend=page.waitForRequest('**/clara.v1.CloudService/SendClaraMessage')
        await button('发送消息').click()
        assert.equal((await residentSend).postDataJSON().text,'矮输入框验证')
        await page.getByText('Clara 演示回复：矮输入框验证',{exact:true}).waitFor()
        await page.locator('.mine').filter({hasText:'矮输入框验证'}).getByRole('button',{name:'引用回复',exact:true}).click()
        await compact.locator('.quote-preview').waitFor()
        assert((await compact.boundingBox()).height>baseHeight)
        await button('取消引用').click()
        await until(async()=>(await compact.boundingBox()).height<=56)
        await page.screenshot({path:join(results,name+'-compact.png')})
        await page.setViewportSize({width:320,height:600})
        await compactInput.fill('多行文字验证\n'.repeat(20))
        await until(async()=>await compact.getAttribute('data-expanded')==='true')
        assert((await compact.boundingBox()).height<=330)
        assert(await compactInput.evaluate(element=>element.scrollHeight>element.clientHeight))
        expandedInput=await compactInput.boundingBox()
        assert((await button('添加内容').boundingBox()).y>=expandedInput.y+expandedInput.height)
        assert(await compact.evaluate(element=>element.scrollWidth<=element.clientWidth))
        await page.screenshot({path:join(results,name+'-expanded-long.png')})
        await button('添加内容').click()
        await list.waitFor()
        const compactMenu=await list.boundingBox()
        assert(compactMenu.x>=0 && compactMenu.x+compactMenu.width<=320)
        assert(compactMenu.y>=0 && compactMenu.y+compactMenu.height<=600)
        await compactInput.press('Escape')
        await until(async()=>await compact.getAttribute('data-expanded')==='true')
        await compactInput.fill('')
        await until(async()=>await compact.getAttribute('data-expanded')==='false')
        await page.setViewportSize(viewport)
        await button('Clara 详情').click()
        await page.locator('.clara-panel').getByRole('button',{name:'定制 Clara'}).click()
        const dialog = page.getByRole('dialog', {name:'定制 Clara'})
        assert.equal(await dialog.locator('.avatar-options button').count(), 7)
        assert.equal(await dialog.locator('.color-options button').count(), 6)
        assert.equal(await page.getByLabel('Clara 头像',{exact:true}).isVisible(), false)
        for (const expression of ['温柔','开心','害羞','惊讶','困困','眨眼']) {
          await button('Clara · ' + expression).click()
          await until(() => dialog.locator('.custom-preview img').evaluate(img => img.complete && img.naturalWidth === 256))
          assert.equal(await dialog.locator('button[aria-pressed="true"]').count(), 1)
        }
        await dialog.screenshot({path:join(results,name+'-customize.png')})
        const checkDialog = async () => {
          const geometry = await dialog.evaluate(node => {
            const r=node.getBoundingClientRect()
            const footer=node.querySelector('.customize-footer').getBoundingClientRect()
            const body=node.querySelector('.customize-body')
            return {x:r.x,y:r.y,right:r.right,bottom:r.bottom,footer:footer.bottom,
              width:innerWidth,height:innerHeight,bodyWidth:body.clientWidth,scrollWidth:body.scrollWidth}
          })
          assert(geometry.x>=0 && geometry.right<=geometry.width)
          assert(geometry.y>=0 && geometry.bottom<=geometry.height)
          assert(geometry.footer<=geometry.height)
          assert(geometry.scrollWidth<=geometry.bodyWidth+1, JSON.stringify(geometry))
        }
        await checkDialog()
        await page.setViewportSize({width:320,height:480})
        await page.evaluate(() => document.documentElement.style.fontSize='20px')
        await checkDialog()
        await button('Clara · 眨眼').scrollIntoViewIfNeeded()
        await page.screenshot({path:join(results,name+'-customize-large-type.png')})
        await page.evaluate(() => document.documentElement.style.removeProperty('font-size'))
        await page.setViewportSize(viewport)
        await button('保存').click()
        await dialog.waitFor({state:'hidden'})
        const presetSaved=(await rpc('ListConversations',{},token)).conversations.find(item=>item.id===conversation.id)
        assert.equal(presetSaved.avatarPath,'preset:clara/wink')
        await page.goto(base)
        await page.locator('.home-greeting img').waitFor()
        await until(() => page.locator('.home-greeting img').evaluate(img=>img.complete && img.naturalWidth===256))
        if(mobile)await button('展开导航').click()
        await button('Clara Bot').click()
        await button('Clara 详情').click()
        await page.locator('.clara-panel').getByRole('button',{name:'定制 Clara'}).click()
        assert.equal(await button('Clara · 眨眼').getAttribute('aria-pressed'),'true')
        await button('桃粉').click()
        assert.equal(await dialog.locator('.custom-preview img').count(),0)
        await button('取消').click()
        await dialog.waitFor({state:'hidden'})
        const unchanged=(await rpc('ListConversations',{},token)).conversations.find(item=>item.id===conversation.id)
        assert.equal(unchanged.avatarPath,'preset:clara/wink')
        await page.locator('.clara-panel').getByRole('button',{name:'定制 Clara'}).click()
        await button('桃粉').click()
        await button('保存').click()
        await dialog.waitFor({state:'hidden'})
        const circleSaved=(await rpc('ListConversations',{},token)).conversations.find(item=>item.id===conversation.id)
        assert.equal(circleSaved.avatarPath || '', '')
        assert.equal(circleSaved.color,'pink')
        await page.locator('.clara-panel').getByRole('button',{name:'定制 Clara'}).click()
        const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a84sAAAAASUVORK5CYII=','base64')
        await page.getByLabel('Clara 头像',{exact:true}).setInputFiles({name:'avatar.png',mimeType:'image/png',buffer:png})
        await page.locator('.custom-preview img').waitFor()
        await button('保存').click()
        await page.getByRole('dialog').waitFor({state:'hidden'})
        const saved=(await rpc('ListConversations',{},token)).conversations.find(item=>item.id===conversation.id)
        assert(saved.avatarPath.endsWith('/avatar.png'))
        await page.goto(base)
        await page.locator('.home-greeting img').waitFor()
        assert(await page.locator('.home-greeting img').evaluate(image=>image.complete && image.naturalWidth===1))
        await page.screenshot({path:join(results,name+'-home.png')})
        await open()
        await page.locator('.composer-actions[aria-busy="false"]').waitFor()
        await page.evaluate(()=>document.documentElement.style.setProperty('--interface-size','20px'))
        await page.setViewportSize({width:320,height:480})
        await input.fill('Skill')
        await until(async () => {
          const bounds = await list.boundingBox()
          return bounds && bounds.x >= 0 && bounds.x + bounds.width <= 320
            && bounds.y >= 0 && bounds.y + bounds.height <= 480
        })
        const narrow=await list.boundingBox()
        assert(narrow.x>=0 && narrow.x+narrow.width<=320)
        assert(narrow.y>=0 && narrow.y+narrow.height<=480)
        await input.press('Escape')
        await page.setViewportSize(viewport)
        await page.route('**/clara.v1.CloudService/ListSkills',route=>route.abort())
        await open()
        await page.getByRole('status').getByText('技能加载失败').waitFor()
        assert(await list.getByRole('option',{name:'添加照片和文件',exact:true}).isVisible())
        await page.unroute('**/clara.v1.CloudService/ListSkills')
        await list.getByRole('button',{name:'重试',exact:true}).click()
        await page.locator('.composer-actions[aria-busy="false"]').waitFor()
        await input.fill('token-0179')
        await list.getByRole('option',{name:'Skill 0179',exact:true}).waitFor()
        assert.deepEqual(errors,[])
        await context.close()
        console.log(name+': composer passed')
      }
    } finally { await browser.close() }
  }
} finally {
  try { process.kill(-server.pid,'SIGTERM') } catch {}
  if(server.exitCode===null)await new Promise(resolve=>server.once('exit',resolve))
  await rm(dir,{recursive:true,force:true})
}
