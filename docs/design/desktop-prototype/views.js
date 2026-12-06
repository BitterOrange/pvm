/* ===== rendering ===== */
function focusKey(el) {
  if (!el || el === document.body) return null;
  if (el.dataset.k) return `k:${el.dataset.k}`;
  if (el.dataset.a) return `a:${el.dataset.a}|${el.dataset.id || el.dataset.app || el.dataset.vm || ''}|${el.dataset.src || ''}`;
  if (el.dataset.c) return `c:${el.dataset.c}|${el.dataset.key || ''}|${el.dataset.id || ''}|${el.dataset.vm || ''}|${el.dataset.scope || ''}|${el.type === 'radio' ? el.value : ''}`;
  if (el.dataset.i) return `i:${el.dataset.i}|${el.dataset.key || ''}|${el.dataset.id || ''}`;
  if (el.id) return `#${el.id}`;
  return null;
}
function findKey(root, key) {
  if (!key) return null;
  return $$('[data-k],[data-a],[data-c],[data-i],[id]', root).find((el) => focusKey(el) === key) || null;
}
const typingIn = (root) => {
  const a = document.activeElement;
  if (!a || !root.contains(a)) return false;
  return a.tagName === 'TEXTAREA' || (a.tagName === 'INPUT' && !['checkbox', 'radio', 'range', 'button'].includes(a.type));
};
function paint(root, html) {
  const a = document.activeElement;
  const key = a && root.contains(a) ? focusKey(a) : null;
  root.innerHTML = html;
  if (key) {
    const el = findKey(root, key);
    if (el) el.focus({ preventScroll: true });
  }
}
let viewPending = false;
function renderView(force) {
  const root = $('#view');
  if (!force && typingIn(root)) { viewPending = true; return; }
  viewPending = false;
  const fn = VIEWS[S.ui.view] || vApps;
  paint(root, fn());
}
function renderChrome() { renderTitlebar(); renderSide(); renderDrawer(); }
function renderAll() {
  renderChrome();
  renderView();
  renderLauncher();
  renderDesk();
  renderTaskbar();
  renderCards();
  renderAppWins();
  if (S.dlg && S.dlg.live) renderDlg();
}

/* ===== prototype bar ===== */
const SCENES = [
  ['empty', '空白（没有虚拟机）', 'Empty (no VMs)', '从“QEMU”或“新建”开始，看第一次使用的样子。', 'Start from QEMU or New VM to see first use.'],
  ['normal', '正常使用', 'Normal use', '双击桌面快捷方式，或点标题栏左上角的应用菜单。', 'Double-click a desktop shortcut, or open the app menu at the top left of the window.'],
  ['fail', '虚拟机启动失败', 'VM fails to start', '双击“Claude Desktop (dev1)”看失败的启动卡片。', 'Double-click “Claude Desktop (dev1)” to see a failed launch.'],
  ['nodegone', '订阅节点消失', 'Subscription node gone', '打开“出口” → my-sub。', 'Open Exits → my-sub.'],
];
function effectiveTheme() {
  const pv = document.documentElement.getAttribute('data-pvm');
  if (pv) return pv;
  const host = document.documentElement.getAttribute('data-theme');
  if (host === 'dark' || host === 'light') return host;
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}
function renderProto() {
  const cur = SCENES.find((s) => s[0] === S.scen);
  const th = effectiveTheme();
  $('#protoBar').innerHTML = `
  <div class="demo" role="group" aria-label="${L('演示控制', 'Demo controls')}">
    <span class="demo-label"><span class="dot"></span>${L('演示控制', 'Demo controls')}</span>
    <div class="seg" role="group" aria-label="${L('场景', 'Scenario')}">${SCENES.map(([id, zh, en]) => `<button type="button" aria-pressed="${S.scen === id}" data-a="scen" data-id="${id}">${L(zh, en)}</button>`).join('')}</div>
    <span class="demo-hint">${L(cur[3], cur[4])}</span>
  </div>
  <div class="proto-right">
    <div class="seg" role="group" aria-label="${L('语言', 'Language')}">
      <button type="button" aria-pressed="${LANG === 'zh'}" data-a="lang" data-id="zh" lang="zh-CN">中文</button>
      <button type="button" aria-pressed="${LANG === 'en'}" data-a="lang" data-id="en" lang="en">English</button>
    </div>
    <div class="seg" role="group" aria-label="${L('主题', 'Theme')}">
      <button type="button" aria-pressed="${th === 'light'}" data-a="theme" data-id="light">${ic('sun')}<span>${L('浅色', 'Light')}</span></button>
      <button type="button" aria-pressed="${th === 'dark'}" data-a="theme" data-id="dark">${ic('moon')}<span>${L('深色', 'Dark')}</span></button>
    </div>
  </div>`;
}

/* ===== window chrome ===== */
function renderTitlebar() {
  const n = runningTasks().length;
  paint($('#titlebar'), `
    <button type="button" class="tb-btn launcher-btn" data-a="launcher" aria-expanded="${S.ui.launcher}" aria-controls="launcher" title="${L('应用菜单（所有虚拟机的程序）', 'App menu (programs from every VM)')}">${ic('grid')}<span class="tb-lbl">${L('应用', 'Apps')}</span></button>
    ${pvmMark('pvm-mark--xs')}<span class="wordmark">PVM Desktop</span>
    <span class="tb-space"></span>
    <button type="button" class="tb-btn" data-a="drawer" aria-expanded="${S.ui.drawer}" aria-controls="drawer">${ic('list')}<span class="tb-lbl">${L('任务', 'Tasks')}</span><span class="count ${n ? '' : 'count--idle'}">${n}<span class="sr-only">${L('个在运行', ' running')}</span></span></button>
    <button type="button" class="tb-btn" data-a="win-min" aria-label="${L('最小化', 'Minimize')}" title="${L('最小化', 'Minimize')}">${ic('minus')}</button>
    <button type="button" class="tb-btn" data-a="win-max" aria-label="${S.ui.winMax ? L('还原', 'Restore') : L('最大化', 'Maximize')}" title="${S.ui.winMax ? L('还原', 'Restore') : L('最大化', 'Maximize')}">${ic('square')}</button>
    <button type="button" class="tb-btn win-close" data-a="win-close" aria-label="${L('关闭窗口（PVM 继续在托盘里运行）', 'Close the window (PVM keeps running in the tray)')}" title="${L('关闭窗口，留在托盘', 'Close to the tray')}">${ic('cross')}</button>`);
}
const NAV = [
  ['apps', 'grid', '应用', 'Apps'],
  ['vms', 'server', '虚拟机', 'Virtual machines'],
  ['create', 'plusCircle', '新建', 'New VM'],
  ['exits', 'globe', '出口', 'Exits'],
  ['ws', 'folder', '工作区', 'Workspaces'],
  null,
  ['qemu', 'cpu', 'QEMU', 'QEMU'],
  ['diag', 'pulse', '诊断', 'Diagnostics'],
  ['settings', 'gear', '设置', 'Settings'],
];
function navBadge(id) {
  const d = D();
  if (id === 'exits' && d.exits.some((e) => e.missing)) return L('有出口需要处理', 'An exit needs attention');
  if (id === 'vms' && d.vms.some((v) => v.err)) return L('有虚拟机启动失败', 'A VM failed to start');
  if (id === 'qemu' && (!d.builds.length || d.vms.some((v) => !buildOk(vmBuild(v))))) return L('需要安装 QEMU 构建', 'A QEMU build is needed');
  return '';
}
function renderSide() {
  const d = D();
  const cur = S.ui.view === 'vm' ? 'vms' : S.ui.view;
  const mism = d.ver.daemon !== d.ver.desktop;
  paint($('#side'), `${NAV.map((n) => {
    if (!n) return '<div class="nav-sep" role="separator"></div>';
    const [id, icon, zh, en] = n;
    const b = navBadge(id);
    return `<button type="button" class="nav-item" data-a="nav" data-id="${id}" ${cur === id ? 'aria-current="page"' : ''} title="${L(zh, en)}">${ic(icon)}<span class="lbl">${L(zh, en)}</span>${b ? `<span class="nav-badge" role="img" aria-label="${esc(b)}">${ic('alert')}</span>` : ''}</button>`;
  }).join('')}
  <div class="side-foot">
    ${d.update ? `<button type="button" class="update-hint" data-a="dlg" data-id="release" title="${L('有新版本', 'Update available')}">${ic('sparkle')}<span>${L(`PVM ${d.update} 可以更新`, `PVM ${d.update} is available`)}<small>${L('查看更新内容', 'See what’s new')}</small></span></button>` : ''}
    <button type="button" class="daemon" data-a="nav" data-id="settings" data-k="daemon-status" title="${L('守护进程', 'Daemon')}"><span class="dot ${mism ? 'dot--warn' : 'dot--ok'}"></span><span class="txt">${mism ? L('守护进程需要重启', 'Daemon needs a restart') : L('守护进程运行中', 'Daemon running')}</span><span class="ver">${esc(d.ver.daemon)}</span></button>
  </div>`);
}

/* ===== task drawer ===== */
function taskIcon(t) {
  if (t.state === 'run') return '<span class="task-icon task-icon--run"><span class="spinner" aria-hidden="true"></span></span>';
  if (t.state === 'done') return `<span class="task-icon task-icon--ok">${ic('check')}</span>`;
  if (t.state === 'fail') return `<span class="task-icon task-icon--fail">${ic('cross')}</span>`;
  return `<span class="task-icon task-icon--cancel">${ic('minus')}</span>`;
}
function taskStatus(t) {
  if (t.state === 'run') return `<span data-ts="${t.id}">${esc(t.steps[t.i] ? P(t.steps[t.i].label) : '')}</span>`;
  if (t.state === 'done') return L('完成', 'Done');
  if (t.state === 'fail') return esc(P(t.err));
  return L('已取消', 'Cancelled');
}
function objChip(t) {
  if (!t.obj) return '';
  const id = t.obj.type === 'app' ? t.obj.vm : t.obj.id;
  return `<span class="chip chip--line">${esc(id)}</span>`;
}
function termHtml(t) {
  const lines = t.cmds.map((c) => `<span class="d">$ ${esc(c)}</span>`).concat(t.out.map((o) => `<span class="${o.k || ''}">${esc(o.s)}</span>`));
  if (t.state === 'run') lines.push('<span class="d">…</span>');
  return lines.join('\n');
}
function taskNode(t) {
  const open = S.ui.openTask === t.id;
  return `<div class="task" id="task-${t.id}">
    <button type="button" class="task-head" data-a="task-toggle" data-id="${t.id}" aria-expanded="${open}">
      ${taskIcon(t)}
      <span class="grow"><span class="t">${esc(P(t.title))} ${objChip(t)}</span><span class="s ${t.state === 'fail' ? 'err' : ''}">${taskStatus(t)}</span></span>
      <span class="when">${esc(P(t.ago))}</span>
    </button>
    ${t.state === 'run' ? progressBar(t) : ''}
    ${open ? `<div class="task-detail">
      ${t.cmds.map((c) => `<div class="cmdline"><code>${esc(c)}</code><button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="copy" data-id="${esc(c)}" aria-label="${L('复制命令', 'Copy the command')}" title="${L('复制命令', 'Copy the command')}">${ic('copy')}</button></div>`).join('')}
      <pre class="term" tabindex="0" aria-label="${L('输出', 'Output')}">${termHtml(t)}</pre>
      ${t.state === 'run' && (t.kind === 'app' || t.kind === 'task') ? `<div class="row-gap"><button type="button" class="btn btn--sm" data-a="task-cancel" data-id="${t.id}">${L('取消这个任务', 'Cancel this task')}</button></div>` : ''}
    </div>` : ''}
  </div>`;
}
function patchTask(t) {
  const el = $(`#task-${t.id}`);
  if (el) {
    const a = document.activeElement;
    const had = a && el.contains(a) ? focusKey(a) : null;
    const pre = el.querySelector('.term');
    const scroll = pre ? pre.scrollTop : 0;
    el.outerHTML = taskNode(t);
    const nu = $(`#task-${t.id}`);
    const term = nu && nu.querySelector('.term');
    if (term) term.scrollTop = term.scrollHeight > scroll ? term.scrollHeight : scroll;
    if (had) { const f = findKey(nu, had); if (f) f.focus({ preventScroll: true }); }
  }
  $$(`[data-steps="${t.id}"]`).forEach((box) => { box.innerHTML = stepItems(t); });
}
function stepItems(t) {
  return t.steps.map((s, i) => {
    let cls = '';
    let icn = '<span class="ring"></span>';
    if (i < t.i || t.state === 'done') { cls = 'done'; icn = ic('check'); }
    else if (i === t.i && t.state === 'run') { cls = 'now'; icn = '<span class="spinner" aria-hidden="true"></span>'; }
    else if (i === t.i && t.state === 'fail') { cls = 'fail'; icn = ic('cross'); }
    return `<li class="${cls}"><span class="si">${icn}</span>${esc(P(s.label))}</li>`;
  }).join('');
}
function renderDrawer() {
  const el = $('#drawer');
  el.hidden = !S.ui.drawer;
  if (!S.ui.drawer) { el.innerHTML = ''; return; }
  const run = D().tasks.filter((t) => t.state === 'run');
  const rest = D().tasks.filter((t) => t.state !== 'run');
  paint(el, `<div class="drawer-head"><h2 id="drawerTitle">${L('任务', 'Tasks')}</h2>
      ${rest.length ? `<button type="button" class="btn btn--ghost btn--sm" data-a="tasks-clear">${L('清除已结束的', 'Clear finished')}</button>` : ''}
      <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="drawer" data-k="drawer-close" aria-label="${L('关闭任务面板', 'Close the task panel')}">${ic('cross')}</button></div>
    <div class="drawer-body">
      <h3 class="h3">${L('运行中', 'Running')} · ${run.length}</h3>
      ${run.map(taskNode).join('') || `<p class="hint" style="margin:0 0 14px">${L('没有正在运行的任务。', 'Nothing is running.')}</p>`}
      ${rest.length ? `<h3 class="h3" style="margin-top:14px">${L('最近', 'Recent')}</h3>${rest.map(taskNode).join('')}` : ''}
      <p class="hint">${L('每个任务都显示它实际运行的 pvm 命令和输出。原型里的命令只是展示，不会执行。', 'Every task shows the pvm command it runs and its output. In this prototype the commands are only shown, never run.')}</p>
    </div>`);
}

/* ===== shared bits ===== */
const pageHead = (title, lede, right = '') => `<div class="page-head"><div><h1 class="title">${title}</h1>${lede ? `<p class="lede">${lede}</p>` : ''}</div>${right ? `<div class="row-gap">${right}</div>` : ''}</div>`;
const notice = (kind, icon, body, actions = '') => `<div class="notice notice--${kind}" role="${kind === 'danger' || kind === 'warn' ? 'alert' : 'status'}">${ic(icon)}<div class="notice-body">${body}${actions ? `<div class="notice-actions">${actions}</div>` : ''}</div></div>`;
const btn = (label, a, o = {}) => `<button type="button" class="btn ${o.cls || ''}" data-a="${a}" ${o.id != null ? `data-id="${esc(o.id)}"` : ''} ${o.vm ? `data-vm="${esc(o.vm)}"` : ''} ${o.app ? `data-app="${esc(o.app)}"` : ''} ${o.k ? `data-k="${esc(o.k)}"` : ''} ${o.dis ? 'disabled' : ''} ${o.title ? `title="${esc(o.title)}"` : ''} ${o.aria ? `aria-label="${esc(o.aria)}"` : ''} ${o.extra || ''}>${o.icon ? ic(o.icon) : ''}${label}</button>`;
const opt = (v, label, cur) => `<option value="${esc(v)}" ${String(v) === String(cur) ? 'selected' : ''}>${esc(label)}</option>`;
function fmtUp(min) {
  const h = Math.floor(min / 60);
  const m = min % 60;
  return h ? L(`${h} 小时 ${m} 分`, `${h} h ${m} min`) : L(`${m} 分钟`, `${m} min`);
}
function emptyBlock(icon, title, text, actions) {
  return `<div class="empty">${ic(icon)}<h2>${title}</h2><p>${text}</p><div class="row-gap" style="justify-content:center">${actions}</div></div>`;
}

