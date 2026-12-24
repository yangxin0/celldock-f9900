'use strict'
const $ = (id) => document.getElementById(id)
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c])
const icon = (d, s = 36) => `<svg class="ic" aria-hidden="true" width="${s}" height="${s}" viewBox="0 0 24 24"><path d="${d}"/></svg>`
const PLUS = 'M12 5v14M5 12h14', MINUS = 'M5 12h14', BACK = 'M15 5l-7 7 7 7', NEXT = 'M9 5l7 7-7 7', UP = 'M12 19V5M6 11l6-6 6 6'
const TALK = 'M20 11.5a7.5 7.5 0 0 1-11 6.6L4 20l1.9-4.5A7.5 7.5 0 1 1 20 11.5z', PLAY = 'M8 5l11 7-11 7z', PAUSE = 'M9 5v14M15 5v14'

let S = null // what the phone last said
let route = '', thread = null, record = null, query = '', back = []
const audio = new Audio()
audio.preload = 'auto'

// Words

const pad = (n) => String(n).padStart(2, '0')
const clock = (t) => `${pad(t.getHours())}:${pad(t.getMinutes())}`
const span = (s) => `${Math.floor(s / 60)}:${pad(Math.floor(s % 60))}`
const day = (t) => new Date(t.getFullYear(), t.getMonth(), t.getDate())
function when(iso, long) {
  const t = new Date(iso), days = Math.round((day(new Date()) - day(t)) / 864e5)
  if (days === 0) return long ? 'Today ' + clock(t) : clock(t)
  const d = days < 7 ? t.toLocaleDateString('en', { weekday: 'short' }) : t.toLocaleDateString('en', { day: 'numeric', month: 'short' })
  return long ? `${d} ${clock(t)}` : d
}
const phoneNumber = (n) => {
  const m = /^(\+?86)?(1\d{2})(\d{4})(\d{4})$/.exec(n || '')
  return m ? `${m[2]} ${m[3]} ${m[4]}` : n || 'No number'
}
const title = (v) => v.name || phoneNumber(v.number)
const letter = (v) => esc([...title(v).replace(/^\+/, '')][0] || '?')
const av = (v) => `<span class="av" aria-hidden="true">${letter(v)}</span>`
const bytes = (n) => n < 1e9 ? `${Math.round(n / 1e6)} MB` : `${(n / 1e9).toFixed(1)} GB`
const minutes = (s) => s < 60 ? `${s} second${s === 1 ? '' : 's'}` : `${Math.round(s / 60)} minute${Math.round(s / 60) === 1 ? '' : 's'}`

// Asking the phone

async function api(path, body) {
  const r = await fetch('api/' + path, body === undefined ? {} : { method: 'POST', body: JSON.stringify(body) })
  const v = await r.json().catch(() => ({ error: 'The app didn’t answer' }))
  if (!r.ok) throw new Error(v.error)
  return v
}
let toastTimer
function say(text) {
  $('toast').textContent = text
  $('toast').hidden = false
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => { $('toast').hidden = true }, 6000)
}
const run = (path, body) => api(path, body).then(() => true, (e) => { say(e.message); return false })

// The screens are drawn 720 wide. The phone's display scale and text size
// change how many units the window has, so the page is resized to fill it.

function fit() {
  const z = innerWidth / 720
  if (!z) return // no size until the window is first shown
  $('app').style.zoom = z
  $('app').style.height = innerHeight / z + 'px'
}
window.addEventListener('resize', fit)
fit()
// Two fingers would only zoom the page out of shape.
for (const kind of ['touchstart', 'touchmove']) {
  document.addEventListener(kind, (e) => { if (e.touches.length > 1) e.preventDefault() }, { passive: false })
}

// Drawing: a region is drawn again only when it differs, and what was
// selected in it stays so.

const drawn = {}
function put(id, html) {
  if (drawn[id] === html) return
  drawn[id] = html
  const el = $(id), at = document.activeElement, held = el.contains(at) ? at.dataset.k : null
  el.innerHTML = html
  if (held) el.querySelector(`[data-k="${CSS.escape(held)}"]`)?.focus({ preventScroll: true })
}

