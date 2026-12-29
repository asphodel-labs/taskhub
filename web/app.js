import * as logic from '/logic.js';

const pollEvery = 1000;
const timeout = 8000;
const maxImage = 20 << 20;
const colors = 6; // of the projects, see style.css

const { hub, title } = document.documentElement.dataset;
const $ = (id) => document.getElementById(id);

let state = null; // the last answer of /api/state
let skew = 0; // the server's clock minus the one of this computer
let etag = '';
let view = 'tasks';
let filter = '';
let images = []; // in the box: {url, name, id}, id is 0 during the upload
let sending = null; // the text that is on its way or has failed: {key, text, images}
let closed = false; // another server has this address now
const bars = new Map(); // of each task: what logic.steady needs

const now = () => Date.now() + skew;

// --- requests ---

/** Sends a request in the name of this page's hub. If another hub answers, the page shows nothing any more. */
async function call(method, path, body, headers = {}) {
  if (closed) {
    throw new Error('this page is closed');
  }
  const res = await fetch(path, { method, body, headers: { 'X-Taskhub-Hub': hub, ...headers }, cache: 'no-store', signal: AbortSignal.timeout(timeout) });
  if (res.headers.get('X-Taskhub-Hub') !== hub) {
    close();
    throw new Error('another server has answered');
  }
  if (!res.ok && res.status !== 304) {
    const answer = await res.json().catch(() => ({}));
    throw new Error(answer.error ?? `the hub answered ${res.status}`);
  }
  return res;
}

const post = (path, body) => call('POST', path, body === undefined ? undefined : JSON.stringify(body));

/** Removes everything of this hub, except for a text that the user has not sent yet. */
function close() {
  closed = true;
  const text = $('text')?.value ?? '';
  document.title = `${title}: reopen`;
  const parts = [h('h1', {}, `This is no longer the hub “${title}”`),
    h('p', {}, 'Another program answers at this address now. Nothing more is shown or sent from this page. Close it and open the hub again.')];
  if (text.trim() !== '') {
    const box = h('textarea', { readonly: '', rows: '6', 'aria-label': 'Your text' });
    box.value = text;
    parts.push(h('p', {}, 'Your text was not sent:'), box);
  }
  document.body.replaceChildren(h('main', { class: 'closed' }, ...parts));
}

let timer = 0;
let newest = 0; // number of the last request for the state; an older answer is dropped

async function poll() {
  clearTimeout(timer);
  const mine = ++newest;
  try {
    const res = await call('GET', '/api/state', undefined, etag ? { 'If-None-Match': etag } : {});
    const next = res.status === 304 ? null : await res.json();
    if (mine !== newest || closed) {
      return;
    }
    $('offline').hidden = true;
    if (next) {
      state = next;
      etag = res.headers.get('ETag') ?? '';
      skew = state.now - Date.now();
      draw();
    }
  } catch (error) {
    if (mine !== newest || closed) {
      return;
    }
    const offline = $('offline');
    offline.hidden = false;
    setText(offline, `The hub does not answer (${error.message}). ${state ? 'This is what it said last.' : ''}`);
  }
  timer = setTimeout(poll, pollEvery);
}

// --- drawing ---

/** Makes an element. Strings become text, never HTML. */
function h(tag, attributes, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attributes)) {
    if (value !== null && value !== undefined && value !== false) {
      node.setAttribute(name, value === true ? '' : value);
    }
  }
  node.append(...children.filter((child) => child !== null && child !== ''));
  return node;
}

function icon(name, label) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('class', `icon ${name}`);
  if (label) {
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', label);
  } else {
    svg.setAttribute('aria-hidden', 'true');
  }
  const use = document.createElementNS('http://www.w3.org/2000/svg', 'use');
  use.setAttribute('href', `#i-${name}`);
  svg.append(use);
  return svg;
}

function setText(node, text) {
  if (node.textContent !== text) {
    node.textContent = text;
  }
}

/** Changes an element into a new one of the same kind and keeps every part that stays, so that the focus,
 * the scroll position and the selection stay too. Parts with a data-key keep their order. */
function patch(old, fresh) {
  for (const { name } of [...old.attributes]) {
    if (name !== 'style' && !fresh.hasAttribute(name)) {
      old.removeAttribute(name);
    }
  }
  for (const { name, value } of fresh.attributes) {
    if (old.getAttribute(name) !== value) {
      old.setAttribute(name, value);
    }
  }
  patchChildren(old, [...fresh.childNodes]);
}

const keyOf = (node) => node.dataset?.key;

