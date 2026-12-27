const $ = id => document.getElementById(id);
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const ago = t => t ? new Date(t * 1000).toLocaleTimeString() : '';
const LIVE = ['queued', 'running', 'paused'];
// The page works like the web agent's: the selected task (sel), the session the next task continues (curSession, or
// endedSession when its browser closed: the next task continues it from a summary), History grouped by session.
let sel = null, curSession = null, endedSession = null, sessInfo = null, connected = false;
// In the Chrome side panel the page is an extension page: config.js (written by the launcher each run) gives the
// panel's address and its per-run key, sent as a header instead of the cookie. In a normal tab both are empty.
// Extension pages refuse inline handlers (onclick="..."), so clicks are wired below with data-* attributes.
const A = window.ARBIT || {};
const B = A.base || '';
const hdrs = () => ({'X-Arbit-Panel': '1', ...(A.key ? {'X-Arbit-Panel-Key': A.key} : {})});
async function api(path, opts = {}) {
  const r = await fetch(B + path, {...opts, headers: {...hdrs(), ...(opts.body ? {'Content-Type': 'application/json'} : {})}});
  const j = await r.json().catch(() => ({}));
  if (!r.ok) { const d = j.detail; throw new Error((d && d.message) || (typeof d === 'string' ? d : '') || ('HTTP ' + r.status)); }
  return j;
}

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
    connected = s.connected && s.browser;
    $('auto').checked = !!s.autostart; $('suggest').style.display = s.asked ? 'none' : '';
  } catch (e) { $('conn').textContent = 'launcher stopped'; $('conn').className = 'pill2 off'; connected = false; }
  $('run').disabled = !connected || running;
}
async function setAuto(on) {
  try { await api('/local/autostart', {method: 'POST', body: JSON.stringify({enabled: on})}); }
  catch (e) { alert(e.message); }
  status();
}
$('auto').onchange = () => setAuto($('auto').checked);
$('autoyes').onclick = () => setAuto(true);
$('autono').onclick = () => setAuto(false);

// ---- the task box: Enter runs, Shift+Enter adds a line
const taskPh = () => $('taskwrap').classList.toggle('filled', !!$('task').value);
$('task').addEventListener('input', taskPh);
$('task').addEventListener('keydown', e => {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (!$('run').disabled) $('run').click(); }
});
$('files').onchange = () => { $('filenames').textContent = [...$('files').files].map(f => f.name).join(', '); };
const asDataUrl = f => new Promise((ok, bad) => { const r = new FileReader(); r.onload = () => ok(r.result); r.onerror = () => bad(r.error); r.readAsDataURL(f); });

// ---- Run. With Keep the session on, the task continues the current session (a busy one queues it as a follow-up),
// or the ended one it was picked from, or starts a new session.
let running = false;
$('run').onclick = async () => {
  const task = $('task').value.trim(); $('formerr').textContent = '';
  if (!task) { $('task').focus(); return; }
  const keep = $('keep').checked;
  running = true; $('run').disabled = true;
  try {
    const files = await Promise.all([...$('files').files].map(async f => ({name: f.name, data: await asDataUrl(f)})));
    const send = (sid, from) => api('/api/tasks', {method: 'POST', body: JSON.stringify({task, max_steps: +$('steps').value || 25,
      browser: 'desktop', ...(files.length ? {files} : {}),
      ...(keep ? (sid ? {session_id: sid} : from ? {continue_from: from} : {new_session: true}) : {})})});
    let t;
    try { t = await send(curSession, curSession ? null : endedSession); }
    catch (e) {  // its browser closed meanwhile: continue it in a new browser with its earlier tasks as context
      if (!(keep && curSession && /session has ended/.test(e.message))) throw e;
      const from = curSession; curSession = null; t = await send(null, from);
    }
    if (t.session_id) curSession = t.session_id;
    endedSession = null; sel = t.id;
    $('task').value = ''; taskPh(); $('files').value = ''; $('filenames').textContent = '';
  } catch (e) { $('formerr').textContent = e.message; }
  running = false; $('run').disabled = !connected;
  refresh();
};

// ---- the session box
function renderSession() {
  const on = $('keep').checked && curSession && sessInfo && sessInfo.open;
  const ended = !on && $('keep').checked && endedSession;
  $('sess').style.display = on || ended ? 'flex' : 'none';
  $('task').placeholder = on || ended ? 'Follow-up: the agent continues and remembers the earlier tasks.' : '';
  $('taskwrap').classList.toggle('fumode', !!(on || ended));
  $('sess-end').style.display = on ? '' : 'none';
  if (ended) $('sess-text').textContent = `Ended session ${endedSession.slice(0, 6)}`;
  if (!on) return;
  const n = (sessInfo.tasks || []).length;
  $('sess-text').textContent = `Session ${curSession.slice(0, 6)} · ${n} task${n === 1 ? '' : 's'}` + (sessInfo.busy ? ' · working' : '');
}
$('keep').onchange = () => { if (!$('keep').checked) curSession = endedSession = null; renderSession(); };
$('sess-fresh').onclick = async () => {
  const sid = curSession;
  curSession = endedSession = null; sessInfo = null; renderSession();
  if (sid) await api('/api/sessions/' + sid + '/release', {method: 'POST'}).catch(() => {});
  refresh();
};
$('sess-end').onclick = async () => {
  if (!curSession) return;
  if (!confirm("End session deletes the agent's memory of this session and its files. Its tasks stay in History, but continuing one later starts from a short summary.\n\nEnd this session?")) return;
  await api('/api/sessions/' + curSession, {method: 'DELETE'}).catch(() => {});
  curSession = endedSession = null; sessInfo = null; renderSession(); refresh();
};