/* ===== Apps ===== */
function tileState(id) {
  const v = getVm(appVm(id));
  const l = launchFor(id);
  if (l && l.state === 'run') {
    return { html: `<span class="state">${launchBar(l)}</span>`, say: l.stage <= 1 ? L(`正在启动 ${v.name}`, `starting ${v.name}`) : L('正在打开', 'opening'), busy: true };
  }
  if (l && l.state === 'fail') return { html: `<span class="state" style="color:var(--danger)">${ic('alert')}${L('启动失败', 'Failed')}</span>`, say: L('启动失败', 'failed') };
  if (S.appWins.some((w) => w.app === id)) return { html: `<span class="state"><span class="dot dot--ok"></span>${L('已打开', 'Open')}</span>`, say: L('已打开', 'open') };
  if (v.state === 'starting') return { html: `<span class="state"><span class="dot dot--busy"></span>${L('启动中', 'Starting')}</span>`, say: L(`${v.name} 启动中`, `${v.name} starting`) };
  if (v.state !== 'running') return { html: `<span class="state"><span class="dot"></span>${L('未运行', 'Not running')}</span>`, say: L(`${v.name} 未运行，会先启动`, `${v.name} is not running and starts first`) };
  return { html: '<span class="state"></span>', say: '' };
}
function tile(id, o = {}) {
  const vmn = appVm(id);
  const pid = id.split('/')[1];
  const p = prog(pid);
  const st = tileState(id);
  const key = `${o.list || o.src || 'x'}-${id}`;
  const src = o.src || 'page';
  const label = L(`打开 ${p.name}（${vmn}）`, `Open ${p.name} (${vmn})`) + (st.say ? L(`，${st.say}`, `, ${st.say}`) : '');
  return `<li class="tile${st.busy ? ' launching' : ''}" data-app="${esc(id)}" ${o.drag ? `draggable="true" data-list="${o.list}"` : ''}>
    <button type="button" class="tile-btn" data-a="launch" data-app="${esc(id)}" data-src="${src}" ${o.drag ? `data-list="${o.list}"` : ''} data-k="tile-${esc(key)}" aria-label="${esc(label)}"></button>
    ${isFav(id) && o.list !== 'favs' ? `<span class="fav">${ic('star', 'ic--fill')}<span class="sr-only">${L('已收藏', 'Favorite')}</span></span>` : ''}
    ${appIcon(pid, '', `<span class="vmtag">${esc(vmn)}</span>`)}
    <span class="nm">${esc(p.name)}</span>
    ${st.html}
    <button type="button" class="tile-more" data-a="app-menu" data-app="${esc(id)}" data-src="${src}" data-k="more-${esc(key)}" aria-haspopup="menu" aria-label="${esc(L(`${p.name}（${vmn}）的更多操作`, `More for ${p.name} (${vmn})`))}">${ic('more')}</button>
  </li>`;
}
function appIds() { return D().order.filter((id) => getVm(appVm(id)) && getVm(appVm(id)).apps.includes(id.split('/')[1])); }
function matches(id, q) { return !q || appName(id).toLowerCase().includes(q) || appVm(id).toLowerCase().includes(q); }
function appResults() {
  const d = D();
  const q = S.ui.appQ.trim().toLowerCase();
  const vf = S.ui.appVm;
  const ids = appIds().filter((id) => vf === 'all' || appVm(id) === vf);
  if (q || vf !== 'all') {
    const hits = ids.filter((id) => matches(id, q));
    const title = q ? L(`搜索“${esc(S.ui.appQ.trim())}”`, `Results for “${esc(S.ui.appQ.trim())}”`) : L(`${esc(vf)} 上的应用`, `Apps on ${esc(vf)}`);
    return `<div class="group-head"><h2>${title}</h2><span class="hint">${L(`${hits.length} 个`, `${hits.length}`)}</span></div>
      ${hits.length ? `<ul class="app-grid">${hits.map((id) => tile(id, { src: 'page', list: 'search' })).join('')}</ul>` : `<p class="hint">${L('没有找到。试试程序名或虚拟机名。', 'Nothing found. Try a program or VM name.')}</p>`}`;
  }
  const favs = d.favs.filter((id) => appIds().includes(id));
  const recent = d.recent.filter((id) => appIds().includes(id)).slice(0, 6);
  let html = '';
  html += `<section class="section" aria-labelledby="h-favs"><div class="group-head"><h2 id="h-favs">${ic('star')} ${L('收藏', 'Favorites')}</h2><span class="hint">${favs.length > 1 ? L('拖动排序；也可以选中后按 Alt+← / Alt+→', 'Drag to reorder, or select and press Alt+← / Alt+→') : ''}</span></div>
    ${favs.length ? `<ul class="app-grid" data-drop="favs">${favs.map((id) => tile(id, { list: 'favs', drag: true })).join('')}</ul>` : `<p class="hint">${L('在程序的“⋯”菜单里选“固定到收藏”，它会出现在这里、应用菜单和托盘菜单里。', 'Choose “Pin to favorites” in a program’s “⋯” menu to show it here, in the app menu and in the tray menu.')}</p>`}</section>`;
  if (recent.length) html += `<section class="section" aria-labelledby="h-recent"><div class="group-head"><h2 id="h-recent">${ic('clock')} ${L('最近使用', 'Recently used')}</h2></div><ul class="recent-row">${recent.map((id) => tile(id, { list: 'recent' })).join('')}</ul></section>`;
  if (S.ui.appGroup === 'vm') {
    html += d.vms.map((v) => {
      const mine = appIds().filter((id) => appVm(id) === v.name);
      if (!mine.length) return '';
      return `<section class="section" aria-labelledby="h-g-${esc(v.name)}"><div class="group-head"><h2 id="h-g-${esc(v.name)}">${ic('server')} ${esc(v.name)}</h2>${vmChip(v)}</div><ul class="app-grid">${mine.map((id) => tile(id, { list: `g-${v.name}` })).join('')}</ul></section>`;
    }).join('');
  } else {
    html += `<section class="section" aria-labelledby="h-all"><div class="group-head"><h2 id="h-all">${ic('grid')} ${L('全部应用', 'All apps')}</h2><span class="hint">${L('可拖动排序', 'Drag to reorder')}</span></div><ul class="app-grid" data-drop="order">${appIds().map((id) => tile(id, { list: 'order', drag: true })).join('')}</ul></section>`;
  }
  return html;
}
function vmChip(v) {
  if (v.err) return `<span class="chip chip--danger">${ic('alert')}${L('启动失败', 'Failed to start')}</span>`;
  return {
    running: `<span class="chip chip--ok">${L('运行中', 'Running')}</span>`,
    starting: `<span class="chip chip--info">${L('启动中', 'Starting')}</span>`,
    stopping: `<span class="chip">${L('正在停止', 'Stopping')}</span>`,
    stopped: `<span class="chip">${L('已停止', 'Stopped')}</span>`,
  }[v.state];
}
function vApps() {
  const d = D();
  const head = pageHead(L('应用', 'Apps'), L('所有虚拟机里的图形程序。点一下就打开；虚拟机没开会先自动启动。', 'Graphical programs from every VM. Click to open; a stopped VM starts first.'),
    d.vms.length ? btn(L('安装程序…', 'Install programs…'), 'dlg', { id: 'install', icon: 'download' }) : '');
  if (!d.vms.length) {
    return `<div class="page">${head}${emptyBlock('grid', L('还没有应用', 'No apps yet'), L('新建一台虚拟机并选装程序后，它的图形程序会出现在这里，也会出现在标题栏的应用菜单里。', 'Create a VM and pick programs; its graphical programs show up here and in the app menu in the title bar.'), btn(L('新建虚拟机', 'New VM'), 'nav', { id: 'create', cls: 'btn--primary', icon: 'plus' }))}</div>`;
  }
  const toolbar = `<div class="toolbar" role="search">
    <div class="search">${ic('search')}<input class="input" type="search" data-i="appQ" data-k="appQ" value="${esc(S.ui.appQ)}" placeholder="${L('搜索应用或虚拟机', 'Search apps or VMs')}" aria-label="${L('搜索应用', 'Search apps')}"></div>
    <select class="select" data-c="appVm" aria-label="${L('按虚拟机筛选', 'Filter by VM')}">${opt('all', L('全部虚拟机', 'All VMs'), S.ui.appVm)}${d.vms.map((v) => opt(v.name, v.name, S.ui.appVm)).join('')}</select>
    <div class="seg" role="group" aria-label="${L('排列', 'Layout')}"><button type="button" aria-pressed="${S.ui.appGroup === 'flat'}" data-a="appGroup" data-id="flat">${L('平铺', 'Flat')}</button><button type="button" aria-pressed="${S.ui.appGroup === 'vm'}" data-a="appGroup" data-id="vm">${L('按虚拟机分组', 'By VM')}</button></div>
  </div>`;
  return `<div class="page page--wide">${head}${toolbar}<div id="appResults">${appResults()}</div></div>`;
}

/* ===== launcher overlay (title-bar app menu) ===== */
function launchResults() {
  const q = S.ui.launchQ.trim().toLowerCase();
  const all = appIds();
  if (!all.length) return `<div class="empty" style="margin-top:24px">${ic('grid')}<h2>${L('还没有应用', 'No apps yet')}</h2><p>${L('新建一台虚拟机后，它的图形程序会出现在这里。', 'Once you create a VM, its graphical programs show up here.')}</p>${btn(L('新建虚拟机', 'New VM'), 'nav', { id: 'create', cls: 'btn--primary' })}</div>`;
  if (q) {
    const hits = all.filter((id) => matches(id, q));
    return hits.length ? `<ul class="app-grid">${hits.map((id) => tile(id, { src: 'launcher', list: 'lq' })).join('')}</ul>` : `<p class="hint" style="text-align:center">${L('没有找到。', 'Nothing found.')}</p>`;
  }
  const favs = D().favs.filter((id) => all.includes(id));
  const recent = D().recent.filter((id) => all.includes(id)).slice(0, 6);
  return `${favs.length ? `<div class="group-head"><h2>${L('收藏', 'Favorites')}</h2></div><ul class="app-grid">${favs.map((id) => tile(id, { src: 'launcher', list: 'lf' })).join('')}</ul>` : ''}
    ${recent.length ? `<div class="group-head"><h2>${L('最近使用', 'Recently used')}</h2></div><ul class="app-grid">${recent.map((id) => tile(id, { src: 'launcher', list: 'lr' })).join('')}</ul>` : ''}
    <div class="group-head"><h2>${L('全部', 'All')}</h2></div><ul class="app-grid">${all.map((id) => tile(id, { src: 'launcher', list: 'la' })).join('')}</ul>`;
}
function renderLauncher() {
  const el = $('#launcher');
  el.hidden = !S.ui.launcher;
  el.setAttribute('aria-label', L('应用菜单', 'App menu'));
  if (!S.ui.launcher) { el.innerHTML = ''; return; }
  if (typingIn(el)) { const box = $('#launchResults'); if (box) paint(box, launchResults()); return; }
  paint(el, `<div class="launcher-top"><div class="search">${ic('search')}<input class="input" type="search" id="launchQ" data-i="launchQ" value="${esc(S.ui.launchQ)}" placeholder="${L('搜索应用或虚拟机', 'Search apps or VMs')}" aria-label="${L('搜索应用', 'Search apps')}"></div>
      <button type="button" class="btn btn--ghost btn--sm" data-a="launcher" data-k="launcher-close">${L('关闭', 'Close')} <kbd>Esc</kbd></button></div>
    <div id="launchResults">${launchResults()}</div>
    <div class="launcher-foot"><button type="button" class="btn btn--sm" data-a="nav" data-id="apps">${ic('grid')}${L('在“应用”页管理', 'Manage on the Apps page')}</button><span class="hint">${L('右键程序可以加桌面快捷方式', 'Right-click a program to add a desktop shortcut')}</span></div>`);
}

/* ===== VMs ===== */
function vmStatus(v) {
  const t = taskFor('vm', v.name);
  if (v.err) return `<span class="vm-status err">${ic('alert')}${esc(P(v.err.msg))} <button type="button" class="linkbtn" data-a="show-task" data-id="${v.err.task}">${L('查看详情', 'Details')}</button></span>`;
  if (v.state === 'running') return `<span class="vm-status"><span class="dot dot--ok"></span>${L('运行中', 'Running')} · ${L('已运行', 'up')} ${fmtUp(v.up)}</span>`;
  if (v.state === 'starting') return `<span class="vm-status"><span class="dot dot--busy"></span>${L('启动中', 'Starting')}${t ? ` · <span data-ts="${t.id}">${esc(P(t.steps[t.i].label))}</span>` : ''}</span>`;
  if (v.state === 'stopping') return `<span class="vm-status"><span class="dot dot--busy"></span>${L('正在停止', 'Stopping')}</span>`;
  return `<span class="vm-status"><span class="dot"></span>${L('已停止', 'Stopped')}</span>`;
}
function vmMeta(v) {
  const b = vmBuild(v);
  const miss = !buildOk(b);
  return `<div class="vm-meta">
    <span>${ic('box')}${esc(v.image)}</span>
    <span>${ic('cpu')}${v.cpus} CPU · ${v.mem} GB · ${v.disk} GB</span>
    <span>${ic('globe')}${esc(exitLabel(vmExit(v)))}${v.route === 'default' ? L('（默认）', ' (default)') : ''}${getExit(vmExit(v)) && getExit(vmExit(v)).missing ? ` <span class="chip chip--warn">${L('节点已失效', 'node gone')}</span>` : ''}</span>
    <span>${ic('bolt')}QEMU ${esc(b || '—')}${miss ? ` <span class="chip chip--danger">${L('缺失', 'missing')}</span>` : ''}${v.avx ? ' · AVX' : ''}</span>
  </div>`;
}
function vmActions(v, compact) {
  const busy = v.state === 'starting' || v.state === 'stopping';
  const main = v.state === 'running'
    ? btn(L('停止', 'Stop'), 'vm-stop', { vm: v.name, cls: 'btn--sm', icon: 'stop' })
    : btn(L('启动', 'Start'), 'vm-start', { vm: v.name, cls: 'btn--sm', icon: 'play', dis: busy });
  return `${main}
    ${btn(L('终端', 'Terminal'), 'vm-term', { vm: v.name, cls: 'btn--sm', icon: 'terminal', dis: busy })}
    ${compact ? '' : btn(L('文件', 'Files'), 'vm-files', { vm: v.name, cls: 'btn--sm', icon: 'files', dis: busy })}
    <button type="button" class="btn btn--sm btn--icon" data-a="vm-menu" data-vm="${esc(v.name)}" aria-haspopup="menu" aria-label="${esc(L(`${v.name} 的更多操作`, `More for ${v.name}`))}">${ic('more')}</button>`;
}
function vVms() {
  const d = D();
  if (!d.vms.length) {
    return `<div class="page">${pageHead(L('虚拟机', 'Virtual machines'), '')}${emptyBlock('server', L('还没有虚拟机', 'No virtual machines yet'),
      d.builds.length ? L('新建一台，几分钟就能用。', 'Create one; it’s ready in a few minutes.') : L('先安装 QEMU，再新建虚拟机。', 'Install QEMU first, then create a VM.'),
      `${d.builds.length ? '' : btn(L('安装 QEMU', 'Install QEMU'), 'nav', { id: 'qemu', cls: 'btn--primary' })}${btn(L('新建虚拟机', 'New VM'), 'nav', { id: 'create', cls: d.builds.length ? 'btn--primary' : '', icon: 'plus' })}`)}</div>`;
  }
  const run = d.vms.filter((v) => v.state === 'running').length;
  const right = `<div class="seg" role="group" aria-label="${L('显示方式', 'View')}"><button type="button" aria-pressed="${S.ui.vmLayout === 'rows'}" data-a="vmLayout" data-id="rows" aria-label="${L('行', 'Rows')}">${ic('rows')}</button><button type="button" aria-pressed="${S.ui.vmLayout === 'cards'}" data-a="vmLayout" data-id="cards" aria-label="${L('卡片', 'Cards')}">${ic('cards')}</button></div>${btn(L('新建虚拟机', 'New VM'), 'nav', { id: 'create', cls: 'btn--primary', icon: 'plus' })}`;
  const head = pageHead(L('虚拟机', 'Virtual machines'), L(`${d.vms.length} 台，${run} 台在运行`, `${d.vms.length} VMs, ${run} running`), right);
  const title = (v) => `<div class="vm-title"><button type="button" class="name" data-a="vm-open" data-vm="${esc(v.name)}">${esc(v.name)}</button>${d.defaultVm === v.name ? `<span class="chip chip--accent">${L('默认', 'Default')}</span>` : ''}${vmStatus(v)}</div>`;
  if (S.ui.vmLayout === 'cards') {
    return `<div class="page page--wide">${head}<div class="vm-cards">${d.vms.map((v) => `<div class="card">${title(v)}${vmMeta(v)}<div class="acts">${vmActions(v, true)}</div>${progressBar(taskFor('vm', v.name), 'edge-progress')}</div>`).join('')}</div></div>`;
  }
  return `<div class="page page--wide">${head}<div class="list">${d.vms.map((v) => `<div class="li vmrow"><div>${title(v)}${vmMeta(v)}</div><div class="acts">${vmActions(v)}</div>${progressBar(taskFor('vm', v.name), 'edge-progress')}</div>`).join('')}</div></div>`;
}

