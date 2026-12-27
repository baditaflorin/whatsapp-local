'use strict';
// The page of `wa admin`. Every number comes from a wa command the server runs
// for GET /api/NAME. The page changes only wa's own state file, through seven
// actions (POST /api/act/NAME: done, draft_edit, draft_drop, draft_opened, chat_opened,
// suggest_accept, suggest_drop); it
// never sends, and "Open in WhatsApp" only types a saved draft into a chat for
// you to read and send. Everything from a chat goes in as text (createTextNode,
// textContent), never as HTML: other people wrote it.

// A demo server (wa admin --demo) marks its page, so that the page knows at once,
// before any call, that every name and number on it is invented. Then nothing
// launches WhatsApp: the page says what it would have opened.
const demo = !!document.querySelector('meta[name="wa-demo"]');
// The private view is decided by the server, which also hides the names before
// they are sent (admin_private.go): this page only says so, and opens nothing.
const privateMeta = document.querySelector('meta[name="wa-private"]');
const privateView = !!privateMeta;
const privateForced = privateView && privateMeta.content === 'forced';
if (privateView && /^#\/chats\//.test(location.hash) && !/^#\/chats\/id[0-9a-f]{12}$/.test(location.hash)) history.replaceState(null, '', '#/today'); // a real address left in the bar
const DEMO_OPENED = 'Demo: this would open the chat in WhatsApp, with the draft typed in for you to read and send. Nothing was opened.';
const DEMO_OPENED_CHAT = 'Demo: this would open the chat in WhatsApp. Nothing was opened.';

const TABS = [
  ['#/today', 'Today'], ['#/overview', 'Overview'], ['#/waiting', 'Waiting'], ['#/requests', 'Join requests'],
  ['#/drafts', 'Drafts'], ['#/promises', 'Promises'], ['#/chats', 'Chats'], ['#/search', 'Search'], ['#/health', 'Health'],
];

// How the page looks: your choice of theme and row density, kept in this browser
// under one key and nothing else (no chat text, no names, no counts).
const PREFS_KEY = 'wa-page-prefs';
const prefs = { theme: 'auto', density: 'comfortable' };
try {
  const saved = JSON.parse(localStorage.getItem(PREFS_KEY) || '{}');
  if (['auto', 'light', 'dark'].includes(saved.theme)) prefs.theme = saved.theme;
  if (['comfortable', 'compact'].includes(saved.density)) prefs.density = saved.density;
} catch (e) { /* no storage, or not ours: the defaults */ }
function applyPrefs() {
  const root = document.documentElement;
  if (prefs.theme === 'auto') root.removeAttribute('data-theme'); else root.setAttribute('data-theme', prefs.theme);
  if (prefs.density === 'compact') root.setAttribute('data-density', 'compact'); else root.removeAttribute('data-density');
}
function setPref(key, value) {
  prefs[key] = value;
  try { localStorage.setItem(PREFS_KEY, JSON.stringify(prefs)); } catch (e) { /* not kept this time */ }
  applyPrefs();
  renderPrefs();
}
function renderPrefs() {
  const box = document.getElementById('prefs');
  if (!box) return;
  const next = (list, v) => list[(list.indexOf(v) + 1) % list.length];
  box.replaceChildren(
    h('button', { type: 'button', class: 'keysonly', title: 'the keyboard shortcuts (press ?)', on: { click: showKeys } }, 'Keys ?'),
    h('button', { type: 'button', title: 'light, dark, or follow this Mac', on: { click: () => setPref('theme', next(['auto', 'light', 'dark'], prefs.theme)) } }, 'Theme: ' + prefs.theme),
    h('button', { type: 'button', title: 'how close the rows sit', on: { click: () => setPref('density', next(['comfortable', 'compact'], prefs.density)) } }, 'Rows: ' + prefs.density));
}
applyPrefs();
const SVGNS = 'http://www.w3.org/2000/svg';

function h(tag, props, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (k === 'class') e.className = v;
    else if (k === 'on') for (const [ev, fn] of Object.entries(v)) e.addEventListener(ev, fn);
    else if (v !== false && v != null) e.setAttribute(k, v);
  }
  for (const k of kids.flat(Infinity)) { // a list inside a list is still elements, never "[object ...]"
    if (k == null || k === false) continue;
    e.append(k.nodeType ? k : document.createTextNode(String(k)));
  }
  return e;
}

function svg(tag, attrs, ...kids) {
  const e = document.createElementNS(SVGNS, tag);
  for (const [k, v] of Object.entries(attrs || {})) e.setAttribute(k, v);
  for (const k of kids) e.append(typeof k === 'string' ? document.createTextNode(k) : k);
  return e;
}

async function api(name, params) {
  const q = params ? '?' + new URLSearchParams(params) : '';
  if (name in badges) badgeAt[name] = Date.now(); // asked just now: nobody asks again for the label
  const r = await fetch('/api/' + name + q, { credentials: 'same-origin', cache: 'no-store' });
  let body = null;
  try { body = await r.json(); } catch (e) { body = null; }
  if (!r.ok) throw new Error((body && body.error) || (r.status + ' ' + r.statusText));
  noteCount(name, body);
  return body;
}

// The tab labels and the browser tab's title carry three counts, and only counts:
// chats that need you, people waiting to be let in, drafts to open. They are read
// from the answers the page asks for anyway; refreshBadges asks for the ones nobody
// has asked for lately.
const badges = { today: null, requests: null, drafts: null }, badgeAt = {};
function noteCount(name, body) {
  let n;
  if (name === 'today' && body && typeof body.need === 'number') n = body.need;
  else if (name === 'requests' && body && typeof body.total === 'number') n = body.total;
  else if (name === 'drafts' && Array.isArray(body)) n = body.filter((d) => d.status === 'draft').length;
  else return;
  badges[name] = n;
  renderNav();
  document.title = (demo ? 'DEMO · ' : '') + (privateView ? 'PRIVATE · ' : '') + (badges.today > 0 ? '(' + badges.today + ') ' : '') + 'WhatsApp · local';
}
function refreshBadges() {
  for (const name of Object.keys(badges)) {
    if (Date.now() - (badgeAt[name] || 0) > 45e3) api(name).catch(() => { /* the label stays as it was */ });
  }
}

let navName = '', navShown = '';
function renderNav() {
  const nav = document.getElementById('nav'), x = nav.scrollLeft;
  nav.replaceChildren(...TABS.map(([href, label]) => {
    const key = href.slice(2), n = badges[key], on = key === navName;
    return h('a', { href, class: on ? 'on' : '', 'aria-current': on ? 'page' : false }, label,
      n > 0 ? h('span', { class: 'count', title: n + ' ' + (key === 'today' ? 'need you' : key === 'drafts' ? 'to open' : 'waiting') }, String(n)) : null);
  }));
  nav.scrollLeft = x;
  const on = nav.querySelector('.on');
  // Only when you changed tab: a count arriving must not move what you scrolled to.
  if (on && navName !== navShown) {
    navShown = navName;
    nav.scrollLeft += on.getBoundingClientRect().left - nav.getBoundingClientRect().left - (nav.clientWidth - on.offsetWidth) / 2;
  }
}

// The page's actions. The server wants the key cookie, a same-origin POST and
// this token (a keyed hash of the key: the cookie is HttpOnly, so the page
// cannot read the key itself). Errors are the command's own words.
let csrf = null;
async function csrfToken() {
  if (csrf) return csrf;
  const r = await fetch('/api/csrf', { credentials: 'same-origin', cache: 'no-store' });
  let b = null;
  try { b = await r.json(); } catch (e) { b = null; }
  if (!r.ok || !b || typeof b.token !== 'string') throw new Error((b && b.error) || 'no action token (' + r.status + ')');
  csrf = b.token;
  return csrf;
}