// ---- History: a session's first task is the row, its follow-ups nest under it behind "▸ N follow-ups" (open while
// one of them is selected). Click a task to see it and continue its session; × deletes it (and its follow-ups).
const openGroups = new Set();
function doneStats(t) {
  const st = t.steps || t.step || 0, sec = t.started && t.finished ? Math.round(t.finished - t.started) : null;
  return (st ? ` · ${st} step${st === 1 ? '' : 's'}` : '') + (sec != null ? ` · ${sec}s` : '');
}
function histRow(t, child, sid, active, ups = 0) {
  const live = LIVE.includes(t.status);
  return `<div class="item ${child ? 'child' : ''} ${t.id === sel ? 'sel' : ''}" data-pick="${esc(t.id)}">` +
    (live ? '' : `<button class="del" type="button" data-del="${esc(t.id)}" data-ups="${ups}" title="${ups ? `Delete this task and its ${ups} follow-up${ups === 1 ? '' : 's'}` : 'Delete this task'}" aria-label="Delete">&times;</button>`) +
    `<div class="t" title="${esc(t.task)}">${esc(t.task)}</div><span class="badge ${esc(t.status)}">${esc(t.status)}</span> ` +
    (t.control && t.control.state === 'paused' ? '<span class="badge paused">needs you</span> ' : '') +
    (sid ? `<span class="badge sid">session ${esc(sid.slice(0, 6))}</span> <span class="badge ${active ? 'active' : 'ended'}" title="${active ? 'Kept: your next task in this session continues with full memory and files' : 'Ended: continuing it starts from a summary of its tasks'}">${active ? 'Active' : 'Ended'}</span> ` : '') +
    `<span class="meta">${ago(t.created)}${t.status === 'completed' ? doneStats(t) : ''}</span></div>`;
}
function histHtml(list) {
  const groups = [], by = {};  // newest first; a session sits where its newest task is
  for (const t of list) {
    const gid = t.group || t.session_id;
    if (!gid) { groups.push([t]); continue; }
    if (!by[gid]) groups.push(by[gid] = []);
    by[gid].push(t);
  }
  return groups.map(g => {
    if (g.length === 1) return histRow(g[0], false, g[0].session_id, g[0].session_open);
    const first = g[g.length - 1], ups = g.slice(0, -1).reverse(), sid = first.group || first.session_id;
    if (ups.some(t => t.id === sel)) openGroups.add(sid);
    const open = openGroups.has(sid), busy = ups.some(t => LIVE.includes(t.status));
    return histRow(first, false, sid, g.some(t => t.session_open), ups.length) +
      `<div class="fu" data-group="${esc(sid)}">${open ? '▾' : '▸'} ${ups.length} follow-up${ups.length === 1 ? '' : 's'}${busy ? ' <span class="badge running">running</span>' : ''}</div>` +
      (open ? ups.map(t => histRow(t, true)).join('') : '');
  }).join('');
}
let tasks = [];
$('list').addEventListener('click', async e => {
  const del = e.target.closest('[data-del]'), grp = e.target.closest('[data-group]'), row = e.target.closest('[data-pick]');
  if (del) { e.stopPropagation(); return delTask(del.dataset.del, +del.dataset.ups); }
  if (grp) { const s = grp.dataset.group; openGroups.has(s) ? openGroups.delete(s) : openGroups.add(s); return refresh(); }
  if (row) pick(row.dataset.pick);
});
async function pick(id) {
  sel = id;
  const t = await api('/api/tasks/' + id).catch(() => null);
  const sid = t && t.session_id;
  if (sid && sid !== curSession) {
    const s = await api('/api/sessions/' + sid).catch(() => null);
    if (s && s.open) { curSession = sid; endedSession = null; sessInfo = s; } else { curSession = null; endedSession = sid; sessInfo = null; }
    $('keep').checked = true;
  }
  refresh(); $('task').focus();
}
async function delTask(id, ups) {
  if (ups && !confirm(`Delete this task and its ${ups} follow-up${ups === 1 ? '' : 's'}? The session ends and its files are deleted.`)) return;
  let r;
  try { r = await api('/api/tasks/' + id, {method: 'DELETE'}); } catch (err) { alert(err.message); return; }
  if ((r.deleted || [id]).includes(sel)) sel = null;
  if (r.session_ended && curSession && !(await api('/api/sessions/' + curSession).catch(() => null))) { curSession = endedSession = null; sessInfo = null; }
  refresh();
}
// Clear history forgets the finished tasks listed here, one by one: the web agent's Clear history (DELETE /api/tasks)
// would also clear the tasks this key ran on the website.
$('clear').onclick = async () => {
  const done = tasks.filter(t => !LIVE.includes(t.status));
  if (!done.length) return;
  if (!confirm('Clear the history? Finished tasks on this computer are forgotten and their sessions end. Running tasks are kept.')) return;
  for (const t of done) await api('/api/tasks/' + t.id, {method: 'DELETE'}).catch(() => {});
  if (sel && done.some(t => t.id === sel)) sel = null;
  if (curSession && !(await api('/api/sessions/' + curSession).catch(() => null))) { curSession = endedSession = null; sessInfo = null; }
  refresh();
};

