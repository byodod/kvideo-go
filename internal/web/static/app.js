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

  function reportBrowserError(code) {
    if (document.body?.dataset.page === 'login') return;
    fetch('/api/telemetry/error', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code }), keepalive: true,
    }).catch(() => {});
  }

  window.addEventListener('error', (event) => {
    if (event instanceof ErrorEvent) reportBrowserError('script_error');
  });
  window.addEventListener('unhandledrejection', (event) => {
    if (event.reason?.name !== 'AbortError') reportBrowserError('unhandled_promise');
  });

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

  const historyByVideo = () => new Map(store.read(HIST_KEY, []).map(item => [item.source + ':' + item.id, item]));
  const playbackLink = ({ id, source, title }, progress, alternatives = []) => {
    const query = new URLSearchParams({ id, source, title });
    const episode = Number(progress?.episode);
    const playlist = Number(progress?.playlist);
    const position = Number(progress?.position);
    if (Number.isInteger(episode) && episode >= 0) query.set('episode', String(episode));
    if (progress?.playlist != null && progress.playlist !== '' && Number.isInteger(playlist) && playlist >= 0) {
      query.set('pl', String(playlist));
    }
    if (Number.isFinite(position) && position > 0) query.set('t', String(position));
    for (const ref of alternatives) query.append('alt', ref);
    return '/play?' + query;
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
    renderSearchHistory();
    window.addEventListener('pageshow', (event) => {
      if (event.persisted) renderSearchHistory();
    });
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

  function renderSearchHistory() {
    const box = $('#searchHistory');
    const list = store.read(SEARCH_KEY, []);
    if (!list.length) {
      box.hidden = true;
      box.replaceChildren();
      return;
    }
    box.hidden = false;
    box.innerHTML = '<span class="muted">最近搜索</span>' + list.map((q) => `
      <span class="history-entry">
        <a class="tag" href="/search?q=${encodeURIComponent(q)}">${esc(q)}</a>
        <button class="history-remove" type="button" aria-label="删除搜索记录「${esc(q)}」" title="删除搜索记录"><span aria-hidden="true">×</span></button>
      </span>`).join('') +
      '<button class="ghost small" id="clearSearchHistory" type="button">清空</button>';
    $$('.history-remove', box).forEach((button, index) => {
      button.addEventListener('click', () => {
        const restoreFocus = document.activeElement === button;
        const next = store.read(SEARCH_KEY, []).filter((query) => query !== list[index]);
        store.write(SEARCH_KEY, next);
        renderSearchHistory();
        if (restoreFocus) {
          const remaining = $$('.history-remove', box);
          const target = remaining[Math.min(index, remaining.length - 1)] || $('.hero-search input');
          target?.focus();
        }
      });
    });
    $('#clearSearchHistory', box).addEventListener('click', () => {
      store.write(SEARCH_KEY, []);
      renderSearchHistory();
    });
  }

  function groupSearchEntries(buckets) {
    const groups = [];
    for (const entries of buckets.values()) {
      const variants = [];
      const ambiguous = [];
      const evidence = (entry) => Number(!!entry.year) + Number(!!entry.kind);
      for (const entry of entries.slice().sort((a, b) => evidence(b) - evidence(a))) {
        const matches = variants.filter(variant =>
          (!entry.year || !variant.year || entry.year === variant.year) &&
          (!entry.kind || !variant.kind || entry.kind === variant.kind));
        if (matches.length !== 1) {
          const target = matches.length ? ambiguous : variants;
          target.push({ year: entry.year, kind: entry.kind, entries: [entry] });
          continue;
        }
        const variant = matches[0];
        variant.year ||= entry.year;
        variant.kind ||= entry.kind;
        variant.entries.push(entry);
      }
      for (const group of variants.concat(ambiguous)) {
        group.entries.sort((a, b) => a.order - b.order);
        groups.push(group);
      }
    }
    return groups.sort((a, b) => a.entries[0].order - b.entries[0].order);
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

    if (!query) {
      $('#searchProgress').remove();
      empty.hidden = false;
      return;
    }
    pushSearch(query);

    const entries = new Map();
    const buckets = new Map();
    const cards = new Map();
    let groups = [];
    let progressByVideo = historyByVideo();
    window.addEventListener('pageshow', (event) => {
      if (!event.persisted) return;
      progressByVideo = historyByVideo();
      applyFilter();
    });
    const active = { source: '', category: '', language: '' };
    const probeBatchSize = 20;
    let probeBudget = probeBatchSize;
    let workers = 0;
    let searchFinished = false;
    const lifetime = new AbortController();
    window.addEventListener('pagehide', (event) => { if (!event.persisted) lifetime.abort(); });

    let onlyPlayable = localStorage.getItem('kvideo:onlyplayable') !== '0';
    let qualitySort = false;
    const onlyBox = $('#onlyPlayable');
    const qualityButton = $('#qualitySort');
    const more = $('#morePlayable');
    const playableStatus = $('#playableStatus');
    const requestedTitle = normTitle(query);
    onlyBox.checked = onlyPlayable;
    const matches = (entry) => Object.entries(active).every(([name, value]) => !value || entry[name] === value);
    const matching = (group) => group.entries.filter(matches);
    const priority = (entry) => entry.probe === 'ready' ? entry.startup : Infinity;
    const compareEntries = (a, b) => (priority(a) - priority(b)) || (b.health - a.health) || (a.order - b.order);
    const relevance = (entry) => {
      const title = normTitle(entry.video.work?.title || entry.title);
      const listed = normTitle(entry.title);
      if (title === requestedTitle || listed === requestedTitle) return 2;
      return Number(Boolean(requestedTitle && (title.startsWith(requestedTitle) || listed.startsWith(requestedTitle))));
    };
    const probeQueue = () => {
      if (!onlyPlayable && !qualitySort) return [];
      let relatedInFlight = false;
      const queue = groups.flatMap(group => {
        const choices = matching(group);
        if (!qualitySort && choices.some(entry => entry.probe === 'ready')) return [];
        if (!qualitySort && choices.some(entry => entry.probe === 'pending')) {
          relatedInFlight ||= group.relevance > 0;
          return [];
        }
        const remaining = choices.filter(entry => !entry.probe)
          .sort((a, b) => b.health - a.health || a.order - b.order);
        const attempts = choices.length - remaining.length;
        const next = qualitySort ? remaining : remaining.slice(0, 1);
        return next.map((entry, index) => ({ entry, relevance: group.relevance, round: attempts + index }));
      });
      const related = queue.filter(hit => hit.relevance > 0);
      const eligible = !searchFinished || (!qualitySort && (relatedInFlight || related.length)) ? related : queue;
      return eligible.sort((a, b) => Number(b.relevance > 0) - Number(a.relevance > 0) ||
        a.round - b.round || b.relevance - a.relevance || b.entry.health - a.entry.health || a.entry.order - b.entry.order);
    };
    const resultCount = () => `${groups.length} 部 · ${entries.size} 条片源`;

    const applyFilter = () => {
      let ready = 0;
      const favoriteKeys = new Set(favList().map(item => item.source + ':' + item.id));
      for (const group of groups) {
        const choices = matching(group).sort(compareEntries);
        const verified = choices.some(entry => entry.probe === 'ready');
        group.startup = verified ? priority(choices[0]) : Infinity;
        if (verified) ready++;
        const { element } = group.card;
        element.hidden = !choices.length || (onlyPlayable && !verified);
        if (!element.hidden) drawGroup(group, choices, favoriteKeys);
      }
      const waiting = probeQueue().length > 0;
      const pending = workers > 0 || (probeBudget > 0 && waiting);
      playableStatus.textContent = onlyPlayable || qualitySort
        ? ready + ' 个已确认可播' + (pending ? ' · 检测中' : '')
        : '';
      more.hidden = pending || !waiting;
      if (qualitySort) {
        for (const group of groups.slice().sort((a, b) => a.startup - b.startup)) results.append(group.card.element);
      }
    };

    function drawGroup(group, choices, favoriteKeys) {
      const previous = choices.reduce((latest, entry) => {
        const item = progressByVideo.get(entry.key);
        if (item?.episode == null) return latest;
        return !latest || Number(item.watchedAt || 0) > Number(latest.watchedAt || 0) ? item : latest;
      }, null);
      const primary = choices.find(entry => entry.key === previous?.source + ':' + previous?.id) || choices[0];
      const referenceSources = new Set([primary.source]);
      const references = [];
      for (const entry of group.entries.slice().sort(compareEntries)) {
        if (referenceSources.has(entry.source)) continue;
        referenceSources.add(entry.source);
        references.push(entry.key);
      }
      const sources = referenceSources.size;
      const sourceNames = [...new Set(group.entries.map(entry => entry.sourceName))].join('、');
      const display = group.entries.find(entry => entry.video.vod_pic) || group.entries[0];
      const favorite = group.entries.find(entry => favoriteKeys.has(entry.key)) || primary;
      const { element } = group.card;
      element.href = playbackLink(primary, previous, references);
      Object.assign(element.dataset, { id: primary.id, source: primary.source, sourceCount: sources,
        probe: choices[0].probe || '', startup: group.startup });
      const signature = JSON.stringify([display.key, primary.key, favorite.key, sourceNames, sources, group.year, previous?.position]);
      if (group.card.signature === signature) return;
      group.card.signature = signature;
      const rendered = document.createElement('template');
      rendered.innerHTML = posterCard({
        title: display.title,
        cover: display.video.vod_pic ? '/api/douban/image?url=' + encodeURIComponent(display.video.vod_pic) : '',
        fav: { id: favorite.id, source: favorite.source, title: display.title,
          poster: display.video.vod_pic || '', remarks: favorite.video.vod_remarks || '' },
        badges: [
          sources > 1 ? '<span class="badge source-count" title="' + esc(sourceNames) + '">' + sources + ' 个片源</span>' : '',
          '<span class="badge ' + healthClass(primary.health) + '">' + esc(primary.sourceName) + '</span>',
          previous?.position > 0 ? '<span class="badge">续播 ' + fmtDur(previous.position) + '</span>' : '',
          group.year ? '<span class="badge">' + esc(group.year) + '</span>' : '',
          primary.video.vod_remarks ? '<span class="badge">' + esc(primary.video.vod_remarks) + '</span>' : '',
          primary.category ? '<span class="badge">' + esc(primary.category) + '</span>' : '',
        ],
      });
      element.replaceChildren(...rendered.content.querySelector('.poster-card').childNodes);
    }

    function probeVisible() {
      if (workers >= 2 || probeBudget === 0 || lifetime.signal.aborted) return;
      for (const { entry } of probeQueue().slice(0, Math.min(2 - workers, probeBudget))) {
        entry.probe = 'pending';
        probeBudget--;
        workers++;
        const params = new URLSearchParams({ id: entry.id, source: entry.source });
        api('/api/play/ready?' + params, { signal: lifetime.signal }).then((result) => {
          entry.probe = result.playable ? 'ready' : 'unavailable';
          entry.startup = Number(result.startupMs) || 0;
        }).catch(() => { entry.probe = 'unavailable'; }).finally(() => {
          workers--;
          if (!lifetime.signal.aborted) { probeVisible(); applyFilter(); }
        });
      }
    }
    onlyBox.addEventListener('change', () => {
      onlyPlayable = onlyBox.checked;
      localStorage.setItem('kvideo:onlyplayable', onlyPlayable ? '1' : '0');
      probeVisible();
      applyFilter();
    });
    qualityButton.addEventListener('click', () => {
      qualitySort = !qualitySort;
      qualityButton.setAttribute('aria-pressed', String(qualitySort));
      if (!qualitySort) for (const group of groups) results.append(group.card.element);
      probeVisible();
      applyFilter();
    });
    more.addEventListener('click', () => { probeBudget += probeBatchSize; probeVisible(); applyFilter(); });

    const renderFilters = () => {
      filters.replaceChildren();
      for (const [group, title] of [['source', '视频源'], ['category', '分类'], ['language', '语言']]) {
        const items = new Map();
        for (const { entries: members } of groups) {
          const values = new Map(members.filter(entry => entry[group]).map(entry => [
            entry[group], group === 'source' ? entry.sourceName : entry[group],
          ]));
          for (const [value, name] of values) {
            const info = items.get(value) || { name, count: 0 };
            info.count++;
            items.set(value, info);
          }
        }
        if (!items.size) continue;
        const row = document.createElement('div');
        row.className = 'search-filter-row';
        const label = document.createElement('span');
        label.textContent = title;
        row.append(label);
        for (const [key, info] of [['', { name: '全部' }], ...items]) {
          const button = document.createElement('button');
          button.type = 'button';
          button.className = 'filter-chip' + (active[group] === key ? ' active' : '');
          button.textContent = info.name + (info.count ? ' ' + info.count : '');
          button.setAttribute('aria-pressed', String(active[group] === key));
          button.addEventListener('click', () => {
            active[group] = key;
            renderFilters();
            probeVisible();
            applyFilter();
          });
          row.append(button);
        }
        filters.append(row);
      }
    };

    const addVideos = (videos) => {
      for (const v of videos) {
        const key = v.source + ':' + v.vod_id;
        if (entries.has(key)) continue;
        const entry = { key, order: entries.size, video: v, id: v.vod_id, source: v.source, title: v.vod_name,
          sourceName: v.sourceDisplayName || v.source, category: v.type_name || '', language: v.vod_lang || '',
          health: Number(v.sourceHealth) || 0, year: v.work?.year || '', kind: v.work?.kind || '' };
        entries.set(key, entry);
        const title = v.work?.title || normTitle(entry.title) || key;
        if (!buckets.has(title)) buckets.set(title, []);
        buckets.get(title).push(entry);
      }
      groups = groupSearchEntries(buckets);
      const keys = new Set();
      for (const group of groups) {
        group.relevance = group.entries.reduce((best, entry) => Math.max(best, relevance(entry)), 0);
        const key = group.entries[0].key;
        keys.add(key);
        let card = cards.get(key);
        if (!card) {
          const element = document.createElement('a');
          element.className = 'poster-card';
          card = { element };
          cards.set(key, card);
        }
        group.card = card;
      }
      groups.sort((a, b) => b.relevance - a.relevance);
      for (const [key, card] of cards) {
        if (keys.has(key)) continue;
        card.element.remove();
        cards.delete(key);
      }
      if (!qualitySort) for (const group of groups) results.append(group.card.element);
      renderFilters();
      probeVisible();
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
            progress.textContent = `已返回 ${completed}/${totalSources} 个源 · ${resultCount()}`;
          } else if (ev.type === 'complete') {
            progress.textContent = `搜索完成 · ${resultCount()}`;
            $('.spinner', $('#searchProgress'))?.remove();
            if (!groups.length) empty.hidden = false;
          } else if (ev.type === 'error') {
            progress.textContent = '搜索出错：' + (ev.message || '未知错误');
          }
        }
      }
      if (!groups.length) empty.hidden = false;
    } catch (err) {
      if (lifetime.signal.aborted) return;
      reportBrowserError('search_transport');
      progress.textContent = err.message;
      empty.hidden = false;
    } finally {
      if (!lifetime.signal.aborted) {
        searchFinished = true;
        probeVisible();
        applyFilter();
      }
    }
  }

  const EPISODES_PER_PAGE = 'kvideo:episodes-per-page';
  const PAGE_SIZES = [5, 10, 15, 20, 30, 50];
  const SEEK_STEP_KEY = 'kvideo:seek-step';
  const SEEK_STEPS = [5, 10, 15, 20, 30, 60];
  const seekStep = () => {
    const value = Number(localStorage.getItem(SEEK_STEP_KEY));
    return SEEK_STEPS.includes(value) ? value : 10;
  };
  const pageSizeForEpisodes = () => {
    const saved = Number(localStorage.getItem(EPISODES_PER_PAGE));
    return PAGE_SIZES.includes(saved) ? saved : 10;
  };

  function mediaDuration(src, signal) {
    return new Promise((resolve) => {
      if (signal.aborted) { resolve(null); return; }
      const video = document.createElement('video');
      video.preload = 'metadata';
      const finish = (value) => {
        clearTimeout(timer);
        signal.removeEventListener('abort', cancel);
        video.removeEventListener('loadedmetadata', ready);
        video.removeEventListener('error', cancel);
        video.removeAttribute('src');
        video.load();
        resolve(value);
      };
      const cancel = () => finish(null);
      const ready = () => finish(Number.isFinite(video.duration) && video.duration > 0 ? video.duration : null);
      const timer = setTimeout(cancel, 4500);
      signal.addEventListener('abort', cancel, { once: true });
      video.addEventListener('loadedmetadata', ready, { once: true });
      video.addEventListener('error', cancel, { once: true });
      video.src = src;
    });
  }

  function mountEpisodePicker(root, { id, source, playlist, episodes, selected, onSelect }) {
    root.innerHTML = '<div class="episode-page-controls"><button type="button" class="ghost small" data-prev>上一页</button>' +
      '<span data-page aria-live="polite"></span><button type="button" class="ghost small" data-next>下一页</button></div>' +
      '<div class="episode-page-items"></div>';
    const items = $('.episode-page-items', root);
    const prev = $('[data-prev]', root), next = $('[data-next]', root);
    const size = pageSizeForEpisodes();
    const pages = Math.max(1, Math.ceil(episodes.length / size));
    let currentPage = Math.floor(Math.max(0, selected) / size);
    let controller;
    const durations = new Map();

    const draw = () => {
      controller?.abort();
      controller = new AbortController();
      const { signal } = controller;
      $('[data-page]', root).textContent = (currentPage + 1) + ' / ' + pages;
      $('.episode-page-controls', root).hidden = pages <= 1;
      prev.disabled = currentPage === 0;
      next.disabled = currentPage === pages - 1;
      items.replaceChildren();
      const pending = [];
      episodes.slice(currentPage * size, (currentPage + 1) * size).forEach((ep, offset) => {
        const index = currentPage * size + offset;
        const button = document.createElement('button');
        button.type = 'button';
        button.className = 'episode-btn' + (index === selected ? ' active' : '');
        button.dataset.ep = String(index);
        if (index === selected) button.setAttribute('aria-current', 'true');
        const name = document.createElement('span');
        name.className = 'episode-title';
        name.textContent = ep.name;
        const duration = document.createElement('span');
        duration.className = 'episode-duration';
        duration.textContent = durations.has(index) ? fmtDur(durations.get(index)) : '…';
        if (!durations.has(index)) pending.push({ index, duration });
        button.append(name, duration);
        button.addEventListener('click', () => onSelect(index));
        items.append(button);
      });
      const worker = async () => {
        while (!signal.aborted && pending.length) {
          const entry = pending.shift();
          const params = new URLSearchParams({ id, source, episode: String(entry.index) });
          if (playlist !== '') params.set('pl', playlist);
          let value = null;
          try {
            const data = await api('/api/episode/duration?' + params, { signal, cache: 'no-store' });
            value = data.duration > 0 ? data.duration : null;
            if (!value && data.mediaUrl && !signal.aborted) value = await mediaDuration(data.mediaUrl, signal);
          } catch { /* A failed or cancelled request can be retried on a later visit. */ }
          if (signal.aborted) return;
          if (value > 0) {
            if (durations.size >= 250) durations.delete(durations.keys().next().value);
            durations.set(entry.index, value);
          }
          entry.duration.textContent = fmtDur(value);
        }
      };
      void worker();
      void worker();
    };
    prev.addEventListener('click', () => { if (currentPage > 0) { currentPage--; draw(); } });
    next.addEventListener('click', () => { if (currentPage + 1 < pages) { currentPage++; draw(); } });
    const clear = () => { controller?.abort(); durations.clear(); };
    const restore = (event) => { if (event.persisted) draw(); };
    window.addEventListener('pagehide', clear);
    window.addEventListener('pageshow', restore);
    draw();
    return () => {
      clear();
      window.removeEventListener('pagehide', clear);
      window.removeEventListener('pageshow', restore);
    };
  }

  /* ---------------- detail ---------------- */
  async function initDetail() {
    const root = $('#detailRoot');
    const id = root.dataset.id;
    const source = root.dataset.source;
    if (!id || !source) { $('#detailSkeleton').hidden = true; return; }

    const data = await api(`/api/detail?id=${encodeURIComponent(id)}&source=${encodeURIComponent(source)}`);
    const d = data.data;
    const prior = store.read(HIST_KEY, []).find((entry) => String(entry.id) === id && entry.source === source);
    recordHistory({ ...prior, id, source, title: d.vod_name, poster: d.vod_pic || '', remarks: d.vod_remarks || '' });
    $('#detailSkeleton').hidden = true;
    const content = $('#detailContent');
    content.hidden = false;

    let activePlaylist = d.playlists?.length ? 0 : -1;
    let disposeEpisodes;
    const renderEpisodes = () => {
      disposeEpisodes?.();
      const episodes = d.playlists?.[activePlaylist]?.episodes || d.episodes || [];
      const playlist = activePlaylist >= 0 ? String(activePlaylist) : '';
      disposeEpisodes = mountEpisodePicker($('#episodeGrid'), {
        id, source, playlist, episodes, selected: -1,
        onSelect: (index) => {
          const params = new URLSearchParams({ id, source, episode: String(index), title: d.vod_name });
          if (playlist !== '') params.set('pl', playlist);
          location.href = '/play?' + params;
        },
      });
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
          <div class="episode-picker" id="episodeGrid"></div>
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

  const normTitle = (s) => String(s || '')
    .normalize('NFKC')
    .toLowerCase()
    .replace(/[\s·・:：\-—_()（）\[\]【】《》,，.。!！?？]/g, '');

  const DANMAKU_PREF_KEY = 'kvideo:danmaku-preferences';
  const DANMAKU_DEFAULTS = { enabled: true, fontSize: 20, speed: 1, area: 100, opacity: 100 };

  function readDanmakuPreferences() {
    const saved = store.read(DANMAKU_PREF_KEY, {}) || {};
    const opacity = Number(saved.opacity);
    return {
      enabled: typeof saved.enabled === 'boolean' ? saved.enabled : DANMAKU_DEFAULTS.enabled,
      fontSize: [16, 20, 24, 28].includes(saved.fontSize) ? saved.fontSize : DANMAKU_DEFAULTS.fontSize,
      speed: [0.75, 1, 1.25, 1.5].includes(saved.speed) ? saved.speed : DANMAKU_DEFAULTS.speed,
      area: [25, 50, 75, 100].includes(saved.area) ? saved.area : DANMAKU_DEFAULTS.area,
      opacity: opacity >= 20 && opacity <= 100 ? opacity : DANMAKU_DEFAULTS.opacity,
    };
  }

  function bindDanmakuPreferences(root, onChange, signal) {
    const fields = $$('[data-danmaku-pref]', root);
    const sync = () => {
      const preferences = readDanmakuPreferences();
      for (const field of fields) {
        const value = preferences[field.dataset.danmakuPref];
        if (field.type === 'checkbox') field.checked = value;
        else if (field.value !== String(value)) field.value = String(value);
      }
      $('[data-danmaku-opacity]', root).value = preferences.opacity + '%';
      onChange?.(preferences);
    };
    root.addEventListener('input', (event) => {
      const field = event.target;
      if (!fields.includes(field)) return;
      const value = field.type === 'checkbox' ? field.checked : Number(field.value);
      store.write(DANMAKU_PREF_KEY, { ...readDanmakuPreferences(), [field.dataset.danmakuPref]: value });
      sync();
    }, { signal });
    window.addEventListener('storage', (event) => {
      if (event.key === DANMAKU_PREF_KEY) sync();
    }, { signal });
    window.addEventListener('pageshow', (event) => {
      if (event.persisted) sync();
    }, { signal });
    sync();
  }

  function createDanmaku(video, canvas, comments, initialPreferences) {
    const ctx = canvas.getContext('2d');
    if (!ctx) return null;
    let laneH, font, preferences;
    let lanes = [];
    const state = {
      list: comments.slice().sort((a, b) => a.t - b.t),
      idx: 0,
      active: [],
      enabled: false,
      last: -1,
      raf: 0,
    };
    const configure = (next) => {
      if (!preferences || preferences.fontSize !== next.fontSize ||
          preferences.speed !== next.speed || preferences.area !== next.area) state.last = -1;
      preferences = next;
      laneH = Math.ceil(preferences.fontSize * 1.5);
      font = '600 ' + preferences.fontSize + 'px "PingFang SC", "Microsoft YaHei", sans-serif';
      canvas.style.opacity = String(preferences.opacity / 100);
    };
    configure(initialPreferences);

    const resize = () => {
      const rect = canvas.getBoundingClientRect();
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.max(1, Math.round(rect.width * dpr));
      canvas.height = Math.max(1, Math.round(rect.height * dpr));
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      state.last = -1;
    };
    resize();
    const observer = new ResizeObserver(resize);
    observer.observe(canvas);
    const reset = () => { state.last = -1; };
    video.addEventListener('seeking', reset);

    const seed = (t) => {
      let low = 0, high = state.list.length;
      while (low < high) {
        const mid = Math.floor((low + high) / 2);
        if (state.list[mid].t < t - 0.4) low = mid + 1;
        else high = mid;
      }
      state.idx = low;
      state.active = [];
      lanes = [];
    };

    const spawn = (item, t) => {
      ctx.font = font;
      const w = ctx.measureText(item.text).width;
      const width = canvas.clientWidth || 1;
      const areaHeight = (canvas.clientHeight || 120) * preferences.area / 100;
      const laneCount = Math.max(1, Math.floor((areaHeight - 6) / laneH));
      let lane = -1;
      for (let i = 0; i < laneCount; i += 1) {
        if (!lanes[i] || lanes[i] <= t) { lane = i; break; }
      }
      if (lane < 0) return; // all lanes busy: drop this one instead of overlapping
      const speed = (width + w) / 9 * preferences.speed;
      lanes[lane] = t + (w / speed) + 0.4;
      state.active.push({ text: item.text, color: item.color, x: width, w, lane, speed });
    };

    const tick = () => {
      state.raf = requestAnimationFrame(tick);
      const t = video.currentTime || 0;
      ctx.clearRect(0, 0, canvas.clientWidth, canvas.clientHeight);
      const moving = !video.paused && !video.seeking && video.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA;
      if (video.seeking || !video.videoWidth) return;
      let dt = t - state.last;
      if (state.last < 0 || dt < 0 || dt > 2) {
        seed(t);
        dt = 0;
      }
      state.last = t;

      if (moving && dt > 0) {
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
        if (moving) item.x -= item.speed * dt;
        const y = 6 + item.lane * laneH;
        ctx.strokeText(item.text, item.x, y);
        ctx.fillStyle = item.color;
        ctx.fillText(item.text, item.x, y);
      }
      state.active = state.active.filter((i) => i.x + i.w >= 0);
      if (state.active.length > 120) state.active.splice(0, state.active.length - 120);
    };
    return {
      configure,
      get enabled() { return state.enabled; },
      get count() { return state.list.length; },
      setEnabled(v) {
        if (state.enabled === v) return;
        state.enabled = v;
        if (v) {
          state.last = -1;
          state.raf = requestAnimationFrame(tick);
        } else {
          cancelAnimationFrame(state.raf);
          state.active = [];
          ctx.clearRect(0, 0, canvas.clientWidth, canvas.clientHeight);
        }
      },
      destroy() {
        cancelAnimationFrame(state.raf);
        observer.disconnect();
        video.removeEventListener('seeking', reset);
      },
    };
  }

  /* ---------------- player ---------------- */
  function mountVideoControls(stage, video, signal) {
    const controls = $('#videoControls', stage);
    const playButton = $('#togglePlayback', controls);
    const back = $('#seekBack', controls);
    const forward = $('#seekForward', controls);
    const timeline = $('#seekTimeline', controls);
    const time = $('#playbackTime', controls);
    const mute = $('#toggleMute', controls);
    const volume = $('#playbackVolume', controls);
    const rate = $('#playbackRate', controls);
    const pip = $('#pipVideo', controls);
    const fullscreen = $('#fullscreenVideo', controls);
    const options = { signal };
    let idleTimer;
    let scrubbing = false;
    video.controls = false;

    const reveal = () => {
      clearTimeout(idleTimer);
      if (controls.hidden) return;
      stage.classList.add('controls-visible');
      if (video.paused || video.ended || scrubbing) return;
      idleTimer = setTimeout(() => {
        const focused = document.activeElement;
        if (!controls.contains(focused) || !focused.matches(':focus-visible')) stage.classList.remove('controls-visible');
      }, 2200);
    };
    const clock = (seconds) => seconds >= 1 ? fmtDur(Math.floor(seconds)) : '0:00';
    const seekBounds = () => {
      if (Number.isFinite(video.duration)) return [0, video.duration];
      const seekable = video.seekable;
      return seekable.length ? [seekable.start(0), seekable.end(seekable.length - 1)] : [0, 0];
    };
    const syncTime = () => {
      const [start, end] = seekBounds();
      timeline.min = String(start);
      timeline.max = String(end);
      if (!scrubbing) timeline.value = String(video.currentTime);
      timeline.disabled = back.disabled = forward.disabled = end <= start;
      const current = clock(scrubbing ? Number(timeline.value) : video.currentTime);
      time.textContent = Number.isFinite(video.duration) ? `${current} / ${clock(video.duration)}` : current;
      timeline.setAttribute('aria-valuetext', current);
    };
    const seek = (position) => {
      const [start, end] = seekBounds();
      if (end > start) video.currentTime = Math.max(start, Math.min(end, position));
    };
    const seekBy = (direction) => {
      seek(video.currentTime + direction * seekStep());
      reveal();
    };
    const syncSeek = () => {
      const seconds = seekStep();
      back.textContent = '快退 ' + seconds + ' 秒';
      forward.textContent = '快进 ' + seconds + ' 秒';
      back.setAttribute('aria-label', back.textContent);
      forward.setAttribute('aria-label', forward.textContent);
      back.dataset.shortLabel = '−' + seconds + '秒';
      forward.dataset.shortLabel = '+' + seconds + '秒';
    };
    const syncPlayback = () => {
      playButton.textContent = video.paused || video.ended ? '播放' : '暂停';
      reveal();
    };
    const togglePlayback = () => {
      if (controls.hidden) return;
      if (!video.paused && !video.ended) video.pause();
      else video.play().catch(() => toast('暂时无法播放，请重试'));
    };
    const syncVolume = () => {
      mute.textContent = video.muted || !video.volume ? '取消静音' : '静音';
      volume.value = String(video.muted ? 0 : video.volume);
    };

    for (const event of ['pointermove', 'pointerdown', 'focusin', 'focusout']) stage.addEventListener(event, reveal, options);
    for (const event of ['timeupdate', 'loadedmetadata', 'durationchange', 'progress', 'emptied']) video.addEventListener(event, syncTime, options);
    for (const event of ['play', 'pause', 'playing', 'ended']) video.addEventListener(event, syncPlayback, options);
    video.addEventListener('volumechange', syncVolume, options);
    video.addEventListener('click', togglePlayback, options);
    playButton.addEventListener('click', togglePlayback, options);
    back.addEventListener('click', () => seekBy(-1), options);
    forward.addEventListener('click', () => seekBy(1), options);
    timeline.addEventListener('input', () => { scrubbing = true; syncTime(); reveal(); }, options);
    timeline.addEventListener('change', () => { scrubbing = false; seek(Number(timeline.value)); reveal(); }, options);
    timeline.addEventListener('blur', () => { scrubbing = false; syncTime(); reveal(); }, options);
    mute.addEventListener('click', () => {
      const audible = !video.muted && video.volume > 0;
      if (!video.volume) video.volume = 1;
      video.muted = audible;
    }, options);
    volume.addEventListener('input', () => { video.volume = Number(volume.value); video.muted = false; }, options);
    rate.addEventListener('change', () => { video.defaultPlaybackRate = video.playbackRate = Number(rate.value); }, options);
    document.addEventListener('keydown', (event) => {
      if (event.altKey || event.ctrlKey || event.metaKey || controls.hidden || timeline.disabled ||
          event.target.closest?.('input, textarea, select, [contenteditable="true"]') ||
          !['ArrowLeft', 'ArrowRight'].includes(event.key)) return;
      event.preventDefault();
      seekBy(event.key === 'ArrowRight' ? 1 : -1);
    }, { capture: true, signal });
    window.addEventListener('pageshow', syncSeek, options);
    window.addEventListener('storage', (event) => { if (event.key === SEEK_STEP_KEY) syncSeek(); }, options);
    signal.addEventListener('abort', () => clearTimeout(idleTimer), { once: true });

    if (document.fullscreenEnabled && stage.requestFullscreen) {
      fullscreen.hidden = false;
      const toggleFullscreen = async () => {
        try {
          if (document.fullscreenElement === stage) await document.exitFullscreen();
          else await stage.requestFullscreen();
        } catch (error) {
          toast('暂时无法切换全屏');
          reportBrowserError('fullscreen_failed');
        }
      };
      fullscreen.addEventListener('click', toggleFullscreen, options);
      video.addEventListener('dblclick', toggleFullscreen, options);
      document.addEventListener('fullscreenchange', () => {
        fullscreen.textContent = document.fullscreenElement === stage ? '退出全屏' : '全屏';
        reveal();
      }, options);
    } else if (typeof video.webkitEnterFullscreen === 'function') {
      fullscreen.hidden = false;
      fullscreen.addEventListener('click', () => video.webkitEnterFullscreen(), options);
    }
    if (document.pictureInPictureEnabled && video.requestPictureInPicture) {
      pip.hidden = false;
      pip.addEventListener('click', async () => {
        try {
          if (document.pictureInPictureElement === video) await document.exitPictureInPicture();
          else await video.requestPictureInPicture();
        } catch (error) { toast('暂时无法切换画中画'); }
      }, options);
      video.addEventListener('enterpictureinpicture', () => { pip.textContent = '退出画中画'; }, options);
      video.addEventListener('leavepictureinpicture', () => { pip.textContent = '画中画'; }, options);
    }

    syncSeek();
    syncTime();
    syncVolume();
    return (available) => {
      controls.hidden = !available;
      if (!available) scrubbing = false;
      syncPlayback();
    };
  }

  async function initPlayer() {
    const root = $('#playerRoot');
    const { id, source, title } = root.dataset;
    const playlist = root.dataset.playlist || '';
    const episode = Math.max(0, Number(root.dataset.episode || 0));
    const video = $('#video');
    const overlay = $('#playerOverlay');
    const overlayText = $('#overlayText');
    const retry = $('#retryPlayback');
    const lines = $('#playerLines');
    const sourcePicker = $('#playerSources');
    const sourceSelect = $('#playerSourceSelect');
    const sourceStatus = $('#playerSourceStatus');
    const options = new URLSearchParams({ id, source, episode: String(episode) });
    if (playlist !== '') options.set('pl', playlist);
    const address = new URLSearchParams(location.search);
    for (const ref of address.getAll('alt')) options.append('alt', ref);
    const initialTime = Number(address.get('t')) || 0;
    const state = { candidates: [], attempt: null, hls: null, tried: new Set(), excluded: new Set() };
    let detail;
    let disposeEpisodePicker;
    let position = Math.max(0, initialTime);
    let lastSaved = 0;
    let backupRequest = null;
    let sourceLookup = null;
    const sourceChoices = new Map();
    const sourceNotes = new Map();
    let lastBackupCheck = -Infinity;
    let danmaku = null;
    let danmakuState = 'idle';
    let danmakuPreferences = readDanmakuPreferences();
    let danmakuWanted = danmakuPreferences.enabled;
    const page = new AbortController();
    const stage = $('#videoStage');
    const setControlsAvailable = mountVideoControls(stage, video, page.signal);
    const startupBackupDelay = 1300;
    const startupDeadline = 4400;
    const startupWithoutBackup = 8000;

    const show = (text, retryable = false) => {
      overlay.hidden = !text;
      overlayText.textContent = text;
      retry.hidden = !retryable;
      $('.spinner', overlay).hidden = retryable;
      setControlsAvailable(!text);
    };
    const saveProgress = (force = false) => {
      if (!detail || !state.attempt?.started || !Number.isFinite(video.duration) || !video.duration) return;
      const now = Date.now();
      if (!force && now - lastSaved < 5000) return;
      lastSaved = now;
      const item = { id, source, title: detail.name || title, poster: detail.pic || '', episode, playlist,
        position: Math.floor(video.currentTime), duration: Math.floor(video.duration), watchedAt: now };
      const list = store.read(HIST_KEY, []).filter((x) => !(String(x.id) === id && x.source === source));
      store.write(HIST_KEY, [item, ...list].slice(0, 200));
    };

    const addCandidate = (candidate) => {
      if (!candidate?.url) return;
      sourceChoices.set(candidate.source, candidate.sourceName || candidate.source);
      const existing = state.candidates.find(c => c.source === candidate.source && c.url === candidate.url);
      if (!existing) state.candidates.push(candidate);
      else if (candidate.healthy && !existing.healthy) Object.assign(existing, candidate);
      return existing || candidate;
    };
    const renderLines = () => {
      const active = state.attempt?.candidate;
      lines.replaceChildren();
      state.candidates.forEach((candidate) => {
        const button = document.createElement('button');
        button.className = 'pl-chip' + (candidate === active ? ' active' : '');
        button.type = 'button';
        button.textContent = (candidate.sourceName || candidate.source) + ' · ' + candidate.playlist;
        button.title = candidate.healthy ? '已验证媒体' : '同集线路，待验证';
        button.setAttribute('aria-pressed', String(candidate === active));
        button.addEventListener('click', () => manualSwitch(candidate));
        lines.append(button);
      });
      const confirmed = state.candidates.filter(c => c.healthy).length;
      const currentSource = active?.source || source;
      $('#playerSubtitle').textContent = sourceChoices.size + ' 个聚合片源 · ' + state.candidates.length + ' 条同集线路 · ' + confirmed + ' 条已验证';
      sourcePicker.hidden = sourceChoices.size < 2;
      const options = Array.from(sourceChoices, ([id, name]) => {
        const status = id === currentSource ? '当前' : state.candidates.some(c => c.source === id && c.healthy) ? '同集已验证'
          : sourceNotes.get(id) || '待查同集';
        return new Option(name + ' · ' + status, id);
      });
      sourceSelect.replaceChildren(...options);
      sourceSelect.value = sourceLookup?.id || currentSource;
    };

    const cancelSourceLookup = () => {
      sourceLookup?.controller.abort();
      sourceLookup = null;
    };
    page.signal.addEventListener('abort', cancelSourceLookup, { once: true });
    sourceSelect.addEventListener('change', async () => {
      const selected = sourceSelect.value;
      cancelSourceLookup();
      sourceStatus.textContent = '';
      const name = sourceChoices.get(selected);
      if (!name || selected === (state.attempt?.candidate.source || source)) return;
      const known = state.candidates.find(c => c.source === selected && c.healthy);
      if (known) {
        manualSwitch(known);
        return;
      }
      const lookup = { id: selected, controller: new AbortController() };
      sourceLookup = lookup;
      sourceStatus.textContent = '正在查找「' + name + '」的同集…';
      const params = new URLSearchParams(options);
      params.set('pick', selected);
      try {
        const data = await api('/api/play/sources?' + params, { signal: lookup.controller.signal });
        if (sourceLookup !== lookup) return;
        const matches = (data.candidates || []).map(addCandidate).filter(Boolean);
        const verified = matches.find(c => c.healthy);
        if (verified) {
          manualSwitch(verified);
          return;
        }
        sourceNotes.set(selected, matches.length ? '待验证播放' : '未找到同集');
        sourceStatus.textContent = matches.length ? '已找到同集，可在下方线路中手动尝试' : '「' + name + '」未找到可确认的同集';
      } catch (error) {
        if (sourceLookup !== lookup) return;
        sourceNotes.set(selected, '暂不可用');
        sourceStatus.textContent = '「' + name + '」' + error.message;
      } finally {
        if (sourceLookup === lookup) {
          sourceLookup = null;
          renderLines();
        }
      }
    });

    const updateStats = (c) => {
      $('#statLine').textContent = c.playlist || '-';
      $('#statTTFB').textContent = c.ttfbMs == null ? '-' : c.ttfbMs + ' ms';
      $('#statRes').textContent = '-';
      $('#statSource').textContent = c.sourceName || c.source;
      $('#statDur').textContent = fmtDur(c.durationS);
      $('#statAds').textContent = c.adBlocks ? '已跳过 ' + (c.adSeconds || 0) + ' 秒' : '-';
    };

    const updateResolution = () => {
      const { videoWidth, videoHeight } = video;
      $('#statRes').textContent = videoWidth && videoHeight ? videoWidth + ' × ' + videoHeight : '-';
    };

    const reportStall = (attempt, reason) => {
      fetch('/api/telemetry/stall', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ source: attempt.candidate.source, reason }),
      }).catch(() => {});
    };

    const findBackup = (preferOther = '') => {
      if (page.signal.aborted) return Promise.resolve(null);
      if (backupRequest) return backupRequest;
      const params = new URLSearchParams(options);
      const skip = new Set(state.excluded);
      for (const c of state.candidates) {
        if (!state.tried.has(c.url) && !c.healthy) continue;
        if (c.source === source) params.append('skipUrl', c.url);
        else skip.add(c.source);
      }
      if (preferOther) skip.add(preferOther);
      params.set('exclude', [...skip].join(','));
      backupRequest = api('/api/play/backup?' + params, { signal: page.signal }).then((result) => {
        const candidate = result.playable ? result.candidate : null;
        if (candidate && !page.signal.aborted && !isMismatch(id, candidate.source)) {
          const added = addCandidate(candidate);
          renderLines();
          return added;
        }
        return null;
      }).catch(() => null).finally(() => { backupRequest = null; });
      return backupRequest;
    };

    const nextCandidate = (avoidSource = '', avoidURL = '') => state.candidates.find((c) =>
      c.source !== avoidSource && c.url !== avoidURL && c.healthy && !state.tried.has(c.url) &&
      !state.excluded.has(c.source) && !isMismatch(id, c.source));

    const nextStartupCandidate = (candidate) => nextCandidate(candidate.source, candidate.url) || nextCandidate('', candidate.url);

    const warmStartupBackup = (attempt) => {
      if (attempt.backupSearch || nextStartupCandidate(attempt.candidate)) return attempt.backupSearch;
      const avoid = sourceChoices.size > 1 ? attempt.candidate.source : '';
      attempt.backupSearch = findBackup(avoid).then((backup) => {
        if (backup || !avoid || attempt.started || state.attempt !== attempt) return backup;
        const otherLine = state.candidates.some(c => c.source === source && c.url !== attempt.candidate.url && !state.tried.has(c.url));
        return otherLine ? findBackup() : null;
      });
      return attempt.backupSearch;
    };

    async function recover(attempt, reason) {
      if (state.attempt !== attempt || attempt.recovering || page.signal.aborted) return;
      attempt.recovering = true;
      saveProgress(true);
      position = attempt.started ? video.currentTime : attempt.target;
      const candidate = attempt.candidate;
      if (attempt.started && attempt.mode === 'direct') {
        toast('直连中断，切换到 VPS 中转');
        play(candidate, position, true);
        return;
      }
      state.tried.add(candidate.url);
      reportStall(attempt, reason);
      show('正在查找同一期的备用线路…');
      video.pause();
      const choose = () => attempt.started ? nextCandidate() : nextStartupCandidate(candidate);
      let next = choose();
      if (!next) {
        await (attempt.started ? findBackup() : warmStartupBackup(attempt));
        if (state.attempt !== attempt || page.signal.aborted) return;
        next = choose();
      }
      if (!next && attempt.mode === 'direct') {
        toast('直连中断，切换到 VPS 中转');
        play(candidate, position, true);
        return;
      }
      if (!next) {
        show('同一期的备用线路暂不可用', true);
        return;
      }
      toast('已换到同一期的备用线路');
      play(next, position, !attempt.started);
    }

    const dmButton = $('#danmakuToggle');
    const syncDanmaku = () => {
      const labels = { idle: '弹幕：开', loading: '弹幕加载中…', empty: '弹幕：暂无同集数据', failed: '弹幕：重试' };
      dmButton.textContent = !danmakuWanted ? '弹幕：关'
        : danmaku ? '弹幕：开 (' + danmaku.count + ')' : labels[danmakuState];
      dmButton.setAttribute('aria-pressed', String(danmakuWanted));
    };
    const maybeDanmaku = (retryLookup = false) => {
      if (!danmakuWanted || !state.attempt?.started ||
          (danmakuState !== 'idle' && !(retryLookup && ['empty', 'failed'].includes(danmakuState)))) return;
      danmakuState = 'loading';
      syncDanmaku();
      const params = new URLSearchParams(options);
      params.set('action', 'episode');
      params.delete('alt');
      api('/api/danmaku?' + params, { signal: page.signal, priority: 'low' }).then(({ comments }) => {
        if (page.signal.aborted) return;
        if (comments?.length) danmaku = createDanmaku(video, $('#danmakuCanvas'), comments, danmakuPreferences);
        danmakuState = danmaku ? 'ready' : 'empty';
        danmaku?.setEnabled(danmakuWanted);
        syncDanmaku();
      }).catch(() => {
        if (page.signal.aborted) return;
        danmakuState = 'failed';
        syncDanmaku();
      });
    };
    dmButton.addEventListener('click', () => {
      if (danmakuWanted && danmakuState === 'failed') {
        maybeDanmaku(true);
        return;
      }
      danmakuWanted = !danmakuWanted;
      danmaku?.setEnabled(danmakuWanted);
      syncDanmaku();
      if (danmakuWanted) maybeDanmaku(true);
    });
    bindDanmakuPreferences($('[data-danmaku-settings]', root), (preferences) => {
      if (danmakuPreferences.enabled !== preferences.enabled) danmakuWanted = preferences.enabled;
      danmakuPreferences = preferences;
      danmaku?.configure(preferences);
      danmaku?.setEnabled(danmakuWanted);
      syncDanmaku();
      if (danmakuWanted) maybeDanmaku();
    }, page.signal);

    function play(candidate, resumeAt, forceProxy = false) {
      saveProgress(true);
      state.attempt?.events.abort();
      if (state.hls) { state.hls.destroy(); state.hls = null; }
      video.pause();
      video.removeAttribute('src');
      video.load();
      const direct = !forceProxy && playMode() === 'direct' && /^https?:\/\//i.test(candidate.url) &&
        !(location.protocol === 'https:' && candidate.url.startsWith('http://'));
      const src = direct ? candidate.url : candidate.proxiedUrl;
      const now = performance.now();
      const attempt = { candidate, target: Math.max(0, resumeAt || 0), mode: direct ? 'direct' : 'proxy',
        started: false, lastTime: 0, lastAdvance: now, begun: now, recovering: false, blocked: false,
        seekingSince: 0,
        events: new AbortController() };
      state.attempt = attempt;
      syncMode();
      updateStats(candidate);
      renderLines();
      show('正在加载视频…');

      const active = () => state.attempt === attempt && !page.signal.aborted;
      const on = (event, callback) => {
        video.addEventListener(event, callback);
        attempt.events.signal.addEventListener('abort', () => video.removeEventListener(event, callback), { once: true });
      };
      const playRejected = (error) => {
        if (!active() || error?.name === 'AbortError') return;
        if (error?.name === 'NotAllowedError') {
          attempt.blocked = true;
          show('');
          return;
        }
        void recover(attempt, 'media');
      };
      const tryPlay = async () => {
        if (!active()) return;
        try {
          await video.play();
        } catch (error) {
          if (!active()) return;
          if (error?.name !== 'NotAllowedError') {
            playRejected(error);
            return;
          }
          video.muted = true;
          await video.play().catch(playRejected);
        }
      };
      on('play', () => {
        if (attempt.blocked) attempt.begun = performance.now();
        attempt.blocked = false;
      });
      on('resize', updateResolution);
      on('loadedmetadata', () => {
        updateResolution();
        if (!active() || attempt.target <= 0) return;
        const target = Number.isFinite(video.duration) ? Math.min(attempt.target, Math.max(0, video.duration - 0.5)) : attempt.target;
        if (Math.abs(video.currentTime - target) > 0.3) video.currentTime = target;
      });
      on('playing', () => {
        if (!active() || attempt.recovering) return;
        attempt.started = true;
        attempt.lastTime = video.currentTime;
        attempt.lastAdvance = performance.now();
        candidate.healthy = true;
        updateResolution();
        show('');
        renderLines();
        maybeDanmaku();
      });
      on('error', () => { if (active() && video.error) void recover(attempt, 'media'); });

      if (candidate.hls && window.Hls?.isSupported()) {
        const hls = new window.Hls({
          enableWorker: true, lowLatencyMode: false,
          maxBufferLength: 300, maxMaxBufferLength: 300, maxBufferSize: 150 * 1000 * 1000,
          backBufferLength: 60, startPosition: attempt.target || -1,
        });
        state.hls = hls;
        hls.on(window.Hls.Events.MEDIA_ATTACHED, () => { if (active()) hls.loadSource(src); });
        hls.on(window.Hls.Events.MANIFEST_PARSED, tryPlay);
        hls.on(window.Hls.Events.ERROR, (_event, data) => {
          if (active() && data.fatal) void recover(attempt, data.type === window.Hls.ErrorTypes.NETWORK_ERROR ? 'network' : 'media');
        });
        hls.attachMedia(video);
      } else {
        video.src = src;
        tryPlay();
      }
    }

    function manualSwitch(candidate, forceProxy = false) {
      cancelSourceLookup();
      sourceStatus.textContent = '';
      const active = state.attempt;
      if (active?.started) position = video.currentTime;
      state.tried.clear();
      state.excluded.delete(candidate.source);
      play(candidate, position, forceProxy);
    }

    const watchdog = setInterval(() => {
      const attempt = state.attempt;
      if (!attempt || attempt.recovering || attempt.blocked) return;
      const now = performance.now();
      if (document.hidden || video.ended || (attempt.started && video.paused)) {
        attempt.lastTime = video.currentTime;
        attempt.lastAdvance = now;
        attempt.seekingSince = 0;
        if (!attempt.started) attempt.begun = now;
        return;
      }
      if (!attempt.started) {
        const elapsed = now - attempt.begun;
        if (elapsed >= startupBackupDelay) void warmStartupBackup(attempt);
        if (elapsed >= startupWithoutBackup || (elapsed >= startupDeadline && nextStartupCandidate(attempt.candidate))) {
          void recover(attempt, 'startup');
        }
        return;
      }
      if (video.seeking) {
        attempt.seekingSince ||= now;
        if (now - attempt.seekingSince >= 10000) void recover(attempt, 'buffering');
        return;
      }
      attempt.seekingSince = 0;
      const time = video.currentTime;
      if (Math.abs(time - attempt.lastTime) > 0.02) {
        attempt.lastTime = time;
        attempt.lastAdvance = now;
      }
      const stallLimit = nextCandidate() ? 2200 : 5000;
      if (now - attempt.lastAdvance >= stallLimit && video.readyState < HTMLMediaElement.HAVE_FUTURE_DATA) {
        void recover(attempt, 'buffering');
        return;
      }
      if (now - lastBackupCheck < 120000 || backupRequest || nextCandidate()) return;
      for (let i = 0; i < video.buffered.length; i++) {
        if (video.buffered.start(i) <= time && video.buffered.end(i) - time >= 15 * Math.max(1, video.playbackRate)) {
          lastBackupCheck = now;
          void findBackup();
          break;
        }
      }
    }, 200);

    video.addEventListener('timeupdate', () => saveProgress());
    video.addEventListener('pause', () => saveProgress(true));
    window.addEventListener('pagehide', (event) => {
      saveProgress(true);
      if (event.persisted) return;
      clearInterval(watchdog);
      page.abort();
      state.attempt?.events.abort();
      state.hls?.destroy();
      danmaku?.destroy();
    });

    const modeButton = $('#playModeBtn');
    const currentMode = () => state.attempt?.mode || playMode();
    const syncMode = () => { modeButton.textContent = currentMode() === 'direct' ? '模式：直连' : '模式：VPS'; };
    syncMode();
    modeButton.addEventListener('click', () => {
      setPlayMode(currentMode() === 'direct' ? 'proxy' : 'direct');
      if (state.attempt) manualSwitch(state.attempt.candidate);
      else syncMode();
    });
    $('#switchSourceBtn').addEventListener('click', async () => {
      const current = state.attempt?.candidate;
      const at = state.candidates.indexOf(current);
      const next = state.candidates.slice(at + 1).concat(state.candidates.slice(0, Math.max(at, 0)))[0] || await findBackup();
      if (next && next !== current) manualSwitch(next);
      else toast('暂无同一期的备用线路');
    });
    $('#reportWrongBtn').addEventListener('click', () => {
      if (!state.attempt) return;
      const attempt = state.attempt;
      addMismatch(id, attempt.candidate.source);
      state.excluded.add(attempt.candidate.source);
      attempt.mode = 'proxy';
      void recover(attempt, 'mismatch');
    });
    retry.addEventListener('click', () => {
      if (state.attempt) manualSwitch(state.attempt.candidate);
      else void resolve();
    });

    async function resolve() {
      try {
        show('正在验证当前分集的线路…');
        const data = await api('/api/play/resolve?' + options, { signal: page.signal });
        detail = data.detail;
        $('#playerTitle').textContent = detail.name || title;
        for (const ref of data.sources || []) sourceChoices.set(ref.id, ref.name);
        for (const c of data.candidates || []) if (!isMismatch(id, c.source)) addCandidate(c);
        renderLines();
        disposeEpisodePicker?.();
        disposeEpisodePicker = mountEpisodePicker($('#episodeList'), {
          id, source, playlist, episodes: detail.episodes || [], selected: episode,
          onSelect: (index) => {
            const next = new URLSearchParams(options);
            next.set('episode', String(index));
            next.set('title', detail.name || title);
            location.href = '/play?' + next;
          },
        });
        const best = nextCandidate();
        if (best) play(best, position);
        else show(data.raceError || '当前分集暂无通过验证的线路', true);
      } catch (error) {
        if (!page.signal.aborted) show('解析失败：' + error.message, true);
      }
    }
    await resolve();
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
  function initErrorLog() {
    const form = $('#errorLogForm');
    const days = $('#logDays');
    const onFull = $('#logOnFull');
    const refresh = $('#refreshErrorLog');
    const status = $('#errorLogStatus');
    const rows = $('#errorLogRows');
    let loading = false, edited = false;
    let requestId = 0;
    let renderedKey = '';
    const components = { playback: '播放', search: '搜索', http: '接口', server: '服务器', browser: '浏览器' };
    const codes = {
      startup: '起播超时', buffering: '缓冲中断', network: '网络错误', media: '媒体错误', mismatch: '内容不符',
      stall: '播放中断', no_source: '暂无可播线路', upstream: '片源请求失败', service_error: '服务响应失败',
      panic: '程序异常', script_error: '页面脚本异常', unhandled_promise: '页面任务异常',
      search_transport: '搜索请求中断', fullscreen_failed: '全屏切换失败',
    };
    const load = async (policy, silent = false) => {
      if (loading && silent) return;
      loading = true;
      const id = ++requestId;
      const submit = form.querySelector('button[type="submit"]');
      if (!silent) {
        refresh.disabled = submit.disabled = true;
        status.textContent = policy ? '正在保存…' : '正在读取错误日志…';
      }
      try {
        const data = await api('/api/logs', policy ? { method: 'PUT', body: JSON.stringify(policy) } : { cache: 'no-store' });
        if (id !== requestId) return;
        if (!edited || policy) {
          days.value = data.policy.days;
          onFull.value = data.policy.onFull;
          edited = false;
        }
        const latest = data.entries[0];
        const key = [data.total, latest?.at, latest?.count].join(':');
        if (renderedKey !== key) {
          renderedKey = key;
          rows.replaceChildren();
          for (const entry of data.entries) {
            const tr = document.createElement('tr');
            for (const value of [new Date(entry.at).toLocaleString('zh-CN'), components[entry.component] || entry.component,
              (codes[entry.code] || entry.code) + (entry.status ? '（HTTP ' + entry.status + '）' : ''),
              entry.location || '—', entry.count]) {
              const cell = document.createElement('td');
              cell.textContent = value;
              tr.append(cell);
            }
            rows.append(tr);
          }
        }
        const full = data.total >= data.capacity && data.policy.onFull === 'pause' ? ' · 已满，等待旧日志过期' : '';
        status.textContent = (policy ? '已保存 · ' : '') + (data.total
          ? '显示最近 ' + data.entries.length + ' 条，共 ' + data.total + ' 条'
          : '暂无错误记录') + ' · 储存上限 ' + data.capacity + ' 条 · 过期自动清理' + full;
      } catch (error) {
        if (!silent && id === requestId) status.textContent = error.message || '无法加载错误日志';
      } finally {
        if (id === requestId) {
          loading = false;
          refresh.disabled = submit.disabled = false;
        }
      }
    };
    refresh.addEventListener('click', () => void load());
    form.addEventListener('input', () => { edited = true; });
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      void load({ days: Number(days.value), onFull: onFull.value });
    });
    void load();
    const timer = setInterval(() => {
      if (!document.hidden && !edited) void load(undefined, true);
    }, 5000);
    window.addEventListener('pagehide', (event) => {
      if (!event.persisted) clearInterval(timer);
    });
  }

  async function initSettings() {
    const tbody = $('#sourceTbody');
    const pageSize = $('#episodesPerPage');
    bindDanmakuPreferences($('[data-danmaku-settings]'));
    pageSize.value = String(pageSizeForEpisodes());
    pageSize.addEventListener('change', () => {
      if (PAGE_SIZES.includes(Number(pageSize.value))) localStorage.setItem(EPISODES_PER_PAGE, pageSize.value);
    });
    const seek = $('#seekStep');
    seek.value = String(seekStep());
    seek.addEventListener('change', () => {
      if (SEEK_STEPS.includes(Number(seek.value))) localStorage.setItem(SEEK_STEP_KEY, seek.value);
    });
    initErrorLog();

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
      const legacyStates = (...baseKeys) => Array.from({ length: localStorage.length }, (_, index) => localStorage.key(index))
        .filter((key) => key && baseKeys.some((base) => key === base || key.startsWith(base + '-p-')))
        .map((key) => unwrap(localStorage.getItem(key)))
        .filter(Boolean);
      legacy.favs = legacyStates('kvideo-favorites-store', 'kvideo-premium-favorites-store')
        .flatMap((state) => state.favorites || []).map((f) => ({
        id: f.videoId, source: f.source, title: f.title,
        poster: f.poster || '', remarks: f.remarks || '', addedAt: f.addedAt || Date.now(),
      })).filter((f) => f.id != null && f.source);
      legacy.history = legacyStates('kvideo-history-store', 'kvideo-premium-history-store')
        .flatMap((state) => state.viewingHistory || state.items || state.history || []).map((h) => ({
        id: h.videoId, source: h.source, title: h.title,
        poster: h.poster || '', remarks: h.remarks || '', watchedAt: Number(h.timestamp) || Date.parse(h.timestamp) || Date.now(),
        episode: Math.max(0, Number(h.episodeIndex) || 0), position: Math.max(0, Number(h.playbackPosition) || 0),
        duration: Math.max(0, Number(h.duration) || 0),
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
        const merged = new Map(store.read(FAV_KEY, []).map((x) => [x.source + ':' + x.id, x]));
        for (const item of r.favs) {
          const key = item.source + ':' + item.id;
          if (!merged.has(key)) merged.set(key, item);
        }
        store.write(FAV_KEY, [...merged.values()].slice(0, 200));
      }
      if (r.history.length) {
        const merged = new Map(store.read(HIST_KEY, []).map((x) => [x.source + ':' + x.id, x]));
        for (const item of r.history) {
          const key = item.source + ':' + item.id;
          const current = merged.get(key);
          if (!current || (item.position > 0 && (!current.position || item.watchedAt > current.watchedAt))) {
            merged.set(key, item);
          }
        }
        store.write(HIST_KEY, [...merged.values()].sort((a, b) => b.watchedAt - a.watchedAt).slice(0, 200));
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
    const probeButton = $('#probeHealth');
    const status = $('#healthProbeStatus');
    const page = new AbortController();
    let timer = null;
    let activeProbe;

    const load = async () => {
      const data = await api('/api/health/sources', { signal: page.signal });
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

    const refresh = () => {
      if (!document.hidden && !page.signal.aborted) load().catch(() => {});
    };
    $('#refreshHealth').addEventListener('click', refresh);
    probeButton.addEventListener('click', async () => {
      activeProbe = new AbortController();
      probeButton.disabled = true;
      status.hidden = false;
      status.textContent = '正在检测片源…';
      try {
        const data = await api('/api/health/probe', { method: 'POST', signal: activeProbe.signal });
        status.textContent = data.tested ? '已检测 ' + data.tested + ' 个片源' : '暂无符合间隔的待测片源';
        await load();
      } catch (error) {
        if (!activeProbe.signal.aborted) status.textContent = '检测失败，请稍后重试';
      } finally {
        activeProbe = null;
        probeButton.disabled = false;
      }
    });
    $('#autoRefresh').addEventListener('change', (e) => {
      clearInterval(timer);
      if (e.target.checked) timer = setInterval(refresh, 10000);
    });
    timer = setInterval(refresh, 10000);
    window.addEventListener('pagehide', (event) => {
      activeProbe?.abort();
      if (!event.persisted) {
        clearInterval(timer);
        page.abort();
      }
    });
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
      const progressByVideo = historyByVideo();
      grid.innerHTML = items.map((it) => {
        const isHist = tab === 'history';
        const href = playbackLink(it, isHist ? it : progressByVideo.get(it.source + ':' + it.id));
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









