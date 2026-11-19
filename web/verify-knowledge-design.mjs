import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdir, mkdtemp, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { parseArgs } from 'node:util'
import { chromium } from 'playwright'

const root = fileURLToPath(new URL('..',import.meta.url))
const {values} = parseArgs({options:{
  baseline:{type:'boolean'},
  binary:{type:'string'},
  smoke:{type:'boolean'},
  'web-root':{type:'string',default:join(root,'web','dist')},
  output:{type:'string'},
}})
const baseline = !!values.baseline
const results = resolve(values.output || join(root,'test-results',baseline ? 'knowledge-redesign-before' : 'knowledge-redesign-after'))
const serverData = await mkdtemp(join(tmpdir(),'clara-knowledge-design-'))
const port = await new Promise((resolve,reject) => {
  const probe = createServer()
  probe.once('error',reject)
  probe.listen(0,'127.0.0.1',() => {
    const {port} = probe.address()
    probe.close(error => error ? reject(error) : resolve(port))
  })
})
const base = 'http://127.0.0.1:'+port
const server = spawn(values.binary ? resolve(values.binary) : 'go',values.binary ? ['server'] : ['run','.','server'],{
  cwd:values.binary ? serverData : root,
  env:{
    ...process.env, LISTEN:'127.0.0.1:'+port, DATA_ROOT:serverData, DATABASE_URL:'', BLOB_BACKEND:'localfs',
    WEB_ROOT:resolve(values['web-root']), ACCOUNT_REGISTRATION:'true', MODEL_DEMO:'true', MODEL_ENDPOINT:'',
    OIDC_PROVIDERS:'', GLUGLOG_ENDPOINT:'', DEBUG:'false', STD_LOG_LEVEL:'error',
    SECRETS_CONFIG_KEY:Buffer.alloc(32).toString('base64'),
  },
  stdio:['ignore','ignore','inherit'],detached:true,
})

const spaceName = '星舰研发资料'
const pageTitle = '星舰部署规范'
const pageText = '先确认飞行计划，再核对人员和发布窗口。'
const question = '请总结这份部署规范。'
const body = [
  '## 发布顺序',
  '',
  pageText,
  '',
  '- 核验部署环境、版本和监控告警。',
  '- 完成后在团队记录补充发布结果。',
  '',
  '2026 年 11 月 18 日',
].join('\n')
const viewports = values.smoke ? [
  {width:320,height:700}, {width:1546,height:1304},
] : [
  {width:1546,height:1304}, {width:1380,height:1300}, {width:1958,height:1300}, {width:390,height:844},
]

async function rpc(service,method,payload,token) {
  const response = await fetch(base+'/api/rpc/clara.v1.'+service+'/'+method,{
    method:'POST',
    headers:{'content-type':'application/json','connect-protocol-version':'1',...(token ? {authorization:'Bearer '+token} : {})},
    body:JSON.stringify(payload),signal:AbortSignal.timeout(6000),
  })
  assert(response.ok,await response.clone().text())
  return response.json()
}

async function settle(page) {
  await page.evaluate(async () => {
    await document.fonts.ready
    await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
  })
}

async function screenshot(page,viewport,state) {
  await settle(page)
  const suffix = values.smoke ? 'light-'+state : state
  await page.screenshot({
    path:join(results,viewport.width+'x'+viewport.height+'-'+suffix+'.png'),
    animations:'disabled',caret:'hide',scale:'css',
  })
}

const button = (scope,name) => scope.getByRole('button',{name,exact:true})
const heading = (scope,name) => scope.getByRole('heading',{name,exact:true})
const tab = (scope,name) => scope.getByRole('tab',{name,exact:true}).or(button(scope,name))

function expectInViewport(box,viewport,message) {
  assert(box && box.x >= 0 && box.y >= 0 && box.x+box.width <= viewport.width+1 &&
    box.y+box.height <= viewport.height+1,message)
}

async function captureMenu(page,viewport,triggerLabel,menuLabel,items,state) {
  const trigger = button(page,triggerLabel)
  await trigger.focus()
  await page.keyboard.press('Enter')
  const menu = page.getByRole('menu',{name:menuLabel,exact:true})
  await menu.waitFor()
  for (const name of items) await menu.getByRole('menuitem',{name,exact:true}).waitFor()
  expectInViewport(await menu.boundingBox(),viewport,'弹出菜单应完整位于视口内')
  await screenshot(page,viewport,state)
  await page.keyboard.press('Escape')
  await menu.waitFor({state:'hidden'})
  assert(await trigger.evaluate(node => node === document.activeElement),'关闭菜单应还原触发按钮焦点')
}