// ---- the selected task
function renderDetail(t) {
  if (!t) { $('detail').innerHTML = ''; return; }
  const live = LIVE.includes(t.status), c = t.control || {};
  const old = document.querySelector('#detail .log');
  const atBottom = !old || old.scrollTop + old.clientHeight >= old.scrollHeight - 20;
  const log = (t.log || []).map(l => esc(l.msg)).join('\n');
  $('detail').innerHTML = `<h2>${esc(t.task)}</h2>
    <div class="meta"><span class="badge ${esc(t.status)}">${esc(t.status)}</span> · step ${t.step || 0} of ${t.max_steps} · ${ago(t.created)}${live ? '<button class="stop" id="stop">Stop</button>' : ''}</div>
    ${c.state === 'paused' ? `<div class="box alert">The agent is paused${c.reason ? ': ' + esc(c.reason) : ''}. Finish it in the Chrome window, then <button id="resume">Resume</button></div>` : ''}
    ${c.state === 'solving' ? `<div class="box alert">Waiting while a ${esc(c.vendor || 'CAPTCHA')} is solved.</div>` : ''}
    <div class="outlabel">Results and Agent Response:</div>
    ${t.result ? `<div class="box">${esc(t.result)}</div>` : t.error ? '' : `<div class="hint" style="margin-bottom:16px">${live ? 'Working on it in your Chrome window…' : 'No answer.'}</div>`}
    ${t.error ? `<div class="box err">${esc(t.error)}</div>` : ''}
    ${(t.outputs || []).length ? `<div class="outlabel">Files the agent made:</div><div class="box">` + t.outputs.map(f =>
      `<div><a href="#" data-file="/api/tasks/${esc(t.id)}/files/${encodeURIComponent(f.name)}" data-name="${esc(f.name.split('/').pop())}">${esc(f.name)}</a> <span class="hint">${Math.ceil(f.size / 1024)} KB</span></div>`).join('') + '</div>' : ''}
    <div class="outlabel">Agent output:</div><div class="box log">${log || '<span class="hint">Waiting for the first step…</span>'}</div>`;
  const el = document.querySelector('#detail .log'); if (atBottom) el.scrollTop = el.scrollHeight;
  if ($('stop')) $('stop').onclick = async () => { $('stop').disabled = true; try { await api('/api/tasks/' + t.id + '/stop', {method: 'POST'}); } catch (e) { alert(e.message); } };
  if ($('resume')) $('resume').onclick = async () => { try { await api('/api/tasks/' + t.id + '/control', {method: 'POST', body: JSON.stringify({action: 'resume'})}); } catch (e) { alert(e.message); } };
}
// Files download through fetch so the side panel's key header goes along (a plain link would not carry it).
$('detail').addEventListener('click', async e => {
  const a = e.target.closest('a[data-file]'); if (!a) return;
  e.preventDefault();
  try {
    const r = await fetch(B + a.dataset.file, {headers: hdrs()});
    if (!r.ok) throw new Error('HTTP ' + r.status);
    const u = URL.createObjectURL(await r.blob());
    const d = Object.assign(document.createElement('a'), {href: u, download: a.dataset.name});
    document.body.append(d); d.click(); d.remove(); setTimeout(() => URL.revokeObjectURL(u), 60000);
  } catch (err) { alert('Download failed: ' + err.message); }
});

// ---- refresh: session, History (this computer's tasks only) and the selected task
let busy = false;
async function refresh() {
  if (curSession) {
    sessInfo = await api('/api/sessions/' + curSession).catch(() => null);
    if (!sessInfo || !sessInfo.open) { endedSession = curSession; curSession = null; }
  }
  renderSession();
  try {
    tasks = (await api('/api/tasks')).filter(t => t.browser === 'desktop');
    $('list').innerHTML = tasks.length ? histHtml(tasks) : '<div class="empty">No tasks yet.</div>';
  } catch (e) { $('list').innerHTML = `<div class="empty">${esc(e.message)}</div>`; }
  busy = tasks.some(t => LIVE.includes(t.status));
  if (sel) renderDetail(await api('/api/tasks/' + sel).catch(() => null));
}
// every second while a task runs, else every 5 seconds
(async function loop() { await refresh().catch(() => {}); setTimeout(loop, busy ? 1000 : 5000); })();
status(); setInterval(status, 3000);
taskPh(); $('task').focus();