/* ===== VM detail ===== */
const VM_TABS = [['overview', '概览', 'Overview'], ['snaps', '快照', 'Snapshots'], ['ports', '端口映射', 'Port maps'], ['mounts', '挂载', 'Mounts'], ['apps', '应用', 'Apps'], ['adv', '高级', 'Advanced']];
function vVm() {
  const v = getVm(S.ui.vm);
  if (!v) { S.ui.view = 'vms'; return vVms(); }
  const d = D();
  const t = taskFor('vm', v.name);
  const tabs = `<div class="tabs" role="tablist" aria-label="${esc(v.name)}">${VM_TABS.map(([id, zh, en]) => `<button type="button" role="tab" id="tab-${id}" aria-controls="panel" aria-selected="${S.ui.vmTab === id}" tabindex="${S.ui.vmTab === id ? 0 : -1}" data-a="vm-tab" data-id="${id}">${L(zh, en)}</button>`).join('')}</div>`;
  const errBox = v.err ? notice('danger', 'alert', `<b>${esc(P(v.err.msg))}</b><br>${L(`${esc(v.name)} 固定在 QEMU ${esc(vmBuild(v))} 上，但这个构建没有安装。装上它，或者改用默认构建 ${esc(d.defaultBuild)}。`, `${esc(v.name)} is pinned to QEMU ${esc(vmBuild(v))}, which is not installed. Install it, or move to the default build ${esc(d.defaultBuild)}.`)}`,
    `${btn(L(`安装 QEMU ${esc(vmBuild(v))}`, `Install QEMU ${esc(vmBuild(v))}`), 'qemu-install', { id: vmBuild(v), cls: 'btn--sm btn--primary' })}${btn(L(`改用默认构建 ${esc(d.defaultBuild)}`, `Use the default build ${esc(d.defaultBuild)}`), 'vm-qemu-default', { vm: v.name, cls: 'btn--sm' })}${btn(L('查看详情', 'Details'), 'show-task', { id: v.err.task, cls: 'btn--sm btn--ghost' })}`) : '';
  return `<div class="page">
    <button type="button" class="back" data-a="nav" data-id="vms">${ic('arrowLeft')}${L('虚拟机', 'Virtual machines')}</button>
    <div class="page-head"><div><h1 class="title" style="display:flex;gap:8px;align-items:center;flex-wrap:wrap">${esc(v.name)} ${vmChip(v)} ${d.defaultVm === v.name ? `<span class="chip chip--accent">${L('默认', 'Default')}</span>` : ''}</h1><p class="lede">${esc(v.image)} · ${L('用户', 'user')} ${esc(v.user)}</p></div><div class="row-gap">${vmActions(v)}</div></div>
    ${t ? `<div style="margin:-6px 0 12px">${progressBar(t)}<div class="hint" style="margin-top:4px">${esc(P(t.title))} · <span data-ts="${t.id}">${esc(P(t.steps[t.i].label))}</span></div></div>` : ''}
    ${errBox}
    ${tabs}
    <div id="panel" role="tabpanel" aria-labelledby="tab-${S.ui.vmTab}">${VM_PANELS[S.ui.vmTab](v)}</div>
  </div>`;
}
const VM_PANELS = {
  overview(v) {
    const e = getExit(vmExit(v));
    const usedPct = Math.round((v.used / v.disk) * 100);
    return `<div class="stat-grid">
      <div class="stat"><div class="k">${ic('power')}${L('状态', 'State')}</div><div class="v">${v.state === 'running' ? L('运行中', 'Running') : v.state === 'starting' ? L('启动中', 'Starting') : L('已停止', 'Stopped')}</div></div>
      <div class="stat"><div class="k">${ic('clock')}${L('运行时长', 'Uptime')}</div><div class="v">${v.state === 'running' ? fmtUp(v.up) : '—'}</div></div>
      <div class="stat"><div class="k">${ic('cpu')}CPU · ${L('内存', 'Memory')}</div><div class="v">${v.cpus} <small>CPU</small> · ${v.mem} <small>GB</small></div></div>
      <div class="stat"><div class="k">${ic('drive')}${L('磁盘', 'Disk')}</div><div class="v">${v.used} <small>/ ${v.disk} GB</small></div><div class="meter" role="meter" aria-label="${L('磁盘已用', 'Disk used')}" aria-valuenow="${usedPct}" aria-valuemin="0" aria-valuemax="100"><i style="width:${usedPct}%"></i></div></div>
    </div>
    <div class="block" style="margin-top:12px"><dl class="kv">
      <dt>${L('出口', 'Exit')}</dt><dd>${esc(exitLabel(vmExit(v)))}${v.route === 'default' ? `<span class="chip">${L('跟随默认', 'follows default')}</span>` : ''}${btn(L('更换', 'Change'), 'dlg', { id: 'route', vm: v.name, cls: 'btn--sm btn--ghost' })}</dd>
      <dt>${L('出口 IP', 'Exit IP')}</dt><dd>${e && e.base ? `${esc(e.base.ip)} · ${esc(e.base.place)}` : e && e.kind === 'warp' ? '203.0.113.21' : e && e.kind === 'mihomo' ? '203.0.113.30' : vmExit(v) === 'noexit' ? L('无外部网络', 'no external network') : L('本机网络', 'this host’s network')}</dd>
      <dt>${L('虚拟机 IP', 'VM IP')}</dt><dd><code>${esc(v.ip)}</code></dd>
      <dt>${L('时区 · 语言', 'Time zone · locale')}</dt><dd>${e ? `${esc(e.tz === 'auto' ? e.tzAuto : e.tz)} · ${esc(e.locale === 'auto' ? e.localeAuto : e.locale)}` : 'UTC · en_US.UTF-8'}</dd>
      <dt>QEMU</dt><dd>${esc(vmBuild(v))}${v.qemu === 'default' ? `<span class="chip">${L('跟随默认构建', 'default build')}</span>` : `<span class="chip">${L('固定', 'pinned')}</span>`}${v.avx ? '<span class="chip chip--line">AVX</span>' : ''}<button type="button" class="linkbtn" data-a="vm-tab" data-id="adv">${L('在“高级”里更改', 'Change under Advanced')}</button></dd>
    </dl></div>`;
  },
  snaps(v) {
    const b = vmBuild(v);
    const rows = v.snaps.map((s) => {
      const blocked = s.ram && s.build !== b;
      return `<div class="li"><span class="ei" style="color:var(--text-2)">${ic('camera')}</span><div class="grow"><div class="name">${esc(s.name)} <span class="chip ${s.ram ? 'chip--info' : ''}">${s.ram ? L('内存 + 磁盘', 'RAM + disk') : L('仅磁盘', 'Disk only')}</span></div>
        <div class="sub">QEMU ${esc(s.build)} · ${esc(P(s.at))} · ${esc(s.size)}</div>
        ${blocked ? `<div class="sub" style="color:var(--warn)">${L(`这是在 QEMU ${esc(s.build)} 上拍的内存快照；${esc(v.name)} 现在用 ${esc(b)}，换回 ${esc(s.build)} 才能恢复。`, `This RAM snapshot was taken on QEMU ${esc(s.build)}; ${esc(v.name)} now uses ${esc(b)}. Switch back to ${esc(s.build)} to restore it.`)}</div>` : ''}</div>
        <div class="acts">${btn(L('恢复…', 'Restore…'), 'dlg', { id: 'restoreSnap', vm: v.name, cls: 'btn--sm', dis: blocked || v.state === 'starting', extra: `data-snap="${esc(s.name)}"` })}${btn(L('删除…', 'Delete…'), 'dlg', { id: 'rmSnap', vm: v.name, cls: 'btn--sm btn--ghost btn--danger-text', extra: `data-snap="${esc(s.name)}"` })}</div>${progressBar(taskFor('snap', `${v.name}/${s.name}`), 'edge-progress')}</div>`;
    }).join('');
    return `<div class="block-head"><p class="hint" style="margin:0;max-width:60ch">${L('内存快照连运行状态一起保存，只能恢复到拍摄它的那个 QEMU 构建和设置。磁盘快照没有这个限制，恢复后虚拟机从关机状态开始。', 'A RAM snapshot keeps the running state too and restores only into the QEMU build and settings that took it. A disk snapshot has no such limit; the VM starts from off after a restore.')}</p>${btn(L('创建快照…', 'Take a snapshot…'), 'dlg', { id: 'snap', vm: v.name, cls: 'btn--primary btn--sm', icon: 'camera' })}</div>
      ${v.snaps.length ? `<div class="list">${rows}</div>` : emptyBlock('camera', L('还没有快照', 'No snapshots yet'), L('升级或做实验之前拍一个，出问题时能退回来。', 'Take one before an upgrade or an experiment so you can go back.'), '')}`;
  },
  ports(v) {
    const f = S.ui.portForm || (S.ui.portForm = { h: '', g: '', udp: false });
    return `<p class="hint" style="margin:0 0 12px">${L('把主机上的端口转到虚拟机里。', 'Forward a port on this host into the VM.')} <code>pvm map ${esc(v.name)} ${L('主机端口', 'host')}:${L('虚拟机端口', 'vm')}</code></p>
      ${v.ports.length ? `<div class="list">${v.ports.map((p) => `<div class="li">${ic('ports')}<div class="grow"><div class="name"><code>${L('主机', 'host')} ${p.h}</code> → <code>${esc(v.name)}:${p.g}</code></div><div class="sub">${p.udp ? 'UDP' : 'TCP'}</div></div><div class="acts">${btn(L('移除', 'Remove'), 'port-rm', { vm: v.name, id: `${p.h}/${p.udp ? 'udp' : 'tcp'}`, cls: 'btn--sm btn--ghost', aria: L(`移除端口映射 ${p.h}`, `Remove port map ${p.h}`) })}</div></div>`).join('')}</div>` : `<p class="hint">${L('还没有端口映射。', 'No port maps yet.')}</p>`}
      <div class="block" style="margin-top:12px"><div class="block-head"><h3>${L('添加端口映射', 'Add a port map')}</h3></div>
        <div class="row-gap" style="align-items:flex-end">
          <div class="field" style="width:130px"><label for="pm-h">${L('主机端口', 'Host port')}</label><input id="pm-h" class="input" inputmode="numeric" data-i="port-h" value="${esc(f.h)}" placeholder="8081"></div>
          <span aria-hidden="true" style="padding-bottom:8px">→</span>
          <div class="field" style="width:130px"><label for="pm-g">${L('虚拟机端口', 'VM port')}</label><input id="pm-g" class="input" inputmode="numeric" data-i="port-g" value="${esc(f.g)}" placeholder="3000"></div>
          <label class="check" style="padding-bottom:6px"><input type="checkbox" data-c="port-udp" ${f.udp ? 'checked' : ''}>UDP</label>
          ${btn(L('添加', 'Add'), 'port-add', { vm: v.name, cls: 'btn--primary' })}
        </div><div class="err" id="port-err" role="alert"></div></div>`;
  },
  mounts(v) {
    const ws = D().ws.filter((w) => w.vm === v.name);
    return `<p class="hint" style="margin:0 0 12px">${L('这台虚拟机用到的主机文件夹。工作区在“工作区”页管理。', 'Host folders this VM uses. Manage workspaces on the Workspaces page.')}</p>
      ${ws.length ? `<div class="list">${ws.map((w) => `<div class="li">${ic('folder')}<div class="grow"><div class="name">${esc(w.id)} ${modeChip(w.mode)}</div><div class="ws-path"><span>${esc(w.host)}</span>${ic(w.mode === 'mount' ? 'link' : 'refresh')}<span>${esc(v.name)}:${esc(w.guest)}</span></div></div><div class="acts">${btn(L('打开主机文件夹', 'Open host folder'), 'host-folder', { id: w.host, cls: 'btn--sm' })}${btn(L('工作区', 'Workspace'), 'nav', { id: 'ws', cls: 'btn--sm btn--ghost' })}</div></div>`).join('')}</div>` : `<p class="hint">${L('没有挂载。', 'Nothing mounted.')}</p>`}
      <div style="margin-top:12px" class="row-gap">${btn(L('挂载文件夹…', 'Mount a folder…'), 'dlg', { id: 'mount', vm: v.name, cls: 'btn--sm', icon: 'plus' })}${btn(L('新建工作区…', 'New workspace…'), 'dlg', { id: 'ws', vm: v.name, cls: 'btn--sm btn--ghost' })}</div>`;
  },
  apps(v) {
    const progs = v.apps.concat(v.cli);
    return `<div class="block-head"><h2 class="h2" style="margin:0">${L('已装程序', 'Installed programs')}</h2>${btn(L('安装程序…', 'Install programs…'), 'dlg', { id: 'install', vm: v.name, cls: 'btn--sm', icon: 'download' })}</div>
      <div class="list">${progs.map((pid) => {
        const p = prog(pid);
        const id = `${v.name}/${pid}`;
        return `<div class="li">${appIcon(pid, 'appicon--sm')}<div class="grow"><div class="name">${esc(p.name)}</div><div class="sub">${p.gui ? L('图形程序', 'Graphical') : L('命令行程序，在终端里用', 'Command line, used in a terminal')}</div></div><div class="acts">${p.gui ? `${btn(L('打开', 'Open'), 'launch', { app: id, cls: 'btn--sm', extra: 'data-src="detail"' })}<button type="button" class="btn btn--sm btn--icon" data-a="app-menu" data-app="${esc(id)}" data-src="detail" aria-haspopup="menu" aria-label="${esc(L(`${p.name} 的更多操作`, `More for ${p.name}`))}">${ic('more')}</button>` : btn(L('在终端里打开', 'Open in a terminal'), 'vm-term', { vm: v.name, cls: 'btn--sm' })}</div></div>`;
      }).join('')}</div>
      <div class="section"><h2 class="h2">${L('应用设置', 'App settings')}</h2>${(() => {
        const dr = vmSetDraft(v);
        const flags = setFlags(v.set, dr.set);
        return `${appSettingsForm(dr.set, 'vmset', v.name)}
      ${flags.length ? `<div class="cmdline" style="margin-top:12px"><code>${esc(`pvm app config ${v.name} ${flags.join(' ')}`)}</code></div>` : ''}
      <div class="row-gap" style="margin-top:12px">${btn(L('保存设置', 'Save settings'), 'appset-save', { vm: v.name, cls: 'btn--primary', id: 'vmset', dis: !flags.length })}<span class="hint">${L('剪贴板、缩放和静音立即生效；其他的对之后打开的程序生效。', 'Clipboard, scale and silence apply now; the rest apply to programs opened later.')}</span></div>`;
      })()}</div>`;
  },
  adv(v) {
    const d = D();
    const running = v.state !== 'stopped';
    const missing = !buildOk(vmBuild(v)) ? vmBuild(v) : null;
    return `<div class="setrows">
      <div class="setrow"><div class="k"><b>${L('QEMU 构建', 'QEMU build')}</b><span class="hint">${L('这台虚拟机使用的 QEMU 构建，从下次启动起生效。RAM 快照只能恢复到创建它的构建和设置。', 'The QEMU build this VM runs on, from its next start on. A RAM snapshot restores only into the build and settings that took it.')}</span>${running ? `<span class="hint" style="display:block;color:var(--warn)">${L(`先停止 ${esc(v.name)} 才能更换。`, `Stop ${esc(v.name)} to change it.`)}</span>` : ''}</div>
        <div class="v"><select class="select" data-c="vm-qemu" data-vm="${esc(v.name)}" aria-label="${L('QEMU 构建', 'QEMU build')}" ${running ? 'disabled' : ''}>${opt('default', L(`跟随默认（${d.defaultBuild || '—'}）`, `Default (${d.defaultBuild || '—'})`), v.qemu)}${d.builds.map((b) => opt(b.tag, `QEMU ${b.tag}${b.rec ? L('（推荐）', ' (recommended)') : ''}`, v.qemu)).join('')}${missing ? opt(missing, L(`QEMU ${missing}（未安装）`, `QEMU ${missing} (not installed)`), v.qemu) : ''}</select></div></div>
      <div class="setrow"><div class="k"><b>${L('WHPX 下启用 AVX', 'AVX on WHPX')}</b><span class="hint">${L('让虚拟机使用主机的 AVX。pvm 会在客户机内核参数中加入 clearcpuid=user_shstk,ibt，并重启虚拟机来检查和应用它。', 'Gives the VM the host’s AVX. pvm adds clearcpuid=user_shstk,ibt to the guest kernel and restarts it to check and apply it.')}</span></div>
        <div class="v"><label class="switch"><input type="checkbox" role="switch" data-c="vm-avx" data-vm="${esc(v.name)}" ${v.avx ? 'checked' : ''} aria-label="${L('WHPX 下启用 AVX', 'AVX on WHPX')}"></label></div></div>
      <div class="setrow"><div class="k"><b>${L('默认虚拟机', 'Default VM')}</b><span class="hint">${L('pvm 命令没有指定虚拟机、当前文件夹也不在任何工作区里时，使用这台虚拟机。', 'The VM that pvm commands use when none is named and the folder is not in a workspace.')}</span></div>
        <div class="v">${d.defaultVm === v.name ? `<span class="chip chip--accent">${L('已是默认', 'Default')}</span>${btn(L('取消默认', 'Clear'), 'vm-default', { vm: v.name, id: 'clear', cls: 'btn--sm btn--ghost' })}` : btn(L('设为默认', 'Make default'), 'vm-default', { vm: v.name, id: 'set', cls: 'btn--sm' })}</div></div>
      <div class="setrow"><div class="k"><b>${L('调整资源', 'Resources')}</b><span class="hint">${v.cpus} CPU · ${v.mem} GB · ${v.disk} GB</span></div><div class="v">${btn(L('调整…', 'Resize…'), 'dlg', { id: 'resize', vm: v.name, cls: 'btn--sm' })}</div></div>
      <div class="setrow"><div class="k"><b style="color:var(--danger)">${L('删除虚拟机', 'Delete the VM')}</b><span class="hint">${L('删除磁盘、快照和端口映射。主机上的工作区文件夹不受影响。', 'Removes its disk, snapshots and port maps. Workspace folders on this host stay.')}</span></div><div class="v">${btn(L(`删除 ${esc(v.name)}…`, `Delete ${esc(v.name)}…`), 'dlg', { id: 'rmVm', vm: v.name, cls: 'btn--sm btn--danger-text' })}</div></div>
    </div>`;
  },
};