async function act(name, body) {
  const token = await csrfToken();
  const r = await fetch('/api/act/' + name, {
    method: 'POST', credentials: 'same-origin', cache: 'no-store',
    headers: { 'Content-Type': 'application/json', 'X-Wa-Csrf': token }, body: JSON.stringify(body),
  });
  const raw = await r.text();
  let b = null;
  try { b = JSON.parse(raw); } catch (e) { b = null; }
  if (!r.ok) {
    if (r.status === 403) csrf = null; // a stale token: ask again next time
    throw new Error((b && b.error) || raw.trim().slice(0, 200) || (r.status + ' ' + r.statusText));
  }
  return (b && b.output) || '';
}

function ago(iso) {
  if (!iso) return '';
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 90) return 'now';
  const m = s / 60;
  if (m < 90) return Math.round(m) + ' min';
  const hr = m / 60;
  if (hr < 23.5) { const n = Math.round(hr); return n + (n === 1 ? ' hour' : ' hours'); }
  const d = hr / 24;
  if (d < 60) return dayCount(Math.round(d));
  const n = Math.round(d / 30);
  return n + (n === 1 ? ' month' : ' months');
}
const dayCount = (n) => n + (n === 1 ? ' day' : ' days');
const daysSince = (n) => (n === 0 ? 'today' : dayCount(n)); // a count of whole days, as you would say it
// A calendar day from the server ("2026-11-27") as "27 Nov"; noon, so no time zone moves it.
const shortDay = (s) => new Date(String(s).slice(0, 10) + 'T12:00:00').toLocaleDateString(undefined, { day: 'numeric', month: 'short' });
// How old a copy is, in words: "14 min old", and "just taken" rather than "now old".
const copyAge = (iso) => { const a = ago(iso); return a === 'now' ? 'just taken' : a + ' old'; };
const stamp = (iso) => iso ? new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' }) : '';
const num = (n) => Number(n || 0).toLocaleString();
// A time in words, with the exact time when you hover it. The timestamp is the server's,
// set as an attribute and as text, never as markup.
function when(iso, suffix) {
  if (!iso) return '';
  const a = ago(iso);
  return h('time', { datetime: iso, title: stamp(iso) }, a === 'now' ? 'now' : a + (suffix || ''));
}
const clock = (iso) => iso ? new Date(iso).toLocaleTimeString(undefined, { timeStyle: 'short' }) : '';
const dayKey = (iso) => { const d = new Date(iso); return d.getFullYear() + '-' + d.getMonth() + '-' + d.getDate(); };
function dayName(iso) {
  const d = new Date(iso), now = new Date(), yest = new Date(now);
  yest.setDate(now.getDate() - 1);
  if (dayKey(iso) === dayKey(now.toISOString())) return 'Today';
  if (dayKey(iso) === dayKey(yest.toISOString())) return 'Yesterday';
  return d.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' });
}
function clip(s, n) {
  s = String(s || '').replace(/\s+/g, ' ').trim();
  return s.length > n ? s.slice(0, n - 1) + '…' : s;
}
const MEDIA = { 1: 'photo', 2: 'video', 3: 'voice message', 4: 'contact', 5: 'location', 8: 'file', 15: 'sticker', 46: 'poll' };
function said(m) {
  if (m.text) return m.text;
  if (m.caption) return '[' + (MEDIA[m.type] || 'media') + '] ' + m.caption;
  return '[' + (MEDIA[m.type] || 'message with no text') + ']';
}
// A person is the usual case: only a group, a channel or a broadcast is marked.
const named = (name, kind) => [name, kind && kind !== 'person' ? [' ', tag(kind)] : null];
const draftTag = (d) => tag('draft #' + d.id + (d.status === 'draft' ? ' waits' : ' ' + d.status));
// The one place a WhatsApp send link is made. The phone is digits only. The text,
// when there is one, is the person's own saved draft text and nothing else:
// never a message, a join request line, a link somebody sent or any other
// chat field, because a stranger's words must never choose what gets typed.
// A text too long for a link makes no link: the page offers Copy text.
const LINK_TEXT_MAX = 1500;
function waUrl(phone, draft) {
  if (privateView) return null; // no real number is here, and nothing opens from a hidden view
  const d = String(phone || '').replace(/\D/g, '');
  if (!/^\d{6,15}$/.test(d)) return null;
  let url = 'whatsapp://send?phone=' + d;
  if (draft) {
    if (typeof draft.text !== 'string' || draft.text === '' || draft.text.length > LINK_TEXT_MAX) return null;
    url += '&text=' + encodeURIComponent(draft.text);
  }
  return url;
}
// A link that opens the chat and types nothing. The click goes through openChat,
// never to the anchor by itself, so that wa can count the chat first.
function chatLink(phone, cls) {
  const url = waUrl(phone, null);
  if (!url) return null;
  const a = h('a', { href: url, class: cls || 'btn quiet', title: 'opens the chat in WhatsApp; nothing is typed or sent' }, 'Open chat');
  a.addEventListener('click', (e) => { e.preventDefault(); openChat(url, phone); });
  return a;
}
const openThread = (jid) => { location.hash = '#/chats/' + encodeURIComponent(jid); };

function card(title, hint, ...body) {
  return h('section', { class: 'card' }, h('h2', null, title, hint ? h('small', null, hint) : null), ...body);
}
const empty = (t) => h('p', { class: 'empty' }, t);
const tag = (t, cls) => h('span', { class: 'tag ' + (cls || '') }, t);
// What the host of a link is (from wa, by host only): text after the link, never a link.
const linkTag = (k) => k && k.label ? tag(k.label, k.kind === 'unusual' ? 'fail' : k.kind === 'social' ? 'warn' : '') : null;

// head: [[label, class?]...]; rows: [{cells: [...], click?}...]. A long list given a limit
// starts with that many rows and a "Show N more" button below it.
const LIST_START = 10, QUEUE_START = 7;
function table(head, rows, limit, none) {
  if (!rows.length) return empty(none || 'Nothing here.');
  // A row that opens something is reachable with Tab and opens with Enter or Space,
  // unless the key came from a button or link inside it.
  const keys = (fn) => (e) => {
    if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); fn(e); }
  };
  const build = (list) => h('table', { class: 'stack' },
    h('thead', null, h('tr', null, head.map(([l, c]) => h('th', { class: c || '' }, l)))),
    h('tbody', null, list.map((r) => r.header
      ? h('tr', { class: 'grp' }, h('th', { colspan: String(head.length), scope: 'colgroup' }, r.header))
      : h('tr', { class: (r.click ? 'click' : '') + (r.sel ? ' sel' : ''), tabindex: r.click ? '0' : false, on: r.click ? { click: r.click, keydown: keys(r.click) } : {} },
        r.cells.map((c, i) => h('td', { class: (head[i] && head[i][1]) || '', 'data-label': (head[i] && head[i][0]) || '' }, c))))));
  if (!limit || rows.length <= limit) return build(rows);
  const wrap = h('div', null, build(rows.slice(0, limit)));
  wrap.append(button('Show ' + (rows.length - limit) + ' more', () => {
    const all = build(rows);
    wrap.replaceChildren(all);
    const first = all.querySelectorAll('tbody tr')[limit]; // focus stays where the new rows begin
    if (first) { if (!first.hasAttribute('tabindex')) first.setAttribute('tabindex', '-1'); first.focus(); }
  }, 'more'));
  return wrap;
}

function tile(label, value, hint, href, hot) {
  const body = [h('div', { class: 'n' }, value), h('div', { class: 'l' }, label + (hint ? ' · ' + hint : ''))];
  return href ? h('a', { class: 'tile' + (hot ? ' hot' : ''), href }, body) : h('div', { class: 'tile' + (hot ? ' hot' : '') }, body);
}

