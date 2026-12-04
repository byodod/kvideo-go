// Verify the favorites flow end-to-end in a real browser: search → click heart
// → open /library → screenshot.
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');

const OUT = 'D:\\DockerProject\\TV\\kvideo-go\\shots';
const CHROME = 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const PORT = 9466;
const BASE = `http://127.0.0.1:${PORT}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

(async () => {
  const chrome = spawn(CHROME, [
    '--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check',
    '--hide-scrollbars', '--window-size=1440,1000',
    `--remote-debugging-port=${PORT}`,
    `--user-data-dir=${path.join(OUT, '..', '.chrome-lib')}`,
    'about:blank',
  ], { stdio: 'ignore' });

  const wait = async (fn, timeout = 30000) => {
    const t0 = Date.now();
    while (Date.now() - t0 < timeout) {
      try { if (await fn()) return true; } catch {}
      await sleep(200);
    }
    throw new Error('timeout');
  };

  try {
    await wait(async () => (await fetch(`${BASE}/json/version`)).ok);
    const target = await (await fetch(`${BASE}/json/new?about:blank`, { method: 'PUT' })).json();
    const ws = new WebSocket(target.webSocketDebuggerUrl);
    await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });

    let id = 0;
    const pending = new Map();
    ws.onmessage = (ev) => {
      const m = JSON.parse(ev.data);
      if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); }
    };
    const send = (method, params = {}) => new Promise((resolve, reject) => {
      const msgId = ++id;
      pending.set(msgId, (m) => (m.error ? reject(new Error(JSON.stringify(m.error))) : resolve(m.result)));
      ws.send(JSON.stringify({ id: msgId, method, params }));
    });
    const evalJS = async (expression) => {
      const r = await send('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
      return r.result ? r.result.value : undefined;
    };

    await send('Page.enable');
    await send('Runtime.enable');
    await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1000, deviceScaleFactor: 1, mobile: false });

    await send('Page.navigate', { url: 'http://127.0.0.1:3933/search?q=%E6%B5%8B%E8%AF%95' });
    await sleep(4500);
    const clicks = await evalJS(`(() => {
      const btn = document.querySelector('.fav-btn');
      if (!btn) return 'no-button';
      btn.click();
      return document.querySelectorAll('.fav-btn.active').length;
    })()`);
    console.log('favorite clicked, active buttons:', clicks);
    await sleep(800);

    await send('Page.navigate', { url: 'http://127.0.0.1:3933/library' });
    await sleep(3000);
    const count = await evalJS(`document.querySelectorAll('#libraryGrid .poster-card').length`);
    console.log('library cards:', count);
    const shot = await send('Page.captureScreenshot', { format: 'png' });
    fs.writeFileSync(path.join(OUT, 'library.png'), Buffer.from(shot.data, 'base64'));
    console.log('captured library.png');
    ws.close();
  } finally {
    try { chrome.kill(); } catch {}
  }
  process.exit(0);
})().catch((e) => { console.error('ERR', e.message); process.exit(1); });