async function expectPlainSurface(surface) {
  assert.deepEqual(await surface.evaluate(node => {
    const css = getComputedStyle(node)
    return [css.backgroundColor,css.backgroundImage,css.borderTopWidth,css.borderRightWidth,css.borderBottomWidth,css.borderLeftWidth]
  }),['rgba(0, 0, 0, 0)','none','0px','0px','0px','0px'],'正文应直接呈现在页面上')
}

async function documentLayout(page,editor,viewport) {
  const title = heading(page,pageTitle)
  const paragraph = editor.getByText(pageText,{exact:true})
  const section = page.locator('.wiki-page-screen')
  const [headingBox,paragraphBox,sectionBox] = await Promise.all([
    title.boundingBox(),paragraph.boundingBox(),section.boundingBox(),
  ])
  assert(Math.abs(headingBox.x-paragraphBox.x) <= 2,'标题和正文第一段应左对齐')
  if (viewport.width >= 600) {
    const size = await title.evaluate(el => parseFloat(getComputedStyle(el).fontSize))
    assert(size >= 29 && size <= 31,'桌面正文标题应为约 30px')
    assert(Math.abs(paragraphBox.width - 760) <= 2,'桌面正文内容列应为约 760px')
    const sectionCenter = sectionBox.x+sectionBox.width/2
    assert(Math.abs(paragraphBox.x+paragraphBox.width/2 - sectionCenter) <= 10,'正文应在工作区居中')
    const toolbar = page.getByRole('toolbar',{name:'页面排版',exact:true})
    const tools = await toolbar.boundingBox()
    assert(tools.height <= 48 && tools.y+tools.height < headingBox.y,'排版工具应简洁地位于文档标题上方')
  }
  await expectPlainSurface(section.locator('.wiki-canvas'))
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),'资料页面不应产生全局横向滚动')
  return paragraphBox
}

async function checkDockOverlay(page,editor,viewport,collapsed,before) {
  const dock = page.getByRole('complementary',{name:'页面 Agent',exact:true})
  const [expanded,after] = await Promise.all([dock.boundingBox(),documentLayout(page,editor,viewport)])
  const edge = ['width','x']
  for (const property of edge) {
    assert(Math.abs(expanded[property]-collapsed[property]) <= 2,'Agent 展开前后的宽度和横向位置应保持一致')
    assert(Math.abs(after[property]-before[property]) <= 2,'Agent 展开不应改变正文的阅读列')
  }
  assert(Math.abs(expanded.y+expanded.height-collapsed.y-collapsed.height) <= 2,'Agent 展开后的底边应保持锚定')
  assert(expanded.height > collapsed.height,'展开的 Agent 应显示会话区域')
  expectInViewport(expanded,viewport,'Agent 浮窗应完全留在视口内')
}

async function lightSmoke(page,viewport,documentPath) {
  await page.goto(base+documentPath)
  await heading(page,pageTitle).waitFor()
  const editor = page.getByRole('textbox',{name:'页面正文',exact:true})
  await editor.getByText(pageText,{exact:true}).waitFor()
  await page.getByText('已同步',{exact:true}).waitFor()
  assert.equal(await page.locator('html').getAttribute('data-theme'),'light')
  const toolbar = page.locator('.wiki-topbar')
  assert(await toolbar.evaluate(node => node.scrollWidth <= node.clientWidth+1),'页头工具栏应容纳在视口内')
  const regions = await toolbar.locator('button:visible,.wiki-sync-dot:visible').evaluateAll(nodes => {
    return nodes.map(node => {
      const {x,y,width,height} = node.getBoundingClientRect()
      return {x,y,width,height,label:node.getAttribute('aria-label') || node.parentElement.getAttribute('title')}
    }).sort((a,b) => a.x-b.x)
  })
  for (let i = 0; i < regions.length; i++) {
    const region = regions[i]
    expectInViewport(region,viewport,'页头操作应完整位于视口内')
    if (i) assert(regions[i-1].x+regions[i-1].width <= region.x+1,
      '页头控件互相重叠：'+regions[i-1].label+' / '+region.label)
  }
  await screenshot(page,viewport,'document-collapsed')
  await captureMenu(page,viewport,'页面菜单','页面菜单',['Markdown','附件'],'document-menu')
  await captureMenu(page,viewport,'文字样式','文字样式',['粗体','小标题'],'document-format')
  const dock = page.getByRole('complementary',{name:'页面 Agent',exact:true})
  const collapsed = await dock.boundingBox()
  expectInViewport(collapsed,viewport,'收起的 Agent 应完整位于视口内')
  const layout = await documentLayout(page,editor,viewport)
  await button(dock,'展开页面 Agent').click()
  await dock.locator('article[data-role=assistant]').filter({hasText:question}).waitFor()
  await settle(page)
  await checkDockOverlay(page,editor,viewport,collapsed,layout)
  await screenshot(page,viewport,'document-expanded')
}