function chart(days) {
  const W = 640, H = 150, L = 34, R = 8, T = 8, B = 20, ph = H - T - B;
  const max = Math.max(5, ...days.map((d) => Math.max(d.sent, d.received)));
  const bw = (W - L - R) / days.length;
  const s = svg('svg', { class: 'chart', viewBox: '0 0 ' + W + ' ' + H, role: 'img', 'aria-label': 'messages per day' });
  for (const f of [0, 0.5, 1]) {
    const y = T + ph * (1 - f);
    s.append(svg('line', { x1: L, x2: W - R, y1: y, y2: y }), svg('text', { x: L - 6, y: y + 3.5, 'text-anchor': 'end' }, String(Math.round(max * f))));
  }
  days.forEach((d, i) => {
    const x = L + i * bw, hr = ph * d.received / max, hs = ph * d.sent / max;
    s.append(svg('g', null,
      svg('title', null, shortDay(d.day) + ': ' + d.sent + ' sent, ' + d.received + ' received'),
      svg('rect', { class: 'r', x: x + bw * 0.1, y: T + ph - hr, width: bw * 0.38, height: hr, rx: 1 }),
      svg('rect', { class: 's', x: x + bw * 0.52, y: T + ph - hs, width: bw * 0.38, height: hs, rx: 1 })));
  });
  if (days.length) {
    s.append(svg('text', { x: L, y: H - 5 }, shortDay(days[0].day)), svg('text', { x: W - R, y: H - 5, 'text-anchor': 'end' }, shortDay(days[days.length - 1].day)));
  }
  return h('div', null, s, h('div', { class: 'legend' }, h('span', null, h('i', { class: 'si' }), 'sent'), h('span', null, h('i', { class: 'ri' }), 'received')));
}

// A section paints when its own data arrives. later() puts a placeholder where the
// section goes (its title is already there) and swaps the section in when the call
// answers, so a slow call holds back only its own section. A call that fails turns
// into a note on that section, with Try again, and does not stop the others. What
// arrives after you moved to another tab is dropped, and its build never runs.
const sleep0 = () => new Promise((r) => setTimeout(r, 0));
function later(promise, build, title, shape) {
  const mine = current, view = viewCtx;
  view.n++;
  const slot = shape === 'tile'
    ? h('div', { class: 'tile loading', 'aria-busy': 'true', title: 'reading ' + title }, h('div', { class: 'n' }, '0'), h('div', { class: 'l' }, title))
    : h('section', { class: 'card skel' + (shape === 'tall' ? ' tall' : ''), 'aria-busy': 'true' },
      h('h2', null, title, h('small', null, 'reading…')), h('div', { class: 'sk' }), h('div', { class: 'sk short' }), h('div', { class: 'sk' }));
  (async () => {
    try {
      let out;
      try {
        const value = await promise;
        if (mine !== current) return;
        out = build(value);
      } catch (e) {
        if (mine !== current) return;
        out = sectionFailed(title, e, shape);
      }
      if (!slot.parentNode) await sleep0(); // the view returns its slots before they are on the page
      if (mine === current && slot.parentNode) slot.replaceWith(...[].concat(out).filter(Boolean));
    } finally {
      if (--view.n === 0 && view.idle) view.idle(); // every section of this view has arrived or been dropped
    }
  })();
  return slot;
}

function sectionFailed(title, e, shape) {
  const why = (e && e.message) || 'unknown error';
  if (shape === 'tile') return h('div', { class: 'tile bad', title: why }, h('div', { class: 'n' }, '–'), h('div', { class: 'l' }, title + ' · could not read'));
  return h('section', { class: 'card' }, h('h2', null, title), h('div', { class: 'note bad' }, 'Could not read this: ' + why + ' ', button('Try again', () => route(true))));
}

// A row of choices: the one picked is pressed. pick(value) is called on a click.
function chips(label, options, current, pick) {
  return h('div', { class: 'chips', role: 'group', 'aria-label': label },
    h('span', { class: 'hint' }, label),
    options.map(([v, l]) => h('button', { type: 'button', class: 'chip' + (v === current ? ' on' : ''), 'aria-pressed': String(v === current), on: { click: () => pick(v) } }, l)));
}

// The words you searched for, marked inside a piece of text. Built from text
// nodes and <mark> elements: what a chat says is never taken for markup.
function highlight(text, query) {
  const words = [...new Set(String(query || '').split(/\s+/).filter(Boolean))].sort((a, b) => b.length - a.length);
  if (!words.length) return String(text);
  const re = new RegExp('(' + words.map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|') + ')', 'gi');
  return String(text).split(re).map((part, i) => (i % 2 ? h('mark', null, part) : part));
}

const countsText = (c) => Object.entries(c || {}).map(([k, v]) => v + ' ' + k).join(', ');

function overview() {
  // One call each; the sections that need the same call share it.
  const digest = api('digest'), daily = api('daily'), schema = api('schema'), reqs = api('requests'), unread = api('unread'), today = api('today');
  const rows = (s, suffix) => ((s || []).find((t) => t.name.endsWith('.' + suffix)) || {}).rows;
  const T = (title, call, build) => later(call, build, title, 'tile');
  const state = later(today, (t) => h('div', { class: 'todayhead' }, h('div', { class: 'big' },
    t.need ? h('a', { href: '#/today' }, t.need + (t.need === 1 ? ' chat needs' : ' chats need') + ' you') : 'Nothing needed you in this copy')), 'What needs you');
  const tiles = h('div', { class: 'tiles' },
    T('waiting for you', digest, (d) => tile('waiting for you', num(d.waiting), d.waiting_over_2_days ? d.waiting_over_2_days + ' over 2 days' : '', '#/waiting', d.waiting_over_2_days > 0)),
    T('not answering you', digest, (d) => tile('not answering you', num(d.not_answering), '', '#/waiting')),
    T('unread chats', unread, (u) => tile('unread chats', u.length >= 50 ? '50+' : num(u.length), '', '#/waiting')),
    T('join requests', reqs, (q) => tile('join requests', num(q.total), '', '#/requests', q.total > 0)),
    T('drafts to open', digest, (d) => tile('drafts to open', num(d.drafts_to_open), d.drafts_opened_not_seen_sent ? d.drafts_opened_not_seen_sent + ' opened' : '', '#/drafts')),
    T('open promises', digest, (d) => tile('open promises', num(d.open_promises), '', '#/promises')));
  return [state, tiles,
    later(daily, (d) => card('Messages per day', 'last 30 days, group events and calls left out', chart(d.days || [])), 'Messages per day', 'tall'),
    later(schema, (s) => h('p', { class: 'hint totals' }, num(rows(s, 'ZWAMESSAGE')) + ' messages in ' + num(rows(s, 'ZWACHATSESSION')) + ' chats on this Mac.'), 'Totals'),
    h('div', { class: 'grid' },
      later(digest, (d) => card('Waiting the longest', 'people who wrote last',
        table([['Who'], ['Why'], ['Waiting', 'num']], (d.longest_waiting || []).map((a) => ({ cells: [named(a.name, a.kind), (a.why || []).join(', '), daysSince(a.days)] })), 0, 'Nobody is waiting.')), 'Waiting the longest'),
      later(reqs, (rq) => card('People waiting to be let in', rq.total ? rq.total + ' in all' : '',
        table([['Who'], ['Group'], ['State'], ['Waiting', 'num']], (rq.requests || []).slice(0, 6).map((r) => ({ cells: [r.name || r.phone || r.jid, r.group, tag(r.state, r.state), daysSince(r.days_waiting)] })), 0, 'Nobody is waiting to be let in.')), 'People waiting to be let in'),
      later(digest, (d) => card('Outreach', 'one row per round',
        table([['Round'], ['People', 'num'], ['To open', 'num'], ['Opened', 'num'], ['Sent', 'num'], ['Answered', 'num'], ['No answer 3d', 'num']],
          (d.campaigns || []).map((c) => ({ cells: [c.name, num(c.people), num(c.to_open), num(c.opened), num(c.sent), num(c.answered), num(c.no_answer_3d)] })), 0, 'No outreach rounds.')), 'Outreach'),
      later(digest, (d) => card('Snoozes ending soon', '', table([['Who'], ['Back at']], (d.snoozes_ending || []).map((s) => ({ cells: [s.name, stamp(s.at)] })), 0, 'No snoozes ending soon.')), 'Snoozes ending soon'))];
}