const fb = (k, label, d, go) => `<a class="fb" data-k="${k}" href="#${go}" aria-label="${esc(label)}">${icon(d)}</a>`
const backTo = (go) => fb('back', 'Back', BACK, go)
const GAP = '<span class="gap"></span>'
function tabs(on, right = '') {
  const unread = S.threads.reduce((n, t) => n + t.unread, 0), fresh = S.calls.filter((c) => !c.seen).length
  const tab = (k, label, n) => `<a href="#${k}" data-k="${k}"${k === on ? ' class="on" aria-current="page"' : ''}>${label}${n && k !== on ? `<span class="badge" aria-label="${n} new">${n > 99 ? '99+' : n}</span>` : ''}</a>`
  return `<nav class="pill tabs" aria-label="Sections">${tab('messages', 'Messages', unread)}${tab('calls', 'Calls', fresh)}${tab('cellular', 'Cellular', 0)}</nav><span class="right"><span class="now">${clock(new Date())}</span>${right}</span>`
}
const row = (k, go, v, line, right, mark = '') => `<a class="row" data-k="${esc(k)}" href="#${esc(go)}">${av(v)}<span class="two"><span class="ln"><span class="nm">${esc(title(v))}</span><span class="tm">${right}</span></span><span class="ln"><span class="pv">${line}</span>${mark}</span></span></a>`
const toggle = (k, label, on) => `<button class="tog" data-k="${k}" data-do="${k}" role="switch" aria-checked="${on}" aria-label="${label}"><i></i></button>`

