// The control panel: the agent page's task box, recipes, History, live view and results (agent.arbitapi.com), for the
// tasks that ran in this computer's Chrome or were started here. Extension pages refuse inline handlers
// (onclick="..."), so every button carries data-do and one listener at the bottom calls its function in DO.
const $ = id => document.getElementById(id);
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const ago = t => t ? new Date(t * 1000).toLocaleTimeString() : '';
const LIVE = ['queued', 'running', 'paused'];
const KIND = {desktop: 'Local Chrome', local: 'Standard', cloud: 'Stealth'};
const DEVIATION = {corrected: 'corrected', confirmed: 'checked', warning: 'check answer', stopped: 'recipe stopped', agent_finished: 'agent took over'};  // a recipe run that differed
const plural = (n, w) => `${n} ${w}${n === 1 ? '' : 's'}`;
// sel: the task shown. curSession: the session the next task continues, or endedSession when it is over (the next task
// continues it from a summary).
let sel = null, curSession = null, endedSession = null, sessInfo = null, sessAt = Date.now(), connected = false;
let cfg = {}, site = '', tasks = [], shown = null;
const DO = {}, CH = {}, IN = {};  // data-do (click), data-ch (change), data-in (input)

// In the Chrome side panel the page is an extension page: config.js (written by the launcher each run) gives the
// panel's address and its per-run key, sent as a header instead of the cookie. In a normal tab both are empty.
const A = window.ARBIT || {};
const B = A.base || '';
const hdrs = () => ({'X-Arbit-Panel': '1', ...(A.key ? {'X-Arbit-Panel-Key': A.key} : {})});
async function api(path, opts = {}) {
  let r;
  try { r = await fetch(B + path, {...opts, headers: {...hdrs(), ...(opts.body ? {'Content-Type': 'application/json'} : {})}}); }
  catch (e) { if (e.name === 'AbortError') throw e; throw new Error('The launcher is not running. Start it again on this computer.'); }
  const j = await r.json().catch(() => ({}));
  if (!r.ok) {
    const d = j.detail, e = new Error((d && d.message) || (typeof d === 'string' ? d : '') || (r.status === 502 ? 'The launcher could not reach Arbit. Check your internet connection.' : 'HTTP ' + r.status));
    e.code = d && d.code; e.status = r.status; throw e;
  }
  return j;
}
const post = (path, body) => api(path, {method: 'POST', ...(body ? {body: JSON.stringify(body)} : {})});

// URLs in the agent's answer become links that open in a new tab (this page stays). Works on the raw text: each piece
// is escaped, so nothing in the answer becomes HTML. Trailing punctuation ("see https://x.com.", "(https://x.com)",
// markdown "[t](https://x.com)") stays out of the link.
const URL_RE = /\b(?:https?:\/\/|www\.)[^\s<>"'`]+/gi;
function linkify(text) {
  text = String(text ?? '');
  let out = '', last = 0;
  for (const m of text.matchAll(URL_RE)) {
    let url = m[0];
    while (/[).,;:!?*\]}]$/.test(url)) {
      if (url.endsWith(')') && (url.split('(').length > url.split(')').length - 1)) break;  // wiki/Foo_(bar)
      url = url.slice(0, -1);
    }
    if (url.length < 8) continue;
    const href = (/^www\./i.test(url) ? 'https://' : '') + url;
    out += esc(text.slice(last, m.index)) +
      `<a href="${esc(href).replace(/"/g, '&quot;')}" target="_blank" rel="noopener noreferrer">${esc(url)}</a>`;
    last = m.index + url.length;
  }
  return out + esc(text.slice(last));
}
// The agent's answer as markdown: headings, lists, tables, quotes, code, bold/italic and links. Escape-first: every
// piece of text goes through esc/linkify, and the only tags are the ones built here, so nothing in the answer becomes
// HTML. Links only for http(s). Copy still copies the raw text.
function mdInline(s) {
  return String(s).split(/(`[^`\n]+`)/).map((part, i) => {
    if (i % 2) return `<code>${esc(part.slice(1, -1))}</code>`;
    return part.split(/(\[[^\]\n]+\]\((?:https?:\/\/|www\.)[^\s)]+\))/i).map((p, j) => {
      if (j % 2) {
        const m = p.match(/^\[([^\]]+)\]\(([^)]+)\)$/), href = (/^www\./i.test(m[2]) ? 'https://' : '') + m[2];
        return `<a href="${esc(href).replace(/"/g, '&quot;')}" target="_blank" rel="noopener noreferrer">${mdEmph(esc(m[1]))}</a>`;
      }
      return linkify(p).split(/(<[^>]+>)/).map((t, k) => k % 2 ? t : mdEmph(t)).join('');
    }).join('');
  }).join('');
}
const mdEmph = s => s.replace(/\*\*(?=\S)(.+?)\*\*/g, '<b>$1</b>').replace(/__(?=\S)(.+?)__/g, '<b>$1</b>')
  .replace(/(^|[^*\w])\*(?=\S)([^*]+?)\*(?![*\w])/g, '$1<i>$2</i>').replace(/(^|[^\w])_(?=\S)([^_]+?)_(?!\w)/g, '$1<i>$2</i>')
  .replace(/~~(?=\S)(.+?)~~/g, '<s>$1</s>');