function waiting() {
  const go = (c) => () => openThread(c.jid);
  return [
    later(api('inbox'), (inbox) => card('Waiting for your reply', 'conversations where the next move is yours; click one to read it',
      table([['Who'], ['Why'], ['Their last message'], ['Ago', 'num'], ['Draft']], (inbox || []).map((a) => ({
        click: go(a.chat),
        cells: [named(a.chat.name || a.chat.jid, a.chat.kind), (a.why || []).map((w) => tag(w)), clip(said(a.last_message), 110), when(a.last_message.time),
          a.draft ? draftTag(a.draft) : ''],
      })), LIST_START, 'Nobody is waiting for your reply.')), 'Waiting for your reply'),
    later(api('followup'), (follow) => card('You wrote last', 'no answer yet',
      table([['Who'], ['Your last message'], ['Ago', 'num']], (follow || []).map((w) => ({ click: go(w.chat), cells: [w.chat.name || w.chat.jid, clip(said(w.last_message), 110), when(w.last_message.time)] })), LIST_START, 'Everyone you wrote to has answered.')), 'You wrote last'),
    later(api('unread'), (unread) => card('Unread', 'unread or marked unread',
      table([['Chat'], ['Unread', 'num'], ['Preview'], ['Ago', 'num']], (unread || []).map((c) => ({ click: go(c), cells: [named(c.name || c.jid, c.kind), c.unread < 0 ? 'marked' : num(c.unread), clip(c.last_text, 90), when(c.last_message)] })), LIST_START, 'Nothing unread.')), 'Unread')];
}

function requests() {
  // The drafts only add each person's draft to the table: the table reads without them.
  const drafts = api('drafts').then((v) => ({ v }), (e) => ({ e }));
  return [h('details', { class: 'howto' }, h('summary', null, 'How to let someone in'),
      h('p', null, 'To let someone in: open the group in WhatsApp, Group info, Pending requests. wa never lets anyone in or turns anyone down. ' +
        'Someone you turned down stays listed until the window ends; hide them with Done (Undo brings them back).')),
    later(Promise.all([api('requests'), drafts]), ([r, dr]) => {
      const byID = new Map((dr.v || []).map((d) => [d.id, d]));
      const groups = new Map();
      for (const q of r.requests || []) {
        const g = q.group || 'a group';
        if (!groups.has(g)) groups.set(g, []);
        groups.get(g).push(q);
      }
      const rows = [];
      const again = (r.requests || []).some((q) => q.asked > 1); // the column only when someone asked twice
      for (const [g, qs] of groups) {
        rows.push({ header: [g, h('span', { class: 'hint' }, ' · ' + qs.length + (qs.length === 1 ? ' person' : ' people'))] });
        for (const q of qs) {
          // A draft of the person's own, if one still waits: its text is the link's text.
          const d = q.draft ? byID.get(q.draft) : null;
          rows.push({
            cells: [h('span', { class: 'who' }, q.name || q.phone || q.jid), tag(q.state, q.state), daysSince(q.days_waiting), ...(again ? [q.asked > 1 ? q.asked + '×' : ''] : []),
              q.they_wrote ? when(q.they_wrote) : '', h('div', null, (q.links || []).map((l, i) => h('div', null, h('div', { class: 'clip' }, l), linkTag((q.link_kinds || [])[i])))),
              h('div', null, d ? draftView(d, d.phone, d.group, 140) : chatLink(q.phone), chatActs(q.jid))],
          });
        }
      }
      const counts = countsText(r.counts);
      return [dr.e ? h('div', { class: 'note bad' }, 'The drafts could not be read: ' + dr.e.message) : null,
        card('Waiting to be let in', r.total + (r.since ? ' since ' + shortDay(r.since) : '') + (counts ? ' · ' + counts : '') + (r.hidden ? ' · ' + r.hidden + ' marked done' : ''),
          table([['Who'], ['State'], ['Waiting', 'num'], ...(again ? [['Asked', 'num']] : []), ['They wrote'], ['Links they sent'], ['']], rows, 0, 'Nobody is waiting to be let in.'))];
    }, 'Waiting to be let in')];
}

// A draft with a number to link to (a group never has one that counts).
function linkable(draft) {
  const phone = draft.phone;
  return !draft.group && !!waUrl(phone, draft);
}

function drafts() {
  return [
    later(api('drafts'), (ds) => {
      const all = ds || [];
      const camps = [...new Set(all.map((d) => d.campaign).filter(Boolean))];
      const st = { camp: '' };
      const body = h('div', null);
      function draw() {
        const list = st.camp ? all.filter((d) => d.campaign === st.camp) : all;
        const toOpen = list.filter((d) => d.status === 'draft');
        const next = toOpen.find(linkable);
        const phone = next && next.phone, draft = next;
        const nextUrl = next ? waUrl(phone, draft) : null;
        const done = list.length - toOpen.length;
        body.replaceChildren(
          camps.length > 1 ? chips('Round', [['', 'All']].concat(camps.map((c) => [c, c])), st.camp, (v) => { st.camp = v; draw(); }) : null,
          !list.length ? null : h('div', { class: 'progress' },
            h('progress', { value: String(done), max: String(Math.max(list.length, 1)), 'aria-label': 'drafts opened' }),
            h('span', null, done + ' of ' + list.length + ' opened' + (toOpen.length ? ' · ' + toOpen.length + ' to open' : '')),
            nextUrl ? button('Open next draft', () => openDraft(nextUrl, draft).then(() => route(true)), 'primary') : null,
            !nextUrl && toOpen.length ? h('span', { class: 'hint' }, 'The next one has no number to link: open it from its row.') : null),
          table([['#'], ['To'], ...(camps.length ? [['Round']] : []), ['Draft'], ['Made', 'num']],
            list.map((d) => ({ cells: ['#' + d.id, [d.chat || d.chat_jid, d.status === 'draft' ? null : [' ', tag(d.status, d.status === 'sent' || d.status === 'replied' ? 'ok' : '')]],
              ...(camps.length ? [d.campaign || ''] : []), draftView(d, d.phone, d.group, 140), when(d.created)] })), LIST_START, 'No drafts waiting.'));
      }
      draw();
      return card('Drafts', 'not sent yet; Open in WhatsApp types one into its chat and you press Send', body);
    }, 'Drafts'),
    later(api('campaigns'), (camps) => card('Outreach rounds', '',
      table([['Round'], ['People', 'num'], ['To open', 'num'], ['Opened', 'num'], ['Sent', 'num'], ['Other words', 'num'], ['Answered', 'num'], ['No answer 3d', 'num'], ['Started', 'num']],
        (camps || []).map((c) => ({ cells: [c.name, num(c.people), num(c.to_open), num(c.opened), num(c.sent), num(c.other_words), num(c.answered), num(c.no_answer_3d), when(c.created)] })), 0, 'No outreach rounds.')), 'Outreach rounds')];
}

function threadView(t) {
  const box = h('div', { class: 'thread' });
  let day = '';
  for (const m of t.messages || []) {
    if (m.time && dayKey(m.time) !== day) { day = dayKey(m.time); box.append(h('div', { class: 'day' }, dayName(m.time))); }
    box.append(h('div', { class: 'msg' + (m.from_me ? ' me' : '') },
      !m.from_me && t.chat.kind === 'group' ? h('span', { class: 'who' }, m.sender) : null,
      m.quote ? h('div', { class: 'quote' }, (m.quote.sender || '') + ': ' + clip(said(m.quote), 120)) : null,
      said(m), h('span', { class: 'who', title: stamp(m.time) }, clock(m.time))));
  }
  setTimeout(() => { box.scrollTop = box.scrollHeight; }, 0);
  return box;
}

