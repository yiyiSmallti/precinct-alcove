const fs = require('node:fs')
const lines = require('node:readline').createInterface({ input: process.stdin })[Symbol.asyncIterator]()
const send = value => process.stdout.write(JSON.stringify(value) + '\n')
const receive = async () => JSON.parse((await lines.next()).value)
const origin = 'https://task.invalid'
const policy = [
  "default-src 'self' data: blob:", "script-src 'self' 'unsafe-inline' 'unsafe-eval' blob:",
  "style-src 'self' 'unsafe-inline'", "connect-src 'self'", "object-src 'none'",
  "base-uri 'self'", "form-action 'self'", "worker-src 'none'",
  'sandbox allow-same-origin allow-scripts allow-forms allow-popups allow-modals'
].join('; ')

// Resolve the trusted browser and driver independently of task files.
async function render () {
  const q = await receive()
  const paths = process.platform === 'darwin'
    ? ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
       '/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge',
       '/Applications/Chromium.app/Contents/MacOS/Chromium',
       '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser']
    : ['/usr/bin/google-chrome-stable', '/usr/bin/google-chrome', '/usr/bin/chromium',
       '/usr/bin/chromium-browser', '/usr/bin/microsoft-edge', '/usr/bin/brave-browser']
  const executablePath = paths.find(p => fs.existsSync(p))
  if (!executablePath) throw Error('需要安装 Chrome、Edge 或 Chromium 才能在隔离任务中截图')
  const { chromium } = require(process.argv[1])
  const browser = await chromium.launch({
    executablePath, headless: true, chromiumSandbox: true, timeout: 15000,
    args: ['--host-resolver-rules=MAP * ~NOTFOUND', '--proxy-server=http://127.0.0.1:0',
      '--proxy-bypass-list=<-loopback>', '--force-webrtc-ip-handling-policy=disable_non_proxied_udp']
  })
  try {
    const context = await browser.newContext({
      viewport: { width: q.width, height: q.height }, deviceScaleFactor: 1,
      offline: true, serviceWorkers: 'block', acceptDownloads: false
    })
    context.setDefaultTimeout(7000)
    // Serialize pipe requests so simultaneous fetches cannot swap replies.
    let queue = Promise.resolve()
    await context.route('**/*', async route => {
      const req = route.request()
      const url = new URL(req.url())
      if (url.protocol !== 'https:' || url.origin !== origin || req.method() !== 'GET') return route.abort()
      let resource
      try { resource = decodeURIComponent(url.pathname.slice(1)) } catch { return route.abort() }
      if (!resource) return route.abort()
      const reply = queue.then(() => { send({ resource }); return receive() })
      queue = reply.catch(() => {})
      const {data, type} = await reply
      if (data == null && req.isNavigationRequest()) return route.abort()
      if (data == null) return route.fulfill({ status: 404, body: 'Not found' })
      await route.fulfill({ body: Buffer.from(data, 'base64'), contentType: type,
        headers: { 'Content-Security-Policy': policy, 'X-Content-Type-Options': 'nosniff' } })
    })
    let page = await context.newPage()
    const entry = origin + '/' + q.page.split('/').map(encodeURIComponent).join('/')
    const response = await page.goto(entry)
    if (!response?.ok()) throw Error('页面加载失败')
    const check = () => {
      if (!page.url().startsWith(origin + '/')) throw Error('只能访问当前任务内的页面')
    }
    for (const step of q.steps || []) {
      check()
      const { action, value, popup } = step
      if (!value) throw Error('操作缺少目标')
      if (action === 'wait_ms' && Number.isInteger(+value) && +value > 0 && +value <= 5000) {
        await page.waitForTimeout(+value)
      } else if (action === 'wait_for') {
        await page.locator('css=' + value).waitFor({ state: 'visible' })
      } else if (action === 'click' || action === 'click_text') {
        const target = action === 'click' ? page.locator('css=' + value) : page.getByText(value, { exact: true })
        if (popup) {
          const [next] = await Promise.all([page.waitForEvent('popup'), target.click()])
          page = next
        } else await target.click()
        await page.waitForLoadState('load')
      } else throw Error('无效的页面操作或等待时间')
    }
    check()
    const title = (await page.title()).slice(0, 256)
    const text = await page.locator('body').evaluate(body => body.innerText.slice(0, 2048))
    const png = await page.screenshot({ type: 'png', animations: 'disabled' })
    check()
    return { title, text, png: png.toString('base64') }
  } finally { await browser.close() }
}
render().then(send, err => send({ error: err.message.slice(0, 600) })).finally(() => process.stdin.destroy())