function patchChildren(old, wanted) {
  const keyed = new Map([...old.children].filter(keyOf).map((child) => [keyOf(child), child]));
  let next = old.firstChild;
  for (const want of wanted) {
    const key = keyOf(want);
    const have = key ? keyed.get(key) : next;
    if (!have || have.parentNode !== old || have.nodeName !== want.nodeName || keyOf(have) !== key) {
      old.insertBefore(want, next);
      continue;
    }
    while (next !== have) {
      const gone = next;
      next = next.nextSibling;
      gone.remove();
    }
    if (have.nodeType === Node.TEXT_NODE) {
      if (have.data !== want.data) {
        have.data = want.data;
      }
    } else {
      patch(have, want);
    }
    next = have.nextSibling;
  }
  while (next) {
    const gone = next;
    next = next.nextSibling;
    gone.remove();
  }
}

const atEnd = (pane) => pane.scrollHeight - pane.clientHeight - pane.scrollTop < 8;

/** Draws the content of a pane. The rows that the user sees stay where they are, or the end stays in view
 * if follow is set and it was in view. */
function drawInto(pane, wanted, follow = false) {
  const { anchorNode, anchorOffset, focusNode, focusOffset, isCollapsed } = getSelection();
  const stay = follow && atEnd(pane);
  const top = pane.getBoundingClientRect().top;
  const row = [...pane.querySelectorAll('li[data-key]')].find((li) => li.getBoundingClientRect().bottom > top);
  const before = row?.getBoundingClientRect().top;
  patchChildren(pane, wanted);
  if (stay) {
    pane.scrollTop = pane.scrollHeight;
  } else if (row?.isConnected) {
    pane.scrollTop += row.getBoundingClientRect().top - before;
  }
  // a changed text loses the selection in it
  const selection = getSelection();
  if (!isCollapsed && pane.contains(anchorNode) && pane.contains(focusNode) &&
    (selection.anchorNode !== anchorNode || selection.anchorOffset !== anchorOffset || selection.focusNode !== focusNode || selection.focusOffset !== focusOffset)) {
    const end = (node, offset) => Math.min(offset, node.nodeType === Node.TEXT_NODE ? node.length : node.childNodes.length);
    selection.setBaseAndExtent(anchorNode, end(anchorNode, anchorOffset), focusNode, end(focusNode, focusOffset));
  }
}

function draw() {
  drawHeader();
  drawTasks();
  drawSide();
}

function drawHeader() {
  const needs = state.counts.need_you;
  setText($('need'), needs === 1 ? '1 needs you' : `${needs} need you`);
  $('need').classList.toggle('quiet', needs === 0);
  $('need').setAttribute('aria-pressed', filter === 'needs' && view === 'tasks');
  document.title = needs > 0 ? `(${needs}) ${title}` : title;
  $('autopilot').setAttribute('aria-pressed', state.autopilot);
  setText($('autopilot').querySelector('b'), state.autopilot ? 'on' : 'off');
  const done = state.tasks.filter(logic.isDone).length;
  for (const tab of $('tabs').children) {
    const { tab: name } = tab.dataset;
    tab.toggleAttribute('aria-current', false);
    if (name === view) {
      tab.setAttribute('aria-current', 'true');
    }
    if (name !== 'chat') {
      setText(tab.querySelector('.count'), String(name === 'done' ? done : state.tasks.length - done));
    }
  }
}

/** Draws the list on the left. Between two answers of the server only its times and bars change. */
function drawTasks() {
  const time = now();
  const list = state.tasks.filter((task) => logic.isDone(task) === (view === 'done'));
  const buttons = view === 'done' ? [] : logic.filters(list, time, filter);
  patchChildren($('filters'), buttons.map(({ key, label, count }) => h('button',
    { type: 'button', class: `filter ${key}`, 'data-key': key, 'data-do': 'filter', 'aria-pressed': String(key === filter) }, label, ' ', h('span', { class: 'count' }, String(count)))));
  const search = $('search').value;
  const shown = list.filter((task) => (view === 'done' || !filter || logic.status(task, time).key === filter) && logic.matches(task, search, time));
  const parts = logic.groups(shown).map(({ project, tasks }) => h('section', { 'data-key': project },
    h('h2', { class: `project c${logic.colorOf(project, colors)}` }, project), h('ul', { class: 'rows' }, ...tasks.map((task) => row(task, time)))));
  drawInto($('tasks'), parts.length > 0 ? parts : [h('p', { class: 'empty' }, nothing(list, search))]);
  for (const bar of $('tasks').querySelectorAll('[role=progressbar]')) {
    bar.style.setProperty('--share', `${bar.dataset.share}%`);
  }
}

function nothing(list, search) {
  if (search.trim() !== '') {
    return `No task here matches “${search.trim()}”.`;
  }
  if (list.length > 0) {
    return 'No task is in this state now.';
  }
  return view === 'done' ? 'No task was finished in the last 24 hours.' : 'No open tasks. Write below what should be done, and the hub finds the project.';
}