const mdCells = l => l.trim().replace(/^\|/, '').replace(/\|$/, '').split('|').map(c => c.trim());
function renderMd(text) {
  const lines = String(text ?? '').replace(/\r\n?/g, '\n').split('\n'), out = [];
  const LIST = /^(\s*)([-*+]|\d+[.)])\s+(.*)$/, TSEP = /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/;
  let i = 0;
  while (i < lines.length) {
    const l = lines[i];
    let m;
    if (!l.trim()) { i++; continue; }
    if ((m = l.match(/^\s*(```|~~~)/))) {  // fenced code
      const fence = m[1], code = [];
      for (i++; i < lines.length && !lines[i].trim().startsWith(fence); i++) code.push(lines[i]);
      i++; out.push(`<pre><code>${esc(code.join('\n'))}</code></pre>`); continue;
    }
    if ((m = l.match(/^\s*(#{1,6})\s+(.*?)\s*#*\s*$/))) { const n = Math.min(m[1].length, 4); out.push(`<h${n}>${mdInline(m[2])}</h${n}>`); i++; continue; }
    if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(l)) { out.push('<hr>'); i++; continue; }
    if (l.includes('|') && i + 1 < lines.length && TSEP.test(lines[i + 1]) && lines[i + 1].includes('-')) {  // table
      const head = mdCells(l), rows = [];
      for (i += 2; i < lines.length && lines[i].includes('|') && lines[i].trim(); i++) rows.push(mdCells(lines[i]));
      out.push(`<div class="tbl"><table><thead><tr>${head.map(c => `<th>${mdInline(c)}</th>`).join('')}</tr></thead><tbody>` +
        rows.map(r => `<tr>${head.map((_, k) => `<td>${mdInline(r[k] ?? '')}</td>`).join('')}</tr>`).join('') + `</tbody></table></div>`);
      continue;
    }
    if (/^\s*>/.test(l)) {
      const q = [];
      for (; i < lines.length && /^\s*>/.test(lines[i]); i++) q.push(lines[i].replace(/^\s*>\s?/, ''));
      out.push(`<blockquote>${renderMd(q.join('\n'))}</blockquote>`); continue;
    }
    if (LIST.test(l)) {  // a list; deeper-indented items nest
      const stack = [];
      let html = '';
      for (; i < lines.length; i++) {
        const li = lines[i].match(LIST);
        if (!li) {
          if (lines[i].trim() && /^\s+/.test(lines[i]) && stack.length) { html += ' ' + mdInline(lines[i].trim()); continue; }  // wrapped item text
          break;
        }
        const ind = li[1].replace(/\t/g, '  ').length, tag = /\d/.test(li[2]) ? 'ol' : 'ul';
        while (stack.length && ind < stack[stack.length - 1].ind) html += `</li></${stack.pop().tag}>`;
        const top = stack[stack.length - 1];
        if (!top || ind > top.ind) {
          const start = tag === 'ol' && parseInt(li[2]) !== 1 ? ` start="${parseInt(li[2])}"` : '';
          html += `<${tag}${start}>`; stack.push({ind, tag});
        } else html += '</li>';
        html += `<li>${mdInline(li[3])}`;
      }
      while (stack.length) html += `</li></${stack.pop().tag}>`;
      out.push(html); continue;
    }
    const para = [];  // paragraph: consecutive plain lines, line breaks kept
    for (; i < lines.length && lines[i].trim() && !LIST.test(lines[i]) && !/^\s*(#{1,6}\s|```|~~~|>)/.test(lines[i]) &&
         !(lines[i].includes('|') && i + 1 < lines.length && TSEP.test(lines[i + 1]) && lines[i + 1].includes('-')); i++) para.push(mdInline(lines[i]));
    if (!para.length) para.push(mdInline(lines[i++]));  // never stall on a line no rule takes
    out.push(`<p>${para.join('<br>')}</p>`);
  }
  return out.join('');
}
// ---- pop-ups
function modal(title, html, {button, onClick} = {}) {
  closeModal();
  document.body.insertAdjacentHTML('beforeend', `<div class="modal-bg" id="modal-bg"><div class="modal" role="dialog" aria-modal="true" aria-label="${esc(title)}">
    <h3>${esc(title)}</h3><div class="p">${html}</div><div class="msg" id="modal-msg"></div><div class="nav"><button class="ghost" id="modal-close">Close</button>
    ${button ? `<button id="modal-ok">${esc(button)}</button>` : ''}</div></div></div>`);
  $('modal-close').onclick = closeModal;
  $('modal-bg').onclick = e => { if (e.target.id === 'modal-bg') closeModal(); };
  if (button) { $('modal-ok').onclick = () => onClick($('modal-ok')); $('modal-ok').focus(); }
}
function closeModal() { $('modal-bg')?.remove(); }
addEventListener('keydown', e => { if (e.key === 'Escape') closeModal(); });
// what went wrong; running out of credits leads to Buy credits on the agent page
function oops(e, title = 'That did not work') {
  if (e.code === 'out_of_credits') modal('Out of credits', esc(e.message.replace(/ Buy more at \S+$/, '')), {button: 'Buy credits', onClick: () => { closeModal(); openSite('buy'); }});
  else modal(title, esc(e.message));
}
// a question before something that can't be undone
const ask = (title, html, button) => new Promise(ok => {
  modal(title, html, {button, onClick: () => { ok(true); closeModal(); }});
  $('modal-close').onclick = () => { closeModal(); ok(false); };
  $('modal-bg').onclick = e => { if (e.target.id === 'modal-bg') { closeModal(); ok(false); } };
});
async function openSite(page) { try { await post('/local/open', {page}); } catch (e) { oops(e, 'Could not open the page'); } }
DO.site = d => openSite(d.page);
function copyText(btn, text, label) {
  const done = ok => { btn.textContent = ok ? 'Copied' : 'Copy failed'; setTimeout(() => { btn.textContent = label; }, 1500); };
  const old = () => {
    const ta = document.createElement('textarea'); ta.value = text; ta.style.cssText = 'position:fixed;opacity:0';
    document.body.append(ta); ta.select(); let ok = false; try { ok = document.execCommand('copy'); } catch (e) {} ta.remove(); done(ok);
  };
  if (navigator.clipboard) navigator.clipboard.writeText(text).then(() => done(true), old); else old();
}
// sets a box's HTML only when it changed: a rebuild every second would undo "Copied" and lose the focus
function setHtml(el, html) { if (el.dataset.html === html) return false; el.innerHTML = html; el.dataset.html = html; return true; }

// ---- launcher status (header)
async function status() {
  try {
    const s = await api('/local/status');
    $('conn').textContent = s.connected ? 'connected' : 'not connected'; $('conn').className = 'pill2 ' + (s.connected ? 'on' : 'off');
    $('brw').textContent = s.browser ? 'browser open' : 'browser closed'; $('brw').className = 'pill2 ' + (s.browser ? 'on' : 'off');
    $('mode').style.display = s.mode ? '' : 'none';
    $('mode').textContent = s.mode === 'attached' ? 'attached to existing Chrome' : 'dedicated profile';
    $('mode').className = 'pill2 ' + (s.mode === 'attached' ? 'on' : '');
    $('mode').title = s.mode === 'attached' ? 'The agent works in your own Chrome, with the sites you are logged in to.'
      : 'The agent works in a separate Chrome profile. To use your own logins, open chrome://inspect/#remote-debugging in Chrome, allow remote debugging, and start the launcher again.';
    $('srv').textContent = s.server + (s.message ? ' · ' + s.message : '');
    connected = s.connected && s.browser; site = s.site || '';
    rejected = !!s.rejected; pairBox();
    $('auto').checked = !!s.autostart; $('suggest').style.display = s.asked ? 'none' : '';
  } catch (e) { $('conn').textContent = 'launcher stopped'; $('conn').className = 'pill2 off'; connected = false; site = ''; }
  bwState();
}
async function setAuto(on) {
  try { await post('/local/autostart', {enabled: on}); } catch (e) { oops(e); }
  status();
}
$('auto').onchange = () => setAuto($('auto').checked);
$('autoyes').onclick = () => setAuto(true);
$('autono').onclick = () => setAuto(false);
// the credits left, as on the agent page
let trialKey = false, balAt = 0;
async function balance() {
  balAt = Date.now();
  const el = $('bal');
  try {
    const b = await api('/api/trial'), n = b.credits || 0; trialKey = b.kind === 'trial';
    noCredits = false; pairBox();
    const low = n < 20 && !(b.overage || {}).enabled;
    setHtml(el, (n < 0 ? `<span><b>0</b> credits, ${Number(-n).toLocaleString()} of overage</span>` : `<span><b>${Number(n).toLocaleString()}</b> credits</span>`) +
      (low ? '<button type="button" data-do="site" data-page="buy">Buy credits &#8599;</button>' : ''));
    el.title = trialKey ? 'Free trial credits left' : 'Credits left on this key, shared with the agent page and Arbit Chat'; el.classList.toggle('low', low); el.hidden = false;
  } catch (e) {
    // a login without a credit account (the 404 is an older server's answer): it can run nothing until it is paired again
    if (e.code === 'credits_required' || e.status === 404) { el.hidden = true; noCredits = true; pairBox(); }
    else if ([401, 403].includes(e.status)) el.hidden = true;
  }  // anything else is a hiccup: what is shown stays
}
// ---- pairing again, with the account whose credits pay for the tasks
let noCredits = false, rejected = false;
function pairBox() {
  $('pairbox').style.display = noCredits || rejected ? '' : 'none';
  $('pairmsg').textContent = rejected ? 'This launcher is no longer signed in to Arbit. Pair it again:'
    : 'This launcher is not connected to an account with credits, so it can\'t run tasks. Pair it with yours:';
}
DO.pair = async () => {
  $('pairerr').textContent = '';
  try { await post('/local/pair', {code: $('paircode').value.trim()}); $('paircode').value = ''; noCredits = rejected = false; pairBox(); await balance(); refresh(); }
  catch (e) { $('pairerr').textContent = e.message; }
};

// ---- where the task runs. Local Chrome is picked each time the panel opens: the others cost up to 4 credits a step
let running = false;
const HINT = {desktop: 'Everything runs in your Chrome, on this computer, with your IP and logins.',
  auto: 'Starts in a browser on our servers and switches to Stealth only if a site blocks it; only the steps after the switch cost 4 credits.',
  local: 'A fast browser on our servers. It has none of your logins.',
  cloud: 'A residential IP that solves CAPTCHAs by itself. It has none of your logins.'};
const REPLAY_ANY = $('replay-row').title, REPLAY_MINE = 'On: Run on a saved recipe repeats its recorded steps. Off: Run gives the agent the recipe\'s task and it does it from scratch, looking at the page as it is now (for a game, or anything that is different each time).';
function bwState() {
  const v = $('bw').value, mine = v === 'desktop';
  $('country').style.display = ['cloud', 'auto'].includes(v) ? '' : 'none';
  // in your Chrome only a recipe you pick replays, so there the switch is about those
  $('replay-row').title = mine ? REPLAY_MINE : REPLAY_ANY;
  const off = mine && !connected;
  $('bwhint').textContent = !off ? HINT[v]
    : 'Your Chrome is not connected. Start the launcher again, or pick another browser to run on our servers.';
  $('bwhint').classList.toggle('off', off);
  $('ph2').textContent = mine ? 'The agent works in this Chrome window. Watch it, or click in it any time.' : 'The agent works in a browser on our servers. Watch it here, or take control any time.';
  $('run').disabled = running || !site || off;
}
$('bw').onchange = () => { bwState(); renderSession(); };
async function loadConfig() {
  try { cfg = await api('/api/config'); } catch (e) { return false; }
  if (cfg.default_max_steps) $('steps').value = cfg.default_max_steps;
  $('country').value = cfg.cloud_proxy_country || 'none';
  if (!cfg.cloud_browser) for (const v of ['auto', 'cloud']) $('bw').querySelector(`[value=${v}]`)?.remove();
  return true;
}
const place = () => {  // the browser fields of a request
  const v = $('bw').value;
  return {browser: v, ...(['cloud', 'auto'].includes(v) ? {proxy_country: $('country').value.trim() || 'none'} : {})};
};
// a session keeps its own browser: it is continued only while the same kind is picked
const fits = kind => { const v = $('bw').value; return v === kind || v === 'auto' && kind !== 'desktop'; };
let endedKind = 'desktop';
const REPLAY_PREF = 'arbit_use_replay';
$('usereplay').checked = localStorage.getItem(REPLAY_PREF) !== '0';
$('usereplay').onchange = () => localStorage.setItem(REPLAY_PREF, $('usereplay').checked ? '1' : '0');
const replayMode = () => $('usereplay').checked ? 'auto' : 'off';

// ---- the task box: Enter runs, Shift+Enter adds a line
let presearch = false;  // an example that needs a web search first turns it on
const taskPh = () => $('taskwrap').classList.toggle('filled', !!$('task').value);
$('task').addEventListener('input', () => { presearch = false; taskPh(); });
$('task').addEventListener('keydown', e => {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (!$('run').disabled) $('run').click(); }
});
$('files').onchange = () => { $('filenames').textContent = [...$('files').files].map(f => f.name).join(', '); };
const asDataUrl = f => new Promise((ok, bad) => { const r = new FileReader(); r.onload = () => ok(r.result); r.onerror = () => bad(r.error); r.readAsDataURL(f); });

// ---- Run: the task continues the current session, or the ended one it was picked from, or starts a new one
$('run').onclick = async () => {
  const task = $('task').value.trim(); $('formerr').textContent = '';
  if (!task) { $('task').focus(); return; }
  const go = sessionNow();
  let how = 'follow';
  if (go.on && sessInfo.busy) how = await new Promise(ok => {
    modal('The agent is still working in this session', `<b>Run alongside</b> starts this task now, as a new session, next to the one that is running. It doesn't remember this session's tasks.<br><br><b>Queue as follow-up</b> waits for the current task, then continues in the same browser with its memory.<br><br><button class="ghost" id="run-queue">Queue as follow-up</button>`,
      {button: 'Run alongside', onClick: () => { closeModal(); ok('new'); }});
    $('run-queue').onclick = () => { closeModal(); ok('follow'); };
    $('modal-close').onclick = () => { closeModal(); ok(null); };
    $('modal-bg').onclick = e => { if (e.target.id === 'modal-bg') { closeModal(); ok(null); } };
  });
  if (!how) return;
  running = true; bwState();
  try {
    const files = await Promise.all([...$('files').files].map(async f => ({name: f.name, data: await asDataUrl(f)})));
    const send = (sid, from) => post('/api/tasks', {task, max_steps: +$('steps').value || 25, search: presearch ? 'auto' : 'off', replay: replayMode(),
      ...place(), ...(files.length ? {files} : {}), ...(sid ? {session_id: sid} : from ? {continue_from: from} : {new_session: true})});
    let t;
    try { t = how === 'new' ? await send() : await send(go.on && curSession, go.ended && endedSession); }
    catch (e) {  // its browser closed meanwhile: continue it in a new browser with its earlier tasks as context
      if (!(how === 'follow' && go.on && /session has ended/.test(e.message))) throw e;
      const from = curSession; curSession = null; t = await send(null, from);
    }
    curSession = t.session_id || null; endedSession = null; sessInfo = null; sel = t.id; presearch = false;
    $('task').value = ''; taskPh(); $('files').value = ''; $('filenames').textContent = '';
  } catch (e) { if (e.code === 'out_of_credits') oops(e); else $('formerr').textContent = e.message; }
  running = false; bwState(); balance(); refresh();
};

