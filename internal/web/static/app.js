/* KVideo-Go front-end: vanilla JS, no inline script (CSP friendly). */
(() => {
  'use strict';

  const $ = (sel, root = document) => root.querySelector(sel);
  const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));

  const toast = (() => {
    let timer = null;
    return (msg) => {
      const el = $('#toast');
      if (!el) return;
      el.textContent = msg;
      el.classList.add('show');
      clearTimeout(timer);
      timer = setTimeout(() => el.classList.remove('show'), 2400);
    };
  })();

  async function api(path, opts = {}) {
    const res = await fetch(path, {
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', ...(opts.headers || {}) },
      ...opts,
    });
    if (res.status === 401) {
      location.href = '/login?next=' + encodeURIComponent(location.pathname + location.search);
      throw new Error('unauthorized');
    }
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
  }

  const healthClass = (score) => (score >= 70 ? 'good' : score >= 40 ? 'warn' : 'bad');

  /* ---- playback transport: proxy through VPS or let the browser fetch ---- */
  const PLAY_MODE_KEY = 'kvideo:playmode';
  const playMode = () => (localStorage.getItem(PLAY_MODE_KEY) === 'direct' ? 'direct' : 'proxy');
  const setPlayMode = (mode) => localStorage.setItem(PLAY_MODE_KEY, mode === 'direct' ? 'direct' : 'proxy');

  /* ---- local library (favorites + history), same idea as upstream ---- */
  const FAV_KEY = 'kvideo:favs';
  const HIST_KEY = 'kvideo:history';
  const store = {
    read(key, fallback) {
      try {
        const raw = localStorage.getItem(key);
        return raw ? JSON.parse(raw) : fallback;
      } catch (e) {
        return fallback;
      }
    },
    write(key, value) {
      try { localStorage.setItem(key, JSON.stringify(value)); } catch (e) { /* quota */ }
    },
  };
  const favList = () => store.read(FAV_KEY, []);
  const isFav = (id, source) => favList().some((x) => String(x.id) === String(id) && x.source === source);
  const toggleFav = (item) => {
    const list = favList();
    const idx = list.findIndex((x) => String(x.id) === String(item.id) && x.source === item.source);
    if (idx >= 0) {
      list.splice(idx, 1);
      store.write(FAV_KEY, list);
      return false;
    }
    list.unshift({ ...item, addedAt: Date.now() });
    store.write(FAV_KEY, list.slice(0, 200));
    return true;
  };
  const MISMATCH_KEY = 'kvideo:mismatch';
  const mismatchList = () => store.read(MISMATCH_KEY, []).filter((x) => Date.now() - (x.ts || 0) < 30 * 864e5);
  const isMismatch = (id, source) => mismatchList().some((x) => String(x.id) === String(id) && x.source === source);
  const addMismatch = (id, source) => {
    const list = mismatchList().filter((x) => !(String(x.id) === String(id) && x.source === source));
    list.push({ id, source, ts: Date.now() });
    store.write(MISMATCH_KEY, list.slice(0, 300));
  };

  const recordHistory = (item) => {
    const list = store.read(HIST_KEY, []).filter((x) => !(String(x.id) === String(item.id) && x.source === item.source));
    list.unshift({ ...item, watchedAt: Date.now() });
    store.write(HIST_KEY, list.slice(0, 200));
  };

  const posterCard = (item) => {
    const cover = item.cover
      ? `<img loading="lazy" src="${esc(item.cover)}" alt="${esc(item.title)}">`
      : '';
    const fallback = `<span class="fallback">${esc(item.title)}</span>`;
    const rate = item.rate ? `<span class="poster-rate">★ ${esc(item.rate)}</span>` : '';
    const fav = item.fav
      ? `<button class="fav-btn ${isFav(item.fav.id, item.fav.source) ? 'active' : ''}"
            type="button" title="收藏"
            data-id="${esc(item.fav.id)}" data-source="${esc(item.fav.source)}"
            data-title="${esc(item.fav.title)}" data-poster="${esc(item.fav.poster || '')}"
            data-remarks="${esc(item.fav.remarks || '')}">♥</button>`
      : '';
    return `
      <a class="poster-card" href="${esc(item.href)}">
        <div class="poster-frame">${cover}${fallback}${rate}${fav}</div>
        <div class="poster-body">
          <p class="poster-title">${esc(item.title)}</p>
          <div class="poster-meta">${(item.badges || []).join('')}</div>
        </div>
      </a>`;
  };


  /* ---------------- home ---------------- */
  async function initHome() {
    const grid = $('#doubanGrid');
    const tagsBox = $('#doubanTags');
    let type = 'movie';
    let tag = '热门';
    const tags = {
      movie: ['热门', '最新', '豆瓣高分', '冷门佳片', '华语', '欧美', '韩国', '日本'],
      tv: ['热门', '最新', '国产剧', '美剧', '日剧', '韩剧', '综艺', '纪录片'],
    };

    const renderTags = () => {
      tagsBox.innerHTML = tags[type]
        .map((t) => `<button class="tag ${t === tag ? 'active' : ''}" data-tag="${esc(t)}">${esc(t)}</button>`)
        .join('');
    };

    const load = async () => {
      grid.innerHTML = '';
      try {
        const data = await api(`/api/douban/recommend?type=${type}&tag=${encodeURIComponent(tag)}&page_limit=24`);
        const subjects = data.subjects || [];
        if (!subjects.length) {
          grid.innerHTML = '<div class="empty-state"><p>暂无推荐内容</p><small>豆瓣接口可能被限流，稍后重试</small></div>';
          return;
        }
        grid.innerHTML = subjects.map((s) => posterCard({
          title: s.title,
          cover: s.cover,
          rate: s.rate,
          href: `/search?q=${encodeURIComponent(s.title)}`,
          badges: [s.is_new ? '<span class="badge good">新片</span>' : ''],
        })).join('');
      } catch (err) {
        grid.innerHTML = `<div class="empty-state"><p>推荐加载失败</p><small>${esc(err.message)}</small></div>`;
      }
    };

    $$('#doubanTabs .tab').forEach((btn) => btn.addEventListener('click', () => {
      $$('#doubanTabs .tab').forEach((b) => b.classList.remove('active'));
      btn.classList.add('active');
      type = btn.dataset.type;
      tag = '热门';
      renderTags();
      load();
    }));

    tagsBox.addEventListener('click', (e) => {
      const btn = e.target.closest('.tag');
      if (!btn) return;
      tag = btn.dataset.tag;
      renderTags();
      load();
    });

    renderTags();
    load();
  }

  /* ---------------- search (SSE over POST) ---------------- */
  const SEARCH_KEY = 'kvideo:searches';
  const pushSearch = (q) => {
    q = String(q || '').trim();
    if (!q) return;
    const list = store.read(SEARCH_KEY, []).filter((x) => x !== q);
    list.unshift(q);
    store.write(SEARCH_KEY, list.slice(0, 12));
  };

  function renderSearchHistory(onPick) {
    const box = $('#searchHistory');
    if (!box) return;
    const list = store.read(SEARCH_KEY, []);
    if (!list.length) {
      box.hidden = true;
      return;
    }
    box.hidden = false;
    box.innerHTML = '<span class="muted">最近搜索</span>' + list.map((q) => `
      <button class="tag" data-q="${esc(q)}">${esc(q)}</button>`).join('') +
      '<button class="ghost small" id="clearSearchHistory" type="button">清空</button>';
    box.querySelectorAll('.tag').forEach((btn) => {
      btn.addEventListener('click', () => onPick(btn.dataset.q));
    });
    const clear = box.querySelector('#clearSearchHistory');
    if (clear) {
      clear.addEventListener('click', () => {
        store.write(SEARCH_KEY, []);
        renderSearchHistory(onPick);
      });
    }
  }

  async function initSearch() {
    const params = new URLSearchParams(location.search);
    const query = params.get('q') || '';
    const results = $('#results');
    const filters = $('#sourceFilters');
    const progress = $('#progressText');
    const empty = $('#emptyState');
    const premiumUser = document.body.dataset.premium === '1';
    let scope = params.get('scope') || 'normal';
    if (!premiumUser) scope = 'normal';

    const scopeBox = $('#scopeTabs');
    if (scopeBox) {
      if (!premiumUser) {
        scopeBox.hidden = true;
      } else {
        scopeBox.hidden = false;
        scopeBox.querySelectorAll('.tab').forEach((btn) => {
          btn.classList.toggle('active', btn.dataset.scope === scope);
          btn.addEventListener('click', () => {
            const next = new URLSearchParams(location.search);
            next.set('scope', btn.dataset.scope);
            location.href = '/search?' + next.toString();
          });
        });
      }
    }

    const pickHistory = (q) => { location.href = '/search?q=' + encodeURIComponent(q); };
    renderSearchHistory(pickHistory);

    if (!query) {
      $('#searchProgress').remove();
      empty.hidden = false;
      return;
    }
    pushSearch(query);
    renderSearchHistory(pickHistory);

    const seen = new Set();
    const bySource = new Map();
    let activeSource = 'all';
    let total = 0;

    let onlyPlayable = localStorage.getItem('kvideo:onlyplayable') === '1';
    const onlyBox = $('#onlyPlayable');
    if (onlyBox) {
      onlyBox.checked = onlyPlayable;
      onlyBox.addEventListener('change', () => {
        onlyPlayable = onlyBox.checked;
        localStorage.setItem('kvideo:onlyplayable', onlyPlayable ? '1' : '0');
        applyFilter();
      });
    }

    const applyFilter = () => {
      $$('.poster-card', results).forEach((el) => {
        const bySource = activeSource === 'all' || el.dataset.source === activeSource;
        const healthy = !onlyPlayable || Number(el.dataset.health || 0) >= 60;
        el.style.display = bySource && healthy ? '' : 'none';
      });
    };

    const renderFilters = () => {
      const chips = [`<button class="filter-chip ${activeSource === 'all' ? 'active' : ''}" data-src="all">全部 <i>${total}</i></button>`];
      for (const [src, info] of bySource) {
        chips.push(`<button class="filter-chip ${activeSource === src ? 'active' : ''}" data-src="${esc(src)}">
          <span class="filter-dot ${healthClass(info.score)}"></span>${esc(info.name)} <i>${info.count}</i>
        </button>`);
      }
      filters.innerHTML = chips.join('');
    };

    filters.addEventListener('click', (e) => {
      const btn = e.target.closest('.filter-chip');
      if (!btn) return;
      activeSource = btn.dataset.src;
      renderFilters();
      applyFilter();
    });

    const addVideos = (videos) => {
      const frag = document.createDocumentFragment();
      for (const v of videos) {
        const key = `${v.source}:${v.vod_id}`;
        if (seen.has(key)) continue;
        seen.add(key);
        total += 1;

        const info = bySource.get(v.source) || { name: v.sourceDisplayName || v.source, count: 0, score: v.sourceHealth || 0 };
        info.count += 1;
        info.score = v.sourceHealth || info.score;
        bySource.set(v.source, info);

        const wrapper = document.createElement('div');
        wrapper.innerHTML = posterCard({
          title: v.vod_name,
          cover: v.vod_pic ? `/api/douban/image?url=${encodeURIComponent(v.vod_pic)}` : '',
          rate: '',
          href: `/detail?id=${encodeURIComponent(v.vod_id)}&source=${encodeURIComponent(v.source)}&title=${encodeURIComponent(v.vod_name)}`,
          fav: { id: v.vod_id, source: v.source, title: v.vod_name, poster: v.vod_pic || '', remarks: v.vod_remarks || '' },
          badges: [
            `<span class="badge ${healthClass(info.score)}">${esc(info.name)}</span>`,
            v.vod_remarks ? `<span class="badge">${esc(v.vod_remarks)}</span>` : '',
            v.type_name ? `<span class="badge">${esc(v.type_name)}</span>` : '',
          ],
        });
        const card = wrapper.firstElementChild;
        card.dataset.source = v.source;
        card.dataset.health = String(info.score || 0);
        frag.appendChild(card);
      }
      results.appendChild(frag);
      renderFilters();
      applyFilter();
    };

    try {
      const res = await fetch('/api/search/stream', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ query, scope }),
      });
      if (res.status === 401) {
        location.href = '/login?next=' + encodeURIComponent(location.pathname + location.search);
        return;
      }
      if (!res.ok || !res.body) throw new Error(`搜索失败 (${res.status})`);

      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buf = '';
      let completed = 0;
      let totalSources = 0;

      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += decoder.decode(value, { stream: true });
        const frames = buf.split('\n\n');
        buf = frames.pop() || '';
        for (const frame of frames) {
          const line = frame.split('\n').find((l) => l.startsWith('data: '));
          if (!line) continue;
          let ev;
          try { ev = JSON.parse(line.slice(6)); } catch { continue; }
          if (ev.type === 'start') {
            totalSources = ev.totalSources || 0;
            progress.textContent = `正在并行搜索 ${totalSources} 个源…`;
          } else if (ev.type === 'videos') {
            addVideos(ev.videos || []);
          } else if (ev.type === 'progress') {
            completed = ev.completedSources || completed;
            progress.textContent = `已返回 ${completed}/${totalSources} 个源 · ${total} 条结果`;
          } else if (ev.type === 'complete') {
            progress.textContent = `搜索完成 · ${total} 条结果`;
            $('.spinner', $('#searchProgress'))?.remove();
            if (!total) empty.hidden = false;
          } else if (ev.type === 'error') {
            progress.textContent = '搜索出错：' + (ev.message || '未知错误');
          }
        }
      }
      if (!total) empty.hidden = false;
    } catch (err) {
      progress.textContent = err.message;
      empty.hidden = false;
    }
  }

  /* ---------------- detail ---------------- */
  async function initDetail() {
    const root = $('#detailRoot');
    const id = root.dataset.id;
    const source = root.dataset.source;
    if (!id || !source) { $('#detailSkeleton').hidden = true; return; }

    const data = await api(`/api/detail?id=${encodeURIComponent(id)}&source=${encodeURIComponent(source)}`);
    const d = data.data;
    recordHistory({ id, source, title: d.vod_name, poster: d.vod_pic || '', remarks: d.vod_remarks || '' });
    $('#detailSkeleton').hidden = true;
    const content = $('#detailContent');
    content.hidden = false;

    let activePlaylist = 0;
    const renderEpisodes = () => {
      const pl = d.playlists && d.playlists[activePlaylist] ? d.playlists[activePlaylist].episodes : d.episodes;
      $('#episodeGrid').innerHTML = pl.map((ep, i) => `
        <button class="episode-btn" data-ep="${i}">${esc(ep.name)}</button>`).join('');
    };

    content.innerHTML = `
      <div class="detail-hero">
        <div class="poster-large">
          ${d.vod_pic ? `<img src="/api/douban/image?url=${encodeURIComponent(d.vod_pic)}" alt="${esc(d.vod_name)}">` : ''}
        </div>
        <div class="detail-meta">
          <h1>${esc(d.vod_name)}</h1>
          <div class="meta-row">
            ${d.vod_remarks ? `<span class="badge">${esc(d.vod_remarks)}</span>` : ''}
            ${d.vod_year ? `<span class="badge">${esc(d.vod_year)}</span>` : ''}
            ${d.type_name ? `<span class="badge">${esc(d.type_name)}</span>` : ''}
            ${d.vod_area ? `<span class="badge">${esc(d.vod_area)}</span>` : ''}
            <span class="badge good">${esc((window.__SOURCES__ || {})[source] || source)}</span>
          </div>
          <p class="plot">${esc((d.vod_content || '暂无简介').replace(/<[^>]+>/g, ''))}</p>
          <div class="playlists" id="playlistTabs">
            ${(d.playlists || []).map((pl, i) => `<button class="pl-chip ${i === 0 ? 'active' : ''}" data-pl="${i}">${esc(pl.name)} (${pl.episodes.length})</button>`).join('')}
          </div>
          <div class="episode-grid" id="episodeGrid"></div>
        </div>
      </div>`;

    renderEpisodes();

    $('#playlistTabs')?.addEventListener('click', (e) => {
      const btn = e.target.closest('.pl-chip');
      if (!btn) return;
      activePlaylist = Number(btn.dataset.pl);
      $$('#playlistTabs .pl-chip').forEach((b) => b.classList.toggle('active', b === btn));
      renderEpisodes();
    });

    $('#episodeGrid').addEventListener('click', (e) => {
      const btn = e.target.closest('.episode-btn');
      if (!btn) return;
      const ep = btn.dataset.ep;
      const pl = d.playlists[activePlaylist];
      const epName = pl ? pl.episodes[Number(ep)].name : '';
      location.href = `/play?id=${encodeURIComponent(id)}&source=${encodeURIComponent(source)}&episode=${encodeURIComponent(ep)}&title=${encodeURIComponent(d.vod_name + ' · ' + epName)}&pl=${activePlaylist}`;
    });
  }

  /* ---------------- danmaku ---------------- */
  const fmtDur = (s) => {
    const total = Math.round(Number(s) || 0);
    if (!total) return '-';
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const sec = total % 60;
    return (h ? `${h}:${String(m).padStart(2, '0')}` : String(m)) + ':' + String(sec).padStart(2, '0');
  };

  const colorFromP = (p) => {
    if (!p) return '#ffffff';
    const n = parseInt(String(p).split(',')[2], 10);
    if (!Number.isFinite(n)) return '#ffffff';
    return '#' + (n & 0xffffff).toString(16).padStart(6, '0');
  };

  const normTitle = (s) => String(s || '')
    .toLowerCase()
    .replace(/[\s·・:：\-—_()（）\[\]【】《》,，.。!！?？]/g, '');

  async function loadDanmaku(title) {
    if (!title) return [];
    try {
      const search = await api(`/api/danmaku?action=search&keyword=${encodeURIComponent(title)}&apiUrl=/api/danmaku`);
      const animes = search.animes || [];
      if (!animes.length) return [];
      const target = normTitle(title);
      let best = animes.find((a) => {
        const name = normTitle(a.animeTitle);
        return name === target || name.includes(target) || target.includes(name);
      });
      if (!best) best = animes[0];
      const eps = best.episodes || [];
      if (!eps.length) return [];
      const idx = Math.min(Number(sessionStorage.getItem('kv:ep') || 0), eps.length - 1);
      const ep = eps[idx] || eps[0];
      const data = await api(`/api/danmaku?action=comments&episodeId=${encodeURIComponent(ep.episodeId)}&apiUrl=/api/danmaku`);
      return (data.comments || [])
        .map((c) => ({ t: Number(c.t) || 0, text: String(c.m || '').slice(0, 80), color: colorFromP(c.p) }))
        .filter((c) => c.text);
    } catch (e) {
      return [];
    }
  }

  function createDanmaku(video, canvas, comments) {
    const ctx = canvas.getContext('2d');
    const laneH = 30;
    const font = '600 20px "PingFang SC", "Microsoft YaHei", sans-serif';
    let lanes = [];
    const state = {
      list: comments.slice().sort((a, b) => a.t - b.t),
      idx: 0,
      active: [],
      enabled: true,
      last: -1,
      paused: false,
      raf: 0,
    };

    const resize = () => {
      const rect = canvas.getBoundingClientRect();
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.max(1, Math.round(rect.width * dpr));
      canvas.height = Math.max(1, Math.round(rect.height * dpr));
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    };
    resize();
    window.addEventListener('resize', resize);

    const seed = (t) => {
      state.idx = 0;
      while (state.idx < state.list.length && state.list[state.idx].t < t - 1) state.idx += 1;
      state.active = [];
      lanes = [];
    };

    const spawn = (item, t) => {
      ctx.font = font;
      const w = ctx.measureText(item.text).width;
      const width = canvas.clientWidth || 1;
      const laneCount = Math.max(1, Math.floor((canvas.clientHeight || 120) / laneH));
      let lane = -1;
      for (let i = 0; i < laneCount; i += 1) {
        if (!lanes[i] || lanes[i] <= t) { lane = i; break; }
      }
      if (lane < 0) return; // all lanes busy: drop this one instead of overlapping
      const speed = (width + w) / 9;
      lanes[lane] = t + (w / speed) + 0.4;
      state.active.push({ text: item.text, color: item.color, x: width, w, lane, speed });
    };

    let lastFrame = performance.now();
    const tick = (now) => {
      state.raf = requestAnimationFrame(tick);
      const dt = Math.min(0.1, Math.max(0, (now - lastFrame) / 1000));
      lastFrame = now;
      const t = video.currentTime || 0;
      ctx.clearRect(0, 0, canvas.clientWidth, canvas.clientHeight);
      if (!state.enabled) return;

      if (state.last < 0 || t < state.last - 2 || t > state.last + 2) seed(t);
      state.last = t;

      if (!video.paused) {
        while (state.idx < state.list.length && state.list[state.idx].t <= t + 0.2) {
          spawn(state.list[state.idx], t);
          state.idx += 1;
        }
      }

      ctx.font = font;
      ctx.textBaseline = 'top';
      ctx.lineWidth = 3;
      ctx.strokeStyle = 'rgba(0,0,0,0.72)';
      for (const item of state.active) {
        if (!video.paused) item.x -= item.speed * dt;
        const y = 6 + item.lane * laneH;
        ctx.strokeText(item.text, item.x, y);
        ctx.fillStyle = item.color;
        ctx.fillText(item.text, item.x, y);
      }
      state.active = state.active.filter((i) => i.x + i.w >= 0);
      if (state.active.length > 120) state.active.splice(0, state.active.length - 120);
    };
    state.raf = requestAnimationFrame(tick);

    return {
      get enabled() { return state.enabled; },
      get count() { return state.list.length; },
      setEnabled(v) {
        state.enabled = v;
        if (!v) {
          state.active = [];
          ctx.clearRect(0, 0, canvas.clientWidth, canvas.clientHeight);
        }
      },
      destroy() {
        cancelAnimationFrame(state.raf);
        window.removeEventListener('resize', resize);
      },
    };
  }

  /* ---------------- player ---------------- */
  async function initPlayer() {
    const root = $('#playerRoot');
    const id = root.dataset.id;
    const source = root.dataset.source;
    const episode = Number(root.dataset.episode || 0);
    const title = root.dataset.title || '';
    const video = $('#video');
    const overlay = $('#playerOverlay');
    const overlayText = $('#overlayText');

    const state = { candidates: [], current: 0, hls: null, stallTimer: null, stalls: 0 };
    const startAt = Number(new URLSearchParams(location.search).get('t') || 0);

    const setOverlay = (text, show = true) => {
      overlay.hidden = !show;
      overlayText.textContent = text;
    };

    // Persist playback position so 历史 can resume where the viewer stopped.
    let lastSaved = 0;
    const saveProgress = (force) => {
      const now = Date.now();
      if (!force && now - lastSaved < 5000) return;
      lastSaved = now;
      if (!video.duration || !isFinite(video.duration)) return;
      const entry = {
        id, source,
        title: $('#playerTitle').textContent || title,
        poster: (state.candidates[state.current] || {}).poster || '',
        episode,
        position: Math.floor(video.currentTime || 0),
        duration: Math.floor(video.duration || 0),
        watchedAt: now,
      };
      const list = store.read(HIST_KEY, []).filter((x) => !(String(x.id) === String(id) && x.source === source));
      list.unshift(entry);
      store.write(HIST_KEY, list.slice(0, 200));
    };
    video.addEventListener('timeupdate', () => saveProgress(false));
    video.addEventListener('pause', () => saveProgress(true));
    window.addEventListener('beforeunload', () => saveProgress(true));

    const stats = (c) => {
      $('#statLine').textContent = c.playlist || '-';
      $('#statTTFB').textContent = c.ttfbMs != null ? `${c.ttfbMs} ms` : '-';
      $('#statRes').textContent = c.resolution || '-';
      $('#statSource').textContent = (window.__SOURCES__ || {})[c.source] || c.source;
      $('#statDur').textContent = c.durationS ? fmtDur(c.durationS) : '-';
      $('#statAds').textContent = c.adBlocks ? `已跳过 ${c.adSeconds || 0}s` : (c.adBlocks === 0 ? '未检测到' : '-');
    };

    const badges = (c) => {
      const list = [];
      if (c.ttfbMs != null) list.push(`<span class="badge ${c.ttfbMs < 400 ? 'good' : c.ttfbMs < 1200 ? 'warn' : 'bad'}">首字节 ${c.ttfbMs}ms</span>`);
      if (c.bandwidth) list.push(`<span class="badge">${(c.bandwidth / 1024 / 1024).toFixed(1)} MB/s</span>`);
      if (c.resolution) list.push(`<span class="badge">${esc(c.resolution)}</span>`);
      if (c.durationS) list.push(`<span class="badge">时长 ${fmtDur(c.durationS)}</span>`);
      if (c.adBlocks) list.push(`<span class="badge good">广告已跳过 ${c.adSeconds || 0}s</span>`);
      list.push(`<span class="badge good">${esc((window.__SOURCES__ || {})[c.source] || c.source)}</span>`);
      $('#playerBadges').innerHTML = list.join('');
    };

    // Which transport to use; "direct" lets the browser hit the CDN itself.
    let forceProxy = false;
    const resolveSrc = (c) => {
      const proxied = c.proxiedUrl || `/api/proxy?url=${encodeURIComponent(c.url)}&src=${encodeURIComponent(c.source)}`;
      const mode = forceProxy ? 'proxy' : playMode();
      if (mode === 'direct' && /^https?:\/\//i.test(c.url || '')) {
        const mixed = location.protocol === 'https:' && c.url.startsWith('http://');
        if (!mixed) return { src: c.url, mode: 'direct' };
      }
      return { src: proxied, mode: 'proxy' };
    };

    const play = (idx) => {
      const c = state.candidates[idx];
      if (!c) return;
      state.current = idx;
      stats(c);
      badges(c);
      setOverlay('正在加载播放地址…');

      const picked = resolveSrc(c);
      const src = picked.src;
      if (state.hls) { state.hls.destroy(); state.hls = null; }
      video.removeAttribute('src');
      video.load();

      const onReady = () => {
        if (startAt > 0 && isFinite(video.duration) && startAt < video.duration - 3) {
          try { video.currentTime = startAt; } catch (e) { /* ignore */ }
        }
        setOverlay('', false);
      };
      const tryPlay = () => video.play().catch(() => { video.muted = true; video.play().catch(() => {}); });
      if (window.Hls && window.Hls.isSupported()) {
        const hls = new window.Hls({
          enableWorker: true,
          lowLatencyMode: false,
          maxBufferLength: 30,
          backBufferLength: 30,
          manifestLoadingTimeOut: 12000,
          fragLoadingTimeOut: 20000,
        });
        state.hls = hls;
        hls.loadSource(src);
        hls.attachMedia(video);
        hls.on(window.Hls.Events.MANIFEST_PARSED, (_ev, data) => {
          const lv = (data && data.levels && data.levels[0]) || null;
          if (lv && lv.height) {
            $('#statRes').textContent = `${lv.width || ''}x${lv.height}`;
          }
          onReady(); tryPlay();
        });
        hls.on(window.Hls.Events.ERROR, (_e, data) => {
          if (!data.fatal) return;
          if (picked.mode === 'direct' && !forceProxy) {
            forceProxy = true;
            toast('浏览器直连失败，已自动切到 VPS 中转');
            try { hls.destroy(); } catch (err) { /* ignore */ }
            state.hls = null;
            play(state.current);
            return;
          }
          if (data.type === window.Hls.ErrorTypes.NETWORK_ERROR) {
            hls.startLoad();
            reportStall('network', c);
          } else {
            failover(c);
          }
        });
      } else {
        video.src = src;
        video.addEventListener('loadedmetadata', () => { onReady(); tryPlay(); }, { once: true });
      }
    };

    const failover = (c) => {
      if (state.current + 1 < state.candidates.length) {
        toast('当前线路播放失败，自动切换下一条');
        play(state.current + 1);
      } else {
        setOverlay('所有线路都不可用，请稍后重试');
      }
    };

    const reportStall = (reason, c) => {
      fetch('/api/telemetry/stall', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ source: c.source, url: c.url, reason }),
      }).catch(() => {});
    };

    video.addEventListener('waiting', () => {
      clearTimeout(state.stallTimer);
      state.stallTimer = setTimeout(() => {
        const c = state.candidates[state.current];
        if (!c) return;
        state.stalls += 1;
        reportStall('buffering', c);
        if (state.stalls >= 3) { state.stalls = 0; failover(c); }
        else toast('播放卡顿，正在尝试恢复…');
      }, 6000);
    });
    video.addEventListener('playing', () => { clearTimeout(state.stallTimer); state.stalls = 0; });
    video.addEventListener('error', () => {
      const c = state.candidates[state.current];
      if (c) failover(c);
    });

    try {
      const q = new URLSearchParams({ id, source, episode: String(episode), title });
      const data = await api(`/api/play/resolve?${q}`);
      const allCandidates = data.candidates || [];
      const filteredCandidates = allCandidates.filter((c) => !isMismatch(id, c.source));
      state.candidates = filteredCandidates.length ? filteredCandidates : allCandidates;
      if (!state.candidates.length) {
        setOverlay('没有找到可播放的线路');
        return;
      }
      $('#playerTitle').textContent = data.detail?.name || title;
      $('#playerSubtitle').textContent = data.playable === false
        ? `${state.candidates.length} 条线路，均未能通过可播检测`
        : `${state.candidates.length} 条线路可用 · 已自动选择最优`;
      saveProgress(true);

      $('#playerLines').innerHTML = state.candidates.map((c, i) => `
        <button class="pl-chip ${i === 0 ? 'active' : ''}" data-idx="${i}">
          ${esc((window.__SOURCES__ || {})[c.source] || c.sourceName || c.source)} · ${esc(c.playlist || '线路')}
        </button>`).join('');
      $('#playerLines').addEventListener('click', (e) => {
        const btn = e.target.closest('.pl-chip');
        if (!btn) return;
        $$('#playerLines .pl-chip').forEach((b) => b.classList.toggle('active', b === btn));
        play(Number(btn.dataset.idx));
      });

      const eps = data.detail?.episodes || [];
      $('#episodeList').innerHTML = eps.map((ep, i) => `
        <button class="episode-btn ${i === episode ? 'active' : ''}" data-ep="${i}">${esc(ep.name)}</button>`).join('');
      $('#episodeList').addEventListener('click', (e) => {
        const btn = e.target.closest('.episode-btn');
        if (!btn) return;
        const ep = btn.dataset.ep;
        location.href = `/play?id=${encodeURIComponent(id)}&source=${encodeURIComponent(source)}&episode=${ep}&title=${encodeURIComponent((data.detail?.name || '') + ' · ' + eps[Number(ep)].name)}`;
      });

      $('#reportWrongBtn')?.addEventListener('click', () => {
        const cur = state.candidates[state.current];
        if (!cur) return;
        addMismatch(id, cur.source);
        toast('已记录「播错了」，后续优先避开该源');
        const next = state.candidates.findIndex((x) => x.source !== cur.source);
        if (next >= 0) play(next);
      });

      const modeBtn = $('#playModeBtn');
      if (modeBtn) {
        const syncMode = () => { modeBtn.textContent = playMode() === 'direct' ? '模式：直连' : '模式：VPS'; };
        syncMode();
        modeBtn.addEventListener('click', () => {
          setPlayMode(playMode() === 'direct' ? 'proxy' : 'direct');
          forceProxy = false;
          syncMode();
          toast(playMode() === 'direct' ? '已切换：浏览器直连' : '已切换：VPS 中转');
          play(state.current);
        });
      }

      $('#switchSourceBtn').addEventListener('click', () => {
        if (state.candidates.length > 1) play((state.current + 1) % state.candidates.length);
      });

      // Danmaku: match the title against the configured backend, then draw on
      // the canvas overlay synced to video.currentTime.
      sessionStorage.setItem('kv:ep', String(episode));
      let danmaku = null;
      const canvas = $('#danmakuCanvas');
      const dmToggle = $('#danmakuToggle');
      if (canvas && dmToggle) {
        loadDanmaku(data.detail?.name || title).then((comments) => {
          if (!comments.length) {
            dmToggle.textContent = '弹幕：无数据';
            dmToggle.disabled = true;
            return;
          }
          danmaku = createDanmaku(video, canvas, comments);
          dmToggle.textContent = `弹幕：开 (${comments.length})`;
          dmToggle.addEventListener('click', () => {
            danmaku.setEnabled(!danmaku.enabled);
            dmToggle.textContent = danmaku.enabled ? `弹幕：开 (${danmaku.count})` : '弹幕：关';
          });
        }).catch(() => { dmToggle.textContent = '弹幕：不可用'; });
      }

      if (data.playable === false) {
        setOverlay('线路暂不可播：' + (data.raceError || '源站拒绝或超时，可手动换线路试试'));
      } else {
        play(0);
      }
    } catch (err) {
      setOverlay('解析失败：' + err.message);
    }
  }

  /* ---------------- iptv ---------------- */
  function parseM3U(text) {
    const lines = text.split(/\r?\n/);
    const channels = [];
    let pending = null;
    for (const raw of lines) {
      const line = raw.trim();
      if (!line) continue;
      if (line.startsWith('#EXTINF:')) {
        const name = line.split(',').pop().trim();
        const attrs = {};
        const re = /([\w-]+)="([^"]*)"/g;
        let m;
        while ((m = re.exec(line))) attrs[m[1]] = m[2];
        pending = { name: attrs['tvg-name'] || name, logo: attrs['tvg-logo'] || '', group: attrs['group-title'] || '未分组' };
      } else if (!line.startsWith('#') && pending) {
        pending.url = line;
        channels.push(pending);
        pending = null;
      }
    }
    return channels;
  }

  async function initIPTV() {
    const grid = $('#channelGrid');
    const video = $('#iptvVideo');
    const player = $('#iptvPlayer');
    let hls = null;
    let channels = [];

    const load = async (url) => {
      grid.innerHTML = '<div class="empty-state"><span class="spinner big"></span><p>正在加载频道…</p></div>';
      try {
        const data = await api('/api/iptv/channels' + (url ? '?url=' + encodeURIComponent(url) : ''));
        channels = data.channels || [];
        if (!channels.length) throw new Error('没有解析到频道（支持 M3U / TXT / JSON）');
        grid.innerHTML = channels.map((c, i) => `
          <button class="channel-btn" data-idx="${i}">
            ${c.logo ? `<img class="channel-logo" loading="lazy" src="${esc(c.logo)}" alt="">` : '<span class="channel-logo"></span>'}
            <span><b>${esc(c.name)}</b><br><small class="muted">${esc(c.group || '')}</small></span>
          </button>`).join('');
        $('#iptvProbeStatus').textContent = `${data.format || ''} · ${channels.length} 个频道`;
        grid.onclick = (e) => {
          const btn = e.target.closest('.channel-btn');
          if (!btn) return;
          const ch = channels[Number(btn.dataset.idx)];
          playChannel(ch);
        };
      } catch (err) {
        grid.innerHTML = `<div class="empty-state"><p>频道加载失败</p><small>${esc(err.message)}</small></div>`;
      }
    };

    const playChannel = (ch) => {
      player.hidden = false;
      $('#iptvChannelName').textContent = ch.name;
      const src = `/api/iptv/stream?url=${encodeURIComponent(ch.url)}`;
      if (hls) { hls.destroy(); hls = null; }
      if (window.Hls && window.Hls.isSupported()) {
        hls = new window.Hls({ lowLatencyMode: true, maxBufferLength: 20 });
        hls.loadSource(src);
        hls.attachMedia(video);
        hls.on(window.Hls.Events.MANIFEST_PARSED, () => video.play().catch(() => {}));
      } else {
        video.src = src;
        video.play().catch(() => {});
      }
      player.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    };

    $('#iptvLoad').addEventListener('click', () => load($('#iptvUrl').value.trim()));

    $('#iptvProbe')?.addEventListener('click', async () => {
      if (!channels.length) { toast('请先加载频道'); return; }
      const btn = $('#iptvProbe');
      const status = $('#iptvProbeStatus');
      const old = btn.textContent;
      btn.disabled = true;
      btn.textContent = '测试中…';
      status.textContent = '';
      try {
        const targets = channels.slice(0, 100);
        const data = await api('/api/iptv/probe', {
          method: 'POST',
          body: JSON.stringify({ channels: targets.map((c) => ({ name: c.name, url: c.url })) }),
        });
        (data.results || []).forEach((r, i) => {
          const el = grid.querySelector('.channel-btn[data-idx="' + i + '"]');
          if (!el) return;
          el.classList.toggle('good', !!r.ok);
          el.classList.toggle('bad', !r.ok);
          el.title = r.ok ? '可播 · 首字节 ' + r.ttfbMs + 'ms' : (r.error || '不可播');
        });
        status.textContent = '可用 ' + data.alive + '/' + data.total;
        toast('频道测试完成：' + data.alive + '/' + data.total + ' 可播');
      } catch (err) {
        status.textContent = '测试失败：' + err.message;
      } finally {
        btn.disabled = false;
        btn.textContent = old;
      }
    });
    $('#iptvClose').addEventListener('click', () => {
      video.pause();
      if (hls) { hls.destroy(); hls = null; }
      player.hidden = true;
    });
    load('');
  }

  /* ---------------- settings ---------------- */
  async function initSettings() {
    const tbody = $('#sourceTbody');

    // Playback transport choice (browser direct vs VPS relay).
    const modeSeg = $('#playModeSeg');
    if (modeSeg) {
      const hint = $('#playModeHint');
      const sync = () => {
        modeSeg.querySelectorAll('.seg-btn').forEach((b) => b.classList.toggle('active', b.dataset.mode === playMode()));
        if (hint) {
          hint.textContent = playMode() === 'direct'
            ? '当前：浏览器直连（不经过服务器，无广告过滤与分片缓存，依赖源站允许跨域）'
            : '当前：VPS 中转（支持广告过滤、分片缓存与防盗链请求头）';
        }
      };
      sync();
      modeSeg.addEventListener('click', (e) => {
        const btn = e.target.closest('.seg-btn');
        if (!btn) return;
        setPlayMode(btn.dataset.mode);
        sync();
        toast('播放模式已保存');
      });
    }
    const load = async () => {
      const data = await api('/api/sources');
      const health = Object.fromEntries((data.health || []).map((h) => [h.sourceId, h]));
      $('#sourceCount').textContent = `${data.sources.length} 个源`;
      tbody.innerHTML = data.sources.map((s) => {
        const h = health[s.id] || {};
        return `<tr>
          <td class="name">${esc(s.name)}</td>
          <td class="url">${esc(s.baseUrl)}</td>
          <td>${esc(s.group || 'normal')}</td>
          <td>${s.priority || 1}</td>
          <td><span class="badge ${healthClass(h.score || 0)}">${h.score ?? '-'}</span></td>
          <td><button class="ghost small" data-edit="${esc(s.id)}">编辑</button>
              <button class="ghost small" data-del="${esc(s.id)}">删除</button></td>
        </tr>`;
      }).join('');
      window.__SOURCES__ = Object.fromEntries(data.sources.map((s) => [s.id, s.name]));
      $('#runtimeInfo').innerHTML = `
        <dt>版本</dt><dd>${(window.__SITE__ || {}).version || '-'}</dd>
        <dt>站点</dt><dd>${(window.__SITE__ || {}).siteName || '-'}</dd>
        <dt>视频源</dt><dd>${data.sources.length} 个（含停用）</dd>
        <dt>健康度算法</dt><dd>成功率 50% + 延迟 30% + 播放 20%</dd>`;
    };

    tbody.addEventListener('click', async (e) => {
      const del = e.target.closest('[data-del]');
      if (del) {
        if (!confirm('确定删除这个视频源？')) return;
        await api(`/api/sources?id=${encodeURIComponent(del.dataset.del)}`, { method: 'DELETE' });
        toast('已删除');
        load();
        return;
      }
      const edit = e.target.closest('[data-edit]');
      if (edit) {
        const data = await api('/api/sources');
        const s = data.sources.find((x) => x.id === edit.dataset.edit);
        if (s) {
          $('#sfId').value = s.id;
          $('#sfName').value = s.name;
          $('#sfBase').value = s.baseUrl;
          $('#sfHeaders').value = s.headers ? JSON.stringify(s.headers) : '';
          $('#sfPriority').value = s.priority || 1;
        }
      }
    });

    $('#sourceForm').addEventListener('submit', async (e) => {
      e.preventDefault();
      const body = {
        id: $('#sfId').value || undefined,
        name: $('#sfName').value.trim(),
        baseUrl: $('#sfBase').value.trim(),
        priority: Number($('#sfPriority').value) || 1,
      };
      const headersRaw = $('#sfHeaders').value.trim();
      if (headersRaw) {
        try { body.headers = JSON.parse(headersRaw); } catch { toast('请求头 JSON 格式错误'); return; }
      }
      try {
        await api('/api/sources', { method: 'POST', body: JSON.stringify(body) });
        toast('已保存');
        $('#sourceForm').reset();
        $('#sfId').value = '';
        load();
      } catch (err) {
        toast(err.message);
      }
    });

    const doImport = async (payload) => {
      const out = $('#importResult');
      out.textContent = '导入中…';
      try {
        const data = await api('/api/sources/import', { method: 'POST', body: JSON.stringify(payload) });
        const r = data.result || {};
        out.textContent = `导入完成：新增 ${r.imported || 0}，更新 ${r.updated || 0}，共 ${r.total || 0} 个源`;
        toast('导入完成');
        load();
      } catch (err) {
        out.textContent = '导入失败：' + err.message;
      }
    };

    $('#importUrlBtn')?.addEventListener('click', () => {
      const url = $('#importUrl').value.trim();
      if (!url) { toast('请填写订阅地址'); return; }
      doImport({ url });
    });

    $('#importJsonBtn')?.addEventListener('click', () => {
      const raw = $('#importJson').value.trim();
      if (!raw) { toast('请粘贴 JSON'); return; }
      doImport({ json: raw });
    });

    /* Legacy (old Next.js app) data lives in this browser under the same
       origin, so it can be migrated without asking the user for anything. */
    const legacy = { sources: [], favs: [], history: [] };

    const scanLegacy = () => {
      const sources = [];
      const seen = new Set();
      const addSources = (obj) => {
        if (!obj || typeof obj !== 'object') return;
        for (const field of ['sources', 'premiumSources']) {
          const arr = obj[field];
          if (!Array.isArray(arr)) continue;
          for (const s of arr) {
            if (!s || !s.baseUrl) continue;
            const key = String(s.baseUrl).replace(/\/+$/, '').toLowerCase();
            if (seen.has(key)) continue;
            seen.add(key);
            sources.push({
              id: s.id, name: s.name || s.baseUrl, baseUrl: s.baseUrl,
              searchPath: s.searchPath, detailPath: s.detailPath,
              headers: s.headers, priority: s.priority, group: s.group,
            });
          }
        }
      };

      try { addSources(JSON.parse(localStorage.getItem('kvideo-settings') || 'null')); } catch (e) { /* ignore */ }
      for (let i = 0; i < localStorage.length; i += 1) {
        const key = localStorage.key(i);
        if (!key || !key.startsWith('kvideo-user-sources-')) continue;
        try { addSources(JSON.parse(localStorage.getItem(key))); } catch (e) { /* ignore */ }
      }
      legacy.sources = sources;

      const unwrap = (raw) => {
        if (!raw) return null;
        try {
          const parsed = JSON.parse(raw);
          return parsed && parsed.state ? parsed.state : parsed;
        } catch (e) {
          return null;
        }
      };
      const favState = unwrap(localStorage.getItem('kvideo-favorites-store'));
      const histState = unwrap(localStorage.getItem('kvideo-history-store'));
      legacy.favs = ((favState && favState.favorites) || []).map((f) => ({
        id: f.videoId, source: f.source, title: f.title,
        poster: f.poster || '', remarks: f.remarks || '', addedAt: f.addedAt || Date.now(),
      })).filter((f) => f.id != null && f.source);
      legacy.history = ((histState && (histState.items || histState.history)) || []).map((h) => ({
        id: h.videoId, source: h.source, title: h.title,
        poster: h.poster || '', remarks: '', watchedAt: h.timestamp || Date.now(),
      })).filter((h) => h.id != null && h.source);
      return legacy;
    };

    $('#legacyScan')?.addEventListener('click', () => {
      const r = scanLegacy();
      $('#legacyResult').textContent =
        `检测到：视频源 ${r.sources.length} 个 / 收藏 ${r.favs.length} 条 / 历史 ${r.history.length} 条`;
    });

    $('#legacyImport')?.addEventListener('click', async () => {
      const out = $('#legacyResult');
      const r = scanLegacy();
      if (!r.sources.length && !r.favs.length && !r.history.length) {
        out.textContent = '没有检测到旧版数据（可能不是同一浏览器或已清理）';
        return;
      }
      out.textContent = '导入中…';
      let sourceInfo = '源 0';
      if (r.sources.length) {
        try {
          const data = await api('/api/sources/import', { method: 'POST', body: JSON.stringify({ json: JSON.stringify(r.sources) }) });
          const res = data.result || {};
          sourceInfo = `源 新增 ${res.imported || 0} / 更新 ${res.updated || 0}`;
        } catch (err) {
          sourceInfo = '源导入失败: ' + err.message;
        }
      }
      if (r.favs.length) {
        const cur = store.read(FAV_KEY, []);
        const seen = new Set(cur.map((x) => `${x.source}:${x.id}`));
        const merged = cur.concat(r.favs.filter((x) => !seen.has(`${x.source}:${x.id}`)));
        store.write(FAV_KEY, merged);
      }
      if (r.history.length) {
        const cur = store.read(HIST_KEY, []);
        const seen = new Set(cur.map((x) => `${x.source}:${x.id}`));
        const merged = cur.concat(r.history.filter((x) => !seen.has(`${x.source}:${x.id}`)));
        store.write(HIST_KEY, merged);
      }
      out.textContent = `导入完成：${sourceInfo}，收藏 +${r.favs.length}，历史 +${r.history.length}`;
      toast('旧版数据已迁移');
      load();
    });

    load();
  }

  /* ---------------- health ---------------- */
  async function initHealth() {
    const box = $('#healthCards');
    let timer = null;

    const load = async () => {
      const data = await api('/api/health/sources');
      const list = data.sources || [];
      if (!list.length) {
        box.innerHTML = '<div class="empty-state"><p>还没有配置视频源</p></div>';
        return;
      }
      box.innerHTML = list.map((h) => `
        <div class="health-card">
          <div class="health-card-head">
            <b>${esc(h.name)}</b>
            <span class="badge ${healthClass(h.score)}">${h.score}</span>
          </div>
          <div class="score-bar"><span style="width:${Math.max(3, h.score)}%"></span></div>
          <div class="health-stats">
            <span>状态 <b>${h.state}</b></span>
            <span>延迟 <b>${h.latencyMs || '-'} ms</b></span>
            <span>成功率 <b>${Math.round((h.successRate || 0) * 100)}%</b></span>
            <span>播放成功 <b>${Math.round((h.streamOkRate || 0) * 100)}%</b></span>
            <span>样本 <b>${h.samples || 0}</b></span>
            <span>失败连击 <b>${h.failStreak || 0}</b></span>
          </div>
          ${h.lastError ? `<p class="muted" style="margin:10px 0 0">最近错误：${esc(h.lastError)}</p>` : ''}
        </div>`).join('');
    };

    $('#refreshHealth').addEventListener('click', load);
    $('#autoRefresh').addEventListener('change', (e) => {
      clearInterval(timer);
      if (e.target.checked) timer = setInterval(load, 10000);
    });
    timer = setInterval(load, 10000);
    load();
  }

  /* ---------------- login ---------------- */
  async function initLogin() {
    const form = $('#loginForm');
    const err = $('#loginError');
    form.addEventListener('submit', async (e) => {
      e.preventDefault();
      err.hidden = true;
      const btn = $('#loginSubmit');
      btn.disabled = true;
      try {
        const res = await fetch('/api/auth', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ password: $('#loginPassword').value }),
        });
        const data = await res.json();
        if (!res.ok || !data.valid) throw new Error(data.message || '密码错误');
        const next = new URLSearchParams(location.search).get('next') || '/';
        location.href = next.startsWith('/') ? next : '/';
      } catch (e2) {
        err.textContent = e2.message;
        err.hidden = false;
        btn.disabled = false;
      }
    });
  }

  /* ---------------- library ---------------- */
  function initLibrary() {
    const grid = $('#libraryGrid');
    const empty = $('#libraryEmpty');
    const emptyText = $('#libraryEmptyText');
    let tab = 'favs';

    const render = () => {
      const items = tab === 'favs' ? favList() : store.read(HIST_KEY, []);
      grid.innerHTML = items.map((it) => {
        const isHist = tab === 'history';
        const href = isHist
          ? `/play?id=${encodeURIComponent(it.id)}&source=${encodeURIComponent(it.source)}&episode=${encodeURIComponent(it.episode ?? 0)}&t=${encodeURIComponent(it.position || 0)}&title=${encodeURIComponent(it.title)}`
          : `/detail?id=${encodeURIComponent(it.id)}&source=${encodeURIComponent(it.source)}&title=${encodeURIComponent(it.title)}`;
        const badges = [`<span class="badge">${esc((window.__SOURCES__ || {})[it.source] || it.source)}</span>`];
        if (it.remarks) badges.push(`<span class="badge">${esc(it.remarks)}</span>`);
        if (isHist) {
          if (it.duration) {
            const pct = Math.min(100, Math.round(((it.position || 0) / it.duration) * 100));
            badges.push(`<span class="badge good">看到 ${fmtDur(it.position || 0)} / ${fmtDur(it.duration)} · ${pct}%</span>`);
          } else if (it.watchedAt) {
            badges.push(`<span class="badge">${new Date(it.watchedAt).toLocaleDateString('zh-CN')}</span>`);
          }
        }
        return posterCard({
          title: it.title,
          cover: it.poster ? `/api/douban/image?url=${encodeURIComponent(it.poster)}` : '',
          rate: '',
          href,
          fav: { id: it.id, source: it.source, title: it.title, poster: it.poster || '', remarks: it.remarks || '' },
          badges,
        });
      }).join('');
      empty.hidden = items.length > 0;
      emptyText.textContent = tab === 'favs' ? '还没有收藏' : '还没有观看记录';
    };

    $('#libraryTabs').addEventListener('click', (e) => {
      const btn = e.target.closest('.tab');
      if (!btn) return;
      tab = btn.dataset.tab;
      $$('#libraryTabs .tab').forEach((b) => b.classList.toggle('active', b === btn));
      render();
    });

    $('#libraryClear').addEventListener('click', () => {
      if (!confirm(tab === 'favs' ? '清空全部收藏？' : '清空全部历史？')) return;
      store.write(tab === 'favs' ? FAV_KEY : HIST_KEY, []);
      render();
    });

    Promise.resolve(window.__CONFIG_PROMISE__ || Promise.resolve()).catch(() => {}).then(render);
  }

  /* ---------------- shared ---------------- */
  function initCommon() {
    $('#logoutBtn')?.addEventListener('click', async () => {
      await fetch('/api/auth/logout', { method: 'POST' });
      location.href = '/login';
    });
    document.addEventListener('click', (e) => {
      const btn = e.target.closest('.fav-btn');
      if (!btn) return;
      e.preventDefault();
      e.stopPropagation();
      const added = toggleFav({
        id: btn.dataset.id,
        source: btn.dataset.source,
        title: btn.dataset.title,
        poster: btn.dataset.poster,
        remarks: btn.dataset.remarks,
      });
      btn.classList.toggle('active', added);
      toast(added ? '已加入片单' : '已取消收藏');
    });
    window.__CONFIG_PROMISE__ = api('/api/config').then((cfg) => {
      window.__SOURCES__ = Object.fromEntries((cfg.sources || []).map((s) => [s.id, s.name]));
      window.__SITE__ = cfg;
    }).catch(() => {});
  }

  const pages = {
    home: initHome,
    search: initSearch,
    detail: initDetail,
    player: initPlayer,
    iptv: initIPTV,
    settings: initSettings,
    health: initHealth,
    login: initLogin,
    library: initLibrary,
  };

  document.addEventListener('error', (e) => {
    const t = e.target;
    if (t && t.tagName === 'IMG') { t.style.display = 'none'; }
  }, true);

  document.addEventListener('DOMContentLoaded', () => {
    initCommon();
    const page = document.body.dataset.page;
    const fn = pages[page];
    if (fn) {
      Promise.resolve(fn()).catch((err) => {
        console.error(err);
        toast(err.message || '加载失败');
      });
    }
  });
})();