function chats(jid) {
  const st = { kind: '', sort: 'last', limit: 100, rows: [] };
  const query = h('input', { type: 'search', placeholder: 'name or number', 'aria-label': 'name or number' });
  const sort = h('select', { 'aria-label': 'sort the chats' }, [['last', 'Newest first'], ['messages', 'Most messages'], ['name', 'Name']].map(([v, l]) => h('option', { value: v }, l)));
  const filters = h('div', null);
  const list = h('div', null, empty('Reading…'));
  const pane = h('div', null, jid ? null : card('Chat', '', empty('Pick a chat to read its last messages.')));
  const key = { last: (a, b) => new Date(b.last_message) - new Date(a.last_message), messages: (a, b) => b.messages - a.messages, name: (a, b) => String(a.name || a.jid).localeCompare(String(b.name || b.jid)) };
  function drawList() {
    const rows = [...st.rows].sort(key[sort.value]);
    const more = st.rows.length >= st.limit && st.limit < 200 ? button('Show more', () => { st.limit = 200; fill(); })
      : st.rows.length >= 200 ? h('div', { class: 'hint' }, 'The newest 200 are shown: search by name to find others.') : null;
    list.replaceChildren(table([['Chat'], ['Messages', 'num'], ['Last', 'num']],
      rows.map((c) => ({ click: () => openThread(c.jid), sel: c.jid === jid, cells: [named(c.name || c.jid, c.kind), num(c.messages), when(c.last_message)] })), 0, 'No chat matches.'), more);
  }
  function drawFilters() {
    filters.replaceChildren(chips('Kind', [['', 'All'], ['person', 'People'], ['group', 'Groups'], ['channel', 'Channels'], ['broadcast', 'Broadcasts']], st.kind, (v) => { st.kind = v; drawFilters(); fill(); }));
  }
  async function fill() {
    const p = { limit: String(st.limit) };
    if (st.kind) p.kind = st.kind;
    if (query.value.trim()) p.query = query.value.trim();
    try {
      st.rows = (await api('chats', p)) || [];
      drawList();
    } catch (e) { list.replaceChildren(h('div', { class: 'note bad' }, 'Could not load: ' + e.message)); }
  }
  sort.addEventListener('change', drawList);
  query.addEventListener('keydown', (e) => { if (e.key === 'Enter') fill(); });
  if (jid) {
    const back = () => h('a', { class: 'btn quiet back', href: '#/chats' }, '← All chats');
    pane.replaceChildren(card('Chat', '', h('div', { class: 'hint' }, 'Reading…')));
    api('thread', { chat: jid, limit: '80' }).then(
      (t) => pane.replaceChildren(back(), card(t.chat.name || t.chat.jid, t.chat.kind + ' · last ' + (t.messages || []).length + ' messages · plain text, written by others', threadView(t))),
      (e) => pane.replaceChildren(back(), h('div', { class: 'note bad' }, 'Could not read the chat: ' + e.message)));
  }
  drawFilters();
  fill();
  // On a narrow screen an open chat is the whole page, with a way back to the list.
  return [h('div', { class: 'picker' + (jid ? ' open' : '') }, h('div', { class: 'bar' }, query, h('button', { on: { click: fill } }, 'Find'), sort), filters),
    h('div', { class: 'split' + (jid ? ' open' : '') }, card('Chats', 'click one to read it', list), pane)];
}

function copyButton(label, text) {
  const b = h('button', { type: 'button', class: 'quiet' }, label);
  b.addEventListener('click', async () => {
    try { await navigator.clipboard.writeText(text); b.textContent = 'Copied'; } catch (e) { b.textContent = 'Copy failed'; }
    setTimeout(() => { b.textContent = label; }, 1500);
  });
  return b;
}
const button = (label, fn, cls) => h('button', cls ? { type: 'button', class: cls, on: { click: fn } } : { type: 'button', on: { click: fn } }, label);

// What the last action said, and Undo for a done mark. Errors are the command's own words.
let flashTimer = null;
function flash(kind, text, undoChat) {
  const box = document.getElementById('flash');
  clearTimeout(flashTimer);
  if (!kind) { box.hidden = true; box.replaceChildren(); return; }
  box.className = 'flash ' + kind;
  box.replaceChildren(h('div', null, h('span', null, text),
    undoChat ? button('Undo', () => change('done', { chat: undoChat, undo: true })) : null,
    button('Dismiss', () => flash(null))));
  box.hidden = false;
  // A failure stays until you dismiss it; an ok notice goes, later when it carries Undo.
  if (kind === 'ok') flashTimer = setTimeout(() => flash(null), undoChat ? 12000 : 6000);
}

// The tool arguments ask for JSON, and accepting a suggestion answers with it: say what
// happened in words. Anything else is the command's own plain text.
function outcome(out) {
  try {
    const o = JSON.parse(out);
    if (o && o.suggestion && o.draft) return 'Suggestion #' + o.suggestion.id + ' is now draft #' + o.draft.id + ': it waits for you to open it.';
  } catch (e) { /* plain text */ }
  return out;
}

// change runs one action, then reads the page again, so that what you see is what the
// state file says. One at a time; the Today tab keeps the row you were on.
let busy = false, keepSel = null, todaySel = null;
async function change(name, body, undoChat) {
  if (busy) return;
  busy = true;
  keepSel = todaySel ? todaySel() : null;
  try {
    const out = await act(name, body);
    await route(true);
    flash('ok', outcome(out) || 'Done.', undoChat);
  } catch (e) {
    keepSel = null;
    flash('bad', e.message);
  } finally { busy = false; }
}

// Done, Snooze 1/3/7 days: for a chat, by its JID. Undo is in the notice after Done.
function chatActs(jid) {
  const items = h('span', { class: 'menu-items', hidden: 'hidden' }, [['1d', '1 day'], ['3d', '3 days'], ['7d', '7 days']].map(([v, l]) =>
    button(l, () => change('done', { chat: jid, snooze: v }, jid))));
  const toggle = button('Snooze ▾', () => {
    items.hidden = !items.hidden;
    toggle.setAttribute('aria-expanded', String(!items.hidden));
  });
  toggle.setAttribute('aria-expanded', 'false');
  return h('div', { class: 'acts' }, button('Done', () => change('done', { chat: jid }, jid)), toggle, items);
}

// "Open in WhatsApp": the click first records that the draft was opened (so that
// wa draft sync can tell sent from not sent), then lets the chat open. If the
// record fails, the error shows and nothing opens. You read the text in WhatsApp
// and press Send: nothing here does.
async function openDraft(url, draft) {
  try { await act('draft_opened', { id: draft.id }); } catch (e) { flash('bad', 'Not opened: ' + e.message); return; }
  if (demo) { flash('ok', DEMO_OPENED); return; }
  location.href = url;
}
// "Open chat", and the o key for a chat with no draft: the click first asks wa to
// count the chat (one with someone who never wrote to you counts against the pace,
// a reply does not), then lets the chat open. If wa refuses, the error shows and
// nothing opens. Nothing is typed, and you press Send in WhatsApp.
async function openChat(url, phone) {
  try { await act('chat_opened', { chat: '+' + String(phone || '').replace(/\D/g, '') }); } catch (e) { flash('bad', 'Not opened: ' + e.message); return; }
  if (demo) { flash('ok', DEMO_OPENED_CHAT); return; }
  location.href = url;
}
function draftLink(draft, phone) {
  const url = waUrl(phone, draft);
  if (!url) return null;
  const a = h('a', { class: 'btn', href: url, title: 'opens the chat in WhatsApp with this draft typed in; you read it and press Send' }, 'Open in WhatsApp');
  a.addEventListener('click', (e) => { e.preventDefault(); openDraft(url, draft); });
  return a;
}
function noLinkWhy(draft, phone, group) {
  if (privateView) return 'Hidden in the private view: switch it off to open this chat in WhatsApp.';
  if (group) return 'A group has no link of its own: open the group in WhatsApp, paste the text and press Send.';
  if (!/^\d{6,15}$/.test(String(phone || '').replace(/\D/g, ''))) return 'No number is known for this chat, so no link: open it in WhatsApp, paste the text and press Send.';
  return 'Too long for a link: copy the text, open the chat in WhatsApp, paste it and press Send.';
}
function dropButton(draft) {
  const b = button('Drop', () => {
    if (b.dataset.armed !== '1') {
      b.dataset.armed = '1'; b.textContent = 'Drop it?';
      setTimeout(() => { b.dataset.armed = ''; b.textContent = 'Drop'; }, 4000);
      return;
    }
    change('draft_drop', { id: draft.id });
  }, 'warn');
  return b;
}