// ---- the session box
const freshed = new Set();
const keepText = h => !h ? '24h' : h % 24 === 0 && h >= 48 ? `${h / 24}d` : `${h}h`;
const leftText = sec => sec >= 3600 ? `${Math.floor(sec / 3600)}h` : `${Math.max(1, Math.ceil(sec / 60))} min`;
const sessionNow = () => ({on: !!(curSession && sessInfo && sessInfo.open && fits(sessInfo.browser)), ended: !curSession && !!endedSession && fits(endedKind)});
const END_LOSES = "End session deletes the agent's memory of this session, its screenshots, your uploaded and made files, and its email inbox logins. Its tasks stay in History, but continuing one later starts from a short summary.";
let sessHelp = false;
function renderSession() {
  const {on, ended} = sessionNow();
  $('sess').style.display = on || ended ? 'flex' : 'none';
  $('task').placeholder = on && (sessInfo.busy || sessInfo.browser_open) ? 'Follow-up: the agent continues in the same browser and remembers the earlier tasks.'
    : on || ended ? 'Follow-up: the agent opens a new browser and remembers the earlier tasks.' : '';
  $('taskwrap').classList.toggle('fumode', on || ended);
  $('sess-end').style.display = on ? '' : 'none';
  $('sess-info').classList.toggle('open', sessHelp); $('sess-info').setAttribute('aria-expanded', sessHelp);
  $('sess-note').style.display = sessHelp ? '' : 'none';
  if (ended) $('sess-text').textContent = `Ended session ${endedSession.slice(0, 6)}`;
  setHtml($('sess-note'), (ended ? '<p>Your next task continues this ended session: the agent gets a summary of its tasks and a new browser.</p>'
    : "<p>Your next task continues this session with the agent's full memory, files and screenshots.</p>") +
    '<p><b>Start fresh</b>: your next task starts a new conversation. This one is kept; click one of its tasks in History to continue it.</p>' +
    '<p><b>End session</b>: ends it now and deletes its memory, screenshots, files and inbox logins. Its tasks stay in History.</p>');
  if (!on) return;
  const left = sessInfo.keep_left == null ? null : Math.max(0, sessInfo.keep_left - (Date.now() - sessAt) / 1000);
  $('sess-text').textContent = `Session ${curSession.slice(0, 6)} (${KIND[sessInfo.browser] || 'Local Chrome'}) · ${plural((sessInfo.tasks || []).length, 'task')}` +
    (sessInfo.busy ? ' · working' : !sessInfo.browser_open ? ' · browser closed' : '') + (left == null ? '' : ` · ${leftText(left)} left`);
}
$('sess-info').onclick = () => { sessHelp = !sessHelp; renderSession(); };
$('sess-info').onkeydown = e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); $('sess-info').onclick(); } };
// Start fresh: the next task starts a new session and the task view empties. The one left is kept, but its tab in your
// Chrome closes now, unless a task still works in it
$('clearview').onclick = async () => {
  const sid = curSession, si = sessInfo;
  curSession = endedSession = null; sessInfo = null; sel = null; shown = null; stopStream(); $('formerr').textContent = '';
  renderSession(); showEmpty(); $('task').focus();
  if (sid && si && !si.busy && si.browser_open) await post(`/api/sessions/${sid}/release`).catch(e => { $('formerr').textContent = 'The last session\'s browser stays open until it times out: ' + e.message; });
  refresh();
};
async function endSession(sid) {
  if (!await ask('End this session?', `<p>${esc(END_LOSES)}</p><p>The browser closes now. Queued tasks in it are dropped; a running one finishes first.</p>`, 'End session')) return;
  try { await api('/api/sessions/' + sid, {method: 'DELETE'}); } catch (e) { return oops(e, 'Could not end the session'); }
  if (curSession === sid) { curSession = endedSession = null; sessInfo = null; }
  refresh();
}
$('sess-end').onclick = () => curSession && endSession(curSession);
DO.endSession = d => endSession(d.id);