function row(task, time) {
  const { key, mark, label, text } = logic.status(task, time);
  const work = logic.worked(task, time, state.now);
  const done = logic.isDone(task);
  const autopilot = !done && (task.autopilot || state.autopilot);
  return h('li', { class: `row ${key}`, 'data-key': String(task.id) },
    icon(mark),
    h('div', { class: 'what' },
      h('div', { class: 'line' },
        h('h3', { title: task.title }, task.title), h('span', { class: 'number' }, `#${task.id}`),
        autopilot ? icon('autopilot', 'Autopilot is on') : null,
        h('span', { class: 'time', title: `Started at ${logic.clock(task.created_at)}, ${logic.duration(work)} of work` },
          done ? `took ${logic.duration(work)}` : logic.duration(time - task.created_at))),
      h('div', { class: 'line' }, h('span', { class: 'chip' }, label), h('span', { class: 'text', title: text }, text)),
      done || task.state === 'done' ? null : bar(task, time)),
    task.run.session ? h('button', { type: 'button', class: 'open', 'data-do': 'open', 'data-task': String(task.id), 'aria-label': `Open the session of #${task.id}`, title: 'Open session' }, icon('session')) : h('span', { class: 'open' }));
}

function bar(task, time) {
  const last = logic.steady(bars.get(task.id), task, logic.progress(task, time, state.now, state.correction));
  bars.set(task.id, last);
  if (last.share === null) {
    return h('div', { class: 'bar none' });
  }
  const percent = (last.share * 100).toFixed(2);
  return h('div', { class: 'bar', role: 'progressbar', 'aria-label': 'Work done', 'aria-valuemin': '0', 'aria-valuemax': '100',
    'aria-valuenow': String(Math.round(last.share * 100)), 'data-share': percent }, h('span', {}));
}

/** Draws the right side: the journal, or Chat. */
function drawSide() {
  const chat = view === 'chat';
  setText($('side-title'), chat ? 'Chat' : 'Last 24 hours');
  setText($('summary'), chat ? 'What you wrote to the hub, and its answers' : logic.summary(state, now()));
  const lines = chat ? state.chat.map(chatLine) : logic.journal(state, now()).map(journalLine);
  drawInto($('side'), [h('ol', { class: chat ? 'chat' : 'journal', 'data-key': chat ? 'chat' : 'journal' }, ...withDays(lines))], true);
}

/** Puts the day in front of the first entry of each day. */
function withDays(lines) {
  let day = '';
  return lines.flatMap(({ at, line }) => {
    const date = new Date(at).toDateString();
    if (date === day) {
      return [line];
    }
    day = date;
    const name = day === new Date(now()).toDateString() ? 'Today' : new Date(at).toLocaleDateString('en', { weekday: 'long', day: 'numeric', month: 'long' });
    return [h('li', { class: 'day', 'data-key': `d${day}` }, name), line];
  });
}

const timeOf = (at) => h('time', { datetime: new Date(at).toISOString() }, logic.clock(at));

function journalLine({ key, at, kind, label, bad, text, task }) {
  const name = h('span', { class: 'title', title: task.title }, task.title);
  const tag = h('span', { class: `label ${kind}${bad ? ' bad' : ''}` }, label);
  const project = h('span', { class: `project c${logic.colorOf(task.project, colors)}` }, task.project);
  const number = h('span', { class: 'number' }, `#${task.id}`);
  return { at, line: h('li', { class: kind, 'data-key': key }, timeOf(at), kind === 'started'
    ? h('div', { class: 'line' }, tag, name, number, project)
    : h('div', {}, h('div', { class: 'line' }, name, number, project), h('p', {}, tag, ' ', text))) };
}

function chatLine(entry) {
  const body = h('div', { class: 'body' });
  if (entry.html) {
    body.innerHTML = entry.html; // made by the server from markdown
  } else {
    body.textContent = entry.text;
  }
  const by = { user: 'You', router: 'Hub' }[entry.author] ?? 'Note';
  return { at: entry.at, line: h('li', { class: entry.author, 'data-key': `m${entry.id}` }, timeOf(entry.at), h('div', {}, h('span', { class: 'label' }, by), body)) };
}

// --- what the user does ---

let noteTimer = 0;

/** Tells the user what has happened, below the box. */
function say(text, failed = false) {
  clearTimeout(noteTimer);
  $('note').className = failed ? 'failed' : '';
  setText($('note'), text);
  if (!failed) {
    noteTimer = setTimeout(() => setText($('note'), ''), 6000);
  }
}