let browser
try {
  let ready = false
  for (let attempt = 0; attempt < 120; attempt++) {
    if (server.exitCode !== null) throw new Error('Clara Cloud exited before starting')
    try {ready = (await fetch(base,{signal:AbortSignal.timeout(1000)})).ok} catch {}
    if (ready) break
    await setTimeout(250)
  }
  assert(ready,'Clara Cloud did not start')
  await mkdir(results,{recursive:true})
  const {token} = await rpc('CloudService','Register',{
    email:'design-review@example.test',password:'wiki-design-fixture-password',
  })
  for (const name of ['部署清单.md','回滚演练记录.txt']) {
    const upload = await fetch(base+'/api/files?path='+encodeURIComponent('/'+name),{
      method:'PUT',headers:{authorization:'Bearer '+token,'content-type':'text/plain;charset=utf-8'},
      body:'用于界面对照的中文示例资料。',
    })
    assert(upload.ok,await upload.clone().text())
  }
  const wiki = (method,payload) => rpc('KnowledgeSpacesService',method,payload,token)
  const {id:spaceId} = await wiki('CreateSpace',{
    name:spaceName,description:'集中维护飞行计划、部署步骤、监控要求和回滚记录。',
  })
  const doc = await wiki('CreatePage',{spaceId,title:pageTitle,markdown:body})
  await wiki('CreatePage',{spaceId,title:'异常回滚记录',markdown:'## 回滚条件\n\n复核监控后记录异常。'})
  const popupDoc = await wiki('CreatePage',{spaceId,parentId:doc.id,title:'部署流程附录'})
  const {conversationId} = await wiki('OpenPageChat',{spaceId,pageId:doc.id})
  await rpc('CloudService','SendMessage',{
    id:conversationId,text:question,requestId:'wiki-design-screenshot',
    knowledgeReferences:[{spaceId,pageId:doc.id}],
  },token)

  browser = await chromium.launch({executablePath:process.env.CHROMIUM_EXECUTABLE})
  for (const viewport of viewports) {
    const mobile = viewport.width < 600
    const theme = values.smoke ? 'light' : 'dark'
    const context = await browser.newContext({
      viewport,hasTouch:mobile,colorScheme:theme,reducedMotion:'reduce',deviceScaleFactor:1,
      locale:'zh-CN',timezoneId:'Asia/Shanghai',
    })
    try {
      await context.addInitScript(({token,theme}) => {
        localStorage.setItem('clara-session',token)
        localStorage.setItem('clara.theme',theme)
      },{token,theme})
      const page = await context.newPage()
      page.setDefaultTimeout(12_000)
      if (values.smoke) {
        await lightSmoke(page,viewport,'/spaces/'+spaceId+'/pages/'+doc.id)
        console.log(viewport.width+'×'+viewport.height+' light smoke passed')
        continue
      }
      await page.goto(base+'/spaces')
      await heading(page,'全部').waitFor()
      await button(page,'部署清单.md').waitFor()
      await screenshot(page,viewport,'files')
      if (mobile) await button(page,'展开导航').click()
      const sidebar = page.getByRole('complementary',{name:'资料空间导航',exact:true})
      await button(sidebar,'创建').click()
      const createMenu = page.getByRole('menu').filter({has:page.getByRole('menuitem',{name:'资料空间',exact:true})})
      await createMenu.waitFor()
      await screenshot(page,viewport,'create-menu')
      await page.keyboard.press('Escape')
      await createMenu.waitFor({state:'hidden'})

      await page.goto(base+'/spaces/'+spaceId)
      await heading(page,spaceName).waitFor()
      if (!baseline) {
        const overview = tab(page,'概览')
        await overview.waitFor()
        assert.equal(await overview.getAttribute('aria-selected') ?? await overview.getAttribute('aria-pressed'),'true')
        await heading(page,'关于 '+spaceName).waitFor()
        await expectPlainSurface(page.getByRole('region',{name:'空间概览',exact:true}))
        if (!mobile) {
          const title = await heading(page,spaceName).boundingBox()
          const search = await page.getByRole('textbox',{name:'搜索此空间',exact:true}).boundingBox()
          assert(Math.abs(title.y+title.height/2-search.y-search.height/2) <= 8,'空间名称与搜索应位于同一横行')
        }
      }
      await screenshot(page,viewport,'space')
      if (!baseline) {
        await captureMenu(page,viewport,'空间操作','空间操作',['共享空间','空间设置','空间回收站'],'space-actions')
        if (mobile) await button(page,'展开导航').click()
        await captureMenu(page,viewport,'空间操作 '+spaceName,'空间操作 '+spaceName,
          ['共享空间','复制空间链接','空间设置'],'space-sidebar-actions')
        if (mobile) await button(page,'关闭导航').click()
        await button(page,'共享空间').click()
        const sharing = page.getByRole('dialog',{name:'共享资料空间',exact:true})
        await sharing.getByText('仅限空间成员',{exact:true}).waitFor()
        await screenshot(page,viewport,'space-sharing')
        await button(sharing,'关闭').click()
        await tab(page,'内容').click()
        await page.getByRole('link',{name:new RegExp(pageTitle)}).first().waitFor()
        await screenshot(page,viewport,'space-content')
      }

      await page.goto(base+'/spaces/'+spaceId+'/pages/'+doc.id)
      await heading(page,pageTitle).waitFor()
      const editor = page.getByRole('textbox',{name:'页面正文',exact:true})
      await editor.getByText(pageText,{exact:true}).waitFor()
      await page.getByText('已同步',{exact:true}).waitFor()
      const dock = page.getByRole('complementary',{name:'页面 Agent',exact:true})
      await dock.and(page.locator('[data-expanded="false"]')).waitFor()
      await screenshot(page,viewport,'document-collapsed')
      if (!baseline) {
        await captureMenu(page,viewport,'页面菜单','页面菜单',['Markdown','新建子页面','附件'],'document-menu')
      }
      const collapsed = await dock.boundingBox()
      const document = !baseline && await documentLayout(page,editor,viewport)
      await button(dock,'展开页面 Agent').click()
      await dock.and(page.locator('[data-expanded="true"]')).waitFor()
      await dock.locator('article[data-role=assistant]').filter({hasText:question}).waitFor()
      await screenshot(page,viewport,'document-expanded')
      if (!baseline) {
        await checkDockOverlay(page,editor,viewport,collapsed,document)
        await page.goto(base+'/spaces/'+spaceId+'/pages/'+popupDoc.id)
        await heading(page,'部署流程附录').waitFor()
        await page.getByText('已同步',{exact:true}).waitFor()
        await editor.locator('p').click({position:{x:1,y:8}})
        await page.keyboard.press('/')
        const commands = page.getByRole('combobox',{name:'插入内容块',exact:true})
        await commands.waitFor()
        await page.getByRole('option',{name:'插入表格',exact:true}).waitFor()
        await screenshot(page,viewport,'document-block-menu')
        await commands.press('Escape')
        await commands.waitFor({state:'hidden'})
        assert(await editor.evaluate(node => node === document.activeElement),'关闭块菜单应还原编辑焦点')

        await page.keyboard.press('@')
        const references = page.getByRole('combobox',{name:'引用 Wiki 页面或空间',exact:true})
        await references.fill('异常回滚记录')
        const reference = page.getByRole('option',{name:/异常回滚记录/})
        await reference.waitFor()
        await screenshot(page,viewport,'document-reference-menu')
        await references.press('Escape')
        await references.waitFor({state:'hidden'})
      }
      console.log(viewport.width+'×'+viewport.height+' captured')
    } finally {
      await context.close()
    }
  }
} finally {
  if (browser) await browser.close()
  if (server.exitCode === null && server.signalCode === null) {
    const stopped = once(server,'exit')
    try {process.kill(-server.pid,'SIGTERM')} catch {}
    await stopped
  }
  await rm(serverData,{recursive:true,force:true})
}