// ---- Copy as CLI: the task in the box with these settings, as a curl command. The key comes from $ARBIT_API_KEY:
// this page never has one.
$('cli').onclick = () => {
  const q = s => "'" + s.replace(/'/g, "'\\''") + "'", py = x => `python3 -c ${q('import sys,json;d=json.load(sys.stdin);print(' + x + ')')}`;
  const body = {task: $('task').value.trim() || 'Go to https://news.ycombinator.com and list the top 3 posts', max_steps: +$('steps').value || 25,
    search: presearch ? 'auto' : 'off', ...(replayMode() === 'off' ? {replay: 'off'} : {}), ...place()};
  const code = `export ARBIT_API_KEY=your-api-key
ID=$(curl -s ${site}/run -H "Authorization: Bearer $ARBIT_API_KEY" -H 'Content-Type: application/json' \\
  -d ${q(JSON.stringify(body))} | ${py('d["id"]')})
while :; do
  R=$(curl -s ${site}/status/$ID -H "Authorization: Bearer $ARBIT_API_KEY")
  S=$(echo "$R" | ${py('d["status"]')})
  case $S in queued|running) sleep 5;; *) break;; esac
done
echo "$R" | ${py('d.get("result") or d.get("error")')}`;
  modal('Run this from your terminal', `<p>Runs ${$('task').value.trim() ? 'the task in the box' : 'an example task'} with your current settings through the API, then prints the agent's answer. Replace <b>your-api-key</b> with your key (Account has it).${$('files').files.length ? ' Uploaded files are not included.' : ''}</p><pre class="cli" id="cli-code"></pre><p class="clidocs"><button class="ghost" style="margin:0" data-do="site" data-page="docs">API docs &#8599;</button></p>`,
    {button: 'Copy', onClick: b => copyText(b, code, 'Copy')});
  $('cli-code').textContent = code;
};

// ---- examples
const EXAMPLES = [
  {label: 'Live Research & Extraction', task: 'Go to hackernews and create a downloadable pdf for me that is one page and summarizes the 3 most interesting of the top 5 stories.'},
  {label: 'Agent Meets Chatbot', fav: true, task: "Go to https://arbitapi.com/chat and strike up a conversation with it for about 5 messages. Share the whole conversation with me and make sure it's interesting!"},
  {label: 'Multi-Step Search & Compare', search: true, task: 'Find the current pricing tiers for Supabase and Neon Postgres, then return a side-by-side comparison table.'},
  {label: 'E-Commerce Check', task: 'Search Amazon for "USB-C NVMe enclosure" and return the top 3 results with prices, ratings, and direct URLs.'},
];
function showEmpty() {
  $('detail').classList.remove('has-task'); delete $('detail').dataset.id;
  $('detail').innerHTML = `<div class="examples"><h3>Try an Example</h3><div class="pills">` + EXAMPLES.map((x, i) =>
    `<button class="pill${x.fav ? ' fav' : ''}" data-do="example" data-i="${i}">${x.fav ? '<i class="favtag">&#9733; Favorite</i>' : ''}<b>${esc(x.label)}</b><span>${esc(x.task)}</span></button>`).join('') +
    `</div><div class="empty">Fills the task box; press Run to start it in the browser you picked.</div></div>`;
}
DO.example = d => {
  const x = EXAMPLES[d.i]; curSession = endedSession = null; sessInfo = null; renderSession();
  $('task').value = x.task; taskPh(); $('steps').value = Math.max(40, +$('steps').value || 0); presearch = !!x.search;
  $('task').focus(); $('task').scrollIntoView({block: 'nearest'});
};

// ---- Recipes (GET /api/recipes): saved ones on top, those kept after a completed task below. Each runs in the kind
// of browser it was saved in. In your Chrome a recipe is kept only when you save it and runs only from its Run button.
let rcs = [], rcAt = 0, rcOpen = null, rcRename = null;
const RC_OPEN = 'arbit_recipes_open', HIST_OPEN = 'arbit_history_open';
async function loadRecipes(force) {
  if (!force && Date.now() - rcAt < 30000) return;
  rcAt = Date.now();
  let got;
  try { got = (await api('/api/recipes')).recipes || []; } catch (e) { if (force) throw e; return; }
  if (JSON.stringify(got) !== JSON.stringify(rcs)) { rcs = got; if (!rcRename) renderRecipes(); }
}
const reloadRecipes = async () => { await loadRecipes(true).catch(() => {}); renderRecipes(); };
function stepText(a) {
  if (a.action === 'open') return 'Open ' + a.page;
  if (a.action === 'click') return 'Click ' + (a.text ? `"${a.text}"` : 'a ' + (a.element || 'element'));
  if (a.action === 'type') return 'Type into a field';
  if (a.action === 'workflow') return 'Read with ' + a.name.replace(/_/g, ' ');
  return 'Run code' + (a.page ? ' on ' + a.page : '');
}
const dedupe = a => a.filter((x, j) => j === 0 || x !== a[j - 1]);
const perRun = r => r.replay_credits != null ? r.replay_credits : 1 + (r.billed_steps || 1) * (r.browser === 'cloud' ? 4 : 1);  // 1 + steps x rate
function recipeCost(r) {
  const n = r.billed_steps != null ? r.billed_steps : r.steps, rate = r.browser === 'cloud' ? 4 : 1;
  return `${plural(perRun(r), 'credit')} per run (1 + ${plural(n, 'step')}${rate > 1 ? ` × ${rate}` : ''})`;
}
const rcp = id => rcs.find(x => x.recipe_id === id);
function recipeRow(r) {
  const id = esc(r.recipe_id), steps = dedupe((r.actions || []).map(stepText));
  const meta = `${recipeCost(r)} · ${plural(r.action_count != null ? r.action_count : r.steps, 'action')}` +
    (r.runs ? ` · ${plural(r.runs, 'run')}` : r.uses ? ` · used ${r.uses}×` : '') + (r.recent_failures ? ' · last replay: the agent took over' : '');
  const open = rcOpen === r.recipe_id, saved = !!r.saved_by_user, name = r.name || r.task;
  const nm = rcRename === r.recipe_id ? `<input class="rn" id="rc-rn" data-do="" data-id="${id}" maxlength="80" aria-label="Recipe name" value="${esc(name)}">`
    : `<div class="t" title="${esc(r.task)}">${esc(name)}</div>` + (saved ? `<button class="pen" title="Rename" aria-label="Rename this recipe" data-do="renameRecipe" data-id="${id}">&#9998;</button>` : '');
  const mode = r.deterministic_only === true ? 'true' : r.deterministic_only || 'false', no = r.strict_refusal;
  const val = saved ? `<div class="val" data-do=""><label for="rc-m-${id}">Deterministic only</label><select id="rc-m-${id}" data-ch="mode" data-id="${id}">` +
    [['false', 'Off: the agent can help'], ['hybrid', 'Hybrid: AI checks'], ['true', 'Strict: no AI']].map(([v, l]) =>
      `<option value="${v}" ${v === mode ? 'selected' : ''} ${v === 'true' && no ? 'disabled' : ''}>${l}${v === 'true' && no ? ' (doesn\'t qualify)' : ''}</option>`).join('') + `</select></div>` +
    (no ? `<div class="valnote"><b>Doesn't qualify for Strict:</b> AI has to read the page for its answer.${mode === 'true' ? ' <b>It won\'t run until you choose Hybrid or Off.</b>' : ''}</div>`
      : mode === 'true' ? `<div class="valnote">Runs without AI. If a step fails, you're charged for the steps that ran.</div>` : '') : '';
  return `<div class="item rc ${saved ? 'saved' : 'auto'}" data-do="openRecipe" data-id="${id}"><div class="nm">${nm}</div>` +
    (r.name && r.name !== r.task ? `<div class="sub" title="${esc(r.task)}">${esc(r.task)}</div>` : '') +
    `<div class="m"><span class="badge kind" title="Runs in this kind of browser, the one it was saved in">${KIND[r.browser] || esc(r.browser)}</span> ${meta}</div>` + val +
    (!saved ? `<button class="save1" title="Move it to Saved Recipes" data-do="pinRecipe" data-id="${id}">Save</button>` : '') +
    (open ? `<ol>${steps.map(x => `<li title="${esc(x)}">${esc(x)}</li>`).join('')}</ol>` : '') +
    (open || saved ? `<div class="acts"><button data-do="runRecipe" data-id="${id}">Run</button>` +
      `<button class="ghost" data-do="optimize" data-id="${id}" title="1 credit/step if faster (free if no improvement). Trims steps the recipe doesn't need, then the agent looks for a shorter way. You choose what to keep.">Make faster</button>` +
      `<button class="ghost" data-do="editRecipe" data-id="${id}" title="Tell the agent what to do differently; its new run becomes the recipe">Edit</button>` +
      (saved ? `<button class="ghost" data-do="delRecipe" data-id="${id}">Delete</button>` : '') + `</div>` + multiHtml(r) : '') + optLine(r) +
    (saved ? '' : `<button class="del" title="Delete this recipe" aria-label="Delete this recipe" data-do="delRecipe" data-id="${id}">×</button>`) + `</div>`;
}
function renderRecipes() {
  const open = localStorage.getItem(RC_OPEN) === '1';
  $('rcbox').style.display = rcs.length ? '' : 'none'; $('rc-count').textContent = `(${rcs.length})`;
  $('rc-head').setAttribute('aria-expanded', open); $('rcbody').hidden = !open;
  const saved = rcs.filter(r => r.saved_by_user), auto = rcs.filter(r => !r.saved_by_user);
  $('rclist').innerHTML = `<div class="rcsec">Saved Recipes</div>` + (saved.map(recipeRow).join('') || `<div class="item" style="font-size:12px;color:var(--muted)">None yet: Save as recipe under a result, or Save one below.</div>`) +
    (auto.length ? `<div class="rcsec auto">Auto-saved <small>· deleted 12 hours after the last run, 30 days once reused, unless you Save</small></div>` + auto.map(recipeRow).join('') : '');
  const x = $('rc-rn');
  if (x) {
    x.focus(); x.select();
    x.onkeydown = e => { if (e.key === 'Enter') { e.preventDefault(); x.blur(); } else if (e.key === 'Escape') { e.stopPropagation(); rcRename = null; x.onblur = null; renderRecipes(); } };
    x.onblur = () => { const r = rcp(rcRename), name = x.value.trim(); rcRename = null; if (r && name && name !== r.name) patchRecipe(r.recipe_id, {name}); else renderRecipes(); };
  }
}
async function patchRecipe(id, body) {
  try { await api('/api/recipes/' + id, {method: 'PATCH', body: JSON.stringify(body)}); } catch (e) { oops(e); }
  await reloadRecipes(); refresh();
}
DO.renameRecipe = d => { rcRename = d.id; renderRecipes(); };
CH.mode = el => patchRecipe(el.dataset.id, {deterministic_only: el.value === 'hybrid' ? 'hybrid' : el.value === 'true'});
DO.pinRecipe = (d, el) => { el.disabled = true; patchRecipe(d.id, {saved_by_user: true}); };
DO.openRecipe = d => { rcOpen = rcOpen === d.id ? null : d.id; renderRecipes(); };
async function recipeTask(path, body, btn) {  // starts a task from a recipe or a result, and shows it
  if (btn) btn.disabled = true;
  try {
    const t = await post(path, body);
    sel = t.id; curSession = endedSession = null; sessInfo = null; refresh(); setTimeout(() => loadRecipes(true).catch(() => {}), 20000);
    return t;
  } catch (e) { oops(e); return null; }
  finally { if (btn) btn.disabled = false; balance(); }
}
const needChrome = r => {  // a recipe of your own Chrome needs it connected
  if (r.browser !== 'desktop' || connected) return false;
  oops(new Error('This recipe runs in your own Chrome, which is not connected. Start the launcher again, then run it.'), 'Your Chrome is not connected'); return true;
};
DO.runRecipe = (d, el) => { const r = rcp(d.id); if (!needChrome(r)) recipeTask('/api/tasks', {recipe_id: d.id, browser: r.browser, search: 'off',
  ...(replayMode() === 'off' ? {replay: 'off', max_steps: +$('steps').value || 25} : {})}, el); };
DO.optimize = (d, el) => needChrome(rcp(d.id)) || startOptimize(d.id, el);
DO.editRecipe = d => {
  const r = rcp(d.id); if (needChrome(r)) return;
  modal('Change this recipe', `<p>The agent does <b>${esc(r.task.slice(0, 120))}</b> again the way you say, and its steps become the recipe. Nothing replays on this run.</p>` +
    `<textarea id="rc-instr" maxlength="1000" placeholder="For example: use the search box instead of the menu, or open the pricing page directly"></textarea>`,
    {button: 'Ask the agent', onClick: async b => {
      const instruction = $('rc-instr').value.trim();
      if (!instruction) { $('modal-msg').textContent = 'Say what to change.'; return; }
      if (await recipeTask(`/api/recipes/${d.id}/modify`, {instruction, max_steps: +$('steps').value || 40}, b)) closeModal();
    }});
  $('rc-instr').focus();
};
DO.delRecipe = async d => {
  const r = rcp(d.id);
  if (!await ask('Delete this recipe?', `<b>${esc((r.name || r.task).slice(0, 80))}</b> is deleted. The next time you send this task, the agent does it from scratch.`, 'Delete recipe')) return;
  try { await api('/api/recipes/' + d.id, {method: 'DELETE'}); } catch (e) { oops(e); }
  reloadRecipes();
};
function toggle(k, dflt) { localStorage.setItem(k, (localStorage.getItem(k) ?? dflt) === '1' ? '0' : '1'); }
function headWire(id, f) {
  $(id).onclick = e => { if (!e.target.closest('button')) f(); };
  $(id).onkeydown = e => { if (e.target === $(id) && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); f(); } };
}
headWire('rc-head', () => { toggle(RC_OPEN, '0'); renderRecipes(); loadRecipes(true).catch(oops); });
function renderHistBox() {
  const open = localStorage.getItem(HIST_OPEN) !== '0';
  $('hist-head').setAttribute('aria-expanded', open); $('histbody').hidden = !open;
}
headWire('hist-head', () => { toggle(HIST_OPEN, '1'); renderHistBox(); });

// ---- Save as recipe, Update Recipe, Run with Agent (under a result)
const savedRecipe = new Set(), updatedRecipe = new Set(), barHidden = new Set();
DO.saveRecipe = d => {
  const t = tasks.find(x => x.id === d.id) || shown, mine = t.browser === 'desktop';
  modal('Save as recipe', `<p>Its steps are kept under <b>Saved Recipes</b>. Run it again in one click: it repeats the steps, usually in seconds, and costs 1 credit plus 1 step per 4 actions it repeats. If the page has changed, the agent does the task instead.</p>` +
    (mine ? `<p>It runs in your own Chrome, only when you press its Run button. Text the agent typed is part of it.</p>` : '') +
    `<label class="wfp"><span>Name</span><input id="wf-name" maxlength="80" value="${esc((t.recipe_name || t.task).replace(/\s+/g, ' ').slice(0, 60))}"></label>`,
    {button: 'Save as recipe', onClick: async b => {
      b.disabled = true; $('modal-msg').textContent = '';
      try {
        const got = await post(`/api/tasks/${d.id}/save-recipe`, {name: $('wf-name').value.trim()});
        savedRecipe.add(d.id); localStorage.setItem(RC_OPEN, '1'); await reloadRecipes(); refresh();
        modal('Recipe saved', `<b>${esc(got.name)}</b> is under Saved Recipes, above History: ${esc(recipeCost(got))}.`);
      } catch (e) { $('modal-msg').textContent = e.message; b.disabled = false; }
    }});
};
DO.updateRecipe = async (d, el) => {
  el.disabled = true;
  try { await post(`/api/tasks/${d.id}/update-recipe`); updatedRecipe.add(d.id); await reloadRecipes(); } catch (e) { oops(e); el.disabled = false; }
  refresh();
};
DO.runWithAgent = (d, el) => recipeTask('/api/tasks', {task: shown.task, max_steps: Math.max(40, +$('steps').value || 40), search: 'off',
  browser: shown.browser, replay: 'off'}, el);