function vmSetDraft(v) {
  if (!S.ui.setDraft || S.ui.setDraft.vm !== v.name) S.ui.setDraft = { vm: v.name, set: { ...v.set } };
  return S.ui.setDraft;
}
/* app settings form: common first, advanced folded */
function appSettingsForm(s, scope, vmName) {
  const sel = (key, label, opts, hint) => `<div class="setrow"><div class="k"><b id="${scope}-${key}-l">${label}</b>${hint ? `<span class="hint">${hint}</span>` : ''}</div><div class="v"><select class="select" data-c="set" data-scope="${scope}" data-key="${key}" ${vmName ? `data-vm="${esc(vmName)}"` : ''} aria-labelledby="${scope}-${key}-l">${opts.map(([v2, zh, en]) => opt(v2, L(zh, en), s[key])).join('')}</select></div></div>`;
  return `<div class="setrows">
      ${sel('clipboard', L('剪贴板', 'Clipboard'), [['both', '双向', 'Both ways'], ['to-guest', '主机到虚拟机', 'Host to VM'], ['to-host', '虚拟机到主机', 'VM to host'], ['off', '关闭', 'Off']])}
      ${sel('drop', L('拖放文件', 'Drop files'), [['on', '开启，上传到虚拟机的 ~/Downloads', 'On, uploads to ~/Downloads in the VM'], ['off', '关闭', 'Off']])}
      ${sel('audio', L('音频', 'Audio'), [['out', '虚拟机声音从主机扬声器播放', 'VM sound on the host speakers'], ['both', '扬声器和主机麦克风', 'Speakers and the host microphone'], ['off', '关闭', 'Off']])}
      ${sel('scale', L('窗口缩放', 'Window scale'), [['1', '不缩放', 'None'], ['1.25', '1.25×', '1.25×'], ['1.5', '1.5×', '1.5×'], ['2', '2×', '2×']], L('虚拟机用更少的像素绘制窗口，再由主机放大显示，画得更快，略显模糊。', 'The VM draws windows at fewer pixels and the host enlarges them: faster, slightly softer.'))}
    </div>
    <details class="fold flat" style="margin-top:10px" ${S.ui.appsFold ? 'open' : ''} data-fold="appsFold"><summary>${ic('chev', 'chev')}${L('高级', 'Advanced')}<span class="hint">${L('渲染进程 CPU、静音、密钥环', 'Render CPUs, silence, keyring')}</span></summary>
      <div class="fold-body" style="padding:10px 0 0;border:0"><div class="setrows">
        ${sel('renderCpus', L('渲染进程 CPU 数', 'Render process CPUs'), [[2, '2 个 vCPU（默认）', '2 vCPUs (default)'], [1, '1 个 vCPU', '1 vCPU'], [4, '4 个 vCPU', '4 vCPUs'], [0, '不限制', 'No limit']], L('只限制 Chromium 和 Electron 程序（比如 Claude Desktop）的渲染进程。', 'Limits only the renderers of Chromium and Electron programs such as Claude Desktop.'))}
        ${sel('silence', L('静音', 'Silence'), [['skip', '不发送，节省 CPU', 'Not sent, saves CPU'], ['send', '和其他声音一样发送', 'Sent like any other sound']])}
        ${sel('keyring', L('密钥环', 'Keyring'), [['off', '交给虚拟机', 'Left to the VM'], ['host', '密码保存在本机', 'Password kept on this host']], L('密码保存在本机时，pvm 在应用启动前解锁 login 密钥环，Claude Desktop 等应用因此保持登录。', 'With the password on this host, pvm unlocks the login keyring before apps start, so apps like Claude Desktop stay signed in.'))}
      </div></div>
    </details>`;
}
function setFlags(a, b) {
  const map = { clipboard: '--clipboard', drop: '--drop', audio: '--audio', scale: '--scale', renderCpus: '--render-cpus', silence: '--audio-silence', keyring: '--keyring' };
  return Object.keys(map).filter((k) => String(a[k]) !== String(b[k])).map((k) => `${map[k]} ${b[k]}`);
}

/* ===== Create ===== */
function createDefaults() {
  const names = D().vms.map((v) => v.name);
  let n = 1;
  while (names.includes(`dev${n}`)) n += 1;
  return { name: `dev${n}`, image: 'ubuntu:26.04', user: 'dev', cpus: 4, mem: 8, disk: 40, exit: 'default', progs: { 'claude-desktop': true, firefox: false, 'claude-code': false, codex: false }, set: APPSET(), qemu: 'default', avx: true, showSet: false };
}
function createCmd(f) {
  const parts = [`pvm create --image ${f.image} --name ${f.name || '…'} --user ${f.user || '…'}`];
  parts.push(`--cpus ${f.cpus} --mem ${f.mem * 1024} --disk ${f.disk}`);
  if (f.qemu !== 'default') parts.push(`--qemu ${f.qemu}`);
  if (f.avx) parts.push('--avx');
  const cmds = [parts.join(' ')];
  const pr = Object.keys(f.progs).filter((k) => f.progs[k]);
  if (pr.length) cmds.push(`pvm app install ${f.name} ${pr.join(' ')}`);
  if (f.exit !== 'default') cmds.push(`pvm route ${f.name} --via ${f.exit}`);
  const flags = setFlags(APPSET(), f.set);
  if (flags.length) cmds.push(`pvm app config ${f.name} ${flags.join(' ')}`);
  return cmds;
}
function nameError(n) {
  if (!n) return L('起个名字。', 'Give it a name.');
  if (!/^[a-z][a-z0-9-]{0,30}$/.test(n)) return L('只能用小写字母、数字和连字符，以字母开头。', 'Use lowercase letters, digits and hyphens, starting with a letter.');
  if (getVm(n)) return L(`已经有一台叫 ${n} 的虚拟机。`, `There is already a VM called ${n}.`);
  return '';
}
function vCreate() {
  const d = D();
  const head = pageHead(L('新建虚拟机', 'New VM'), L('填好名称和镜像就能创建，其他都有默认值，创建后还能改。', 'A name and an image are enough; everything else has a default and can change later.'));
  const c = S.ui.create;
  if (c) {
    const t = d.tasks.find((x) => x.id === c.task);
    const done = t && t.state === 'done';
    const failed = t && t.state === 'fail';
    return `<div class="page">${head}<div class="block"><div class="block-head"><h3>${done ? L(`${esc(c.name)} 已创建，正在运行`, `${esc(c.name)} is created and running`) : L(`正在创建 ${esc(c.name)}`, `Creating ${esc(c.name)}`)}</h3>${t && t.state === 'run' ? `<span class="hint">${L('可以离开这一页，进度在任务面板里。', 'You can leave this page; progress stays in the task panel.')}</span>` : ''}</div>
      ${t ? `${t.state === 'run' ? progressBar(t) : ''}<ol class="steps" style="margin-top:12px" data-steps="${t.id}">${stepItems(t)}</ol>` : ''}
      <div class="row-gap" style="margin-top:16px">${done ? `${btn(L(`打开 ${esc(c.name)}`, `Open ${esc(c.name)}`), 'vm-open', { vm: c.name, cls: 'btn--primary' })}${btn(L('去“应用”页', 'Go to Apps'), 'nav', { id: 'apps' })}${btn(L('再建一台', 'Create another'), 'create-again', { cls: 'btn--ghost' })}` : failed ? btn(L('返回修改', 'Back to the form'), 'create-again') : btn(L('查看命令和输出', 'Show command and output'), 'show-task', { id: t && t.id, cls: 'btn--ghost' })}</div></div></div>`;
  }
  const f = S.ui.createForm || (S.ui.createForm = createDefaults());
  const noQemu = !d.builds.length;
  const exits = [['default', L(`跟随默认（${exitLabel(d.defaultExit)}）`, `Default (${exitLabel(d.defaultExit)})`)]].concat(d.exits.map((e) => [e.name, `${e.name} · ${kindLabel(e.kind)}`]), [['direct', L('直连', 'direct')], ['noexit', L('不联网', 'noexit')]]);
  const ne = nameError(f.name);
  return `<div class="page">${head}
    ${noQemu ? notice('warn', 'warning', `<b>${L('还没有安装 QEMU', 'QEMU is not installed yet')}</b><br>${L('装好 QEMU 才能创建虚拟机。', 'Install QEMU before creating a VM.')}`, btn(L('去安装 QEMU', 'Install QEMU'), 'nav', { id: 'qemu', cls: 'btn--sm btn--primary' })) : ''}
    <form id="createForm" class="form-stack" style="margin-top:${noQemu ? 14 : 0}px" novalidate>
      <div class="block"><div class="form-grid">
        <div class="field"><label for="cf-name">${L('名称', 'Name')}</label><input id="cf-name" class="input" data-i="cf" data-key="name" value="${esc(f.name)}" autocomplete="off" spellcheck="false" aria-describedby="cf-name-err" aria-invalid="${!!ne}"><span class="err" id="cf-name-err">${esc(ne)}</span></div>
        <div class="field"><label for="cf-image">${L('镜像', 'Image')}</label><select id="cf-image" class="select" data-c="cf" data-key="image">${['ubuntu:26.04', 'ubuntu:24.04', 'debian:13'].map((x) => opt(x, x, f.image)).join('')}</select></div>
        <div class="field"><label for="cf-user">${L('用户名', 'User name')}</label><input id="cf-user" class="input" data-i="cf" data-key="user" value="${esc(f.user)}" autocomplete="off" spellcheck="false"></div>
      </div></div>
      <div class="block"><div class="block-head"><h3>${L('资源', 'Resources')}</h3><span class="hint">${L('这台电脑有 12 个逻辑处理器、32 GB 内存。', 'This host has 12 logical processors and 32 GB of memory.')}</span></div>
        <div class="form-stack">
          ${slider('cpus', 'CPU', f.cpus, 1, 12, 1, '')}
          ${slider('mem', L('内存', 'Memory'), f.mem, 2, 24, 1, ' GB')}
          ${slider('disk', L('磁盘', 'Disk'), f.disk, 10, 200, 5, ' GB')}
        </div></div>
      <div class="block"><div class="form-grid">
        <div class="field"><label for="cf-exit">${L('出口', 'Exit')}</label><select id="cf-exit" class="select" data-c="cf" data-key="exit">${exits.map(([v2, l2]) => opt(v2, l2, f.exit)).join('')}</select><span class="hint">${L('虚拟机通过它上网。', 'The VM reaches the internet through it.')}</span></div>
      </div></div>
      <div class="block"><div class="block-head"><h3>${L('程序', 'Programs')}</h3><span class="hint">${L('创建时一起装好，之后也能装。', 'Installed with the VM; more can be added later.')}</span></div>
        <div class="form-grid">${CATALOG.map((pid) => `<label class="check"><input type="checkbox" data-c="cf-prog" data-key="${pid}" ${f.progs[pid] ? 'checked' : ''}><span>${esc(prog(pid).name)}<small>${prog(pid).gui ? L('图形程序', 'Graphical') : L('命令行', 'Command line')}</small></span></label>`).join('')}</div></div>
      <div class="block"><div class="block-head"><h3>${L('应用设置', 'App settings')}</h3><button type="button" class="btn btn--sm btn--ghost" data-a="cf-showset" aria-expanded="${f.showSet}">${f.showSet ? L('收起', 'Hide') : L('展开', 'Show')}</button></div>
        <p class="hint" style="margin:0">${L('使用默认设置，创建后可以在虚拟机的“应用”标签里修改。', 'Uses the defaults; change them later on the VM’s Apps tab.')}</p>
        ${f.showSet ? `<div style="margin-top:12px">${appSettingsForm(f.set, 'cf', '')}</div>` : ''}</div>
      <details class="fold" ${S.ui.cfAdv ? 'open' : ''} data-fold="cfAdv"><summary>${ic('chev', 'chev')}${L('高级', 'Advanced')}<span class="hint">QEMU ${esc(f.qemu === 'default' ? d.defaultBuild || '—' : f.qemu)}${f.avx ? ' · AVX' : ''}</span></summary>
        <div class="fold-body"><div class="form-grid" style="margin-top:10px">
          <div class="field"><label for="cf-qemu">${L('QEMU 构建', 'QEMU build')}</label><select id="cf-qemu" class="select" data-c="cf" data-key="qemu">${opt('default', L(`默认（${d.defaultBuild || '—'}）`, `Default (${d.defaultBuild || '—'})`), f.qemu)}${d.builds.map((b) => opt(b.tag, `QEMU ${b.tag}`, f.qemu)).join('')}</select></div>
          <div class="field"><span class="flabel">${L('WHPX 下启用 AVX', 'AVX on WHPX')}</span><label class="switch"><input type="checkbox" role="switch" data-c="cf" data-key="avx" ${f.avx ? 'checked' : ''}><span class="hint">${L('让虚拟机使用主机的 AVX', 'Give the VM the host’s AVX')}</span></label></div>
        </div></div></details>
      <div class="block" style="background:var(--bg-sunken)"><div class="block-head"><h3>${L('将要运行', 'Will run')}</h3></div><div id="cf-cmd">${createCmd(f).map((c) => `<div class="cmdline" style="margin-bottom:6px"><code>${esc(c)}</code></div>`).join('')}</div></div>
      <div class="row-gap"><button type="submit" class="btn btn--primary" data-a="create" ${noQemu ? 'disabled' : ''}>${L(`创建 ${esc(f.name || '虚拟机')}`, `Create ${esc(f.name || 'the VM')}`)}</button><button type="button" class="btn btn--ghost" data-a="cf-reset">${L('恢复默认', 'Reset')}</button></div>
    </form></div>`;
}
function slider(key, label, val, min, max, step, unit) {
  return `<div class="field"><label for="cf-${key}">${label}</label><div class="slider-row"><input id="cf-${key}" type="range" min="${min}" max="${max}" step="${step}" value="${val}" data-i="cf" data-key="${key}" aria-valuetext="${val}${unit}"><output for="cf-${key}" id="cf-${key}-out">${val}${unit}</output></div></div>`;
}