const screens = {
  messages() {
    put('bar', tabs('messages', fb('new', 'New message', PLUS, 'find')))
    put('view', S.threads.length ? `<div class="list">${S.threads.map((t) => row(t.key, 't/' + encodeURIComponent(t.key), t,
      (t.state === 'failed' ? '<span class="bad">Not sent: </span>' : '') + esc(t.last), when(t.at), t.unread ? `<span class="badge" aria-label="${t.unread} unread">${t.unread}</span>` : '')).join('')}</div>`
      : '<p class="empty">No messages yet. Type a number to write one.</p>')
    put('dock', '')
  },
  find() {
    if (!$('q')) put('bar', backTo('messages') + '<input class="pill" id="q" data-k="q" type="text" autocomplete="off" aria-label="Name or number" placeholder="Name or number">')
    if (document.activeElement !== $('q') && !$('view').contains(document.activeElement)) { $('q').value = query; $('q').focus() }
    const q = query.trim().toLowerCase(), digits = q.replace(/[^0-9+]/g, ''), isNumber = /^[0-9+*# -]+$/.test(q)
    const people = new Map()
    for (const v of [...S.threads, ...S.calls]) if (v.number && !people.has(v.key)) people.set(v.key, v)
    for (const [key, name] of Object.entries(S.names)) if (!people.has(key)) people.set(key, { key, number: key, name })
    const found = [...people.values()].filter((v) => title(v).toLowerCase().includes(q) || (digits && v.number.includes(digits)))
    const rows = found.map((v) => row(v.key, 't/' + encodeURIComponent(v.key), v, v.name ? esc(phoneNumber(v.number)) : 'Write a message', ''))
    if (isNumber && digits.length > 2 && !people.has(digits)) rows.push(row('new', 't/' + encodeURIComponent(digits), { number: digits }, 'Text this number', ''))
    put('view', rows.length ? `<div class="list">${rows.join('')}</div>` : `<p class="empty">${q ? 'No one by that name. ' : ''}Type a number to text someone new.</p>`)
    put('dock', '')
  },
  thread() {
    const key = route.slice(2), t = S.threads.find((t) => t.key === key) || { key, number: key, name: S.names[key] || '' }
    put('bar', `${backTo('messages')}<button class="pill" data-k="name" data-do="name" aria-label="${esc(title(t))}, change the name">${av(t)}<span class="t">${esc(title(t))}</span></button>${GAP}`)
    if (!thread || thread.key !== key) { put('view', ''); return }
    let last = 0
    const lines = thread.list.map((m) => {
      const at = new Date(m.at), mark = at - last > 36e5 ? `<p class="mk">${when(m.at, true)}</p>` : ''
      last = at
      if (!m.mine) return `${mark}<p class="b them">${esc(m.body)}</p>`
      if (m.state === 'sending') return `${mark}<div class="out"><p class="b you going">${esc(m.body)}</p><span class="mk">Sending…</span></div>`
      if (m.state === 'failed') return `${mark}<div class="out"><p class="b you">${esc(m.body)}</p><span class="why">${esc(m.why)}</span><span class="ways"><button class="way pri" data-k="again${m.id}" data-do="retry" data-id="${m.id}">Try again</button><button class="way" data-k="edit${m.id}" data-do="edit" data-id="${m.id}">Edit</button><button class="way" data-k="rm${m.id}" data-do="remove" data-id="${m.id}">Remove</button></span></div>`
      return `${mark}<p class="b you">${esc(m.body)}</p>`
    })
    const v = $('view'), end = v.scrollHeight - v.scrollTop - v.clientHeight < 60 || thread.fresh
    put('view', `<div class="msgs">${lines.join('')}</div>`)
    if (end) v.scrollTop = v.scrollHeight
    thread.fresh = false
    if (!$('msg')) {
      put('dock', `<form class="float write" id="write"><input id="msg" data-k="msg" type="text" autocomplete="off" aria-label="Message" placeholder="Message ${esc(title(t))}"><button class="go" data-k="send" aria-label="Send">${icon(UP, 34)}</button></form>`)
      $('msg').focus()
    }
  },
  calls() {
    put('bar', tabs('calls'))
    const s = S.settings, line = !s.gpt ? 'Off. Calls only ring.' : S.why_not ? `<span class="warn">Can’t yet: ${esc(S.why_not)}</span>` : `After ${s.ring_seconds} seconds of ringing`
    const how = (c) => ({ missed: 'Missed', declined: c.incoming ? 'You declined' : 'No answer', you: `You talked for ${minutes(c.seconds)}`, gpt: 'GPT: ' + esc(c.title || 'answered'), 'gpt+you': 'GPT, then you: ' + esc(c.title || 'talked') })[c.how] || ''
    put('view', `<section class="card"><div class="sr"><a href="#gpt" data-k="gpt" aria-label="GPT answers calls, settings"><span class="two"><span class="nm">GPT answers calls</span><span class="pv">${line}</span></span>${icon(NEXT, 32)}</a>${toggle('answering', 'GPT answers calls', s.gpt)}</div></section><div class="list">${S.calls.map((c) =>
      row(c.id, /gpt/.test(c.how) ? 'c/' + c.id : 't/' + encodeURIComponent(c.key), c, how(c), when(c.at), c.seen ? '' : '<span class="dot" role="img" aria-label="New"></span>')).join('')}</div>${S.calls.length ? '' : '<p class="empty">No calls yet.</p>'}`)
    put('dock', '')
  },
  record() {
    const c = record
    if (!c || c.id !== route.slice(2)) { put('bar', backTo('calls')); put('view', ''); put('dock', ''); return }
    put('bar', `${backTo('calls')}<h1 class="pill">${av(c)}<span class="t">${esc(title(c))}</span></h1>${c.number ? fb('text', 'Message ' + title(c), TALK, 't/' + encodeURIComponent(c.key)) : GAP}`)
    const at = audio.currentTime, listening = c.recording && (at > 0 || !audio.paused), turns = c.turns || []
    let took = !c.took_over
    const said = turns.map((t, i) => {
      const cur = listening && at >= t.at && (i === turns.length - 1 || at < turns[i + 1].at)
      const mark = !took && t.at >= c.took_over ? `<p class="mk">You took over at ${span(c.took_over)}</p>` : ''
      took = took || !!mark
      return `${mark}<button class="b ${t.who}${cur ? ' cur' : ''}" data-k="turn${i}" data-do="from" data-at="${t.at}" aria-label="${{ gpt: 'GPT', them: 'Caller', you: 'You', after: 'Caller or you' }[t.who]}: ${esc(t.text)}. Play from here">${esc(t.text)}</button>`
    })
    const sum = c.title ? `<section class="sum"><h2>${esc(c.title)}</h2><p>${esc(c.summary)}</p></section>` : ''
    put('view', `<div class="msgs" style="justify-content:flex-start"><p class="mk">${when(c.at, true)}, ${minutes(c.seconds)}</p>${sum}${said.join('') || '<p class="mk">Nothing was said.</p>'}${took ? '' : `<p class="mk">You took over at ${span(c.took_over)}</p>`}<button class="delb" data-k="delete" data-do="delete">Delete call</button></div>`)
    if (!c.recording) { put('dock', ''); return }
    if (!$('seek')) put('dock', `<section class="float player" aria-label="Recording"><button class="playb" id="play" data-k="play" data-do="play"></button><input class="seek" id="seek" data-k="seek" type="range" min="0" step="0.1" value="0" aria-label="Position in the recording"><span class="clock" id="clock"></span></section>`)
    const all = isFinite(audio.duration) ? audio.duration : c.seconds
    const word = audio.paused ? 'Play' : 'Pause'
    if ($('play').dataset.is !== word) { $('play').dataset.is = word; $('play').setAttribute('aria-label', word); $('play').innerHTML = icon(audio.paused ? PLAY : PAUSE, 34) }
    $('seek').max = all
    if (!seeking) $('seek').value = at
    $('clock').textContent = `${span(at)} / ${span(all)}`
  },
  gpt() {
    put('bar', `${backTo('calls')}<h1 class="pill plain">How GPT answers</h1>${GAP}`)
    const s = S.settings, press = (k, v, label) => `<button data-k="${v}" data-do="who" data-v="${v}" aria-pressed="${s.who === v}">${label}</button>`
    if (!$('hi')) {
      put('view', `<section class="card" id="how"></section><label class="lab" for="hi">Says it’s AI and the call is recorded, then</label><textarea class="area one" id="hi" data-k="hi">${esc(s.greeting)}</textarea><label class="lab" for="todo">What it should do</label><textarea class="area" id="todo" data-k="todo">${esc(s.instructions)}</textarea><section class="card" id="keyrow" style="margin-top:14px"></section>`)
      delete drawn.how; delete drawn.keyrow
    }
    put('how', `<div class="sr mid"><span class="grow">Answers</span><span class="seg">${press('who', 'everyone', 'Everyone')}${press('who', 'unknown', 'Unknown only')}</span></div><div class="sr mid"><span class="grow">Rings first for</span><button class="fb small" data-k="less" data-do="ring" data-v="-5" aria-label="5 seconds less">${icon(MINUS, 30)}</button><span aria-live="polite" style="width:90px;text-align:center;font-weight:500">${s.ring_seconds} s</span><button class="fb small" data-k="more" data-do="ring" data-v="5" aria-label="5 seconds more">${icon(PLUS, 30)}</button></div>`)
    put('keyrow', `<div class="sr mid"><span class="grow">OpenAI key</span><button class="way" data-k="key" data-do="key">${S.key ? 'Change' : 'Add'}</button></div>`)
    put('dock', '')
  },
  cellular() {
    put('bar', tabs('cellular'))
    const c = S.cellular
    const name = !c.known ? 'Can’t read the modem' : !c.sim ? 'No SIM' : !c.registered ? 'No network' : c.operator || 'Connected'
    const line = !c.known ? 'It is asked again by itself.' : !c.registered ? 'Messages wait here until it’s back.' : `${c.network}${c.roaming ? ', roaming' : ''}${c.signal < 0 ? '' : `, signal ${c.signal}%`}`
    const data = c.data ? (c.wifi ? 'Ready. Wi-Fi is in use.' : 'In use. Wi-Fi is off.') : c.wifi ? 'Off. Wi-Fi is in use.' : 'Off. GPT can’t answer calls.'
    const bars = [16, 28, 40, 52].map((h, i) => `<i style="height:${h}px"${c.signal > i * 25 ? ' class="on"' : ''}></i>`).join('')
    const over = S.settings.limit_gb > 0 && S.month > S.settings.limit_gb * 1e9
    if (!$('limit')) {
      put('view', '<section class="card" id="net"></section><dl class="card"><div id="used"></div><div class="sr low" style="border-top:2px solid var(--line)"><dt><label for="limit">Monthly limit</label></dt><dd><input class="num" id="limit" data-k="limit" type="text" inputmode="decimal" placeholder="None"> GB</dd></div></dl>')
      delete drawn.net; delete drawn.used
      $('limit').value = S.settings.limit_gb || ''
    }
    put('net', `<div class="sr"><span class="two"><h1 class="nm">${esc(name)}</h1><span class="pv">${esc(line)}</span></span><span class="bars" role="img" aria-label="Signal ${c.signal < 0 ? 'unknown' : c.signal + ' percent'}">${bars}</span></div><div class="sr"><span class="two"><span class="nm">Mobile data</span><span class="pv">${data}</span></span>${toggle('data', 'Mobile data', c.data)}</div>`)
    put('used', `<div class="sr low"><dt>Today</dt><dd>${bytes(S.today)}</dd></div><div class="sr low"><dt>This month</dt><dd${over ? ' class="bad"' : ''}>${bytes(S.month)}</dd></div>`)
    put('dock', '')
  },
}

const act = (k, label, key, cls = '', pressed) => `<button class="act ${cls}" data-k="${k}" data-do="call" data-v="${k}"${pressed === undefined ? '' : ` aria-pressed="${pressed}"`}>${label}<small>${key}</small></button>`
function drawCall(c) {
  const who = (chip, cls, low) => `<header class="caller${low ? ' low' : ''}">${av(c)}<div><span class="chip ${cls}">${chip}</span><h1>${esc(title(c))}</h1>${c.name ? `<p>${esc(phoneNumber(c.number))}</p>` : ''}</div></header>`
  const note = (html) => `<section class="note">${html}</section>`
  const since = span(Math.max(0, (Date.now() - new Date(c.since)) / 1000))
  $('bar').className = ''
  if (c.phase === 'gpt') {
    $('bar').className = 'mid'
    put('bar', `<h1 class="pill plain">${c.recorded ? '<span class="rec" role="img" aria-label="Recording"></span>' : ''}<span class="t">GPT with ${esc(title(c))}</span><span class="now" style="font-size:31px;font-weight:400">${since}</span></h1>`)
    put('view', `<div class="msgs">${c.turns.map((t) => `<p class="b ${t.who}">${esc(t.text)}</p>`).join('') || '<p class="mk">GPT is saying hello…</p>'}</div>`)
    $('view').scrollTop = $('view').scrollHeight
    put('dock', `<div class="acts">${act('hangup', 'Hang up', 'End key', 'del')}${act('speaker', c.speaker ? 'Listening' : 'Listen', 'Space', '', c.speaker)}${act('takeover', 'Take over', 'Phone key', 'pri')}</div>`)
    return
  }
  put('bar', '')
  if (c.phase === 'ringing') {
    const left = c.answer_at ? Math.max(0, (new Date(c.answer_at) - Date.now()) / 1000) : 0, all = S.settings.ring_seconds
    put('view', who('Calling you', 'need') + (c.answer_at
      ? note(`<div style="flex:1"><p class="nm">${left > 0 ? `GPT answers in ${Math.ceil(left)} second${Math.ceil(left) === 1 ? '' : 's'}` : 'GPT is answering…'}</p><div class="prog"><i style="width:${Math.min(100, 100 - left / all * 100).toFixed(1)}%"></i></div></div>`)
      : c.why ? note(`<span class="two"><span class="nm">GPT can’t answer: ${esc(c.why)}</span><span class="pv">Your phone keeps ringing.</span></span>`) : ''))
    put('dock', `<div class="acts">${act('hangup', 'Decline', 'End key', 'del')}${c.answer_at ? act('gpt', 'GPT now', 'Space') : ''}${act('answer', 'Answer', 'Phone key', 'pri')}</div>`)
    return
  }
  put('view', who(c.phase === 'dialing' ? 'Calling' : 'You, ' + since, '', !c.recorded) + (c.recorded ? note('<span class="rec" role="img" aria-label="Recording"></span><span class="two"><span class="nm">Still recording</span><span class="pv">Your part joins the transcript.</span></span>') : ''))
  put('dock', `<div class="acts">${act('hangup', 'Hang up', 'End key', 'del')}${c.phase === 'you' ? act('mute', c.muted ? 'Muted' : 'Mute', 'M', '', c.muted) + act('speaker', 'Speaker', 'S', '', c.speaker) : ''}</div>`)
}

let was = '', ringing = ''
function draw() {
  if (!S) return
  const screen = S.call ? 'call' : route.startsWith('t/') ? 'thread' : route.startsWith('c/') ? 'record' : screens[route] ? route : 'messages'
  const now = screen === 'call' ? 'call' : route || 'messages'
  if (now !== was) {
    for (const id of ['bar', 'view', 'dock']) { delete drawn[id]; $(id).innerHTML = '' }
    $('bar').className = ''
    $('view').scrollTop = 0
    $('app').classList.add('view-in')
    setTimeout(() => $('app').classList.remove('view-in'), 200)
  }
  $('view').style.paddingBottom = { thread: '112px', record: '116px', call: S.call?.phase === 'gpt' ? '130px' : '0' }[screen] || '20px'
  $('fadeend').hidden = !['thread', 'record'].includes(screen)
  $('fade').hidden = screen === 'call' && S.call.phase !== 'gpt'
  if (screen === 'call') { audio.pause(); drawCall(S.call) } else screens[screen]()
  if (now !== was) {
    was = now
    if (['messages', 'calls'].includes(now)) $('view').querySelector('.row')?.focus({ preventScroll: true })
    if (screen === 'call') $('view').focus()
  }
  const ring = S.call?.phase === 'ringing' ? S.call.number + S.call.since : ''
  if (ring && ring !== ringing) window.webkit?.messageHandlers?.celldock?.postMessage('ring')
  ringing = ring
}

// Moving about

async function load() {
  if (route.startsWith('t/')) {
    const key = route.slice(2), fresh = thread?.key !== key, list = await api('thread?key=' + encodeURIComponent(key))
    if (route !== 't/' + key) return
    thread = { key, list, fresh: fresh || thread.fresh || list.length !== thread.list.length }
    if (!S?.call && list.some((m) => !m.mine && !m.read)) api('read', { key }).catch(() => {})
  } else if (route.startsWith('c/')) {
    const id = route.slice(2), c = await api('call?id=' + id)
    if (route !== 'c/' + id) return
    if (record?.id !== id && c.recording) audio.src = 'api/recording.wav?id=' + id
    record = c
    if (!c.seen) api('seen', {}).catch(() => {})
  }
  draw()
}
function moved() {
  const from = route
  route = decodeURIComponent(location.hash.slice(1)) || 'messages'
  if (from === 'calls' && S?.calls.some((c) => !c.seen)) api('seen', {}).catch(() => {})
  if (from !== route) { audio.pause(); if (!route.startsWith('c/')) record = null; if (!route.startsWith('t/')) thread = null }
  if (route !== 'find') query = ''
  draw()
  load().catch((e) => { say(e.message); go('calls') })
}
const go = (to) => { location.hash = '#' + to }
const goBack = () => {
  if (!$('ask').hidden) return closeAsk()
  if (S?.call) return
  const b = $('bar').querySelector('[data-k=back]')
  if (b) b.click(); else if (route !== 'messages') go('messages'); else window.webkit?.messageHandlers?.celldock?.postMessage('hide')
}

// Questions

let answerAsk = null, before = null
function ask(html, done) {
  before = document.activeElement?.dataset.k
  $('ask').innerHTML = `<form role="alertdialog" aria-modal="true" aria-labelledby="askt">${html}</form>`
  $('ask').hidden = false
  answerAsk = done
  ;($('ask').querySelector('input') || $('ask').querySelector('button')).focus()
}
function closeAsk() {
  $('ask').hidden = true
  $('ask').innerHTML = ''
  answerAsk = null
  if (before) document.querySelector(`[data-k="${CSS.escape(before)}"]`)?.focus()
}
const ways = (no, yes, cls = 'pri') => `<div class="ways2"><button type="button" class="act" data-do="close">${no}<small>Back key</small></button><button class="act ${cls}">${yes}</button></div>`

const save = (change) => run('settings', { settings: { ...S.settings, ...change } })
const actions = {
  close: closeAsk,
  call: (el) => run('call', { action: el.dataset.v }),
  answering: () => save({ gpt: !S.settings.gpt }),
  who: (el) => save({ who: el.dataset.v }),
  ring: (el) => save({ ring_seconds: Math.min(30, Math.max(5, S.settings.ring_seconds + Number(el.dataset.v))) }),
  data: async (el) => { el.disabled = true; await run('data', { on: !S.cellular.data }); el.disabled = false },
  retry: (el) => run('retry', { id: el.dataset.id }),
  remove: (el) => run('remove', { id: el.dataset.id }),
  edit: async (el) => {
    const m = thread.list.find((m) => m.id === el.dataset.id)
    if (m && await run('remove', { id: m.id })) { $('msg').value = m.body; $('msg').focus() }
  },
  name: () => {
    const key = route.slice(2), t = S.threads.find((t) => t.key === key) || { number: key }
    ask(`<h1 id="askt">Name for ${esc(phoneNumber(t.number))}</h1><input type="text" maxlength="40" autocomplete="off" aria-label="Name" value="${esc(S.names[key] || '')}">${ways('Cancel', 'Save')}`, async (v) => { if (await run('name', { key, name: v })) { delete drawn.dock; $('dock').innerHTML = ''; draw() } })
  },
  key: () => ask(`<h1 id="askt">OpenAI key</h1><input type="password" autocomplete="off" aria-label="OpenAI key">${ways('Cancel', 'Save')}`, (v) => run('key', { key: v })),
  delete: () => ask(`<h1 id="askt">Delete this call?</h1><p>This deletes the ${record.recording ? 'recording and the ' : ''}transcript with ${esc(title(record))}. You can’t get them back.</p>${ways('Keep', 'Delete', 'del')}`, async () => { if (await run('delete-call', { id: record.id })) go('calls') }),
  play: () => audio.paused ? audio.play().catch(() => say('The recording can’t be played')) : audio.pause(),
  from: (el) => { if (!record.recording) return; audio.currentTime = Number(el.dataset.at); audio.play().catch(() => say('The recording can’t be played')) },
}
document.addEventListener('click', (e) => {
  const el = e.target.closest('[data-do]')
  if (el) { e.preventDefault(); actions[el.dataset.do](el) }
})
document.addEventListener('submit', async (e) => {
  e.preventDefault()
  if (e.target.id === 'write') {
    const text = $('msg').value
    if (!text.trim()) return
    $('msg').value = ''
    const number = (S.threads.find((t) => t.key === route.slice(2)) || { number: route.slice(2) }).number
    if (await run('send', { number, text })) { if (thread) thread.fresh = true; load().catch(() => {}) } else if ($('msg') && !$('msg').value) $('msg').value = text
  } else if (answerAsk) {
    const done = answerAsk, v = e.target.querySelector('input')?.value ?? ''
    closeAsk()
    done(v)
  }
})

let seeking = false, saveTimer
document.addEventListener('input', (e) => {
  const v = e.target.value
  if (e.target.id === 'q') { query = v; draw() }
  if (e.target.id === 'seek') { seeking = true; audio.currentTime = Number(v) }
  const change = { hi: { greeting: v }, todo: { instructions: v }, limit: { limit_gb: Math.max(0, parseFloat(v) || 0) } }[e.target.id]
  if (change) { Object.assign(S.settings, change); clearTimeout(saveTimer); saveTimer = setTimeout(() => save({}), 600) }
})
document.addEventListener('change', (e) => { if (e.target.id === 'seek') seeking = false })
for (const e of ['timeupdate', 'play', 'pause', 'ended', 'loadedmetadata', 'seeked']) audio.addEventListener(e, () => { if (record) draw() })

// Keys. The window gives the phone's own keys their names here.

window.celldockKey = (name) => {
  if (name === 'back') return goBack()
  const c = S?.call, press = (v) => $('dock').querySelector(`[data-v=${v}]`)?.click()
  if (!c) { if (name === 'end' && route !== 'messages') go('messages'); return }
  if (name === 'phone') press(c.phase === 'ringing' ? 'answer' : 'takeover')
  if (name === 'end') press('hangup')
}
window.celldockTheme = (light) => $('app').classList.toggle('light', light)

document.addEventListener('keydown', (e) => {
  const at = document.activeElement, typing = at.matches('input[type=text],input[type=password],textarea')
  if (e.isComposing || e.ctrlKey || e.metaKey) return
  if (e.key === 'Escape') { e.preventDefault(); return goBack() }
  if (!$('ask').hidden) {
    if (!/^Arrow/.test(e.key) || (typing && !/Up|Down/.test(e.key))) return
    e.preventDefault()
    return step($('ask').querySelectorAll('input,button'), /Down|Right/.test(e.key) ? 1 : -1)
  }
  if (S?.call) {
    const k = { ' ': S.call.phase === 'ringing' ? 'gpt' : 'speaker', m: 'mute', s: 'speaker', End: 'hangup' }[e.key]
    const b = k && $('dock').querySelector(`[data-v=${k}]`)
    if (b && !(e.key === ' ' && at.dataset.do === 'call')) { e.preventDefault(); b.click(); return }
  }
  if (/^Arrow/.test(e.key)) {
    if (at.tagName === 'TEXTAREA' || (/Left|Right/.test(e.key) && (typing || at.type === 'range'))) return
    e.preventDefault()
    return step(document.querySelectorAll('#bar a,#bar button,#bar input,#view a,#view button,#view input,#view textarea,#dock button,#dock input'), /Down|Right/.test(e.key) ? 1 : -1)
  }
  if (typing || e.key.length !== 1 || S?.call || e.altKey) return
  if (route.startsWith('t/') && e.key !== ' ') return $('msg')?.focus()
  if (route.startsWith('c/') && e.key === ' ' && at.tagName !== 'BUTTON') { e.preventDefault(); return $('play')?.click() }
  if (['messages', 'calls'].includes(route) && e.key !== ' ') { e.preventDefault(); query = e.key; go('find') }
})
function step(all, by) {
  const list = [...all].filter((el) => !el.disabled && el.offsetParent)
  const i = list.indexOf(document.activeElement), next = list[i < 0 ? 0 : Math.min(list.length - 1, Math.max(0, i + by))]
  next?.focus()
  next?.scrollIntoView({ block: 'center' })
}

// The phone says when something changes.

function listen() {
  const events = new EventSource('api/events')
  events.onmessage = (e) => {
    const typing = saveTimer && ['hi', 'todo', 'limit'].includes(document.activeElement?.id)
    const mine = typing ? S.settings : null
    S = JSON.parse(e.data)
    if (mine) Object.assign(S.settings, { greeting: mine.greeting, instructions: mine.instructions, limit_gb: mine.limit_gb })
    draw()
    if (/^[tc]\//.test(route)) load().catch((e) => { if (route.startsWith('c/')) go('calls') })
  }
}
window.addEventListener('hashchange', moved)
setInterval(() => { if (S?.call || clock(new Date()) !== $('bar').querySelector('.now')?.textContent) draw() }, 500)
moved()
listen()