DO.hideBar = d => { barHidden.add(d.id); show(shown); };

// ---- Make faster (decide ask): stage 1 trims for free, then the agent looks for a shorter way; a pop-up compares them
const OPT_SEEN = 'arbit_opt_seen', optRunning = {};
let optKey = '{}';
function optLine(r) {
  const t = tasks.find(x => x.id === optRunning[r.recipe_id]), o = t && t.optimize;
  if (!o || o.status !== 'running') return '';
  return `<div class="m optline">Making faster…${o.stage1_actions < o.old_actions ? ` trimmed ${o.old_actions} → ${plural(o.stage1_actions, 'action')} (free);` : ''} the agent is looking for a shorter way.</div>`;
}
function checkOptimize() {
  const seen = new Set(JSON.parse(localStorage.getItem(OPT_SEEN) || '[]'));
  for (const t of tasks) {
    const o = t.optimize;
    if (!o || o.decide !== 'ask') continue;
    if (o.status === 'running') { optRunning[o.recipe_id] = t.id; continue; }
    if (optRunning[o.recipe_id] === t.id) delete optRunning[o.recipe_id];
    if (['pending', 'none'].includes(o.status) && !seen.has(t.id) && !$('modal-bg')) {
      seen.add(t.id); localStorage.setItem(OPT_SEEN, JSON.stringify([...seen].slice(-100)));
      optModal(t.id); break;
    }
  }
  const k = JSON.stringify(optRunning);
  if (k !== optKey) { optKey = k; if (!rcRename) renderRecipes(); }
}
const optCost = c => `${plural(c.replay_credits, 'credit')} <small>(1 + ${plural(c.billed_steps, 'step')})</small>`;
async function optModal(tid) {
  let t;
  try { t = await api('/api/tasks/' + tid); } catch (e) { return oops(e); }
  const o = t.optimize;
  if (!o) return;
  if (o.status !== 'pending' || !(o.new_actions < o.old_actions)) {
    modal('No faster way found', `<p>The recipe <b>${esc(o.name)}</b> takes ${o.old_actions} actions, and neither trimming it nor the agent's new run found a shorter way.${o.best_actions ? ` The best it found takes ${o.best_actions}.` : ''}${o.live_ok ? '' : ' The agent\'s run did not finish.'} It stays as it was. No credits were charged.</p>`,
      {button: 'Try again', onClick: b => { closeModal(); startOptimize(o.recipe_id, b); }});
    return;
  }
  const steps = dedupe((o.steps_preview || []).map(stepText));
  const how = o.source === 'live' ? `the agent's new run, ${o.stage2_raw_actions} actions, trimmed to ${o.new_actions}` : 'trimming the recipe (free)';
  modal('A faster way was found', `<table class="optcmp"><tr><th></th><th>Old recipe</th><th>New</th></tr>` +
    `<tr><td>Actions</td><td>${o.old_actions}</td><td><b>${o.new_actions}</b> <span class="good">−${o.old_actions - o.new_actions}</span></td></tr>` +
    `<tr><td>Per run</td><td>${optCost(o.old)}</td><td><b>${optCost(o.new)}</b></td></tr></table>` +
    `<div class="optsub">${o.billable ? `This run cost ${plural(t.credits_used || 0, 'credit')}: 1 credit/step if faster (free if no improvement).` : 'No credits charged: trimming is free, and the agent\'s run did not beat the recipe (1 credit/step if faster, free if no improvement).'}</div>` +
    `<div class="optsub">From ${how}.${(o.removed || []).length ? ' Removed: ' + esc(o.removed.join(', ')) + '.' : ''}</div>` +
    (steps.length ? `<ol class="optsteps">${steps.map(x => `<li>${esc(x)}</li>`).join('')}</ol>` : '') +
    (o.preview ? `<div class="optsub">Result of the new run</div><pre class="optprev">${esc(o.preview)}</pre>` : '') +
    `<div class="optbtns"><button id="opt-replace">Replace old</button><button class="ghost" id="opt-new">Save as new</button><button class="ghost" id="opt-more">Make even faster</button></div>`);
  document.querySelector('#modal-bg .modal').classList.add('wide');
  const busyBtns = on => ['opt-replace', 'opt-new', 'opt-more'].forEach(x => { $(x).disabled = on; });
  const decide = action => async () => {
    busyBtns(true); $('modal-msg').textContent = '';
    try {
      const got = await post(`/api/tasks/${tid}/optimize-decision`, {action});
      await reloadRecipes(); refresh();
      const name = esc(got.recipe ? got.recipe.name : o.name);
      modal(action === 'replace' ? 'Recipe replaced' : 'Saved as a new recipe', action === 'replace' ? `<b>${name}</b> now takes ${o.new_actions} actions: ${optCost(o.new)} per run.`
        : `<b>${name}</b> is under Saved Recipes (${o.new_actions} actions, ${optCost(o.new)} per run). <b>${esc(o.name)}</b> is unchanged.`);
    } catch (e) { $('modal-msg').textContent = e.message; busyBtns(false); }
  };
  $('opt-replace').onclick = decide('replace'); $('opt-new').onclick = decide('save_new');
  $('opt-more').onclick = async () => { closeModal(); startOptimize(o.recipe_id, null, tid); };
}
DO.review = d => optModal(d.id);
async function startOptimize(rid, btn, seed) {
  const t = await recipeTask(`/api/recipes/${rid}/optimize`, {max_steps: +$('steps').value || 40, decide: 'ask', ...(seed ? {seed_task_id: seed} : {})}, btn);
  if (t) { optRunning[rid] = t.id; renderRecipes(); }
}