/* ===== Exits ===== */
function exitUsers(name) {
  const d = D();
  const vms = d.vms.filter((v) => vmExit(v) === name);
  const rules = d.rules.filter((r) => r.to === name);
  return { vms, rules };
}
function usedLine(name) {
  const u = exitUsers(name);
  const vm = u.vms.map((v) => `${v.name}${v.route === 'default' ? L('（跟随默认）', ' (default)') : ''}`);
  const parts = [];
  if (vm.length) parts.push(L(`虚拟机：${vm.join('、')}`, `VMs: ${vm.join(', ')}`));
  if (u.rules.length) parts.push(L(`规则：${u.rules.map((r) => r.value).join('、')}`, `Rules: ${u.rules.map((r) => r.value).join(', ')}`));
  return parts.length ? esc(parts.join(L('；', '; '))) : L('没有虚拟机或规则在用', 'Not used by any VM or rule');
}
const EXIT_IC = { pvm: 'server', warp: 'cloud', mihomo: 'route', direct: 'globe', noexit: 'lock' };
function exitSub(e) {
  if (e.kind === 'pvm') return `pvm-exit · ${esc(e.base ? e.base.place : e.server)}`;
  if (e.kind === 'warp') return `WARP · ${L('免费账户', 'free account')}`;
  return `Mihomo · ${esc(e.chain.join(' → '))}`;
}
function exitItem(name, icon, title, sub, extra = '') {
  const cur = S.ui.exitSel === name;
  const u = exitUsers(name);
  const n = u.vms.length;
  return `<button type="button" class="exit-item" data-a="exit-sel" data-id="${esc(name)}" aria-current="${cur}"><span class="ei">${ic(icon)}</span><span class="grow"><span class="name">${title}${D().defaultExit === name ? `<span class="chip chip--accent">${L('默认', 'Default')}</span>` : ''}${extra}</span><span class="sub">${sub}${n ? ` · ${L(`${n} 台虚拟机`, `${n} VM${n > 1 ? 's' : ''}`)}` : ''}</span></span>${progressBar(taskFor('exit', name), 'edge-progress')}</button>`;
}
function pendingExitItem() {
  const p = S.ui.pendingExit;
  const t = p && D().tasks.find((x) => x.id === p.task);
  if (!t || t.state !== 'run') return '';
  return `<div class="exit-item" aria-busy="true"><span class="ei">${ic(EXIT_IC[p.kind] || 'server')}</span><span class="grow"><span class="name">${esc(p.name)}</span><span class="sub">${L('正在添加', 'Adding')} · <span data-ts="${t.id}">${esc(P(t.steps[t.i].label))}</span></span></span>${progressBar(t, 'edge-progress')}</div>`;
}
function vExits() {
  const d = D();
  const tabs = `<div class="seg" role="group" aria-label="${L('出口页', 'Exits page')}" style="margin-bottom:14px"><button type="button" aria-pressed="${S.ui.exitsTab === 'exits'}" data-a="exits-tab" data-id="exits">${L(`出口 · ${d.exits.length}`, `Exits · ${d.exits.length}`)}</button><button type="button" aria-pressed="${S.ui.exitsTab === 'rules'}" data-a="exits-tab" data-id="rules">${L(`路由规则 · ${d.rules.length}`, `Routing rules · ${d.rules.length}`)}</button></div>`;
  const defBar = `<div class="default-exit"><label for="defExit">${L('默认出口', 'Default exit')}</label><select id="defExit" class="select" data-c="defExit">${d.exits.map((e) => opt(e.name, `${e.name} · ${kindLabel(e.kind)}`, d.defaultExit)).join('')}${opt('direct', L('直连', 'direct'), d.defaultExit)}${opt('noexit', L('不联网', 'noexit'), d.defaultExit)}</select><span class="hint">${L('没有单独设置出口的虚拟机用它。', 'For VMs without an exit of their own.')} ${(() => { const f = d.vms.filter((v) => v.route === 'default').map((v) => v.name); return f.length ? L(`现在：${esc(f.join('、'))}`, `Now: ${esc(f.join(', '))}`) : ''; })()}</span>${progressBar(taskFor('exit', '__default'), '')}</div>`;
  const head = pageHead(L('出口', 'Exits'), L('虚拟机通过出口上网。每个出口有自己的时区、语言和 IP 漂移保护。', 'VMs reach the internet through an exit. Each exit has its own time zone, locale and IP drift protection.'), btn(L('添加出口', 'Add an exit'), 'dlg', { id: 'addExit', cls: 'btn--primary', icon: 'plus' }));
  if (S.ui.exitsTab === 'rules') return `<div class="page page--wide">${head}${defBar}${tabs}${rulesEditor()}</div>`;
  const list = `<div class="exit-list" role="list">
      ${d.exits.length ? '' : `<p class="hint" style="margin:4px 12px 8px">${L('还没有添加出口。虚拟机现在直接用本机网络。', 'No exits yet. VMs use this host’s network directly.')}</p>`}
      ${d.exits.map((e) => exitItem(e.name, EXIT_IC[e.kind], esc(e.name), exitSub(e), e.missing ? `<span class="warnic" role="img" aria-label="${L('节点已不在订阅中', 'Node no longer in the subscription')}">${ic('warning')}</span>` : '')).join('')}
      ${pendingExitItem()}
      <div class="list-label">${L('内置', 'Built in')}</div>
      ${exitItem('direct', 'globe', L('直连', 'direct'), L('用本机网络', 'this host’s network'))}
      ${exitItem('noexit', 'lock', L('不联网', 'noexit'), L('没有外部网络', 'no external network'))}
    </div>`;
  const sel = S.ui.exitSel;
  const e = getExit(sel);
  const detail = e ? exitDetail(e) : (sel === 'direct' || sel === 'noexit') ? builtinDetail(sel) : `<p class="hint">${L('选一个出口。', 'Pick an exit.')}</p>`;
  return `<div class="page page--wide">${head}${defBar}${tabs}<div class="split"><div>${list}</div><div>${detail}</div></div></div>`;
}
function builtinDetail(name) {
  const d = D();
  const text = name === 'direct'
    ? L('不经过任何出口，虚拟机直接用本机的网络上网。', 'No exit: the VM uses this host’s network directly.')
    : L('没有外部网络：不经过本机，也不经过任何出口。SSH、挂载和本机端口映射照常工作。作为规则的去向时，只拦截匹配的域名或 IP 段。', 'No external network, neither through this host nor any exit. SSH, mounts and host port maps stay up. As a rule’s target it blocks just the matched domains or CIDR.');
  return `<div class="detail-head"><h2>${name === 'direct' ? L('直连', 'direct') : L('不联网', 'noexit')} <span class="chip">${L('内置', 'Built in')}</span></h2><div class="acts">${d.defaultExit === name ? '' : btn(L('设为默认出口', 'Make default'), 'exit-default', { id: name, cls: 'btn--sm' })}</div></div>
    <div class="block"><p style="margin:0">${text}</p><p class="hint" style="margin:10px 0 0">${usedLine(name)}</p></div>`;
}
function tzRows(e) {
  const tzs = ['Asia/Tokyo', 'Asia/Shanghai', 'Asia/Singapore', 'America/Los_Angeles', 'Europe/London', 'UTC'];
  const locs = ['ja_JP.UTF-8', 'zh_CN.UTF-8', 'en_US.UTF-8', 'en_SG.UTF-8', 'en_GB.UTF-8'];
  return `<div class="block"><div class="block-head"><h3>${L('时区和语言', 'Time zone and locale')}</h3><span class="hint">${L('默认跟随出口 IP 所在地，和 IP 保持一致。', 'Follow where the exit IP is, so they match.')}</span></div>
    <div class="form-grid">
      <div class="field"><label for="tz-${esc(e.name)}">${L('时区', 'Time zone')}</label><select id="tz-${esc(e.name)}" class="select" data-c="exit-tz" data-id="${esc(e.name)}">${opt('auto', L(`自动（${e.tzAuto}）`, `Auto (${e.tzAuto})`), e.tz)}${tzs.map((x) => opt(x, x, e.tz)).join('')}</select></div>
      <div class="field"><label for="loc-${esc(e.name)}">${L('语言区域', 'Locale')}</label><select id="loc-${esc(e.name)}" class="select" data-c="exit-locale" data-id="${esc(e.name)}">${opt('auto', L(`自动（${e.localeAuto}）`, `Auto (${e.localeAuto})`), e.locale)}${locs.map((x) => opt(x, x, e.locale)).join('')}</select></div>
    </div><p class="hint" style="margin:8px 0 0">${L('改动在虚拟机下次连上这个出口时生效。', 'Changes apply the next time a VM connects through this exit.')}</p></div>`;
}
function testBlock(e, label, sub) {
  const t = taskFor('exit', e.name);
  const running = t && t.kind === 'exittest';
  const r = e.test;
  let res = '';
  if (running) res = `<div class="test-result"><span class="spinner" aria-hidden="true"></span><span data-ts="${t.id}">${esc(P(t.steps[t.i].label))}</span></div>`;
  else if (r) res = `<div class="test-result" role="status">${r.ok ? `<span class="chip chip--ok">${ic('check')}${L('通过', 'Passed')}</span>` : `<span class="chip chip--warn">${ic('warning')}${L('有问题', 'Problem')}</span>`}${r.items.map(([k, v2]) => `<span>${esc(P(k))} <b>${esc(P(v2))}</b></span>`).join('')}</div>`;
  return `<div class="block"><div class="block-head"><h3>${L('测试', 'Test')}</h3>${btn(label, 'exit-test', { id: e.name, cls: 'btn--sm', icon: 'pulse', dis: running })}</div><p class="hint" style="margin:0">${sub}</p>${res}</div>`;
}
function exitDetail(e) {
  const head = `<div class="detail-head"><h2>${esc(e.name)} <span class="chip chip--line">${kindLabel(e.kind)}</span>${D().defaultExit === e.name ? `<span class="chip chip--accent">${L('默认', 'Default')}</span>` : ''}</h2>
    <div class="acts">${D().defaultExit === e.name ? '' : btn(L('设为默认', 'Make default'), 'exit-default', { id: e.name, cls: 'btn--sm' })}<button type="button" class="btn btn--sm btn--icon" data-a="exit-menu" data-id="${esc(e.name)}" aria-haspopup="menu" aria-label="${esc(L(`${e.name} 的更多操作`, `More for ${e.name}`))}">${ic('more')}</button></div></div>
    <p class="hint" style="margin:-6px 0 12px">${usedLine(e.name)}</p>`;
  if (e.kind === 'pvm') return head + pvmDetail(e);
  if (e.kind === 'warp') return head + warpDetail(e);
  return head + mihomoDetail(e);
}
function pvmDetail(e) {
  const scopes = [['city', '同一城市', 'Same city'], ['region', '同一地区', 'Same region'], ['country', '同一国家', 'Same country'], ['any', '不限', 'Anywhere']];
  return `<div class="block"><div class="block-head"><h3>${L('连接', 'Connection')}</h3></div><dl class="kv">
      <dt>${L('服务器', 'Server')}</dt><dd><code>${esc(e.server)}</code></dd>
      <dt>${L('端点', 'Endpoint')}</dt><dd><code>${esc(e.endpoint)}</code></dd>
      <dt>${L('传输方式', 'Transport')}</dt><dd><select class="select select--sm" style="width:auto" data-c="exit-transport" data-id="${esc(e.name)}" aria-label="${L('传输方式', 'Transport')}">${opt('auto', L('自动', 'Auto'), e.transport)}${opt('udp', 'UDP', e.transport)}${opt('tcp', L('TCP（UDP 被挡时用）', 'TCP (when UDP is blocked)'), e.transport)}</select></dd>
      <dt>${L('隧道 IP', 'Tunnel IP')}</dt><dd><code>${esc(e.tunnel)}</code></dd>
    </dl></div>
    ${tzRows(e)}
    <div class="block"><div class="block-head"><h3>${L('IP 漂移保护', 'IP drift protection')}</h3>${btn(L('重新绑定', 'Rebind'), 'exit-rebind', { id: e.name, cls: 'btn--sm', icon: 'refresh', dis: e.ipMode === 'off', title: L('把现在的 IP 和位置设为新的基线', 'Take the current IP and place as the new baseline') })}</div>
      <p class="hint" style="margin:0 0 10px">${L('出口的 IP 或地区超出范围时，pvm 切断这个出口，虚拟机不会悄悄换到别的地方上网。', 'When the exit’s IP or region leaves the allowed range, pvm cuts the exit, so a VM never quietly goes online from somewhere else.')}</p>
      <dl class="kv" style="margin-bottom:12px"><dt>${L('基线', 'Baseline')}</dt><dd>${e.ipMode === 'off' ? L('没有基线', 'No baseline') : `<code>${esc(e.base.ip)}</code> · ${esc(e.base.place)}`}</dd></dl>
      <div class="form-grid">
        <div class="field"><label for="ipm-${esc(e.name)}">${L('模式', 'Mode')} <code class="faint">--ip-mode</code></label><select id="ipm-${esc(e.name)}" class="select" data-c="exit-ipmode" data-id="${esc(e.name)}">${opt('static', L('固定：IP 或地区一变就切断', 'Static: cut on any IP or region change'), e.ipMode)}${opt('dynamic', L('动态：IP 可以变，超出范围才切断', 'Dynamic: the IP may change within the scope'), e.ipMode)}${opt('off', L('关闭', 'Off'), e.ipMode)}</select></div>
        <div class="field"><label for="ips-${esc(e.name)}">${L('范围', 'Scope')} <code class="faint">--ip-scope</code></label><select id="ips-${esc(e.name)}" class="select" data-c="exit-ipscope" data-id="${esc(e.name)}" ${e.ipMode !== 'dynamic' ? 'disabled' : ''}>${scopes.map(([v2, zh, en]) => opt(v2, L(zh, en), e.ipScope)).join('')}</select>${e.ipMode !== 'dynamic' ? `<span class="hint">${L('只在动态模式下用。', 'Used in dynamic mode only.')}</span>` : ''}</div>
      </div></div>
    ${testBlock(e, L('测试连接和速度', 'Test connection and speed'), L('握手、查出口 IP 和位置，再测下载和上传速度。', 'Handshake, look up the exit IP and place, then measure download and upload.'))}
    <div class="block"><div class="block-head"><h3>${L('其他设备', 'Other devices')}</h3></div>
      <div class="li" style="padding:6px 0;border:0">${ic('qr')}<div class="grow"><div class="name">${L('导出 WireGuard 配置', 'Export a WireGuard config')}</div><div class="sub">${L('标准的 WireGuard 客户端配置，手机扫码就能用这个出口。', 'A standard WireGuard client config; a phone can scan it to use this exit.')}</div></div>${btn(L('导出…', 'Export…'), 'dlg', { id: 'wg', extra: `data-exit="${esc(e.name)}"`, cls: 'btn--sm' })}</div>
      <div class="li" style="padding:6px 0;border-top:1px solid var(--border)">${ic('link')}<div class="grow"><div class="name">${L('生成邀请', 'Create an invite')}</div><div class="sub">${L('另一台电脑上的 pvm 用它加入这个出口。', 'pvm on another computer joins this exit with it.')}</div></div>${btn(L('生成…', 'Create…'), 'dlg', { id: 'invite', extra: `data-exit="${esc(e.name)}"`, cls: 'btn--sm' })}</div>
    </div>`;
}
function warpDetail(e) {
  return `<div class="block"><div class="block-head"><h3>${L('账户', 'Account')}</h3><span class="chip chip--ok">${ic('check')}${L('已注册', 'Registered')}</span></div><dl class="kv">
      <dt>${L('账户类型', 'Account')}</dt><dd>${L('免费账户', 'Free')}</dd>
      <dt>${L('设备', 'Device')}</dt><dd>${L('这台电脑在 Cloudflare 上注册的一台 WARP 设备', 'One WARP device registered with Cloudflare for this host')}</dd>
      <dt>${L('端点', 'Endpoint')}</dt><dd><code>${esc(e.endpoint)}</code></dd>
    </dl></div>
    ${tzRows(e)}
    ${testBlock(e, L('测试连接', 'Test connection'), L('连上 WARP，查出口 IP 和延迟。', 'Connect through WARP and look up the exit IP and latency.'))}`;
}
function nodeRows(e) {
  const q = S.ui.nodeQ.trim().toLowerCase();
  const nodes = e.nodes.filter((n) => !q || n.n.toLowerCase().includes(q));
  const role = (n) => {
    const i = e.chain.indexOf(n);
    if (i < 0) return '';
    if (e.chain.length === 1) return L('当前节点', 'Current');
    return i === e.chain.length - 1 ? L('当前 · 出口', 'Current · exit') : L('当前 · 中转', 'Current · relay');
  };
  return nodes.map((n) => `<div class="node ${e.chain.includes(n.n) ? 'cur' : ''}" role="listitem"><span class="grow"><b>${esc(n.n)}</b> ${role(n.n) ? `<span class="chip chip--accent">${role(n.n)}</span>` : ''}</span><span class="lat">${n.ms} ms</span>${e.chain.length === 1 && e.chain[0] === n.n ? '' : btn(L('只用这个', 'Use only this'), 'node-use', { id: n.n, cls: 'btn--sm btn--ghost', extra: `data-exit="${esc(e.name)}"`, aria: L(`只用节点 ${n.n}`, `Use only node ${n.n}`) })}</div>`).join('') || `<p class="hint" style="padding:8px 12px;margin:0">${L('没有匹配的节点。', 'No matching nodes.')}</p>`;
}
function mihomoDetail(e) {
  const t = taskFor('exit', e.name);
  const updating = t && t.kind === 'subupdate';
  const gone = e.missing ? notice('warn notice--strong', 'warning', `<b>${L(`节点 ${esc(e.missing)} 已不在订阅中`, `Node ${esc(e.missing)} is no longer in the subscription`)}</b><br>${L('出口保留旧节点，不会自动切换。旧节点随时可能失效；用到这个出口的虚拟机和规则也受影响。', 'The exit keeps the old node and won’t switch on its own. The old node may stop working at any time, and the VMs and rules on this exit go with it.')}`, btn(L('选择其他节点', 'Choose another node'), 'focus-nodes', { cls: 'btn--sm btn--primary' })) : '';
  const lastTxt = e.last.ok ? L(`${P(e.last.ago)}（成功）`, `${P(e.last.ago)} (succeeded)`) : L(`${P(e.last.ago)}（失败）`, `${P(e.last.ago)} (failed)`);
  const delta = (e.last.add.length || e.last.del.length) ? `<span class="delta">${e.last.add.map((n) => `<span class="chip chip--ok">+${esc(n)}</span>`).join('')}${e.last.del.map((n) => `<span class="chip chip--danger">−${esc(n)}</span>`).join('')}</span>` : `<span class="hint">${L('节点没有变化', 'No node changes')}</span>`;
  return `${gone ? `<div style="margin-bottom:12px">${gone}</div>` : ''}
    <div class="block"><div class="block-head"><h3>${L('来源', 'Source')}</h3></div><dl class="kv">
      <dt>${e.src.type === 'sub' ? L('订阅', 'Subscription') : L('文件', 'File')}</dt><dd>${e.src.type === 'sub' ? `<code>${esc(e.src.host)}</code><span class="hint">${L('只显示主机名，完整链接含 token，只存在本机', 'Host name only; the full link holds a token and stays on this host')}</span>` : `<code>${esc(e.src.file)}</code>`}</dd>
    </dl></div>
    <div class="block"><div class="block-head"><h3>${L('节点和链路', 'Nodes and chain')}</h3>${btn(L('编辑链路…', 'Edit chain…'), 'dlg', { id: 'chain', extra: `data-exit="${esc(e.name)}"`, cls: 'btn--sm', icon: 'edit' })}</div>
      <div class="chain" aria-label="${L('当前链路', 'Current chain')}">${e.chain.map((n, i) => `${i ? `<span class="arrow" aria-hidden="true">→</span>` : ''}<span class="hop ${n === e.missing ? 'gone' : ''}">${n === e.missing ? ic('warning') : ''}${esc(n)}</span>`).join('')}</div>
      <p class="hint" style="margin:6px 0 0">${e.chain.length > 1 ? L(`流量先到 ${esc(e.chain[0])}，再从 ${esc(e.chain[e.chain.length - 1])} 出去。`, `Traffic goes to ${esc(e.chain[0])} first and leaves from ${esc(e.chain[e.chain.length - 1])}.`) : L('只用一个节点。', 'A single node.')}</p>
      <div class="search" style="max-width:none;margin-top:12px">${ic('search')}<input class="input" type="search" id="nodeQ" data-i="nodeQ" value="${esc(S.ui.nodeQ)}" placeholder="${L(`搜索 ${e.nodes.length} 个节点`, `Search ${e.nodes.length} nodes`)}" aria-label="${L('搜索节点', 'Search nodes')}"></div>
      <div class="nodes" id="nodeList" role="list">${nodeRows(e)}</div>
    </div>
    ${e.src.type === 'sub' ? `<div class="block"><div class="block-head"><h3>${L('订阅更新', 'Subscription updates')}</h3>${btn(updating ? L('正在更新…', 'Updating…') : L('立即更新', 'Update now'), 'sub-update', { id: e.name, cls: 'btn--sm', icon: 'refresh', dis: updating })}</div>
      <dl class="kv"><dt>${L('上次更新', 'Last update')}</dt><dd>${updating ? `<span class="spinner" aria-hidden="true"></span><span data-ts="${t.id}">${esc(P(t.steps[t.i].label))}</span>` : esc(lastTxt)}</dd>
      <dt>${L('上次结果', 'Last result')}</dt><dd>${delta}</dd>
      <dt><label for="auto-${esc(e.name)}">${L('自动更新', 'Auto update')}</label></dt><dd><select id="auto-${esc(e.name)}" class="select select--sm" style="width:auto" data-c="sub-auto" data-id="${esc(e.name)}">${[['off', '关闭', 'Off'], ['6h', '每 6 小时', 'Every 6 hours'], ['12h', '每 12 小时', 'Every 12 hours'], ['24h', '每 24 小时', 'Every 24 hours'], ['7d', '每 7 天', 'Every 7 days']].map(([v2, zh, en]) => opt(v2, L(zh, en), e.auto)).join('')}</select></dd></dl>
      <p class="hint" style="margin:10px 0 0">${L('订阅由本机直接下载，服务商会看到本机的公网地址。当前节点从订阅里消失时，出口保留旧节点，不会自动切换。', 'This host downloads the subscription itself, so the provider sees this host’s public address. If the current node leaves the subscription, the exit keeps it and won’t switch on its own.')}</p></div>` : ''}
    ${tzRows(e)}
    ${testBlock(e, L('测试连接', 'Test connection'), L('经过当前链路连接，查出口 IP 和延迟。', 'Connect through the current chain and look up the exit IP and latency.'))}`;
}