const actions = {
  autopilot: async () => {
    await post('/api/autopilot', { on: !state.autopilot });
  },
  open: async ({ task }) => {
    await post(`/api/tasks/${task}/open`);
  },
  need: () => {
    filter = filter === 'needs' && view === 'tasks' ? '' : 'needs';
    show('tasks');
  },
  filter: ({ key }) => {
    filter = filter === key ? '' : key;
    show('tasks');
  },
  tab: ({ tab }) => show(tab),
};

function show(name) {
  const other = name !== view;
  view = name;
  draw();
  if (other) {
    $('tasks').scrollTop = 0;
    $('side').scrollTop = $('side').scrollHeight;
  }
}

document.addEventListener('click', async (event) => {
  const button = event.target.closest('[data-do]');
  if (!button || !state || closed) {
    return;
  }
  try {
    const wait = actions[button.dataset.do](button.dataset);
    if (wait) {
      await wait;
      await poll();
    }
  } catch (error) {
    say(`This did not work: ${error.message}`, true);
  }
});

$('search').addEventListener('input', () => state && drawTasks());

document.addEventListener('keydown', (event) => {
  if (closed || !event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) {
    return;
  }
  // in a text field these keys move the cursor
  const target = { KeyF: 'search', KeyN: 'text' }[event.code];
  if (target && !event.target.closest('input, textarea')) {
    event.preventDefault();
    $(target).focus();
  }
});

// --- the box for a new task ---

const box = $('text');

function drawBox() {
  box.style.height = 'auto';
  box.style.height = `${box.scrollHeight}px`;
  $('send').disabled = box.value.trim() === '' || box.readOnly || images.some((image) => image.id === 0);
  patchChildren($('images'), images.map((image) => h('li', { 'data-key': image.url, class: image.id === 0 ? 'loading' : null },
    h('img', { src: image.url, alt: image.name }),
    h('button', { type: 'button', 'data-image': image.url, 'aria-label': `Remove ${image.name}`, title: 'Remove' }, icon('remove')))));
}

function removeImage(url) {
  images = images.filter((image) => image.url !== url);
  URL.revokeObjectURL(url);
  drawBox();
}

async function addImage(file) {
  if (file.size > maxImage) {
    say('This image is larger than 20 MB.', true);
    return;
  }
  const image = { url: URL.createObjectURL(file), name: file.name || 'image', id: 0 };
  images.push(image);
  drawBox();
  try {
    const res = await call('POST', `/api/attachments?name=${encodeURIComponent(image.name)}`, file);
    image.id = (await res.json()).id;
    drawBox();
  } catch (error) {
    if (!closed) {
      removeImage(image.url);
      say(`The image was not added: ${error.message}`, true);
    }
  }
}

box.addEventListener('paste', (event) => {
  const files = [...event.clipboardData.files].filter((file) => file.type.startsWith('image/'));
  if (files.length > 0 && !box.readOnly) {
    event.preventDefault();
    files.forEach(addImage);
  }
});

$('images').addEventListener('click', (event) => {
  const button = event.target.closest('[data-image]');
  if (button && !box.readOnly) {
    removeImage(button.dataset.image);
    box.focus();
  }
});

box.addEventListener('input', drawBox);

box.addEventListener('keydown', (event) => {
  // 229 is a key that an input method still works with
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing && event.keyCode !== 229) {
    event.preventDefault();
    if (!$('send').disabled) {
      $('new').requestSubmit();
    }
  }
});

$('new').addEventListener('submit', async (event) => {
  event.preventDefault();
  if (closed || box.readOnly) {
    return;
  }
  const text = box.value;
  const ids = images.map((image) => image.id);
  // the same text after a failure keeps its key: the first request can have arrived
  if (sending?.text !== text || sending.images.join() !== ids.join()) {
    sending = { key: crypto.randomUUID(), text, images: ids };
  }
  box.readOnly = true;
  drawBox();
  try {
    await post('/api/send', sending);
    sending = null;
    images.forEach((image) => URL.revokeObjectURL(image.url));
    images = [];
    box.value = '';
    say('Sent. The hub decides where it goes, see Chat.');
    poll();
  } catch (error) {
    if (closed) {
      return;
    }
    say(`Not sent: ${error.message}`, true);
  }
  box.readOnly = false;
  drawBox();
});

// The box for the new task grows and pushes the end of the journal out of view.
let following = true;
$('side').addEventListener('scroll', ({ target }) => {
  following = atEnd(target);
});
new ResizeObserver(() => {
  if (following && !closed) {
    $('side').scrollTop = $('side').scrollHeight;
  }
}).observe($('side'));
new ResizeObserver(() => !closed && drawBox()).observe(box.parentElement);

poll();
setInterval(() => state && !closed && drawTasks(), 1000);