// A draft: its text, Open in WhatsApp (or Copy text), Edit and Drop. The text is
// the person's own; clipAt shortens what a table row shows, not what is sent.
const TEXT_MAX = 4000;
function draftView(d, phone, group, clipAt) {
  const root = h('div', { class: 'draftview' });
  function show() {
    const link = group ? null : draftLink(d, phone); // a group has no link, whatever phone it carries
    root.replaceChildren(
      h('div', { class: 'msg me' }, clipAt ? clip(d.text, clipAt) : d.text),
      h('div', { class: 'acts' }, link, copyButton('Copy text', d.text), button('Edit', edit), dropButton(d)),
      ...(link ? [] : [h('div', { class: 'hint' }, noLinkWhy(d, phone, group))]));
  }
  function edit() {
    const ta = h('textarea', { rows: '5', maxlength: String(TEXT_MAX), 'aria-label': 'the text of draft #' + d.id });
    ta.value = d.text;
    root.replaceChildren(ta, h('div', { class: 'acts' }, button('Save', () => change('draft_edit', { id: d.id, text: ta.value })), button('Cancel', show)));
    ta.focus();
  }
  show();
  return root;
}

// A reply a Claude session suggested when you asked: shown as text, never as a link and
// never a draft until you accept it. Accept makes an ordinary draft, with its own Open link.
function suggestionBox(s) {
  return h('div', { class: 'draftbox' },
    h('div', { class: 'hint' }, 'Suggested reply #' + s.id + (s.why ? ' (' + s.why + ')' : '') + ': not a draft until you accept it'),
    h('div', { class: 'msg me' }, s.text),
    h('div', { class: 'acts' }, button('Accept as a draft', () => change('suggest_accept', { id: s.id })),
      copyButton('Copy text', s.text), button('Drop', () => change('suggest_drop', { id: s.id }), 'warn')));
}

let keyHandler = null;
function setKeys(fn) {
  if (keyHandler) document.removeEventListener('keydown', keyHandler);
  keyHandler = fn;
  if (fn) document.addEventListener('keydown', fn);
}

// Keys that work on every tab: ? lists them, / goes to search, g then a letter goes to a
// tab. They wait while you type in a field, hold a modifier, or have the list open. d and s
// (Done, Snooze 1 day) belong to Today and are in todayView.
const GO = { t: 'today', o: 'overview', w: 'waiting', r: 'requests', d: 'drafts', p: 'promises', c: 'chats', s: 'search', h: 'health' };
const KEYS = [
  [['j', 'k'], 'next and previous chat on Today'],
  [['o'], 'open the chat in WhatsApp (the draft typed in, if one waits; nothing is sent)'],
  [['d'], 'mark the chat done (Undo shows for a few seconds)'],
  [['s'], 'snooze the chat for a day'],
  [['g'], 'then t, o, w, r, d, p, c, s or h: Today, Overview, Waiting, Join requests, Drafts, Promises, Chats, Search or Health'],
  [['/'], 'search'],
  [['?'], 'this list'],
];
let goUntil = 0;
document.addEventListener('keydown', (e) => {
  if (e.metaKey || e.ctrlKey || e.altKey || e.isComposing || /^(input|textarea|select)$/i.test((e.target && e.target.tagName) || '') || (e.target && e.target.isContentEditable)) return;
  if (document.querySelector('dialog[open]')) return;
  if (Date.now() < goUntil && GO[e.key]) { e.preventDefault(); e.stopImmediatePropagation(); goUntil = 0; location.hash = '#/' + GO[e.key]; return; }
  goUntil = 0;
  if (e.key === 'g') goUntil = Date.now() + 1500;
  else if (e.key === '?') { e.preventDefault(); showKeys(); }
  else if (e.key === '/') {
    e.preventDefault();
    const box = document.querySelector('#main input[type=search]');
    if (box) box.focus(); else location.hash = '#/search';
  }
});
function showKeys() {
  let dlg = document.getElementById('keys');
  if (!dlg) {
    dlg = h('dialog', { id: 'keys', class: 'keys', 'aria-labelledby': 'keys-title' }, h('h2', { id: 'keys-title' }, 'Keys'),
      h('dl', null, KEYS.flatMap(([ks, what]) => [h('dt', null, ks.flatMap((k, i) => [i ? ' ' : null, h('kbd', null, k)])), h('dd', null, what)])),
      button('Close', () => dlg.close()));
    document.body.append(dlg);
  }
  if (typeof dlg.showModal === 'function' && !dlg.open) dlg.showModal();
}

function today() {
  return [later(api('today'), todayView, 'Queue')];
}

