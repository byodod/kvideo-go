// Minimal CDP screenshotter: one Chrome, many navigations.
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');

const OUT = 'D:\\DockerProject\\TV\\kvideo-go\\shots';
const CHROME = 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const PORT = 9455;
const BASE = `http://127.0.0.1:${PORT}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const shots = [
  ['http://127.0.0.1:3933/search?q=%E6%B5%8B%E8%AF%95', 'search.png', 6000],
  ['http://127.0.0.1:3933/health', 'health.png', 4000],
  ['http://127.0.0.1:3933/play?id=1001&source=mock&episode=1&title=%E6%B5%8B%E8%AF%95%E7%94%B5%E5%BD%B1%20%C2%B7%20%E7%AC%AC02%E9%9B%86', 'player.png', 9000],
  ['http://127.0.0.1:3933/settings', 'settings.png', 4000],
];

(async () => {
  const chrome = spawn(CHROME, [
    '--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check',
    '--hide-scrollbars', '--window-size=1440,1000',
    `--remote-debugging-port=${PORT}`,
    `--user-data-dir=${path.join(OUT, '..', '.chrome-cdp')}`,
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

    await send('Page.enable');
    await send('Network.enable');
    await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1000, deviceScaleFactor: 1, mobile: false });

    for (const [url, file, waitMs] of shots) {
      await send('Page.navigate', { url });
      await sleep(waitMs);
      const shot = await send('Page.captureScreenshot', { format: 'png' });
      fs.writeFileSync(path.join(OUT, file), Buffer.from(shot.data, 'base64'));
      console.log('captured', file);
    }
    ws.close();
  } finally {
    try { chrome.kill(); } catch {}
  }
  process.exit(0);
})().catch((e) => { console.error('ERR', e.message); process.exit(1); });