/* routing rules */
const RULE_TYPES = [['domain-suffix', '域名后缀', 'Domain suffix'], ['domain-prefix', '域名前缀', 'Domain prefix'], ['domain-keyword', '域名关键词', 'Domain keyword'], ['cidr', 'IP 段（CIDR）', 'IP range (CIDR)']];
function ruleTargets(cur) {
  const d = D();
  return d.exits.map((e) => opt(e.name, L(`出口 ${e.name}`, `exit ${e.name}`), cur)).join('') + opt('direct', L('直连', 'direct'), cur) + opt('noexit', L('不联网（拦截）', 'noexit (block)'), cur);
}
function ruleCmd(r) {
  const flag = r.type === 'cidr' ? '--cidr' : `--${r.type}`;
  if (r.to === 'direct') return `pvm route add direct ${flag} ${r.value || '…'}`;
  return `pvm route add proxy ${flag} ${r.value || '…'} --via ${r.to}`;
}
function ruleDiffCmds(saved, draft) {
  const same = (a, b) => a.type === b.type && a.value === b.value && a.to === b.to;
  let k = 0;
  while (k < saved.length && k < draft.length && same(saved[k], draft[k])) k += 1;
  const cmds = [];
  for (let i = saved.length; i > k; i -= 1) cmds.push(`pvm route rm ${i}`);
  draft.slice(k).forEach((r) => cmds.push(ruleCmd(r)));
  return cmds;
}
function rulesCmdsHtml(draft) {
  if (draft.some((r) => ruleError(r))) return `<p class="hint" style="margin:6px 0 0">${L('先改好标红的规则，这里才会列出命令。', 'Fix the rules marked in red first; the commands show up here then.')}</p>`;
  const cmds = ruleDiffCmds(D().rules, draft);
  return cmds.length ? cmds.map((c) => `<div class="cmdline" style="margin-top:6px"><code>${esc(c)}</code></div>`).join('') + `<p class="hint" style="margin:8px 0 0">${L('pvm route add 总是加在最后，所以第一处改动之后的规则会先删掉，再按新顺序加回来。', 'pvm route add always appends, so rules after the first change are removed and added back in the new order.')}</p>` : `<p class="hint" style="margin:6px 0 0">${L('没有改动。', 'No changes.')}</p>`;
}
function rulesStatus(draft) {
  const dirty = JSON.stringify(draft) !== JSON.stringify(D().rules);
  const i = draft.findIndex((r) => ruleError(r));
  const bad = i >= 0 ? L(`第 ${i + 1} 条：${ruleError(draft[i])}`, `Rule ${i + 1}: ${ruleError(draft[i])}`) : '';
  return { dirty, bad, text: bad || (dirty ? L('有没保存的改动。', 'Unsaved changes.') : L('已保存。', 'Saved.')) };
}
function rulesEditor() {
  const draft = S.ui.rulesDraft || (S.ui.rulesDraft = JSON.parse(JSON.stringify(D().rules)));
  const rs = rulesStatus(draft);
  const dirty = rs.dirty;
  const t = taskFor('rules', 'all');
  const rows = draft.map((r, i) => `<tr data-rule="${esc(r.id)}">
      <td class="idx"><button type="button" class="grip" data-a="noop" aria-label="${L(`第 ${i + 1} 条，拖动排序；也可以用右边的上移、下移`, `Rule ${i + 1}; drag to reorder, or use move up and down`)}">${ic('grip')}</button></td>
      <td class="idx">${i + 1}</td>
      <td><select class="select select--sm" data-c="rule" data-id="${esc(r.id)}" data-key="type" aria-label="${L(`第 ${i + 1} 条的类型`, `Type of rule ${i + 1}`)}">${RULE_TYPES.map(([v2, zh, en]) => opt(v2, L(zh, en), r.type)).join('')}</select></td>
      <td><input class="input input--sm input--mono" data-i="rule" data-id="${esc(r.id)}" data-key="value" value="${esc(r.value)}" placeholder="${r.type === 'cidr' ? '203.0.113.0/24' : 'example.com'}" aria-label="${L(`第 ${i + 1} 条的值`, `Value of rule ${i + 1}`)}" aria-invalid="${!!(r.value !== '' && ruleError(r))}" spellcheck="false"></td>
      <td><select class="select select--sm" data-c="rule" data-id="${esc(r.id)}" data-key="to" aria-label="${L(`第 ${i + 1} 条的去向`, `Target of rule ${i + 1}`)}">${ruleTargets(r.to)}</select></td>
      <td class="ops">
        <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="rule-move" data-id="${esc(r.id)}" data-dir="-1" data-k="rule-up-${esc(r.id)}" ${i === 0 ? 'disabled' : ''} aria-label="${L(`上移第 ${i + 1} 条`, `Move rule ${i + 1} up`)}">${ic('arrowUp')}</button>
        <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="rule-move" data-id="${esc(r.id)}" data-dir="1" data-k="rule-dn-${esc(r.id)}" ${i === draft.length - 1 ? 'disabled' : ''} aria-label="${L(`下移第 ${i + 1} 条`, `Move rule ${i + 1} down`)}">${ic('arrowDown')}</button>
        <button type="button" class="btn btn--ghost btn--icon btn--sm" data-a="rule-rm" data-id="${esc(r.id)}" aria-label="${L(`删除第 ${i + 1} 条`, `Delete rule ${i + 1}`)}">${ic('trash')}</button>
      </td></tr>`).join('');
  return `<p class="hint" style="margin:0 0 12px">${L('规则对所有虚拟机生效，从上往下匹配。没有命中的流量走各虚拟机自己的出口。', 'Rules apply to every VM and match from the top. Traffic no rule matches goes through each VM’s own exit.')}</p>
    <div class="card" style="overflow:visible">${draft.length ? `<table class="rules"><thead><tr><th class="idx"><span class="sr-only">${L('拖动', 'Drag')}</span></th><th class="idx">#</th><th>${L('类型', 'Type')}</th><th>${L('值', 'Value')}</th><th>${L('去向', 'Goes to')}</th><th class="ops"><span class="sr-only">${L('操作', 'Actions')}</span></th></tr></thead><tbody id="ruleBody">${rows}</tbody></table>` : `<p class="hint" style="padding:16px;margin:0">${L('还没有规则。所有流量都走各虚拟机自己的出口。', 'No rules yet. All traffic goes through each VM’s own exit.')}</p>`}
      <div style="padding:10px;border-top:1px solid var(--border)">${btn(L('添加规则', 'Add a rule'), 'rule-add', { cls: 'btn--sm', icon: 'plus' })}</div></div>
    <div class="row-gap" style="margin-top:12px">${btn(t ? L('正在保存…', 'Saving…') : L('保存规则', 'Save rules'), 'rules-save', { cls: 'btn--primary', dis: !dirty || !!t || !!rs.bad })}${dirty ? btn(L('放弃改动', 'Discard changes'), 'rules-reset', { cls: 'btn--ghost' }) : ''}<span class="hint ${rs.bad ? 'err-text' : ''}" id="rulesState" role="status">${esc(rs.text)}</span></div>
    ${progressBar(t)}
    <details class="fold" style="margin-top:14px"><summary>${ic('chev', 'chev')}${L('将要运行的命令', 'Commands that will run')}</summary><div class="fold-body" id="rulesCmds">${rulesCmdsHtml(draft)}</div></details>
    <div class="block" style="margin-top:14px"><div class="block-head"><h3>${L('试一个地址', 'Try an address')}</h3><span class="hint"><code>pvm route explain</code></span></div>
      <div class="row-gap"><select class="select" style="width:auto" id="exVm" aria-label="${L('虚拟机', 'VM')}">${D().vms.map((v) => opt(v.name, v.name, 'dev1')).join('') || opt('', L('没有虚拟机', 'No VMs'), '')}</select><input class="input input--mono" style="flex:1;min-width:160px" id="exHost" placeholder="www.example.org" aria-label="${L('域名或 IP', 'Domain or IP')}" spellcheck="false">${btn(L('看它走哪里', 'Explain'), 'route-explain', { cls: 'btn--sm' })}</div>
      <p class="hint" id="exOut" role="status" style="margin:8px 0 0"></p></div>`;
}

/* ===== Workspaces ===== */
function modeChip(m) {
  return { mount: `<span class="chip chip--info">${L('挂载', 'Mount')}</span>`, sync: `<span class="chip chip--accent">${L('同步', 'Sync')}</span>`, copy: `<span class="chip">${L('复制', 'Copy')}</span>` }[m];
}
function vWs() {
  const d = D();
  const head = pageHead(L('工作区', 'Workspaces'), L('主机文件夹和虚拟机之间的共享。挂载两边实时一致；同步在两边各有一份，用推送和拉取交换改动；复制只上传一次，结果再取回来。', 'Folders shared between this host and a VM. A mount is live on both sides; sync keeps a copy on each side and moves changes with push and pull; copy uploads once and you bring results back.'), d.vms.length ? btn(L('新建工作区…', 'New workspace…'), 'dlg', { id: 'ws', cls: 'btn--primary', icon: 'plus' }) : '');
  if (!d.ws.length) return `<div class="page">${head}${emptyBlock('folder', L('还没有工作区', 'No workspaces yet'), d.vms.length ? L('把一个主机文件夹交给虚拟机，在里面用终端或应用打开。', 'Hand a host folder to a VM and open it there in a terminal or app.') : L('先新建一台虚拟机。', 'Create a VM first.'), d.vms.length ? btn(L('新建工作区…', 'New workspace…'), 'dlg', { id: 'ws', cls: 'btn--primary' }) : btn(L('新建虚拟机', 'New VM'), 'nav', { id: 'create', cls: 'btn--primary' }))}</div>`;
  return `<div class="page">${head}<div class="form-stack">${d.ws.map((w) => {
    const v = getVm(w.vm);
    const t = taskFor('ws', w.id);
    return `<div class="card card-pad"><div class="row-gap"><b style="font-size:14px">${esc(w.id)}</b>${modeChip(w.mode)}<span class="chip chip--line">${ic('server')}${esc(w.vm)}</span>${v ? vmChip(v) : ''}<span class="spacer"></span><span class="hint">${t ? `<span data-ts="${t.id}">${esc(P(t.steps[t.i].label))}</span>` : w.last ? (w.mode === 'copy' ? L(`上次复制：${esc(P(w.last))}`, `Copied ${esc(P(w.last))}`) : L(`上次同步：${esc(P(w.last))}`, `Last sync: ${esc(P(w.last))}`)) : w.mode === 'mount' ? L('实时', 'Live') : ''}</span></div>
      <div class="ws-path"><span>${esc(w.host)}</span>${ic(w.mode === 'mount' ? 'link' : 'refresh')}<span>${esc(w.vm)}:${esc(w.guest)}</span></div>
      <div class="ws-acts">
        ${w.mode === 'sync' ? `${btn(L('推送', 'Push'), 'ws-push', { id: w.id, cls: 'btn--sm', icon: 'upload', dis: !!t, title: L('把主机上的改动送进虚拟机', 'Send host changes into the VM') })}${btn(L('拉取', 'Pull'), 'ws-pull', { id: w.id, cls: 'btn--sm', icon: 'download', dis: !!t, title: L('把虚拟机里的改动取回主机', 'Bring VM changes back to the host') })}` : ''}
        ${w.mode === 'copy' ? btn(L('取回到新文件夹…', 'Bring back to a new folder…'), 'ws-clone', { id: w.id, cls: 'btn--sm', icon: 'download', dis: !!t, title: L('把虚拟机里的副本下载到一个新文件夹', 'Download the VM copy into a new folder') }) : ''}
        ${btn(L('终端', 'Terminal'), 'ws-term', { id: w.id, cls: 'btn--sm', icon: 'terminal' })}
        ${btn(L('应用…', 'App…'), 'dlg', { id: 'runCmd', vm: w.vm, cls: 'btn--sm', icon: 'window', extra: `data-ws="${esc(w.id)}"` })}
        ${btn(L('文件', 'Files'), 'vm-files', { vm: w.vm, cls: 'btn--sm', icon: 'files' })}
        ${btn(L('打开主机文件夹', 'Open host folder'), 'host-folder', { id: w.host, cls: 'btn--sm', icon: 'folder' })}
        <span class="spacer"></span>
        ${btn(L('删除…', 'Delete…'), 'dlg', { id: 'rmWs', cls: 'btn--sm btn--ghost btn--danger-text', extra: `data-ws="${esc(w.id)}"` })}
      </div>${progressBar(t, 'edge-progress')}</div>`;
  }).join('')}</div></div>`;
}

/* ===== QEMU ===== */
function vQemu() {
  const d = D();
  const t = taskFor('qemu', 'install');
  if (!d.builds.length) {
    return `<div class="page">${pageHead(L('安装 QEMU', 'Install QEMU'), L('pvm 用 QEMU 运行虚拟机。先装一个构建，之后可以随时增加或更换。', 'pvm runs VMs on QEMU. Install one build first; you can add or switch builds later.'))}
      ${t ? `<div class="block"><div class="block-head"><h3>${esc(P(t.title))}</h3></div>${progressBar(t)}<ol class="steps" style="margin-top:12px" data-steps="${t.id}">${stepItems(t)}</ol></div>` : ''}
      <div class="choice-grid">
        <div class="choice choice--rec"><span class="chip chip--accent" style="align-self:flex-start">${L('推荐', 'Recommended')}</span><h3>${L('安装推荐构建', 'Install the recommended build')}</h3><p>${L('QEMU 11.1，pvm-qemu 项目的构建，已针对 WHPX 验证（包括 AVX）。约 148 MB。', 'QEMU 11.1 built by the pvm-qemu project, validated on WHPX including AVX. About 148 MB.')}</p><code class="faint">pvm qemu install 11.1 --use</code>${btn(L('安装 QEMU 11.1', 'Install QEMU 11.1'), 'qemu-install', { id: '11.1', cls: 'btn--primary', dis: !!t })}</div>
        <div class="choice"><h3>${L('从文件安装', 'Install from a file')}</h3><p>${L('已经下载好的 pvm-qemu 压缩包，比如在没有网络的电脑上。', 'A pvm-qemu archive you already downloaded, for a machine without internet access.')}</p><code class="faint">pvm qemu install --file …</code>${btn(L('选择文件…', 'Choose a file…'), 'qemu-file', { dis: !!t })}</div>
        <div class="choice"><h3>${L('用 MSYS2', 'Use MSYS2')}</h3><p>${L('已经装了 MSYS2 UCRT64 时，用它自带的 QEMU。没有针对 WHPX 验证，虚拟机不带 AVX。', 'If MSYS2 UCRT64 is installed, use its QEMU. It isn’t validated on WHPX, so VMs run without AVX.')}</p><code class="faint">pacman -S mingw-w64-ucrt-x86_64-qemu</code>${btn(L('检测 MSYS2', 'Detect MSYS2'), 'qemu-msys2', { dis: !!t })}</div>
      </div></div>`;
  }
  const users = (tag) => d.vms.filter((v) => vmBuild(v) === tag).map((v) => v.name);
  const missing = [...new Set(d.vms.map(vmBuild).filter((tag) => !buildOk(tag)))];
  return `<div class="page">${pageHead('QEMU', L('虚拟机跑在哪个 QEMU 构建上。没有固定构建的虚拟机用默认构建。', 'Which QEMU build each VM runs on. VMs without a pinned build use the default.'), `${btn(L('安装其他构建…', 'Install another build…'), 'dlg', { id: 'qemuMore', icon: 'download' })}${btn(L('清理残留文件', 'Clean up leftovers'), 'qemu-gc', { cls: 'btn--ghost', title: 'pvm qemu gc -y' })}`)}
    ${t ? `<div class="block"><div class="block-head"><h3>${esc(P(t.title))}</h3></div>${progressBar(t)}<ol class="steps" style="margin-top:12px" data-steps="${t.id}">${stepItems(t)}</ol></div>` : ''}
    <div class="list">${missing.map((tag) => `<div class="li">${ic('cpu')}<div class="grow"><div class="name">QEMU ${esc(tag)} <span class="chip chip--danger">${L('缺失', 'Missing')}</span></div><div class="sub">${L(`${esc(users(tag).join('、'))} 固定在这个构建上，但它没有安装。`, `${esc(users(tag).join(', '))} ${users(tag).length > 1 ? 'are' : 'is'} pinned to this build, but it is not installed.`)}</div></div><div class="acts">${btn(L(`安装 QEMU ${esc(tag)}`, `Install QEMU ${esc(tag)}`), 'qemu-install', { id: tag, cls: 'btn--sm btn--primary', dis: !!t })}</div></div>`).join('')}
      ${d.builds.map((b) => {
        const u = users(b.tag);
        return `<div class="li">${ic('cpu')}<div class="grow"><div class="name">QEMU ${esc(b.tag)} ${b.rec ? `<span class="chip chip--accent">${L('推荐', 'Recommended')}</span>` : ''}${d.defaultBuild === b.tag ? `<span class="chip chip--ok">${L('默认', 'Default')}</span>` : ''}</div><div class="sub">${L('pvm-qemu 构建', 'pvm-qemu build')} · ${esc(b.size)} · ${L(`${esc(P(b.at))}安装`, `installed ${esc(P(b.at))}`)} · ${u.length ? L(`${esc(u.join('、'))} 在用`, `used by ${esc(u.join(', '))}`) : L('没有虚拟机在用', 'not used')}</div></div>
          <div class="acts">${d.defaultBuild === b.tag ? '' : btn(L('设为默认', 'Make default'), 'qemu-default', { id: b.tag, cls: 'btn--sm' })}${btn(L('删除…', 'Delete…'), 'dlg', { id: 'rmBuild', cls: 'btn--sm btn--ghost btn--danger-text', dis: u.length > 0 || d.defaultBuild === b.tag, title: u.length ? L(`${u.join('、')} 在用，不能删除`, `In use by ${u.join(', ')}`) : d.defaultBuild === b.tag ? L('默认构建不能删除', 'The default build can’t be deleted') : '', extra: `data-tag="${esc(b.tag)}"` })}</div></div>`;
      }).join('')}</div>
    <p class="hint" style="margin-top:12px">${L('单台虚拟机的构建和 AVX 在虚拟机详情的“高级”标签里改。', 'Change one VM’s build and AVX on its Advanced tab.')}</p></div>`;
}

/* ===== Diagnostics ===== */
function doctorItems() {
  const d = D();
  const it = [];
  it.push(d.ver.daemon === d.ver.desktop ? ['pass', ['版本一致', 'Versions match'], [`PVM Desktop、pvm 和守护进程都是 ${d.ver.desktop}`, `PVM Desktop, pvm and the daemon are all ${d.ver.desktop}`]] : ['warn', ['版本不一致', 'Versions differ'], [`守护进程是 ${d.ver.daemon}，PVM Desktop 是 ${d.ver.desktop}。在设置里重启守护进程。`, `The daemon is ${d.ver.daemon} and PVM Desktop is ${d.ver.desktop}. Restart the daemon in Settings.`]]);
  it.push(d.accel === 'WHPX' ? ['pass', ['加速器：WHPX', 'Accelerator: WHPX'], ['Windows Hypervisor Platform 可用', 'Windows Hypervisor Platform is available']] : ['warn', ['没有硬件加速，只能用 TCG', 'No hardware acceleration; TCG only'], ['虚拟机会慢很多。在 Windows 功能里打开“Windows 虚拟机监控程序平台”后重启。', 'VMs will be much slower. Turn on “Windows Hypervisor Platform” in Windows features and restart.']]);
  if (!d.builds.length) it.push(['fail', ['没有安装 QEMU', 'QEMU is not installed'], ['在 QEMU 页安装推荐构建。', 'Install the recommended build on the QEMU page.']]);
  else it.push(['pass', [`QEMU ${d.defaultBuild}（默认）已安装`, `QEMU ${d.defaultBuild} (default) is installed`], [`共 ${d.builds.length} 个构建`, `${d.builds.length} builds in all`]]);
  d.vms.filter((v) => !buildOk(vmBuild(v))).forEach((v) => it.push(['fail', [`${v.name} 固定的 QEMU ${vmBuild(v)} 没有安装`, `QEMU ${vmBuild(v)}, pinned by ${v.name}, is not installed`], [`安装它，或者运行 pvm qemu use default --vm ${v.name}`, `Install it, or run pvm qemu use default --vm ${v.name}`]]));
  d.exits.filter((e) => e.missing).forEach((e) => it.push(['warn', [`${e.name} 的节点 ${e.missing} 已不在订阅中`, `${e.name}: node ${e.missing} is no longer in the subscription`], ['出口保留旧节点，不会自动切换。在出口页选择其他节点。', 'The exit keeps the old node and won’t switch on its own. Choose another node on the Exits page.']]));
  it.push(['pass', ['守护进程运行中', 'The daemon is running'], [d.settings.daemonLogin ? '登录时自动启动' : '登录时不自动启动', d.settings.daemonLogin ? 'Starts at sign-in' : 'Doesn’t start at sign-in']]);
  it.push(['pass', ['Xpra 可用', 'Xpra is available'], ['图形程序的窗口通过它显示到主机', 'Graphical programs reach this host through it']]);
  it.push(['pass', ['磁盘空间充足', 'Enough disk space'], ['数据目录所在磁盘还剩 212 GB', '212 GB free on the data folder’s disk']]);
  return it;
}
function vmCheckItems(v, audit) {
  const e = getExit(vmExit(v));
  const x = vmExit(v);
  const ipOf = () => (e && e.base ? e.base.ip : e && e.kind === 'warp' ? '203.0.113.21' : e ? '203.0.113.30' : '—');
  if (audit) {
    return [
      ['pass', [`路由：默认走 ${exitLabel(x)}`, `Route: through ${exitLabel(x)} by default`], [`${D().rules.length} 条分流规则`, `${D().rules.length} split rules`]],
      ['pass', ['DNS 经过出口解析', 'DNS resolves through the exit'], ['TCP、UDP 和 ICMP 探测都从出口出去', 'TCP, UDP and ICMP probes all leave through the exit']],
      ['pass', ['IPv6 已关闭，不会绕过出口', 'IPv6 is off, so it can’t bypass the exit'], ['', '']],
      ['pass', [`时区和语言跟随出口 ${exitLabel(x)}`, `Time zone and locale follow exit ${exitLabel(x)}`], [e ? `${e.tz === 'auto' ? e.tzAuto : e.tz} · ${e.locale === 'auto' ? e.localeAuto : e.locale}` : '—', e ? `${e.tz === 'auto' ? e.tzAuto : e.tz} · ${e.locale === 'auto' ? e.localeAuto : e.locale}` : '—']],
      [v.ports.length ? 'warn' : 'pass', [v.ports.length ? `有 ${v.ports.length} 个端口映射，主机上的程序能连进虚拟机` : '没有端口映射', v.ports.length ? `${v.ports.length} port maps; programs on this host can reach into the VM` : 'No port maps'], [v.ports.map((p) => `${p.h} → ${p.g}`).join('、') || '', v.ports.map((p) => `${p.h} → ${p.g}`).join(', ') || '']],
      [v.set.clipboard === 'both' ? 'warn' : 'pass', [`剪贴板：${{ both: '双向', 'to-guest': '主机到虚拟机', 'to-host': '虚拟机到主机', off: '关闭' }[v.set.clipboard]}`, `Clipboard: ${v.set.clipboard}`], ['双向时，虚拟机里的程序能读到主机剪贴板', 'Both ways lets programs in the VM read the host clipboard']],
    ];
  }
  if (v.state !== 'running') return [['fail', [`${v.name} 没有运行`, `${v.name} is not running`], ['只检查了配置。启动后再检查一次。', 'Only its configuration was checked. Start it and check again.']], buildOk(vmBuild(v)) ? ['pass', [`QEMU ${vmBuild(v)} 已安装`, `QEMU ${vmBuild(v)} is installed`], ['', '']] : ['fail', [`QEMU ${vmBuild(v)} 没有安装`, `QEMU ${vmBuild(v)} is not installed`], [`pvm qemu install ${vmBuild(v)}`, `pvm qemu install ${vmBuild(v)}`]]];
  return [
    ['pass', ['虚拟机与主机局域网隔离', 'The VM is isolated from the host’s LAN'], ['局域网和主机上的地址都连不到', 'LAN and host addresses are unreachable']],
    e && e.missing ? ['warn', [`出口 ${e.name} 的节点 ${e.missing} 已不在订阅中`, `Exit ${e.name}: node ${e.missing} is gone from the subscription`], ['两条出网路径仍经过旧节点；出口保留它，不会自动切换', 'Both egress paths still use the old node; the exit keeps it and won’t switch']]
      : ['pass', [`两条出网路径都经过 ${exitLabel(x)}`, `Both egress paths go through ${exitLabel(x)}`], [e ? `出口 IP ${ipOf()}${e.base ? `，在基线范围内（${e.base.place}）` : ''}` : '', e ? `exit IP ${ipOf()}${e.base ? `, within the baseline (${e.base.place})` : ''}` : '']],
    ['pass', [`agent ${D().ver.cli}，和 pvm 一致`, `agent ${D().ver.cli}, matches pvm`], ['', '']],
    ['pass', [`磁盘已用 ${Math.round((v.used / v.disk) * 100)}%`, `Disk ${Math.round((v.used / v.disk) * 100)}% used`], [`${v.used} / ${v.disk} GB`, `${v.used} / ${v.disk} GB`]],
  ];
}
function checkList(items) {
  const n = (k) => items.filter((x) => x[0] === k).length;
  const sym = { pass: 'check', warn: 'alert', fail: 'cross' };
  const word = { pass: L('通过', 'Pass'), warn: L('注意', 'Warning'), fail: L('失败', 'Fail') };
  return `<div class="tally" style="margin:10px 0">${n('pass') ? `<span class="chip chip--ok">${L(`${n('pass')} 项通过`, `${n('pass')} passed`)}</span>` : ''}${n('warn') ? `<span class="chip chip--warn">${L(`${n('warn')} 项注意`, `${n('warn')} warnings`)}</span>` : ''}${n('fail') ? `<span class="chip chip--danger">${L(`${n('fail')} 项失败`, `${n('fail')} failed`)}</span>` : ''}</div>
    <ul class="checks list">${items.map(([k, title, sub]) => `<li class="${k}"><span class="ci">${ic(sym[k])}<span class="sr-only">${word[k]}</span></span><div class="grow"><div>${esc(P(title))}</div>${P(sub) ? `<div class="sub">${esc(P(sub))}</div>` : ''}</div></li>`).join('')}</ul>`;
}
function vDiag() {
  const d = D();
  const r = S.ui.diag || {};
  const host = taskFor('diag', 'host');
  const vmt = taskFor('diag', 'vm');
  return `<div class="page">${pageHead(L('诊断', 'Diagnostics'), L('检查这台电脑和虚拟机。结果只留在本机，除非你导出诊断包。', 'Check this computer and the VMs. Results stay on this host unless you export a diagnostics bundle.'), btn(L('导出诊断包…', 'Export a diagnostics bundle…'), 'dlg', { id: 'diagExport', icon: 'download' }))}
    <div class="block"><div class="block-head"><h3>${L('这台电脑', 'This computer')} <code class="faint">pvm doctor</code></h3>${btn(L('运行检查', 'Run checks'), 'diag-host', { cls: 'btn--sm btn--primary', dis: !!host })}</div>
      ${host ? `${progressBar(host)}<p class="hint"><span data-ts="${host.id}">${esc(P(host.steps[host.i].label))}</span></p>` : r.host ? checkList(r.host) : `<p class="hint" style="margin:0">${L('加速器、QEMU、守护进程、Xpra 和磁盘空间。', 'Accelerator, QEMU, daemon, Xpra and disk space.')}</p>`}</div>
    <div class="block"><div class="block-head"><h3>${L('虚拟机', 'A VM')}</h3>
      <div class="row-gap">${d.vms.length ? `<select class="select select--sm" style="width:auto" data-c="diagVm" aria-label="${L('虚拟机', 'VM')}">${d.vms.map((v) => opt(v.name, v.name, S.ui.diagVm)).join('')}</select>${btn(L('检查', 'Check'), 'diag-vm', { id: 'check', cls: 'btn--sm', dis: !!vmt, title: `pvm check ${S.ui.diagVm}` })}${btn(L('安全审计', 'Audit'), 'diag-vm', { id: 'audit', cls: 'btn--sm', dis: !!vmt, title: `pvm audit ${S.ui.diagVm}` })}` : `<span class="hint">${L('没有虚拟机', 'No VMs')}</span>`}</div></div>
      ${vmt ? `${progressBar(vmt)}<p class="hint"><span data-ts="${vmt.id}">${esc(P(vmt.steps[vmt.i].label))}</span></p>` : r.vm ? `<p class="hint" style="margin:0"><code>${esc(r.vmCmd)}</code></p>${checkList(r.vm)}` : `<p class="hint" style="margin:0"><code>pvm check ${esc(S.ui.diagVm)}</code> ${L('看连接、agent、出口和磁盘；', 'looks at SSH, the agent, the exit and the disk;')} <code>pvm audit ${esc(S.ui.diagVm)}</code> ${L('看端口、剪贴板等暴露面。', 'looks at ports, the clipboard and other exposure.')}</p>`}</div>
  </div>`;
}

/* ===== Settings ===== */
function vSettings() {
  const d = D();
  const s = d.settings;
  const mism = d.ver.daemon !== d.ver.desktop;
  const sw = (key, label, hint) => `<div class="setrow"><div class="k"><b id="st-${key}">${label}</b>${hint ? `<span class="hint">${hint}</span>` : ''}</div><div class="v"><label class="switch"><input type="checkbox" role="switch" data-c="setting" data-key="${key}" ${s[key] ? 'checked' : ''} aria-labelledby="st-${key}"></label></div></div>`;
  return `<div class="page">${pageHead(L('设置', 'Settings'), '')}
    <div class="section"><h2 class="h2">${L('常规', 'General')}</h2><div class="setrows">
      <div class="setrow"><div class="k"><b id="st-lang">${L('语言', 'Language')}</b></div><div class="v"><select class="select" data-c="st-lang" aria-labelledby="st-lang">${opt('zh', '中文', LANG)}${opt('en', 'English', LANG)}</select></div></div>
      <div class="setrow"><div class="k"><b id="st-theme">${L('外观', 'Appearance')}</b></div><div class="v"><select class="select" data-c="st-theme" aria-labelledby="st-theme">${opt('system', L('跟随系统', 'Follow the system'), s.theme)}${opt('light', L('浅色', 'Light'), s.theme)}${opt('dark', L('深色', 'Dark'), s.theme)}</select></div></div>
    </div></div>
    <div class="section"><h2 class="h2">${L('启动', 'Startup')}</h2><div class="setrows">
      ${sw('daemonLogin', L('登录时启动守护进程', 'Start the daemon at sign-in'), L('虚拟机、出口和工作区都由它管理。', 'It runs the VMs, exits and workspaces.'))}
      ${sw('appLogin', L('登录时启动 PVM Desktop', 'Start PVM Desktop at sign-in'), L('只在托盘里，不弹出窗口。托盘菜单里有收藏和最近使用的应用。', 'In the tray only, no window. The tray menu lists favorite and recent apps.'))}
    </div></div>
    <div class="section"><h2 class="h2">${L('应用', 'Apps')}</h2><div class="setrows">
      <div class="setrow"><div class="k"><b id="st-ask">${L('打开应用时虚拟机没有运行', 'When an app’s VM isn’t running')}</b><span class="hint">${L('对应用页、应用菜单、托盘和桌面快捷方式都生效。', 'Applies to the Apps page, the app menu, the tray and desktop shortcuts.')}</span></div><div class="v"><select class="select" data-c="st-ask" aria-labelledby="st-ask">${opt('auto', L('先启动虚拟机，再打开（默认）', 'Start the VM, then open (default)'), s.ask ? 'ask' : 'auto')}${opt('ask', L('先询问', 'Ask first'), s.ask ? 'ask' : 'auto')}</select></div></div>
    </div></div>
    <div class="section"><details class="fold" ${S.ui.setAdv ? 'open' : ''} data-fold="setAdv"><summary>${ic('chev', 'chev')}${L('高级', 'Advanced')}<span class="hint">${L('默认虚拟机', 'Default VM')}</span></summary><div class="fold-body" style="padding-top:12px"><div class="setrows">
      <div class="setrow"><div class="k"><b id="st-dvm">${L('默认虚拟机', 'Default VM')}</b><span class="hint">${L('pvm 命令没有指定虚拟机、当前文件夹也不在任何工作区里时，使用这台虚拟机。', 'The VM that pvm commands use when none is named and the folder is not in a workspace.')}</span></div><div class="v"><select class="select" data-c="st-dvm" aria-labelledby="st-dvm">${opt('', L('无', 'None'), d.defaultVm || '')}${d.vms.map((v) => opt(v.name, v.name, d.defaultVm || '')).join('')}</select></div></div>
    </div></div></details></div>
    <div class="section"><h2 class="h2">${L('关于', 'About')}</h2>
      ${mism ? `<div style="margin-bottom:10px">${notice('warn', 'warning', `<b>${L('守护进程版本和 PVM Desktop 不一致', 'The daemon version differs from PVM Desktop')}</b><br>${L(`守护进程 ${esc(d.ver.daemon)}，PVM Desktop ${esc(d.ver.desktop)}。新功能可能用不了，重启守护进程后一致。`, `Daemon ${esc(d.ver.daemon)}, PVM Desktop ${esc(d.ver.desktop)}. New features may not work until the daemon restarts.`)}`, btn(L('重启守护进程', 'Restart the daemon'), 'daemon-restart', { cls: 'btn--sm btn--primary' }))}</div>` : ''}
      ${d.accel !== 'WHPX' ? `<div style="margin-bottom:10px">${notice('warn', 'warning', `<b>${L('没有硬件加速，虚拟机只能用 TCG', 'No hardware acceleration; VMs fall back to TCG')}</b><br>${L('TCG 是纯软件模拟，会慢很多。在 Windows 功能里打开“Windows 虚拟机监控程序平台”，重启电脑。', 'TCG is pure software emulation and much slower. Turn on “Windows Hypervisor Platform” in Windows features and restart the computer.')}`)}</div>` : ''}
      <div class="block"><dl class="kv">
        <dt>PVM Desktop</dt><dd>${esc(d.ver.desktop)}${d.update ? `<button type="button" class="linkbtn" data-a="dlg" data-id="release">${L(`${esc(d.update)} 可以更新`, `${esc(d.update)} available`)}</button>` : ''}</dd>
        <dt>pvm</dt><dd>${esc(d.ver.cli)}</dd>
        <dt>${L('守护进程', 'Daemon')}</dt><dd>${esc(d.ver.daemon)}${mism ? `<span class="chip chip--warn">${L('不一致', 'differs')}</span>` : ''}</dd>
        <dt>${L('加速器', 'Accelerator')}</dt><dd>${esc(d.accel)}${d.accel !== 'WHPX' ? `<span class="chip chip--warn">${L('慢', 'slow')}</span>` : ''}</dd>
        <dt>${L('数据目录', 'Data folder')}</dt><dd><code>%LOCALAPPDATA%\\pvm</code>${btn(L('打开', 'Open'), 'host-folder', { id: '%LOCALAPPDATA%\\pvm', cls: 'btn--sm btn--ghost' })}</dd>
      </dl></div></div>
  </div>`;
}

const VIEWS = { apps: vApps, vms: vVms, vm: vVm, create: vCreate, exits: vExits, ws: vWs, qemu: vQemu, diag: vDiag, settings: vSettings };