function todayView(t) {
  const rows = t.rows || [];
  const list = h('div', { class: 'queue' });
  const detail = h('div', null, card('Pick a chat', '', h('p', { class: 'empty keysonly' }, 'j and k move, o opens the chat in WhatsApp (with the draft typed in, if one waits; nothing is sent), d marks it done. ? lists every key.')));
  const split = h('div', { class: 'split' }, card('Queue', h('span', { class: 'keysonly' }, 'j / k to move · o to open · ? for keys'), list), detail);
  const narrow = () => window.matchMedia('(max-width: 900px)').matches;
  // A narrow screen shows the list or the chat, never one under the other.
  const back = () => {
    split.classList.remove('open');
    const row = list.querySelector('.qrow.sel');
    if (row) { row.focus({ preventScroll: true }); row.scrollIntoView({ block: 'center' }); }
  };
  const backButton = () => button('← All chats', back, 'back');
  let cur = -1, shown = 0, visible = QUEUE_START;
  const keep = keepSel;
  keepSel = null;
  todaySel = () => ({ jid: cur >= 0 ? rows[cur].jid : null, idx: cur, open: split.classList.contains('open') });
  function paint() {
    // A row is a name, one line of what they said, and one line of facts.
    const els = rows.slice(0, visible).map((r, i) => {
      // The server's reasons often say a draft waits already; say it once.
      const draftSaid = (r.why || []).some((w) => /draft #\d/.test(w));
      const facts = [...(r.why || []), r.draft && !draftSaid ? 'draft #' + r.draft.id + (r.draft.status === 'draft' ? ' waits' : ' ' + r.draft.status) : null, r.suggestion ? 'suggested reply' : null].filter(Boolean);
      return h('div', { class: 'qrow' + (i === cur ? ' sel' : ''), tabindex: '0', role: 'button', on: { click: () => show(i, true), keydown: (e) => { if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); show(i, true); } } } },
        h('div', { class: 'qtop' }, h('strong', null, r.chat || r.jid), r.group ? tag('group') : null, tag(r.kind, r.kind), h('span', { class: 'when' }, daysSince(r.days))),
        r.text ? h('div', { class: 'qtext' }, clip(r.text, 150)) : null,
        facts.length ? h('div', { class: 'qfacts' }, facts.join(' · ')) : null);
    });
    if (rows.length > visible) els.push(button('Show ' + (rows.length - visible) + ' more', () => { visible = rows.length; paint(); }, 'more'));
    list.replaceChildren(...els);
  }
  async function show(i, asked) {
    if (i < 0 || i >= rows.length) return;
    cur = i; if (i >= visible) visible = i + 1; paint();
    if (asked) { split.classList.add('open'); if (narrow()) window.scrollTo(0, 0); }
    const mine = ++shown;
    const r = rows[i];
    const plain = chatLink(r.phone, 'btn');
    // The same order on every chat: the one thing to do, then Done, Snooze, and the rest.
    const acts = h('div', { class: 'acts' },
      r.draft && waUrl(r.phone, r.draft) ? null : plain, // with a link-able draft, its own link opens the chat
      chatActs(r.jid),
      copyButton('Copy name', r.chat || r.jid),
      plain || r.draft ? null : h('span', { class: 'hint' }, privateView ? 'Hidden in the private view: switch it off to open chats in WhatsApp.' : 'A group has no link of its own: open WhatsApp and search for this name.'));
    const extra = [];
    // The draft is the person's own text; r.text, the line that asks, is not.
    if (r.draft) extra.push(h('div', { class: 'draftbox' }, h('div', { class: 'hint' }, 'Draft #' + r.draft.id + ' (' + r.draft.status + (r.draft.campaign ? ', ' + r.draft.campaign : '') + ')'),
      draftView(r.draft, r.phone, r.group, 0)));
    if (r.suggestion) extra.push(suggestionBox(r.suggestion));
    if ((r.links || []).length) extra.push(h('div', { class: 'draftbox' }, h('div', { class: 'hint' }, 'Links they sent (plain text: check them before you open one)'), (r.links || []).map((l, i) => h('div', null, h('code', null, l), ' ', linkTag((r.link_kinds || [])[i])))));
    detail.replaceChildren(backButton(), card(r.chat || r.jid, (r.why || []).join(' · '), acts, ...extra, h('div', { class: 'hint' }, 'Reading…')));
    try {
      const th = await api('thread', { chat: r.jid, limit: '30' });
      if (mine !== shown) return;
      detail.replaceChildren(backButton(), card(r.chat || r.jid, (r.why || []).join(' · '), acts, ...extra, threadView(th)));
    } catch (e) {
      if (mine === shown) detail.replaceChildren(backButton(), card(r.chat || r.jid, (r.why || []).join(' · '), acts, ...extra, h('div', { class: 'note bad' }, 'Could not read the chat: ' + e.message)));
    }
  }
  setKeys((e) => {
    if (e.metaKey || e.ctrlKey || e.altKey || /^(input|textarea|select)$/i.test((e.target && e.target.tagName) || '')) return;
    if (e.key === 'j' || e.key === 'ArrowDown') { e.preventDefault(); show(Math.min(rows.length - 1, cur + 1), true); }
    else if (e.key === 'k' || e.key === 'ArrowUp') { e.preventDefault(); show(Math.max(0, cur - 1), true); }
    else if (e.key === 'o' && cur >= 0) {
      // The same path as the button: with a draft, it records the opening first.
      const r = rows[cur];
      const withDraft = r.draft ? waUrl(r.phone, r.draft) : null;
      if (withDraft) { openDraft(withDraft, r.draft); return; }
      const chat = waUrl(r.phone, null);
      if (chat) openChat(chat, r.phone);
    }
    else if (e.key === 'd' && cur >= 0) change('done', { chat: rows[cur].jid }, rows[cur].jid);
    else if (e.key === 's' && cur >= 0) change('done', { chat: rows[cur].jid, snooze: '1d' }, rows[cur].jid);
  });
  paint();
  if (keep && rows.length) {
    let i = rows.findIndex((x) => x.jid === keep.jid);
    // The chat you had open stays open. One you just finished is gone: back to the list.
    const same = i >= 0;
    if (i < 0) i = Math.min(Math.max(keep.idx, 0), rows.length - 1);
    show(i, same && keep.open);
  } else if (rows.length && window.matchMedia('(min-width: 901px)').matches) show(0); // a wide screen opens on the top chat; a narrow one waits for a tap
  const follows = (t.counts || {}).follow || 0;
  const age = t.snapshot_age_minutes;
  const old = age == null || age > 90; // the line under the header says since when
  const headline = t.need === 0 ? (old ? 'Nothing needed you in this copy' : '✓ All caught up') : t.need + (t.need === 1 ? ' chat needs' : ' chats need') + ' you';
  const sub = [
    t.need === 0 ? (old ? 'Newer messages are not in it.' : 'Nothing needs you right now.') : 'Most pressing first: answers you waited for, ended snoozes, replies you owe, drafts, promises.',
    ...(follows ? [' ', h('a', { href: '#/waiting' }, follows + ' ha' + (follows === 1 ? 's' : 've') + ' not answered you'), '.'] : []),
    rows.length < t.total ? ' The top ' + rows.length + ' are shown.' : null];
  const top = h('div', { class: 'todayhead' }, h('div', null, h('div', { class: 'big' }, headline), h('div', { class: 'hint' }, sub)));
  return [top, rows.length ? split : null];
}

function promises() {
  return [h('details', { class: 'howto' }, h('summary', null, 'How wa finds promises'),
      h('p', null, 'Messages where you said you would do something, and you have not written in that chat since. wa finds them by phrases ("I\'ll send", "îți trimit"), so some are not promises. Click a row to read the chat.')),
    later(api('promises'), (ps) => card('Promises still open', 'the last 60 days, oldest first',
      table([['Said'], ['Chat'], ['Your message'], ['Phrase']], [...(ps || [])].sort((a, b) => new Date(a.time) - new Date(b.time)).map((q) => ({
        click: () => openThread(q.chat_jid),
        cells: [when(q.time, ' ago'), q.chat || q.chat_jid, clip(said(q), 160), q.phrase ? tag(q.phrase) : ''],
      })), LIST_START, 'No open promises.')), 'Promises still open')];
}

function health() {
  return [later(api('doctor'), (d) => {
    const order = { fail: 0, warn: 1, ok: 2 };
    const checks = [...(d.checks || [])].sort((a, b) => (order[a.status] ?? 3) - (order[b.status] ?? 3));
    const row = (c) => ({ cells: [tag(c.status, c.status), c.name, c.detail, c.hint ? h('span', { class: 'acts' }, h('code', null, c.hint), copyButton('Copy', c.hint)) : ''] });
    const head = [['Status'], ['Check'], ['What'], ['Fix']];
    const bad = checks.filter((c) => c.status !== 'ok'), fine = checks.filter((c) => c.status === 'ok');
    const c = d.counts || {}, fail = c.fail || 0, warn = c.warn || 0;
    const headline = fail ? (fail === 1 ? '1 thing needs fixing' : fail + ' things need fixing')
      : warn ? (warn === 1 ? '1 thing to look at' : warn + ' things to look at') : '✓ Everything is in order';
    return [h('div', { class: 'todayhead' },
      h('div', null, h('div', { class: 'big' }, headline),
        h('div', { class: 'hint' }, bad.length ? bad.map((x) => x.name).join(', ') + '. ' : '', 'Run ', h('code', null, 'wa doctor'), ' in a terminal for the same list.')),
      button('Re-check', () => route(true))),
      bad.length ? card('Needs a look', 'what keeps the copy fresh and your chats private', table(head, bad.map(row))) : null,
      // What is fine can wait behind one line, closed.
      fine.length ? h('details', { class: 'fine' }, h('summary', null, 'Show the ' + fine.length + (bad.length ? ' that are fine' : ' checks')), h('div', { class: 'card' }, table(head, fine.map(row)))) : null];
  }, 'Health')];
}

function search() {
  const st = { who: 'any', since: '', limit: 60, text: '', found: null };
  const input = h('input', { type: 'search', placeholder: 'words in a message, photo caption or link title', autofocus: 'autofocus', 'aria-label': 'words to search for' });
  const filters = h('div', null);
  const out = h('div', null, empty('Type something and press Enter.'));
  const day = (iso) => new Date(iso).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric' });
  function draw() {
    filters.replaceChildren(
      chips('Who wrote it', [['any', 'Anyone'], ['me', 'You'], ['them', 'Them']], st.who, (v) => { st.who = v; draw(); }),
      chips('How far back', [['', 'Any time'], ['7d', '7 days'], ['30d', '30 days'], ['90d', '90 days'], ['365d', 'A year']], st.since, (v) => { st.since = v; if (st.text) go(); else draw(); }));
    if (st.found === null) return;
    const all = st.found;
    const shown = all.filter((m) => st.who === 'any' || (st.who === 'me') === !!m.from_me);
    const rows = [];
    let last = '';
    for (const m of shown) {
      const d = day(m.time);
      if (d !== last) { rows.push({ header: d }); last = d; }
      rows.push({ click: () => openThread(m.chat_jid), cells: [clock(m.time), m.chat, m.from_me ? 'you' : m.sender, highlight(clip(said(m), 200), st.text)] });
    }
    const more = all.length >= st.limit && st.limit < 200 ? button('Show more', () => { st.limit = 200; go(); }) : null;
    out.replaceChildren(card(shown.length + (shown.length === all.length ? '' : ' of ' + all.length) + ' newest matches', all.length >= 200 ? 'the newest 200: narrow it with the filters' : '',
      table([['Time'], ['Chat'], ['From'], ['Text']], rows, 0, 'No message matches.'), more));
  }
  async function go() {
    const text = input.value.trim();
    if (!text) return;
    if (text !== st.text) st.limit = 60;
    st.text = text;
    out.replaceChildren(empty('Searching…'));
    try {
      st.found = (await api('search', st.since ? { text, limit: String(st.limit), since: st.since } : { text, limit: String(st.limit) })) || [];
      draw();
    } catch (e) { out.replaceChildren(h('div', { class: 'note bad' }, 'Search failed: ' + e.message)); }
  }
  input.addEventListener('keydown', (e) => { if (e.key === 'Enter') go(); });
  draw();
  return [h('div', { class: 'bar' }, input, h('button', { on: { click: go } }, 'Search')), filters, out];
}

