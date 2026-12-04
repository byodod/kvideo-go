// Capture the IPTV page after loading a playlist and probing channels.
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');

const OUT = 'D:\\DockerProject\\TV\\kvideo-go\\shots';
const CHROME = 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const PORT = 9488;
const BASE = `http://127.0.0.1:${PORT}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

(async () => {
  const chrome = spawn(CHROME, [
    '--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check',
    '--hide-scrollbars', '--window-size=1440,1000',
    `--remote-debugging-port=${PORT}`,
    `--user-data-dir=${path.join(OUT, '..', '.chrome-iptv')}`,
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
    await send('Page.navigate', { url: 'http://127.0.0.1:3933/iptv' });
    await sleep(2000);

    await evalJS(`(() => {
      const input = document.querySelector('#iptvUrl');
      input.value = 'http://127.0.0.1:18090/media/test.m3u';
      document.querySelector('#iptvLoad').click();
      return true;
    })()`);
    await sleep(2500);

    await evalJS(`document.querySelector('#iptvProbe').click()`);
    await sleep(8000);

    const info = await evalJS(`(() => ({
      channels: document.querySelectorAll('.channel-btn').length,
      good: document.querySelectorAll('.channel-btn.good').length,
      bad: document.querySelectorAll('.channel-btn.bad').length,
      status: (document.querySelector('#iptvProbeStatus') || {}).textContent || '',
    }))()`);
    console.log(JSON.stringify(info));

    const shot = await send('Page.captureScreenshot', { format: 'png' });
    fs.writeFileSync(path.join(OUT, 'iptv-probe.png'), Buffer.from(shot.data, 'base64'));
    console.log('captured iptv-probe.png');
    ws.close();
  } finally {
    try { chrome.kill(); } catch {}
  }
  process.exit(0);
})().catch((e) => { console.error('ERR', e.message); process.exit(1); });
