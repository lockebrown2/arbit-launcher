const $ = id => document.getElementById(id);
const esc = s => String(s ?? '').replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));
let cur = null, session = null, poll = null;
// In the Chrome side panel the page is an extension page: config.js (written by the launcher each run) gives the
// panel's address and its per-run key, sent as a header instead of the cookie. In a normal tab both are empty.
const A = window.ARBIT || {};
const B = A.base || '';
const hdrs = () => ({'X-Arbit-Panel': '1', ...(A.key ? {'X-Arbit-Panel-Key': A.key} : {})});
async function api(path, opts = {}) {
  const r = await fetch(B + path, {...opts, headers: {...hdrs(), ...(opts.body ? {'Content-Type': 'application/json'} : {})}});
  const j = await r.json().catch(() => ({}));
  if (!r.ok) { const d = j.detail; throw new Error((d && d.message) || (typeof d === 'string' ? d : '') || ('HTTP ' + r.status)); }
  return j;
}
async function status() {
  try {
    const s = await api('/local/status');
    $('conn').textContent = s.connected ? 'connected' : 'not connected'; $('conn').className = 'pill ' + (s.connected ? 'on' : 'off');
    $('brw').textContent = s.browser ? 'browser open' : 'browser closed'; $('brw').className = 'pill ' + (s.browser ? 'on' : 'off');
    $('srv').textContent = s.server + (s.message ? ' · ' + s.message : '');
    $('run').disabled = !s.connected || !s.browser;
    $('auto').checked = !!s.autostart; $('suggest').style.display = s.asked ? 'none' : '';
  } catch (e) { $('conn').textContent = 'launcher stopped'; $('conn').className = 'pill off'; $('run').disabled = true; }
}
const asDataUrl = f => new Promise((ok, bad) => { const r = new FileReader(); r.onload = () => ok(r.result); r.onerror = () => bad(r.error); r.readAsDataURL(f); });
$('run').onclick = async () => {
  const task = $('task').value.trim(); $('formerr').textContent = '';
  if (!task) { $('task').focus(); return; }
  $('run').disabled = true;
  try {
    const files = await Promise.all([...$('files').files].map(async f => ({name: f.name, data: await asDataUrl(f)})));
    const body = {task, max_steps: +$('steps').value || 25, browser: 'desktop', ...(files.length ? {files} : {})};
    if ($('keep').checked) Object.assign(body, session ? {session_id: session} : {new_session: true});
    const t = await api('/api/tasks', {method: 'POST', body: JSON.stringify(body)});
    if ($('keep').checked && t.session_id) session = t.session_id;
    $('task').value = ''; $('files').value = '';
    show(t.id); history();
  } catch (e) {
    $('formerr').textContent = e.message;
    if (/session has ended/.test(e.message)) session = null;
  } finally { sessUI(); status(); }
};
async function setAuto(on) {
  try { await api('/local/autostart', {method: 'POST', body: JSON.stringify({enabled: on})}); }
  catch (e) { alert(e.message); }
  status();
}
$('auto').onchange = () => setAuto($('auto').checked);
$('autoyes').onclick = () => setAuto(true);
$('autono').onclick = () => setAuto(false);
$('task').onkeydown = e => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) $('run').click(); };
function sessUI() {
  $('sess').textContent = session ? 'Session ' + session.slice(0, 6) + ' open' : '';
  $('endsess').style.display = session ? '' : 'none';
}
$('keep').onchange = () => { if (!$('keep').checked && session) $('endsess').click(); };
$('endsess').onclick = async () => { const s = session; session = null; sessUI(); try { await api('/api/sessions/' + s, {method: 'DELETE'}); } catch (e) {} };
function show(id) { cur = id; clearInterval(poll); render(); poll = setInterval(render, 1000); }
async function render() {
  if (!cur) return;
  let t; try { t = await api('/api/tasks/' + cur); } catch (e) { $('view').innerHTML = `<p class="err">${esc(e.message)}</p>`; clearInterval(poll); return; }
  const live = t.status === 'queued' || t.status === 'running';
  const c = t.control || {};
  const log = (t.log || []).map(l => esc(l.msg)).join('\n');
  const atBottom = (() => { const el = document.querySelector('.log'); return !el || el.scrollTop + el.clientHeight >= el.scrollHeight - 20; })();
  $('view').innerHTML = `
    <div class="row" style="margin-top:0"><span class="status ${esc(t.status)}">${esc(t.status)}</span>
      <span class="muted">step ${t.step || 0} of ${t.max_steps}</span>
      ${live ? '<button id="stop" class="danger" style="margin-left:auto">Stop</button>' : ''}</div>
    <div style="margin-top:8px">${esc(t.task)}</div>
    ${c.state === 'paused' ? `<div class="alert">The agent is paused${c.reason ? ': ' + esc(c.reason) : ''}. Finish it in the Chrome window, then <button id="resume">Resume</button></div>` : ''}
    ${c.state === 'solving' ? `<div class="alert">Waiting while a ${esc(c.vendor || 'CAPTCHA')} is solved.</div>` : ''}
    ${t.result ? `<div class="result">${esc(t.result)}</div>` : ''}
    ${t.error ? `<div class="err">${esc(t.error)}</div>` : ''}
    ${(t.outputs || []).length ? `<div class="files"><h2 style="margin-top:12px">Files the agent made</h2>` + t.outputs.map(f =>
      `<div><a href="#" data-file="/api/tasks/${esc(t.id)}/files/${encodeURIComponent(f.name)}" data-name="${esc(f.name.split('/').pop())}">${esc(f.name)}</a> <span class="muted">${Math.ceil(f.size / 1024)} KB</span></div>`).join('') + '</div>' : ''}
    <div class="log">${log || '<span class="muted">Waiting for the first step…</span>'}</div>`;
  const el = document.querySelector('.log'); if (atBottom) el.scrollTop = el.scrollHeight;
  if ($('stop')) $('stop').onclick = async () => { $('stop').disabled = true; try { await api('/api/tasks/' + t.id + '/stop', {method: 'POST'}); } catch (e) { alert(e.message); } };
  if ($('resume')) $('resume').onclick = async () => { try { await api('/api/tasks/' + t.id + '/control', {method: 'POST', body: JSON.stringify({action: 'resume'})}); } catch (e) { alert(e.message); } };
  if (!live) { clearInterval(poll); history(); }
  document.querySelectorAll('#hist div').forEach(d => d.classList.toggle('sel', d.dataset.id === cur));
}
async function history() {
  try {
    const ts = (await api('/api/tasks')).filter(t => t.browser === 'desktop');
    $('hist').innerHTML = ts.length ? ts.slice(0, 30).map(t => `<div data-id="${esc(t.id)}" title="${esc(t.task)}"><span class="status ${esc(t.status)}">●</span> ${esc(t.task)}</div>`).join('') : 'No tasks yet.';
    document.querySelectorAll('#hist div').forEach(d => { d.onclick = () => show(d.dataset.id); d.classList.toggle('sel', d.dataset.id === cur); });
  } catch (e) {}
}
// Files download through fetch so the side panel's key header goes along (a plain link would not carry it).
$('view').addEventListener('click', async e => {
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
status(); history(); setInterval(status, 3000); setInterval(history, 10000);