// Why the last copy did not work, in plain words. The command's own words hold paths, so
// they stay in Health and in the header pill's tooltip.
function copyFailure(error) {
  if (/no ChatStorage\.sqlite/i.test(error)) return 'WhatsApp has no chat database on this Mac to copy, so nothing newer can be read.';
  if (/not permitted|permission denied/i.test(error)) return 'wa-snapshot may not read WhatsApp\'s folder: it needs Full Disk Access.';
  return 'The last copy did not work.';
}
// One sentence under the header, only while what you read is old.
function sayOld(s, late) {
  const box = document.getElementById('stale');
  if (!late) { box.hidden = true; box.replaceChildren(); return; }
  box.replaceChildren(h('strong', null, 'These are your chats as of ' + stamp(s.manifest.created_at) + '.'), ' ',
    ...(s.last_error ? [copyFailure(s.last_error.error), ' ', h('a', { href: '#/health' }, 'See Health')]
      : ['Nothing newer has been copied: run ', h('code', null, 'wa refresh'), '.']));
  box.hidden = false;
}

// The header: the Reload button is there at once; each pill appears when its own call answers.
function snap() {
  const box = document.getElementById('snap');
  const copy = h('span', { class: 'pills' }), health = h('span', { class: 'pills' });
  box.replaceChildren(copy, health,
    ...(privateView ? [] : [h('a', { class: 'btn quiet', href: '/private/on', title: 'hide every name, number and message, on the server, for showing this page to others' }, 'Hide names')]),
    h('button', { title: 'read everything again', on: { click: () => route() } }, 'Reload'));
  api('status').then((s) => {
    const kids = [];
    let old = false;
    if (!s.manifest) kids.push(h('span', { class: 'pill bad' }, 'no snapshot yet: run wa refresh'));
    else {
      const sched = Number(s.schedule_minutes) || 0;
      const lateMs = (sched ? Math.max(90, 3 * sched) : 12 * 60) * 60e3;
      const late = (Date.now() - new Date(s.manifest.created_at).getTime()) > lateMs;
      old = late;
      kids.push(h('span', { class: 'pill' + (late ? ' warn' : ''), title: sched ? 'a snapshot every ' + sched + ' minutes' : 'a snapshot only when you run wa refresh' },
        'copy ' + copyAge(s.manifest.created_at) + (sched ? '' : ' · not scheduled')));
      // What this page shows is of the copy it read last; a newer one is a click away.
      if (seenCopy === null) seenCopy = s.manifest.created_at;
      else if (s.manifest.created_at !== seenCopy) kids.push(h('button', { class: 'pill warn', title: 'a newer copy of your chats has been taken since this page read them', on: { click: () => route() } }, 'a newer copy is ready · Reload'));
    }
    // While the copy is old the line under the header says why: no second pill for it.
    if (s.last_error && !old) kids.push(h('span', { class: 'pill bad', title: s.last_error.error }, 'last snapshot failed ' + (ago(s.last_error.at) === 'now' ? 'just now' : ago(s.last_error.at) + ' ago')));
    copy.replaceChildren(...kids);
    sayOld(s, old);
  }, (e) => copy.replaceChildren(h('span', { class: 'pill bad' }, e.message)));
  api('doctor').then((d) => {
    const fail = (d.counts || {}).fail || 0, warn = (d.counts || {}).warn || 0;
    if (fail) health.replaceChildren(h('a', { class: 'pill bad', href: '#/health' }, fail + (fail === 1 ? ' problem' : ' problems')));
    else if (warn) health.replaceChildren(h('a', { class: 'pill warn', href: '#/health' }, warn + (warn === 1 ? ' warning' : ' warnings')));
    else health.replaceChildren();
  }, () => { /* the pill is a hint: the Health tab says what failed */ });
}

// Once a minute, while this tab is the one you are looking at: the header and the
// three counts are read again, so a newer copy and a new request show by themselves.
// The page itself is not redrawn: that is Reload's job.
let seenCopy = null, pollAt = 0;
function poll() {
  if (document.hidden) return;
  pollAt = Date.now();
  snap();
  refreshBadges();
}
document.addEventListener('visibilitychange', () => { if (!document.hidden && Date.now() - pollAt > 60e3) poll(); });
setInterval(poll, 60e3);

let current = 0;
// The sections the view being drawn is still waiting for, and what to do when it has none.
let viewCtx = { n: 0, idle: null };
async function route(keepFlash) {
  const mine = ++current;
  // After an action the old screen stays (dimmed) until the new one is complete; a
  // move to another tab starts from a clean page.
  const quiet = keepFlash === true;
  if (!quiet) { flash(null); keepSel = null; }
  seenCopy = null; // this read is of the newest copy
  const m = (location.hash || '#/').match(/^#\/([a-z]*)\/?(.*)$/) || [];
  const name = m[1] || 'today', rest = m[2] ? decodeURIComponent(m[2]) : '';
  navName = name;
  renderNav();
  const views = { today, overview, waiting, requests, drafts, promises, chats: () => chats(rest), search, health };
  setKeys(null);
  todaySel = null;
  const main = document.getElementById('main');
  const view = viewCtx = { n: 0, idle: null };
  if (quiet) main.classList.add('refreshing');
  else { main.classList.remove('refreshing'); main.replaceChildren(empty('Loading…')); }
  snap();
  try {
    const kids = (await (views[name] || today)()).filter(Boolean);
    if (mine !== current) return;
    if (!quiet) { main.replaceChildren(...kids); setTimeout(refreshBadges, 0); return; }
    // Built off the page: it goes in when every section has arrived, or after 8 s.
    const box = document.createDocumentFragment();
    box.append(...kids);
    let done = false;
    const swap = () => {
      if (done || mine !== current) return;
      done = true;
      const y = window.scrollY;
      const hadFocus = main.contains(document.activeElement) && document.activeElement !== main;
      main.classList.remove('refreshing');
      main.replaceChildren(box);
      window.scrollTo(0, y);
      if (hadFocus) (main.querySelector('.qrow.sel') || main).focus({ preventScroll: true }); // the element you were on is gone: the row you were on, or the page
      refreshBadges();
    };
    if (view.n === 0) swap(); else { view.idle = swap; setTimeout(swap, 8000); }
  } catch (e) {
    if (mine === current) { main.classList.remove('refreshing'); main.replaceChildren(h('div', { class: 'note bad' }, 'Could not load this page: ' + e.message)); }
  }
}
window.addEventListener('hashchange', () => route());
// A first stop for the keyboard: past the header to the page. (Made here, not in
// the HTML: an in-page #main address would be taken for a tab by the router.)
document.body.prepend(h('a', { class: 'skip', href: '#/', on: { click: (e) => { e.preventDefault(); document.getElementById('main').focus(); } } }, 'Skip to the page'));
if (demo) {
  document.body.prepend(h('div', { class: 'demo-banner', role: 'note' }, h('strong', null, 'DEMO'),
    ' invented people, numbers and chats. Nothing here is real, and nothing is sent.'));
}
if (privateView) {
  document.body.prepend(h('div', { class: 'private-banner', role: 'note' }, h('strong', null, 'PRIVATE VIEW'),
    ' names, numbers and messages are hidden before they reach this page; counts, dates and kinds are real. Read-only. ',
    privateForced ? null : h('a', { href: '/private/off' }, 'Show names')));
}
renderPrefs();
route();