// ---- Run multiple (POST /api/recipes/{id}/batch): the recipe runs N times in order, a variable changing on each run
const multi = {};
function mstate(r) {
  const v = (r.variables || [])[0];
  return multi[r.recipe_id] ||= {on: false, runs: 3, varName: v ? v.name : '', start: v && v.value !== '' ? +v.value : 1, step: 1, values: '', mode: v ? 'inc' : 'none'};
}
const listVals = m => m.values.split(',').map(x => x.trim()).filter(Boolean);
const multiRuns = m => m.mode === 'list' ? listVals(m).length : Math.max(0, Math.floor(+m.runs || 0));
const multiEst = r => { const n = multiRuns(mstate(r)), c = perRun(r); return `${plural(n, 'run')} × ${plural(c, 'credit')} = <b>${n * c} credits</b> (estimated)`; };
function multiPreview(m) {
  if (m.mode === 'none' || !m.varName) return 'Every run is the same.';
  const vals = m.mode === 'list' ? listVals(m) : Array.from({length: Math.min(multiRuns(m), 50)}, (_, k) => +m.start + k * (+m.step || 0));
  return vals.slice(0, 5).map((v, k) => `#${k + 1}: ${esc(m.varName)} = ${esc(v)}`).join(' · ') + (vals.length > 5 ? ' …' : '');
}
function multiHtml(r) {
  const m = mstate(r), vars = r.variables || [], id = esc(r.recipe_id), f = k => `data-id="${id}" data-k="${k}"`;
  const opt = (v, t) => `<option value="${v}" ${m.mode === v ? 'selected' : ''}>${t}</option>`;
  const found = vars.length ? `Found in this recipe: ${vars.map(v => `<b>${esc(v.name)}</b>${v.value !== '' ? ' = ' + esc(v.value) : ''}`).join(', ')}` : 'No variables found in this recipe: name one that appears in its task or addresses.';
  return `<div class="multi" data-do=""><label class="val"><input type="checkbox" ${m.on ? 'checked' : ''} data-ch="multi" ${f('on')}> Run multiple?</label>` + (m.on ? `<div class="mbody">` +
    `<label>Number of runs <input type="number" min="2" max="50" value="${esc(m.runs)}" ${m.mode === 'list' ? 'disabled' : ''} data-in="multi" ${f('runs')}></label>` +
    `<label>Variable <select data-ch="multi" ${f('mode')}>${opt('none', 'None (same run)')}${opt('inc', 'Start + increment')}${opt('list', 'List of values')}</select></label>` +
    (m.mode === 'none' ? '' : `<div class="mrow"><input class="mname" placeholder="name, e.g. page" aria-label="Variable name" value="${esc(m.varName)}" data-in="multi" ${f('varName')}>` +
      (m.mode === 'inc' ? `<span>=</span><input type="number" class="mnum" value="${esc(m.start)}" title="Starting value" data-in="multi" ${f('start')}><span>+</span><input type="number" class="mnum" value="${esc(m.step)}" title="Added on each run" data-in="multi" ${f('step')}>`
        : `<input class="mvals" placeholder="comma-separated, e.g. shoes, hats, bags" aria-label="Values" value="${esc(m.values)}" data-in="multi" ${f('values')}>`) + `</div>` +
      `<div class="mhint">${found}${!m.varName || vars.some(v => v.name === m.varName) ? '' : ` <span class="bad">${esc(m.varName)} isn't in its recorded steps, so only the task text changes.</span>`}</div>`) +
    `<div class="mhint" id="mprev-${id}">${multiPreview(m)}</div><div class="mest" id="mest-${id}">${multiEst(r)}</div>` +
    `<button id="mgo-${id}" data-do="startBatch" data-id="${id}" ${m.batch && m.batch.status === 'running' ? 'disabled' : ''}>Start ${multiRuns(m)} runs</button>` +
    (m.batch ? `<div class="mhint" id="mbat-${id}">${batchLine(m.batch)}</div>` : '') + `</div>` : '') + `</div>`;
}
IN.multi = el => {
  const r = rcp(el.dataset.id), m = mstate(r), id = r.recipe_id; m[el.dataset.k] = el.value;
  $('mest-' + id).innerHTML = multiEst(r); $('mprev-' + id).innerHTML = multiPreview(m); $('mgo-' + id).textContent = `Start ${multiRuns(m)} runs`;
};
CH.multi = el => { mstate(rcp(el.dataset.id))[el.dataset.k] = el.type === 'checkbox' ? el.checked : el.value; renderRecipes(); };
function batchLine(b) {
  const done = (b.tasks || []).filter(t => !LIVE.includes(t.status)).length;
  return b.status === 'running' ? `Running ${Math.min(done + 1, b.runs)} of ${b.runs}… <button class="ghost" data-do="stopBatch" data-id="${esc(b.id)}">Stop after this one</button>`
    : b.status === 'completed' ? `Done: ${b.runs} runs. See History.` : b.status === 'stopped' ? `Stopped after ${done} of ${b.runs}.` : `Stopped: ${esc(b.error || 'an error')}`;
}
DO.stopBatch = async (d, el) => { el.disabled = true; try { await post(`/api/batches/${d.id}/stop`); } catch (e) { oops(e); } };
DO.startBatch = async (d, el) => {
  const r = rcp(d.id), m = mstate(r), n = multiRuns(m);
  if (needChrome(r)) return;
  if (n > 50 || n < (m.mode === 'list' ? 1 : 2)) return oops(new Error(m.mode === 'list' ? 'Give 1 to 50 values, separated by commas.' : 'Number of runs: 2 to 50.'));
  const body = {runs: n};
  if (m.mode !== 'none') {
    if (!/^[A-Za-z_][\w-]{0,30}$/.test(m.varName)) return oops(new Error('Name the variable (letters, digits, _), e.g. page.'));
    body.variable = m.varName.trim();
    if (m.mode === 'inc') { body.start = +m.start; body.step = +m.step || 0; } else body.values = listVals(m);
  }
  if (!await ask('Run it several times?', `<b>${esc((r.name || r.task).slice(0, 60))}</b> runs ${plural(n, 'time')}, one after another. Estimated ${n * perRun(r)} credits.`, `Start ${n} runs`)) return;
  try { m.batch = await post(`/api/recipes/${d.id}/batch`, body); sel = m.batch.task_ids[0]; renderRecipes(); refresh(); pollBatch(d.id); } catch (e) { oops(e); }
};
async function pollBatch(rid) {
  const m = multi[rid];
  try { m.batch = await api('/api/batches/' + m.batch.id); } catch (e) { return; }
  if ($('mbat-' + rid)) setHtml($('mbat-' + rid), batchLine(m.batch));
  if (m.batch.status === 'running') setTimeout(() => pollBatch(rid), 3000); else reloadRecipes();
}

// ---- History: a recipe's runs sit under one card; otherwise a session's first task is the row and its follow-ups
// nest under it (open while one of them is selected)
const openGroups = new Set(), stopping = new Set();
const recipeName = t => (rcp(t.recipe_id) || {}).name || t.recipe_name || 'Recipe';
function doneStats(t) {
  const st = t.steps || t.step || 0, sec = t.started && t.finished ? Math.round(t.finished - t.started) : null;
  return (st ? ` · ${plural(st, 'step')}` : '') + (sec != null ? ` · ${sec}s` : '');
}
function histRow(t, {child, sid, active, ups = 0, left, endSid, run} = {}) {
  const live = LIVE.includes(t.status), id = esc(t.id), b = t.batch;
  const acts = (t.optimize && t.optimize.decide === 'ask' && ['pending', 'none'].includes(t.optimize.status) ? `<button class="hsave" type="button" data-do="review" data-id="${id}">Review faster way</button>` : '') +
    (live ? `<button class="hstop" type="button" data-do="stop" data-id="${id}">${stopping.has(t.id) ? 'Stopping…' : 'Stop'}</button>`
      : `<button class="hdel" type="button" title="${ups ? `Delete this task and its ${plural(ups, 'follow-up')}` : 'Delete this task'}" data-do="delTask" data-id="${id}" data-ups="${ups}">Delete</button>`) +
    (endSid ? `<button class="hend" type="button" title="End this session: deletes its memory, screenshots and files" data-do="endSession" data-id="${esc(endSid)}">End session</button>` : '');
  const n = acts.split('<button').length - 1;
  return `<div class="item ${child ? 'child' : ''} ${run ? 'rcrun' : ''} ${t.id === sel ? 'sel' : ''} ${n > 2 ? 'acts3' : n > 1 ? 'acts2' : ''}" data-do="pick" data-id="${id}"><div class="hact">${acts}</div>` +
    `<div class="t" title="${esc(t.task)}">${run ? `Run #${t.run_number}` : esc(t.task)}</div><span class="badge ${esc(t.status)}">${esc(t.status)}</span> ` +
    (t.deviation && !live ? `<span class="badge paused" title="${esc(t.deviation.message)}">${DEVIATION[t.deviation.outcome] || 'check answer'}</span> ` : '') +
    (t.control && t.control.state === 'paused' ? '<span class="badge paused">needs you</span> ' : '') + (child ? '' : `<span class="badge kind">${KIND[t.browser] || ''}</span> `) +
    (sid ? `<span class="badge ${active ? 'active' : 'ended'}" title="Session ${esc(sid.slice(0, 6))}. ${active ? 'Kept: your next task in this session continues with full memory and files' : 'Ended: continuing it starts from a summary of its tasks'}">${active ? 'Active' + (left ? ' · ' + leftText(left) + ' left' : '') : 'Ended'}</span> ` : '') +
    `<span class="meta">${ago(t.created)}${t.status === 'completed' ? doneStats(t) : ''}${b ? ` · ${b.index} of ${b.of}` + (b.variable ? ` · ${esc(b.variable)} = ${esc(b.value)}` : '') : ''}</span></div>`;
}
function histHtml(list) {
  const groups = [], by = {};  // newest first; a group sits where its newest task is
  for (const t of list) {
    const k = t.recipe_id && t.run_number ? 'rcp:' + t.recipe_id : t.group || t.session_id;
    if (!k) { groups.push([t]); continue; }
    if (!by[k]) { groups.push(by[k] = []); by[k].key = k; }
    by[k].push(t);
  }
  return groups.map(g => {
    const k = g.key || '', busy = x => x.some(t => LIVE.includes(t.status)) ? ' <span class="badge running">running</span>' : '';
    if (k.startsWith('rcp:')) {
      if (g.some(t => t.id === sel)) openGroups.add(k);
      const open = openGroups.has(k);
      return `<div class="item rcgroup" data-do="group" data-id="${esc(k)}"><div class="t rt"><span class="badge recipe">&#9654; Recipe</span> ${esc(recipeName(g[0]))}</div>` +
        `<span class="meta">${open ? '▾' : '▸'} ${plural(g.length, 'run')} · last ${ago(Math.max(...g.map(t => t.created || 0)))}</span>${busy(g)}</div>` +
        (open ? g.map(t => histRow(t, {child: true, run: true})).join('') : '');
    }
    const endSid = (g.find(t => t.session_open && t.session_id) || {}).session_id, first = g[g.length - 1], ups = g.slice(0, -1).reverse();
    const row = histRow(first, {sid: k, active: !!endSid, ups: ups.length, left: Math.max(...g.map(t => t.session_keep_left || 0)), endSid});
    if (!ups.length) return row;
    if (ups.some(t => t.id === sel)) openGroups.add(k);
    const open = openGroups.has(k);
    return row + `<div class="fu" data-do="group" data-id="${esc(k)}">${open ? '▾' : '▸'} ${plural(ups.length, 'follow-up')}${busy(ups)}</div>` + (open ? ups.map(t => histRow(t, {child: true})).join('') : '');
  }).join('');
}
DO.group = d => { openGroups.has(d.id) ? openGroups.delete(d.id) : openGroups.add(d.id); renderList(); };
DO.pick = async d => {
  sel = d.id;
  const t = tasks.find(x => x.id === d.id), sid = t && t.session_id;
  if (t && t.browser && !fits(t.browser)) { $('bw').value = t.browser; bwState(); }
  if (sid && sid !== curSession) {
    const s = await api('/api/sessions/' + sid).catch(() => null);
    if (s && s.open) { curSession = sid; endedSession = null; sessInfo = s; sessAt = Date.now(); } else { curSession = null; endedSession = sid; endedKind = t.browser; sessInfo = null; }
  }
  refresh();
};
DO.stop = async (d, el) => {
  if (stopping.has(d.id)) return;
  stopping.add(d.id); el.textContent = 'Stopping…'; el.disabled = true;
  try { await post(`/api/tasks/${d.id}/stop`); } catch (e) { oops(e, 'Could not stop the task'); }
  stopping.delete(d.id); refresh();
};
async function sessionGone() { if (curSession && !(await api('/api/sessions/' + curSession).catch(() => null))) { curSession = endedSession = null; sessInfo = null; } }
function drop(ids) { if (ids.includes(sel)) { sel = null; shown = null; stopStream(); showEmpty(); } if (ids.length) endedSession = null; }
DO.delTask = async d => {
  if (+d.ups && !await ask('Delete this task?', `Its ${plural(+d.ups, 'follow-up')} ${+d.ups === 1 ? 'is' : 'are'} deleted too. The session ends and its files are deleted.`, 'Delete')) return;
  let r;
  try { r = await api('/api/tasks/' + d.id, {method: 'DELETE'}); } catch (e) { return oops(e, 'Could not delete the task'); }
  drop(r.deleted || [d.id]); await sessionGone(); refresh();
};
// Clear history deletes the finished tasks listed here one by one, so tasks run on the website are never touched
$('clear').onclick = async () => {
  const done = tasks.filter(t => !LIVE.includes(t.status));
  if (!done.length || !await ask('Clear the history?', 'The finished tasks listed here are deleted and their sessions end. Running tasks, your recipes and tasks you ran on the website are kept.', 'Clear history')) return;
  $('clear').disabled = true; $('clear').textContent = 'Clearing…';
  const gone = new Set(), bad = [];
  for (const t of done) {
    if (gone.has(t.id)) continue;
    try { for (const x of (await api('/api/tasks/' + t.id, {method: 'DELETE'})).deleted || [t.id]) gone.add(x); }
    catch (e) { if (e.status === 404) gone.add(t.id); else { bad.push(e); if (e.status === 401 || !e.status) break; } }
  }
  $('clear').disabled = false; $('clear').textContent = 'Clear history';
  drop([...gone]); await sessionGone(); refresh();
  const left = done.filter(t => !gone.has(t.id)).length;
  if (bad.length) oops(new Error(`${plural(left, 'task')} could not be deleted: ${bad[0].message}`), 'History was not fully cleared');
};
function renderList() { setHtml($('list'), tasks.length ? histHtml(tasks) : '<div class="empty">No tasks yet.</div>'); }

// ---- the selected task. In your own Chrome you see the browser itself; one on our servers shows here, with Take control
function build(t) {
  const mine = t.browser === 'desktop';
  $('detail').innerHTML = `<h2 id="d-task"></h2><div class="meta" id="d-meta"></div><div class="capalert" id="d-capalert"></div><div id="d-alert"></div>` +
    (mine ? '' : `<div class="viewer"><div class="bar"><span class="dot" id="d-dot"></span><span class="url" id="d-url"></span><span class="baracts"><span class="livebadge" id="d-live"></span><span id="d-ctl"></span></span></div>
      <div class="banner" id="d-banner"></div><div class="screen" id="d-screen" tabindex="0"><span id="d-ph">The browser appears here once the agent opens a page.</span><img id="d-img" alt="Live view of the agent's browser" style="display:none"></div></div>`) +
    `<div class="outlabel">Results and Agent Response:</div><div id="d-out"></div>
    <div class="outlabel">Agent output:</div><div class="logwrap"><div class="box log" id="log" style="max-height:40vh;overflow:auto"></div><button class="ghost copy" data-do="copyOut" data-k="log">Copy</button></div>`;
  $('detail').dataset.id = t.id; $('detail').classList.add('has-task'); lastFrame = -1;
  if (!mine) wireScreen(t.id);
  if (matchMedia('(max-width:760px)').matches) $('detail').scrollIntoView({block: 'start'});  // it opens above the lists
}
const built = id => $('detail').dataset.id === id;
let outText = {}, outputs = [];
DO.copyOut = (d, el) => copyText(el, outText[d.k] || '', 'Copy');
function resultHtml(t) {
  const live = LIVE.includes(t.status), id = esc(t.id);
  let out = (t.result ? `<div class="box outbox md">${renderMd(t.result)}<button class="ghost copy" data-do="copyOut" data-k="result">Copy</button></div>` : '') +
    (t.error ? `<div class="box err outbox">${linkify(t.error)}<button class="ghost copy" data-do="copyOut" data-k="error">Copy</button></div>` : '');
  if (t.deviation && t.deviation.message && !`${t.result || ''}${t.error || ''}`.includes(t.deviation.message)) out += `<div class="box">${esc(t.deviation.message)}</div>`;
  outputs = t.outputs || [];
  if (outputs.length) out += `<div class="box"><div style="margin-bottom:8px"><b>Files the agent made</b></div><div class="ofiles">` + outputs.map((f, i) =>
    `<div class="ofile">${/\.(png|jpe?g|webp|gif|bmp|svg)$/i.test(f.name) ? `<img data-of="${i}" alt="${esc(f.name)}">` : ''}<span>${esc(f.name)} (${f.size >= 1048576 ? (f.size / 1048576).toFixed(1) + ' MB' : Math.max(1, Math.round(f.size / 1024)) + ' KB'})</span>` +
    `<button class="ghost" data-do="download" data-i="${i}">Download</button></div>`).join('') + `</div></div>`;
  if (live) return out || `<div class="outwait">${t.browser === 'desktop' ? 'Working on it in your Chrome window…' : 'The answer appears here when the agent finishes.'}</div>`;
  const sec = t.started && t.finished ? Math.round(t.finished - t.started) : null;
  out = (out || '<div class="outwait">No answer.</div>') + `<div class="box totbar"><span class="chip">Steps <b>${t.steps || t.step || 0}</b></span>${sec != null ? `<span class="chip">Time <b>${sec}s</b></span>` : ''}${t.credits_used != null ? `<span class="chip cr">Credits used <b>${t.credits_used.toLocaleString()}</b></span>` : ''}</div>`;
  if (t.status === 'completed' && t.recipe_id && t.run_number) {
    if (updatedRecipe.has(t.id) || t.updated_recipe_id) return out + `<div class="box wfsave saved">Recipe updated with this run's steps.</div>`;
    if (barHidden.has(t.id)) return out;
    return out + `<div class="box wfsave runbar"><button class="cta" data-do="updateRecipe" data-id="${id}" ${t.can_update_recipe && !(t.replay && t.replay.complete) ? 'title="Replace the recipe\'s steps with this run\'s"' : 'disabled title="This run repeated the recipe\'s own steps: the recipe is already up to date"'}>Update Recipe</button>` +
      `<button class="ghost" data-do="runWithAgent" title="Run the same task again with the agent doing it from scratch (no replay)">Run with Agent</button><button class="ghost" data-do="hideBar" data-id="${id}" title="Keep the recipe as it is">Do not save</button></div>`;
  }
  if (savedRecipe.has(t.id) || t.saved_recipe_id) return out + `<div class="box wfsave saved">Saved under Saved Recipes.</div>`;
  if (t.can_save_recipe) out += `<div class="box wfsave"><button class="cta" data-do="saveRecipe" data-id="${id}">Save as recipe</button><span>Run it again in one click. With Use replay steps on, it repeats these steps; off, the agent does the task afresh.</span></div>`;
  else if (t.recipe_blocked === 'secret') out += `<div class="box wfsave">Not kept as a recipe: it may have typed a password, card number or one-time code.</div>`;
  return out;
}
function totals(t) {
  const k = t.tokens || {input: 0, output: 0}, n = x => (x || 0).toLocaleString();
  return `\n\n— totals —\nTotal steps: ${t.steps || t.step || 0}` + (t.credits_used != null ? `\nCredits used: ${n(t.credits_used)}` : '') +
    ((k.input || 0) + (k.output || 0) ? `\nTotal tokens: ${n(k.input + k.output)}\nInput tokens: ${n(k.input)}\nOutput tokens: ${n(k.output)}` : '');
}
function show(t) {
  if (!t) return;
  shown = t;
  if (!built(t.id)) build(t);
  const live = LIVE.includes(t.status), on = t.status === 'running', mine = t.browser === 'desktop', id = esc(t.id);
  const c = on && t.control || {}, st = c.state || null, paused = st === 'paused';
  $('d-task').textContent = t.recipe_id && t.run_number ? `${recipeName(t)} · Run #${t.run_number}: "${t.task}"` : t.task;
  const sec = t.started ? ` · ${((t.finished || Date.now() / 1000) - t.started).toFixed(0)}s` : '';
  setHtml($('d-meta'), `<span class="badge ${esc(t.status)}">${esc(t.status)}</span> <span class="badge kind">${KIND[t.browser] || ''}</span> · step ${t.step || t.steps || 0} of ${t.max_steps}${sec}${t.success === false ? ' · agent reports unfinished' : ''}` +
    (t.browser_switch ? ` · <span title="${esc(t.browser_switch.why)}">Stealth from step ${t.browser_switch.at_step + 1} (${esc(t.browser_switch.why)})</span>` : '') +
    (live ? `<button class="stop" data-do="stop" data-id="${id}">${stopping.has(t.id) ? 'Stopping…' : 'Stop'}</button>` : '') +
    (on && mine && !st ? `<button class="ghost" data-do="control" data-id="${id}" data-a="take" title="Pause the agent and use the page yourself">Pause agent</button>` : ''));
  setHtml($('d-alert'), !mine ? '' : paused ? `<div class="box alert">${esc(c.reason || 'The agent is paused.')} Finish it in the Chrome window, then <button data-do="control" data-id="${id}" data-a="resume">Resume</button></div>`
    : st === 'pausing' ? '<div class="box alert">Pausing the agent…</div>' : st === 'solving' ? `<div class="box alert">Waiting while a ${esc(c.vendor || 'CAPTCHA')} is solved.</div>` : '');
  if (!mine) showLive(t, on, c, st);
  outText = {result: t.result || '', error: t.error || ''};
  if (setHtml($('d-out'), resultHtml(t))) for (const img of $('d-out').querySelectorAll('img[data-of]'))
    fileUrl(t.id, outputs[+img.dataset.of].name).then(u => { img.src = u; }).catch(() => img.remove());
  const log = $('log'), atBottom = log.scrollHeight - log.scrollTop - log.clientHeight < 40;
  const text = ((t.log || []).length ? t.log.map(l => l.msg).join('\n') : t.status === 'queued' ? 'Waiting for the previous task to finish…' : 'Waiting for the first step…') +
    (t.transcript && t.transcript.length ? '\n\n— what the model did —\n' + t.transcript.join('\n') : '') + (live ? '' : totals(t));
  if (log.textContent !== text) { log.textContent = text; if (atBottom) log.scrollTop = 1e9; }
  outText.log = text;
}
// files go through fetch so the side panel's key header goes along (a plain link would not carry it)
const blobs = {};
const fileUrl = (tid, name) => blobs[tid + '/' + name] ||= fetch(`${B}/api/tasks/${tid}/files/${name.split('/').map(encodeURIComponent).join('/')}`, {headers: hdrs()})
  .then(r => r.ok ? r.blob() : Promise.reject(new Error('HTTP ' + r.status))).then(b => URL.createObjectURL(b)).catch(e => { delete blobs[tid + '/' + name]; throw e; });
DO.download = async d => {
  const f = outputs[+d.i];
  try { const a = Object.assign(document.createElement('a'), {href: await fileUrl(shown.id, f.name), download: f.name.split('/').pop()}); document.body.append(a); a.click(); a.remove(); }
  catch (e) { oops(e, 'Could not download the file'); }
};

// ---- live view and Take control, for a browser on our servers
let inControl = null, lastFrame = -1, frameUrl = null, sendChain = Promise.resolve(), textBuf = '', textTimer = null, lastMove = 0, streamCtl = null, streamFor = null, fastTimer = null;
const KEYS = new Set(['Enter','Tab','Backspace','Delete','Escape','ArrowLeft','ArrowUp','ArrowRight','ArrowDown','Home','End','PageUp','PageDown']);
DO.control = async (d, el) => {
  el.disabled = true;
  try { await post(`/api/tasks/${d.id}/control`, {action: d.a}); } catch (e) { oops(e, d.a === 'take' ? 'Could not pause the agent' : 'Could not resume the agent'); }
  refresh();
};
DO.stealth = async (d, el) => {  // the same task again, in the browser that solves CAPTCHAs
  const task = shown.task;
  if (!await ask('Switch to Stealth?', 'This task stops and starts again in Stealth, which costs 4 credits per step.', 'Switch to Stealth')) return;
  await DO.stop(d, el);
  $('bw').value = 'cloud'; curSession = endedSession = null; sessInfo = null; $('task').value = task; taskPh(); bwState(); $('run').click();
};
function showLive(t, on, c, st) {
  const paused = st === 'paused', waited = c.since ? ` (${Math.round(Date.now() / 1000 - c.since)}s)` : '', cap = paused && c.captcha && t.browser === 'local' ? c.captcha : null, id = esc(t.id);
  $('d-dot').className = 'dot' + (on ? ' on' : '');
  $('d-live').textContent = on ? '● Live' : ''; $('d-live').className = 'livebadge on';
  $('d-url').textContent = t.page ? (t.page.title ? t.page.title + ' — ' : '') + t.page.url : on ? 'Starting the browser…' : '';
  setHtml($('d-ctl'), !on ? '' : paused ? `<button class="ctl resume" data-do="control" data-id="${id}" data-a="resume">Resume agent</button>` : st === 'pausing' ? '<button class="ctl wait" disabled>Pausing…</button>'
    : `<button class="ctl take" data-do="control" data-id="${id}" data-a="take" title="Pause the agent and use the browser yourself, e.g. to solve a CAPTCHA">Take control</button>`);
  setHtml($('d-capalert'), cap ? `<div class="head">Please verify in the browser below and press Resume agent, or switch to Stealth and try again.</div><div class="why">The page shows a ${esc(cap)}. The Datacenter browser can't solve it by itself; Stealth solves CAPTCHAs automatically.</div>` +
    `<div class="acts"><button class="resume" data-do="control" data-id="${id}" data-a="resume">Resume agent</button>${cfg.cloud_browser ? `<button class="stealth" data-do="stealth" data-id="${id}">Switch to Stealth and try again</button>` : ''}</div>` : '');
  $('d-capalert').classList.toggle('on', !!cap);
  $('d-banner').classList.toggle('on', !!st && !cap);
  $('d-banner').textContent = st === 'pausing' ? 'Pausing the agent… (a browser action already running finishes first)' : st === 'solving' ? `The browser is solving a ${c.vendor || 'CAPTCHA'} by itself; the agent waits${waited}.`
    : paused ? `${c.reason || 'You have control.'} Click, drag, scroll and type in the picture below. The agent waits up to ${cfg.pause_minutes || 10} min${waited}.` : '';
  $('d-screen').classList.toggle('control', paused);
  inControl = paused ? t.id : null;
  if (inControl && streamFor !== t.id) { stopStream(); streamFrames(t.id); } else if (!inControl) stopStream();
  if (!inControl && t.frame_n && t.frame_n !== lastFrame) pollFrame(t.id);
}
function sendEvents(id, events) { sendChain = sendChain.then(() => post(`/api/tasks/${id}/input`, {events})).catch(e => console.warn('input', e.message)); }
function flushText(id) { clearTimeout(textTimer); textTimer = null; if (textBuf) { sendEvents(id, [{type: 'text', text: textBuf}]); textBuf = ''; } }
function pagePoint(e) {
  const img = $('d-img'), r = img.getBoundingClientRect();
  if (!img.naturalWidth || !r.width) return null;
  return {x: Math.round((e.clientX - r.left) * img.naturalWidth / r.width), y: Math.round((e.clientY - r.top) * img.naturalHeight / r.height)};
}
function wireScreen(id) {
  const scr = $('d-screen'), on = () => inControl === id;
  scr.addEventListener('pointerdown', e => { const p = on() && pagePoint(e); if (!p) return; e.preventDefault(); scr.focus(); scr.setPointerCapture(e.pointerId); flushText(id); sendEvents(id, [{type: 'move', ...p}, {type: 'down', ...p}]); });
  scr.addEventListener('pointermove', e => { if (!on() || !e.buttons || Date.now() - lastMove < 40) return; lastMove = Date.now(); const p = pagePoint(e); if (p) sendEvents(id, [{type: 'move', buttons: 1, ...p}]); });
  scr.addEventListener('pointerup', e => { const p = on() && pagePoint(e); if (p) sendEvents(id, [{type: 'up', ...p}]); });
  scr.addEventListener('wheel', e => { if (!on()) return; e.preventDefault(); sendEvents(id, [{type: 'scroll', ...(pagePoint(e) || {x: 700, y: 380}), dx: e.deltaX, dy: e.deltaY}]); }, {passive: false});
  scr.addEventListener('keydown', e => {
    if (!on() || e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key.length === 1) { e.preventDefault(); textBuf += e.key; clearTimeout(textTimer); textTimer = setTimeout(() => flushText(id), 80); }
    else if (KEYS.has(e.key)) { e.preventDefault(); flushText(id); sendEvents(id, [{type: 'key', key: e.key, modifiers: e.shiftKey ? 8 : 0}]); }
  });
  scr.addEventListener('paste', e => { if (!on()) return; e.preventDefault(); flushText(id); sendEvents(id, [{type: 'text', text: e.clipboardData.getData('text')}]); });
}
async function pollFrame(id) {
  const r = await fetch(`${B}/api/tasks/${id}/frame?since=${lastFrame}`, {headers: hdrs()}).catch(() => null);
  if (!r || r.status !== 200 || !built(id)) return;
  lastFrame = +(r.headers.get('X-Frame-N') || lastFrame);
  setFrame(await r.blob());
}
function setFrame(blob) {
  const img = $('d-img'); if (!img) return;
  const old = frameUrl; frameUrl = URL.createObjectURL(blob);
  img.onload = () => { $('d-screen').style.aspectRatio = img.naturalWidth + '/' + img.naturalHeight; if (old) URL.revokeObjectURL(old); };
  img.src = frameUrl; img.style.display = ''; $('d-ph').style.display = 'none';
}
function stopStream() { if (streamCtl) streamCtl.abort(); streamCtl = null; streamFor = null; clearInterval(fastTimer); fastTimer = null; }
async function streamFrames(id) {  // while you are in control: every frame as Chrome paints it (polling if that fails)
  const ctl = streamCtl = new AbortController(); streamFor = id;
  try {
    const r = await fetch(`${B}/api/tasks/${id}/stream`, {headers: hdrs(), signal: ctl.signal});
    if (!r.ok || !r.body) throw new Error('HTTP ' + r.status);
    const reader = r.body.getReader();
    for (let buf = new Uint8Array(0);;) {
      const {value, done} = await reader.read();
      if (done) break;
      const nb = new Uint8Array(buf.length + value.length); nb.set(buf); nb.set(value, buf.length); buf = nb;
      let latest = null;
      while (buf.length >= 4) {  // 4 bytes of length, then a JPEG
        const len = (buf[0] << 24 | buf[1] << 16 | buf[2] << 8 | buf[3]) >>> 0;
        if (buf.length < 4 + len) break;
        latest = buf.slice(4, 4 + len); buf = buf.slice(4 + len);
      }
      if (latest && built(id)) setFrame(new Blob([latest], {type: 'image/jpeg'}));
    }
  } catch (e) { if (ctl.signal.aborted) return; }
  if (streamCtl === ctl && inControl === id) fastTimer = setInterval(() => inControl && pollFrame(inControl), 200);
}

// ---- one listener for every button in the lists, the task view and the pop-ups: the innermost data-do wins
document.addEventListener('click', e => {
  const el = e.target.closest('[data-do]'), f = el && DO[el.dataset.do];
  if (f && !el.disabled) f(el.dataset, el);
});
document.addEventListener('change', e => { const f = CH[e.target.dataset.ch]; if (f) f(e.target); });
document.addEventListener('input', e => { const f = IN[e.target.dataset.in]; if (f) f(e.target); });

// ---- refresh: session, History (this computer's tasks and the ones started here) and the selected task
let busy = false, wasBusy = false, seq = 0;
async function refresh() {
  const me = ++seq;
  if (curSession) {
    const sid = curSession, s = await api('/api/sessions/' + sid).catch(e => e.status === 404 ? null : sessInfo);
    if (sid === curSession) { if (s && s.open) { sessInfo = s; sessAt = Date.now(); } else { endedKind = (sessInfo || shown || {}).browser || 'desktop'; endedSession = sid; curSession = null; sessInfo = null; } }
  }
  renderSession();
  try {
    const got = (await api('/api/tasks')).filter(t => t.browser === 'desktop' || t.source === 'launcher');
    if (me !== seq) return;  // a newer refresh is on its way
    tasks = got; $('hist-count').textContent = tasks.length ? `(${tasks.length})` : ''; renderList(); checkOptimize();
  } catch (e) { setHtml($('list'), `<div class="empty">${esc(e.message)}</div>`); }
  busy = tasks.some(t => LIVE.includes(t.status));
  if (wasBusy && !busy) { balance(); loadRecipes(true).catch(() => {}); } else loadRecipes();
  wasBusy = busy;
  const id = sel;
  if (id) {
    const row = tasks.find(x => x.id === id), t = await api('/api/tasks/' + id).catch(() => null);
    if (t && sel === id) show({can_save_recipe: row && row.can_save_recipe, can_update_recipe: row && row.can_update_recipe, ...t});
  }
}
// every second while a task runs, else every 5 seconds
(async function loop() { await refresh().catch(e => console.warn(e)); setTimeout(loop, busy ? 1000 : 5000); })();
(async () => { await status(); showEmptyOnce(); while (!await loadConfig()) await new Promise(r => setTimeout(r, 3000)); bwState(); balance(); })();
function showEmptyOnce() { if (!sel) showEmpty(); }
setInterval(status, 3000);
// live while a task runs (it is charged step by step), else every 20 s
setInterval(() => { if (Date.now() - balAt > (busy ? 2500 : 20000)) balance(); }, 1000);
renderHistBox(); taskPh(); $('task').focus();
