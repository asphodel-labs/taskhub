import { changesView } from '/changes.js';
import { atEnd, drawInto, h, icon, mayFollow, patchChildren, setText } from '/dom.js';
import { taskForm } from '/form.js';
import { keyboard } from '/keys.js';
import * as logic from '/logic.js';
import { grow, reader, showAnswer } from '/review.js';
import { settingsDialog } from '/settings.js';
import * as view from '/view.js';

const pollEvery = 1000;
const timeout = 8000;
const diffTimeout = 330_000; // the first fetch of a large repository takes long, and the hub gives it 5 minutes
const mergeTimeout = 40_000; // gh asks GitHub several times, and the user must learn whether it was merged
const maxImage = 20 << 20;
const maxKeepalive = 15_000; // characters; the browser allows 64 KB

const { hub, title } = document.documentElement.dataset;
const $ = (id) => document.getElementById(id);

let state = null; // the last answer of /api/state
let skew = 0; // the server's clock minus the one of this computer
let etag = '';
let tab = 'tasks';
let filter = '';
const kindKey = `taskhub ${hub} reviews`;
let kind = localStorage.getItem(kindKey) ?? ''; // of logic.reviewKinds, for Tasks and Done
const projectKey = `taskhub ${hub} done project`;
let inProject = localStorage.getItem(projectKey) ?? ''; // the choice of a project in Done, see logic.keepsProject
const inboxFilter = { by: '', author: '', label: '', draft: '' };
const foldsKey = `taskhub ${hub} folds`;
const folded = logic.folds(localStorage, foldsKey); // the projects that the inbox shows only as a heading
let others = false; // the inbox shows the pull requests that do not wait for the user
let older = false; // Done shows also what was finished more than a day ago
let taskID = 0; // of the open task, 0 if there is none
let lastDay = null; // the last answer of /api/quiet: {..., etag}, only while the tab shows it
let shown = null; // the last answer of /api/tasks/{id} for it: {now, task, messages, etag}
let arriving = false; // the open task has not been drawn yet
let takesFocus = false; // it gets the focus then: the user has not gone elsewhere since
let changesFrom = 'list'; // where the user was before the changes of a pull request: 'list' or 'side'
let diff = null; // the last review in agterm that this page has opened: {id, asked}, where asked says whether followDiff has asked
const leftKey = `taskhub ${hub} left`;
const shownLeft = logic.shownReviews(localStorage, leftKey);
let closed = false; // another server has this address now
const bars = new Map(); // of each task: what logic.steady needs
const picks = new Map(); // of each question: what the user has done in its options, {at, picked}
const held = new Set(); // questions that the user took over from autopilot
const running = new Set(); // clicks that the hub works on
const descriptions = new Map(); // of pull requests that show theirs, by place and address: {html}, or {} until GitHub has answered
const changing = new Set(); // addresses of pull requests that GitHub is making a draft or ready

const now = () => Date.now() + skew;
/** Says whether the right side shows the last day, or would if it had it. */
const quiet = () => !taskID && state !== null && logic.hasDay(tab, state, now());
const openTask = () => shown?.task ?? state?.tasks.find(({ id }) => id === taskID);

// --- requests ---

/** Sends a request in the name of this page's hub. If another hub answers, the page shows nothing any more. The
 * error has the status of the answer; without one nobody knows whether the hub got the request. */
async function call(method, path, body, headers = {}, keepalive = false, limit = timeout) {
  if (closed) {
    throw new Error('this page is closed');
  }
  const res = await fetch(path, { method, body, keepalive, headers: { 'X-Taskhub-Hub': hub, ...headers }, cache: 'no-store', signal: AbortSignal.timeout(limit) });
  if (res.headers.get('X-Taskhub-Hub') !== hub) {
    close();
    throw new Error('another server has answered');
  }
  if (!res.ok && res.status !== 304) {
    const answer = await res.json().catch(() => ({}));
    throw Object.assign(new Error(answer.error ?? `the hub answered ${res.status}`), { status: res.status, question: answer.question, notesText: answer.notes_text });
  }
  return res;
}

const post = (path, body, keepalive) => call('POST', path, body === undefined ? undefined : JSON.stringify(body), {}, keepalive);

/** Removes everything of this hub, except for the texts that the user has not sent yet. Several answers can find out
 * at once that another hub is here. */
function close() {
  if (closed) {
    return;
  }
  closed = true;
  const notOpened = drafts.all().filter(({ task }) => !boxes.has(task)).map(({ task, text }) => ({ id: task, text, busy: false }));
  const reviewed = new Map([...reviews.values(), ...noteDrafts.all().map(({ task, text }) => ({ question: task, ...text }))].map((review) => [review.question, review]));
  const notes = [...reviewed.values()].filter((review) => review.notes.length > 0)
    .map((review) => ({ id: `notes ${review.question}`, text: logic.notesText(review), busy: review.sending ?? false }));
  const pullNotes = pullNoteDrafts.all().map(({ task, text }) => ({ id: `pull note ${task}`, text: text.text, busy: false }));
  const answers = [...replies].map(([thread, text]) => ({ id: `reply ${thread}`, text, busy: false }));
  const forms = formDrafts.all().map(({ task, text }) => ({ id: `form ${task}`, text: `${text.title}\n\n${text.description}`, busy: false }));
  const { unsent, unsure } = logic.leftover([...boxes.values(), ...notOpened, ...notes, ...pullNotes, ...answers, ...forms], outbox.all());
  reviews.clear();
  sessionStorage.removeItem(draftsKey);
  sessionStorage.removeItem(outboxKey);
  sessionStorage.removeItem(notesKey);
  localStorage.removeItem(foldsKey);
  localStorage.removeItem(kindKey);
  localStorage.removeItem(projectKey);
  sessionStorage.removeItem(formsKey);
  sessionStorage.removeItem(pullNotesKey);
  sessionStorage.removeItem(repliesKey);
  localStorage.removeItem(changesKey);
  localStorage.removeItem(leftKey);
  document.title = `${title}: reopen`;
  const parts = [h('h1', {}, `This is no longer the hub “${title}”`),
    h('p', {}, 'Another program answers at this address now. Nothing more is shown or sent from this page. Close it and open the hub again.')];
  const show = (line, texts) => {
    if (texts.length > 0) {
      parts.push(h('p', {}, line));
    }
    for (const text of texts) {
      const area = h('textarea', { readonly: '', rows: '6', 'aria-label': 'Your text' });
      area.value = text;
      parts.push(area);
    }
  };
  show(unsent.length === 1 ? 'Your text was not sent:' : 'Your texts were not sent:', unsent);
  show('This was on its way and may have arrived. Look in the hub before you send it again:', unsure);
  document.body.replaceChildren(h('main', { class: 'closed' }, ...parts));
}

let timer = 0;
let newest = 0; // number of the last round of requests; an older answer is dropped

const get = (path, known) => call('GET', path, undefined, known ? { 'If-None-Match': known } : {});

async function poll() {
  clearTimeout(timer);
  const mine = ++newest;
  try {
    const all = older && tab === 'done';
    const [res, taskRes, dayRes] = await Promise.all([get(all ? '/api/state?all=1' : '/api/state', etag), taskID ? get(`/api/tasks/${taskID}`, shown?.etag) : null,
      quiet() ? get('/api/quiet', lastDay?.etag) : null]);
    const next = res.status === 304 ? null : await res.json();
    const task = !taskRes || taskRes.status === 304 ? null : await taskRes.json();
    const day = !dayRes || dayRes.status === 304 ? null : await dayRes.json();
    if (task) {
      await readReviews(task.task); // before the card is there, so that it does not grow under the user's eyes
    }
    if (mine !== newest || closed) {
      return;
    }
    $('offline').hidden = true;
    if (next) {
      state = next;
      etag = res.headers.get('ETag') ?? '';
      skew = state.now - Date.now();
    }
    if (task) {
      shown = { ...task, etag: taskRes.headers.get('ETag') ?? '' };
    }
    if (day) {
      lastDay = { ...day, etag: dayRes.headers.get('ETag') ?? '' };
    } else if (!logic.hasDay(tab, state, now())) {
      lastDay = null; // the next one is another one
    }
    if (next || task || day) {
      draw();
    }
    if (shown && await readReviews(shown.task) && !closed) {
      drawSide();
    }
    if (next) {
      followForms();
    }
    followDiff();
    if (quiet() && !lastDay) {
      poll(); // at once, so that the journal is not seen first
      return;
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

function draw() {
  drawHeader();
  drawTasks();
  drawSide();
  drawBox();
  drawDocument();
  markRead();
}

function drawHeader() {
  const needs = state.counts.need_you;
  setText($('need'), needs === 1 ? '1 needs you' : `${needs} need you`);
  $('need').classList.toggle('quiet', needs === 0);
  $('need').setAttribute('aria-pressed', filter === 'needs' && tab === 'tasks');
  document.title = needs > 0 ? `(${needs}) ${title}` : title;
  $('autopilot').setAttribute('aria-pressed', state.autopilot);
  setText($('autopilot').querySelector('b'), state.autopilot ? 'on' : 'off');
  const done = state.tasks.filter(logic.isDone);
  const { fresh, stuck } = logic.chatCount(state);
  const blocked = logic.routerBlocked(state.chat) !== '';
  const counts = { tasks: state.forms.length + state.tasks.filter((task) => !logic.isDone(task) && !logic.isSnoozed(task, now())).length, done: done.filter((task) => logic.staysInDone(task, now())).length, pulls: state.pulls.filter(logic.isOpenPull).length, inbox: logic.inboxCount(state.inbox), chat: fresh + stuck + (blocked ? 1 : 0) };
  for (const node of $('tabs').children) {
    const name = node.dataset.tab;
    if (name === tab) {
      node.setAttribute('aria-current', 'true');
    } else {
      node.removeAttribute('aria-current');
    }
    if (name === 'stats') {
      continue; // it has no number
    }
    setText(node.querySelector('.count'), ['chat', 'pulls', 'inbox'].includes(name) && String(counts[name]) === '0' ? '' : String(counts[name]));
  }
  const chat = $('tabs').querySelector('[data-tab=chat]');
  chat.classList.toggle('new', fresh > 0);
  chat.classList.toggle('stuck', stuck > 0 || blocked);
  chat.title = [fresh > 0 && `${fresh} new`, stuck > 0 && `${stuck} ${stuck === 1 ? 'waits' : 'wait'} for your decision`, blocked && 'the router cannot get messages now'].filter(Boolean).join(', ');
}

/** Chooses which tasks the lists show, also after a reload. */
function setKind(chosen) {
  kind = chosen;
  localStorage.setItem(kindKey, kind);
}

/** Draws the list on the left. Between two answers of the server only its times and bars change. */
function drawTasks() {
  keys.keepRow(drawList);
}

function drawList() {
  const time = now();
  if (tab === 'pulls') {
    drawPulls(time);
    return;
  }
  if (tab === 'inbox') {
    drawInbox(time);
    return;
  }
  const done = tab === 'done';
  const all = state.tasks.filter((task) => logic.isDone(task) === done && (!done || older || logic.staysInDone(task, time)));
  const kept = all.filter((task) => logic.keepsKind(task, kind));
  const list = done ? kept.filter((task) => logic.keepsProject(task, inProject)) : kept;
  const search = $('search').value;
  const forms = done ? [] : logic.findForms(state.forms, filter, search);
  const buttons = done ? [] : logic.filters(list, time, filter, search, logic.findForms(state.forms, '', search).length);
  const choice = done || kind || all.some((task) => task.review) ? [h('select', { class: `filter${kind ? ' chosen' : ''}`, name: 'kind', 'data-key': 'kind', 'aria-label': 'Reviews' },
    ...Object.entries(logic.reviewKinds).map(([value, label]) => h('option', { value }, label)))] : [];
  if (done) {
    choice.push(h('select', { class: `filter${inProject ? ' chosen' : ''}`, name: 'project', 'data-key': 'project', 'aria-label': 'Projects' },
      ...logic.projectChoices(kept, inProject).map(([value, label]) => h('option', { value }, label))));
  }
  patchChildren($('filters'), [...choice, ...buttons.map(({ key, label, count }) => h('button',
    { type: 'button', class: `filter ${key}`, 'data-key': key, 'data-do': 'filter', 'aria-pressed': String(key === filter) }, label, ' ', h('span', { class: 'count' }, String(count))))]);
  for (const { name } of choice) {
    $('filters').querySelector(`select[name=${name}]`).value = name === 'kind' ? kind : inProject;
  }
  const found = list.filter((task) => (done || (filter ? logic.status(task, time).key === filter : !logic.isSnoozed(task, time) || search.trim() !== '')) && logic.matches(task, search, time));
  const common = (task) => ({ time, readAt: state.now, autopilot: state.autopilot, selected: task.id === taskID });
  const doneRows = (tasks) => h('ul', { class: 'rows', 'data-key': 'done' }, ...logic.byEnd(tasks).map((task) => view.doneRow(task, common(task))));
  const parts = done && inProject === 'split' ? logic.doneGroups(found).map(({ project, tasks }) => h('section', { 'data-key': `p${project}` }, view.projectName('h2', project), doneRows(tasks)))
    : done ? [doneRows(found)]
    : logic.groups(found).map(({ project, tasks }) => h('section', { 'data-key': `p${project}` },
      view.projectName('h2', project), h('ul', { class: 'rows' }, ...tasks.map((task) => view.row(task, { ...common(task), bar: task.state === 'done' ? null : bar(task, time) })))));
  if (forms.length > 0) {
    parts.unshift(h('section', { 'data-key': 'forms' }, h('h2', { class: 'project' }, 'New tasks to submit'),
      h('ul', { class: 'rows' }, ...forms.map((one) => view.formRow(one, { time, selected: one.id === form.shown() })))));
  }
  if (found.length === 0 && forms.length === 0) {
    parts.push(h('p', { class: 'empty', 'data-key': 'empty' }, nothing(list, search)));
    if (search.trim() !== '') {
      parts.push(h('button', { type: 'button', class: 'older', 'data-key': 'clear', 'data-do': 'clear-search' }, icon('remove'), 'Clear the search'));
    }
  }
  if (done) {
    parts.push(h('button', { type: 'button', class: 'older', 'data-key': 'older', 'data-do': 'older', 'aria-pressed': String(older) }, icon('wait'), older ? 'Show only the last 24 hours' : 'Show older tasks'));
  }
  drawInto($('tasks'), parts);
}

const refreshButton = () => h('button', { type: 'button', class: 'filter', 'data-key': 'refresh', 'data-do': 'refresh' }, 'Refresh');

/** Draws the pull requests on the left. */
function drawPulls(time) {
  const search = $('search').value;
  const found = logic.pullOrder(state.pulls).filter((pull) => logic.matchesPull(pull, search));
  patchChildren($('filters'), state.pulls.length === 0 ? [] : [refreshButton()]);
  drawInto($('tasks'), found.length > 0
    ? [h('ul', { class: 'rows', 'data-key': 'pulls' }, ...found.map((pull) => view.pullRow(pull, state.tasks.find(({ id }) => id === pull.task), { time, selected: pull.task !== 0 && pull.task === taskID, changing: changing.has(pull.url), description: descriptions.get(`list ${pull.url}`) })))]
    : [h('p', { class: 'empty', 'data-key': 'empty' }, state.pulls.length > 0 ? `No pull request here matches “${search.trim()}”.` : 'No open pull requests. Yours in the GitHub repositories of this hub’s projects appear here, also those that a task creates.')]);
}

/** Makes the lists that filter the inbox. A chosen filter stays, so that the user can take it back. */
function inboxFilters(items) {
  if (items.length === 0 && !Object.values(inboxFilter).some(Boolean)) {
    return null;
  }
  const { by, author, label, draft } = inboxFilter;
  const { authors, labels } = logic.inboxChoices(items, inboxFilter);
  const choice = (name, title, chosen, all, ...options) => h('select', { class: `filter${chosen ? ' chosen' : ''}`, name, 'data-key': name, 'aria-label': title }, h('option', { value: '' }, all), ...options);
  const option = (value) => h('option', { value }, value);
  const counted = (value, title, change) => h('option', { value }, `${title} (${items.filter((item) => logic.keepsInbox(item, change)).length})`);
  return h('div', { class: 'selects', 'data-key': 'selects' },
    draft || items.some((item) => item.draft) ? choice('draft', 'Ready or draft', draft, 'Ready and drafts', counted('ready', 'Ready', { draft: 'ready' }), counted('draft', 'Drafts', { draft: 'draft' })) : null,
    by || authors.length > 0 ? choice('author', 'Author', by || author, 'All authors', counted('by:people', 'People', { by: 'people' }), counted('by:bots', 'Bots', { by: 'bots' }),
      authors.length > 0 ? h('optgroup', { label: 'One author' }, ...authors.map(option)) : null) : null,
    labels.length > 0 ? choice('label', 'Label', label, 'All labels',
      ...logic.labelGroups(labels).flatMap(({ name, labels: names }) => (name ? h('optgroup', { label: name, 'data-key': `group ${name}` }, ...names.map(option)) : names.map(option)))) : null);
}

/** Draws what waits for the user on GitHub on the left, or the other pull requests. */
function drawInbox(time) {
  const { error, checked_at: checked } = state.inbox;
  const items = state.inbox.items.filter((item) => logic.waitsForUser(item) !== others);
  const search = $('search').value;
  const found = logic.inboxGroups(items.filter((item) => logic.keepsInbox(item, inboxFilter) && logic.matchesInbox(item, search)));
  const which = (key, label, on, count) => h('button', { type: 'button', class: 'filter', 'data-key': key, 'data-do': 'inbox-which', 'aria-pressed': String(others === on) },
    label, ' ', h('span', { class: 'count' }, count));
  patchChildren($('filters'), [which('waiting', 'For you', false, logic.inboxCount(state.inbox)),
    which('others', 'Other PRs', true, String(state.inbox.items.filter((item) => !logic.waitsForUser(item)).length)), refreshButton(),
    checked ? h('span', { class: 'time', 'data-key': 'checked' }, `checked ${logic.duration(time - checked)} ago`) : null, inboxFilters(items)].filter(Boolean));
  for (const select of $('filters').querySelectorAll('select')) {
    const value = select.name === 'author' && inboxFilter.by ? `by:${inboxFilter.by}` : inboxFilter[select.name];
    if (select.value !== value) {
      select.value = value;
    }
  }
  const parts = found.map(({ project, items: list }) => h('section', { 'data-key': `p${project}` }, view.inboxHead(project, list.length, folded.has(project)),
    folded.has(project) ? null : h('ul', { class: 'rows' }, ...list.map((item) => view.inboxRow(item, state.tasks.find(({ id }) => id === item.task), { time, selected: item.task !== 0 && item.task === taskID, changing: changing.has(item.url), description: descriptions.get(`list ${item.url}`) })))));
  if (error) {
    parts.unshift(h('p', { class: 'empty', 'data-key': 'error' }, `GitHub could not be read: ${error}`));
  }
  if (found.length === 0 && (!error || items.length > 0)) {
    parts.push(h('p', { class: 'empty', 'data-key': 'empty' }, items.length > 0 ? search.trim() ? `Nothing here matches “${search.trim()}”.` : 'Nothing here matches the filters.' : checked ? others ? 'No other pull request is open in the GitHub repositories of this hub’s projects.' : 'Nothing waits for you in the GitHub repositories of this hub’s projects.' : 'GitHub was not asked yet.'));
  }
  drawInto($('tasks'), parts);
}

function nothing(list, search) {
  if (search.trim() !== '') {
    return `No task here matches “${search.trim()}”.`;
  }
  if (list.length > 0) {
    return tab !== 'done' && !filter ? 'All open tasks are snoozed.' : 'No task is in this state now.';
  }
  const project = tab === 'done' && inProject.startsWith('in:') ? ` in the project “${inProject.slice(3)}”` : '';
  if (kind) {
    return `No task here${project} matches the filter “${logic.reviewKinds[kind]}”.`;
  }
  if (project) {
    return `No task here is${project}.`;
  }
  if (tab !== 'done') {
    return 'No open tasks. Write below what should be done, and the hub finds the project.';
  }
  return older ? 'No task was finished yet.' : 'No task was finished in the last 24 hours.';
}

function bar(task, time) {
  const last = logic.steady(bars.get(task.id), task, logic.progress(task, time, state.now, state.correction));
  bars.set(task.id, last);
  if (last.share === null) {
    return h('div', { class: 'bar none' });
  }
  return h('div', { class: 'bar', role: 'progressbar', 'aria-label': 'Work done', 'aria-valuemin': '0', 'aria-valuemax': '100',
    'aria-valuenow': String(Math.round(last.share * 100)), 'data-share': (last.share * 100).toFixed(2) }, h('span', {}));
}

/** Draws the right side: a task, the journal, the summary of Done, or Chat. With onlyTimes nothing else has changed. */
function drawSide(onlyTimes = false) {
  const time = now();
  const head = (name, line) => [h('h2', { id: 'side-title', tabindex: '-1' }, name), h('p', { id: 'summary' }, line)];
  const blockedLine = () => {
    const reason = logic.routerBlocked(state.chat);
    return reason ? [h('p', { class: 'mark bad', 'data-key': 'blocked' }, h('b', {}, 'The router cannot get messages now'), ` · ${reason}`)] : [];
  };
  document.body.classList.toggle('has-task', taskID !== 0);
  document.body.classList.toggle('has-chat', tab === 'chat' && taskID === 0);
  const isDay = quiet() && lastDay !== null && lastDay.ended_at > 0;
  document.body.classList.toggle('has-day', isDay || tab === 'stats' && taskID === 0);
  if (taskID) {
    const task = openTask();
    if (task) {
      patchChildren($('side-head'), view.taskHead({ task, messages: shown?.messages ?? [], time, autopilot: state.autopilot, described: (url) => descriptions.get(`side ${url}`) }));
    }
    if (onlyTimes && !task?.questions.some((question) => question.auto_at)) {
      return;
    }
    drawInto($('side'), shown ? view.conversation({ ...shown, time, autopilot: state.autopilot, state: pickOf, notes: (entry) => logic.unsentNotes(entry, noteDrafts.get(entry.question)) }) : [h('p', { class: 'empty', 'data-key': 'loading' }, 'Loading…')], true);
    drawAnswers();
    if (shown && arriving) {
      arriving = false;
      arrive();
    }
    return;
  }
  if (tab === 'done') {
    const result = logic.outcome(state.tasks.filter((task) => logic.isDone(task) && (older || logic.isRecent(task, time))));
    patchChildren($('side-head'), head(older ? 'What came out so far' : 'What came out in the last 24 hours', result.line || 'Nothing was finished'));
    drawInto($('side'), view.outcome(result));
    return;
  }
  if (isDay !== showsDay) {
    showsDay = isDay;
    $('side').scrollTop = 0;
  }
  const fullness = tab === 'stats' && lastDay ? [view.fullness(logic.fullness(lastDay, state.tasks))] : [];
  if (isDay) {
    const day = logic.lastDay(lastDay, time);
    patchChildren($('side-head'), head(tab === 'stats' ? 'Stats' : 'All quiet', day.line));
    drawInto($('side'), [...fullness, ...view.lastDay(day)]);
    return;
  }
  if (tab === 'stats') {
    patchChildren($('side-head'), head('Stats', 'The last day on which a task was finished'));
    drawInto($('side'), [...fullness, h('p', { class: 'empty', 'data-key': 'empty' }, lastDay ? 'No task was finished yet.' : 'Loading…')]);
    return;
  }
  const chat = tab === 'chat';
  patchChildren($('side-head'), chat ? [...head('Chat', 'What you wrote to the hub, and its answers'), ...blockedLine()] : head('Last 24 hours', logic.summary(state, time)));
  const heldUp = logic.heldUp(state.chat);
  const lines = chat ? state.chat.map((entry) => view.chatLine(entry, heldUp.get(entry.id))) : logic.journal(state, time).map(view.journalLine);
  drawInto($('side'), lines.length === 0 && chat ? [h('p', { class: 'empty', 'data-key': 'empty' }, 'Ask what is going on, or write what should be done.')]
    : [h('ol', { class: chat ? 'chat' : 'journal', 'data-key': tab }, ...view.withDays(lines, time))], true);
}

/** Returns what the page knows about the document of a question whose card has the questions in it, or null. */
const reviewOf = ({ id, asked: count }) => (count > 0 ? reviews.get(id) ?? null : null);

function pickOf(question) {
  const known = reviewOf(question);
  return { at: question.recommended ?? 0, picked: -1, sending: running.has(`reply${question.id}`) || (known?.sending ?? false),
    notes: logic.noteLine(question, known ? { text: known } : noteDrafts.get(question.id)), places: known?.questions ?? [], written: known?.notes.length ?? 0, merged: known?.merged ?? false, ...picks.get(question.id) };
}

const receipts = logic.receipts((_, upTo) => post('/api/chat/read', { message: upTo }));

/** Marks Chat as read if the user sees it now. If that fails, the next drawing or focus tries again. */
async function markRead() {
  await null; // a form that has come with this state opens after the drawing, and covers Chat
  if (!document.hasFocus() || closed || review.shown() || changes.shown() || form.shown()) { // they cover Chat
    return;
  }
  const last = state.chat.findLast(({ recipient }) => recipient === 'user')?.id ?? 0;
  try {
    if (tab === 'chat' && !taskID && last > state.chat_read && await receipts.send('chat', last)) {
      await poll();
    }
  } catch (error) {
    if (!closed) {
      say(`This could not be marked as read: ${error.message}`, true);
    }
  }
}

// --- where the user is ---

let showsDay = false; // the right side was last drawn with the last day

/** Says whether the right side is read from its start and not from its end. */
const startsAtTop = () => !taskID && (tab === 'done' || showsDay);

/** Leaves the right side as it is drawn for the first time: its end is in view. */
function toEnd() {
  $('side').scrollTop = $('side').scrollHeight;
}

/** Shows a view, or a task if id is not 0. */
function go(name, id = 0) {
  keepText();
  leaveDocument();
  leaveForm();
  const moves = name !== tab || id !== taskID;
  if (name !== tab) {
    tab = name;
    etag = ''; // Done can ask for older tasks
    $('tasks').scrollTop = 0;
  }
  if (id !== taskID) {
    drafts.flush(taskID);
    taskID = id;
    shown = null;
    arriving = id !== 0;
    takesFocus = arriving;
  }
  draw();
  if (moves && startsAtTop()) {
    $('side').scrollTop = 0;
  } else if (moves) {
    toEnd();
  }
  return poll();
}

/** Is called when the conversation of a task is here. The user can answer at once with the keys, or read on. */
function arrive() {
  toEnd();
  if (takesFocus && !document.activeElement?.closest('input, textarea, #menu')) {
    focusSide();
  }
}

/** Gives the focus to the right side. If a task has several questions, the user chooses one first: the end shows another
 * one than the first. Returns false if the page is too narrow to show it. */
function focusSide() {
  if (form.shown()) {
    $('form-title').focus({ preventScroll: true });
    return true;
  }
  if (!$('side').checkVisibility()) {
    return false;
  }
  const target = taskID && shown ? logic.keyTarget(shown.task.questions, 0) : null;
  const known = target && reviewOf(target);
  const open = known ? logic.firstOpen(known.questions, known.notes) : -1;
  const place = $('side').querySelector(`[data-question="${target?.id}"] .review-question[data-number="${open + 1}"]`);
  if (place) {
    place.closest('.card').scrollIntoView({ block: 'start' });
    focusPlace(stopOf(place));
    return true;
  }
  const option = target && $('side').querySelector(`[data-question="${target.id}"][role=radio][tabindex="0"]`);
  if (option) {
    option.focus(); // and comes into view
  } else {
    $('side-title').focus({ preventScroll: true });
  }
  return true;
}

/** Closes what is open on the right side, and goes to its row. */
function back() {
  const from = form.shown() ? `f${form.shown()}` : `t${taskID}`;
  go(tab);
  $('side-title').focus({ preventScroll: true }); // if the list has no row, or does not show
  keys.focusList(from);
}

/** Asks before something that cannot be undone. choices is an element with more to choose, or null. Without no there is only one button. */
function confirm(question, text, yes, no, choices = null) {
  const dialog = $('dialog');
  return new Promise((resolve) => {
    const choice = (label, value, main) => {
      const node = h('button', { type: 'button', class: main ? 'main' : null }, label);
      node.addEventListener('click', () => dialog.close(value));
      return node;
    };
    dialog.setAttribute('aria-labelledby', 'dialog-title');
    dialog.replaceChildren(h('h2', { id: 'dialog-title' }, question), h('p', {}, text), ...(choices ? [choices] : []), h('div', { class: 'line send' }, ...(no ? [choice(no, '')] : []), choice(yes, 'yes', true)));
    dialog.returnValue = '';
    dialog.onclose = () => resolve(dialog.returnValue === 'yes');
    dialog.showModal();
  });
}

/** Shows a link that could not be copied, selected, so that the user can copy it. */
function showLink(url) {
  const field = h('input', { type: 'text', readonly: true, value: url, 'aria-label': 'Link' });
  confirm('Copy the link', 'It could not be copied. Copy it from here.', 'Close', null, field);
  field.select();
}

// --- what the user does ---

const seen = ({ run, turn, turnNo, state: was }) => ({ run, turn, turn_no: Number(turnNo), state: was });

/** Marks a pull request as ready, or makes it a draft after a question. The button shows it until the page has the new status. from says whose it is, if it is not the user's. */
async function setDraft(path, url, draft, from = '') {
  const name = logic.pullName(url);
  if (draft && !await confirm(`Make draft: ${name}?`, `${from}GitHub shows the change to everyone who can see it.`, 'Make draft', 'Cancel')) {
    return;
  }
  changing.add(url);
  drawTasks();
  try {
    await post(`${path}/draft`, { draft });
    say(`${name} is ${draft ? 'a draft' : 'ready for review'}.`);
    await poll();
  } finally {
    changing.delete(url);
    if (!closed) {
      drawTasks();
    }
  }
}

const actions = {
  autopilot: () => post('/api/autopilot', { on: !state.autopilot }),
  'autopilot-task': ({ task, on }) => {
    if (state.autopilot) {
      say('Autopilot is on for all tasks. Switch it off at the top first.');
      return null;
    }
    return post(`/api/tasks/${task}/autopilot`, { on: on === 'true' });
  },
  follow: ({ task, on }) => post(`/api/tasks/${task}/follow`, { on: on === 'true' }),
  snooze: async ({ task }) => {
    const time = now();
    const times = logic.snoozeTimes(time);
    const select = h('select', {}, ...times.map(({ label }, at) => h('option', { value: String(at) }, label)));
    if (await confirm(`Snooze #${task}?`, 'The task leaves the list and does not count under “Needs you” until then. Its agent goes on.', 'Snooze', 'Cancel', h('label', {}, 'How long', select))) {
      const { until } = times[select.value];
      await post(`/api/tasks/${task}/snooze`, { until });
      say(`#${task} is snoozed until ${logic.dayAndClock(until, time)}. The filter “Snoozed” shows it.`);
    }
  },
  unsnooze: ({ task }) => post(`/api/tasks/${task}/snooze`, { until: 0 }),
  refresh: async () => {
    await post('/api/github/refresh');
    say('Asking GitHub…');
  },
  fix: async ({ pull, what, task }) => {
    await post(`/api/pulls/${pull}/fix`, { what });
    say(`Sent to the agent of #${task}.`);
  },
  file: ({ path, line }) => post('/api/files/open', { path, line: Number(line) }),
  'inbox-start': async ({ id }) => {
    const { task } = await (await post(`/api/inbox/${id}/start`)).json();
    say(`Task #${task} started.`);
  },
  'inbox-which': ({ key }) => {
    others = key === 'others';
    drawTasks();
  },
  'inbox-fold': ({ project }) => {
    folded.toggle(project);
    drawTasks();
  },
  'inbox-draft': async ({ id, draft }) => {
    const item = state.inbox.items.find((one) => one.id === Number(id));
    await setDraft(`/api/inbox/${id}`, item.url, draft === 'true', `This pull request is from ${item.author || 'somebody else'}. `);
  },
  'pull-draft': async ({ url, draft }) => {
    await setDraft(logic.pullPath(state.pulls.find((one) => one.url === url)), url, draft === 'true');
  },
  description: async ({ path, url, where }) => {
    const key = `${where} ${url}`;
    const redraw = () => {
      if (!closed) {
        drawTasks();
        drawSide();
      }
    };
    if (descriptions.delete(key)) {
      redraw();
      return;
    }
    descriptions.set(key, {});
    redraw();
    try {
      descriptions.set(key, await (await call('GET', `${path}/description`)).json());
    } catch (error) {
      descriptions.delete(key);
      throw error;
    } finally {
      redraw();
    }
  },
  'copy-link': ({ url }) => { // returns nothing to wait for: a slow hub must not stop the next copy
    navigator.clipboard.writeText(url).then(() => tell('The link is copied.'), () => showLink(url));
  },
  'inbox-hide': ({ id }) => post(`/api/inbox/${id}/hide`),
  'inbox-approve': async ({ id }) => {
    const pull = await (await call('GET', `/api/inbox/${id}/pull`)).json();
    const { note, question, text } = logic.approval(pull);
    if (note) {
      say(note);
    } else if (await confirm(question, text, 'Approve', 'Cancel')) {
      await post(`/api/inbox/${id}/approve`, { commit: pull.commit });
      say(`${logic.pullName(pull.url)} is approved.`);
    }
  },
  'inbox-merge': async ({ id }) => {
    const pull = await (await call('GET', `/api/inbox/${id}/pull`)).json();
    const lastKey = `taskhub ${hub} merge method ${logic.repositoryOf(pull.url)}`;
    const { note, question, text, yes, path, body, methods, done } = logic.merging(pull, localStorage.getItem(lastKey));
    if (note) {
      say(note);
      return;
    }
    const select = methods.length > 0 ? h('select', {}, ...methods.map(({ value, label }) => h('option', { value }, label))) : null;
    if (select) {
      select.value = body.method;
    }
    if (await confirm(question, text, yes, 'Cancel', select && h('label', {}, 'Method', select))) {
      const sent = select ? { ...body, method: select.value } : body;
      await call('POST', `/api/inbox/${id}/${path}`, JSON.stringify(sent), {}, false, mergeTimeout);
      if (select) {
        localStorage.setItem(lastKey, select.value);
      }
      say(done);
    }
  },
  dequeue: async ({ path }) => {
    const { note, question, text, yes, body, done } = logic.leavingQueue(await (await call('GET', `${path}/pull`)).json());
    if (note) {
      say(note);
    } else if (await confirm(question, text, yes, 'Cancel')) {
      await call('POST', `${path}/dequeue`, JSON.stringify(body), {}, false, mergeTimeout);
      say(done);
    }
  },
  changes: ({ path, url }) => showChanges(path, url),
  'inbox-diff': async ({ id, url }) => {
    say(`Fetching ${logic.pullName(url)}…`);
    const { review } = await (await call('POST', `/api/inbox/${id}/diff`, undefined, {}, false, diffTimeout)).json();
    diff = { id: review, asked: false };
    say(`${logic.pullName(url)} is open in agterm, over this page.`);
  },
  confirm: ({ task, finished }) => post(`/api/tasks/${task}/confirm`, { finished_at: Number(finished) }),
  open: ({ task }) => post(`/api/tasks/${task}/open`),
  stop: async ({ task, run, turnNo }) => {
    await post(`/api/tasks/${task}/stop`, { run, turn_no: Number(turnNo) });
    say(`The main agent of #${task} was interrupted. A second agent, if there is one, keeps running.`);
  },
  restart: ({ task, ...data }) => post(`/api/tasks/${task}/restart`, seen(data)),
  close: async ({ task, ask, ...data }) => {
    if (!ask || await confirm(`Close the session of #${task}?`, ask, 'Close the session', 'Keep it open')) {
      await post(`/api/tasks/${task}/close`, seen(data));
    }
  },
  resend: ({ id, delivery }) => post(`/api/messages/${id}/resend`, { delivery: Number(delivery) }),
  again: ({ id, delivery }) => post(`/api/messages/${id}/resend`, { delivery: Number(delivery), unfinished: true }),
  arrived: ({ id, delivery }) => post(`/api/messages/${id}/arrived`, { delivery: Number(delivery) }),
  discard: ({ id, delivery }) => post(`/api/messages/${id}/discard`, { delivery: Number(delivery) }),
  unblock: ({ id, delivery }) => post(`/api/messages/${id}/unblock`, { delivery: Number(delivery) }),
  blocker: ({ id }) => {
    const entry = $('side').querySelector(`[data-key="m${id}"]`);
    entry.scrollIntoView({ block: 'center' });
    entry.querySelector('.mark button')?.focus({ preventScroll: true });
    entry.animate({ outline: ['3px solid var(--yellow)', '3px solid transparent'] }, 2000);
  },
  dismiss: ({ id, delivery }) => post(`/api/messages/${id}/dismiss`, { delivery: Number(delivery) }),
  'offer-send': async ({ offer }) => { // it answers the open question, so the notes go with it too
    const question = logic.openQuestion(openTask());
    await (question ? withNotes(question.id, () => post(`/api/offers/${offer}/send`)) : post(`/api/offers/${offer}/send`));
  },
  'offer-dismiss': ({ offer }) => post(`/api/offers/${offer}/dismiss`),
  restore: ({ id }) => {
    const entry = (taskID ? shown.messages : state.chat).find((message) => message.id === Number(id));
    const target = current();
    if (isFixed(target)) {
      return;
    }
    putIntoBox(target, entry.text, entry.question);
  },
  document: async ({ task, question }) => { // a command can be for a task that is not open
    const wanted = Number(task ?? taskID);
    if (wanted !== taskID) {
      await go(tab === 'chat' ? 'tasks' : tab, wanted);
    }
    if (taskID !== wanted) {
      return; // the user has gone on to another one
    }
    if (shown) {
      await openDocument(Number(question));
    } else {
      tell('The task did not arrive yet. Try again.');
    }
  },
  review: ({ question }) => post(`/api/questions/${question}/review`),
  'close-document': closeDocument,
  'send-notes': async ({ question }) => {
    review.finish();
    await answer(Number(question), '');
    if (review.shown()?.question === Number(question)) { // from the card, the user can have opened another one
      closeDocument();
      toEnd();
    }
  },
  'put-notes': async ({ question }) => {
    const target = current();
    if (isFixed(target)) {
      throw Object.assign(new Error('the text in the box is on its way or may have arrived: decide about it first'), { status: 409 });
    }
    review.finish();
    const text = await lateNotes(Number(question));
    forgetNotes(Number(question));
    closeDocument();
    putIntoBox(target, text, Number(question));
  },
  picture: ({ url, name }) => {
    const shut = h('button', { type: 'button' }, 'Close');
    shut.addEventListener('click', () => $('dialog').close());
    $('dialog').removeAttribute('aria-labelledby');
    $('dialog').replaceChildren(h('img', { src: url, alt: name }), h('div', { class: 'line send' }, h('span', { class: 'help' }, name), shut));
    $('dialog').onclose = null;
    $('dialog').showModal();
  },
  hold: ({ question }) => takeOver(Number(question)),
  pick: ({ question, index }) => pick(Number(question), Number(index)),
  reply: ({ question }) => reply(Number(question)),
  show: ({ task }) => {
    if (Number(task) !== taskID) {
      go(tab === 'chat' ? 'tasks' : tab, Number(task));
    }
  },
  back,
  need: () => {
    filter = filter === 'needs' && tab === 'tasks' && !kind ? '' : 'needs';
    setKind(''); // the number on the button counts all tasks
    go('tasks', taskID);
  },
  filter: ({ key }) => {
    filter = filter === key ? '' : key;
    drawHeader();
    drawTasks();
  },
  'clear-search': () => {
    $('search').value = '';
    $('search').focus();
    drawTasks();
  },
  form: ({ id }) => openForm(Number(id)),
  'close-form': closeForm,
  'discard-form': async ({ id: named }) => {
    const id = Number(named ?? form.shown());
    if (await confirm('Discard this new task?', 'No task starts, and your changes to it are lost. The message that it comes from stays in Chat.', 'Discard', 'Keep it')) {
      await post(`/api/forms/${id}/discard`);
      formDrafts.forget(id);
      if (form.shown() === id) {
        closeForm();
      }
    }
  },
  older: () => {
    older = !older;
    etag = '';
    draw();
    return poll();
  },
  tab: ({ tab: name }) => {
    leaveChanges();
    go(name);
  },
  new: () => {
    leaveChanges();
    if (taskID || form.shown()) {
      go(tab);
    }
    area.focus();
  },
  'next-need': () => {
    leaveChanges();
    const next = logic.nextNeed(state.tasks, state.forms, { task: form.shown() ? 0 : taskID, form: form.shown() }, now());
    if (!next || next.form === form.shown() || !form.shown() && next.task === taskID) {
      tell(next ? 'Nothing else needs you.' : 'Nothing needs you now.');
    } else if (next.task) {
      go('tasks', next.task);
    } else {
      go('tasks');
      openForm(next.form);
    }
  },
  help: () => keys.help(),
  settings: () => settings.open(),
};

/** Does what a click asks for. The same click counts again only when the hub has answered and the page shows it. */
async function act(data) {
  const key = data.do === 'reply' ? `reply${data.question}` : JSON.stringify([data.do, data.task, data.id, data.offer, data.question, data.pull, data.what, data.path, data.line, data.url, data.where]);
  if (running.has(key)) {
    return;
  }
  const place = current();
  try {
    const wait = actions[data.do](data);
    if (!wait) {
      return;
    }
    running.add(key);
    await wait;
    await poll();
  } catch (error) {
    if (!closed) {
      const reason = logic.refusal(error, false);
      const opened = review.shown();
      if (opened && Number(data.question ?? opened.question) === opened.question) {
        opened.problem = reason;
      } else {
        say(reason, true, place);
      }
      await poll();
      drawDocument();
    }
  } finally {
    running.delete(key);
    if (data.do === 'reply' && !closed) {
      drawSide();
    }
  }
}

document.addEventListener('click', (event) => {
  const node = event.target.closest('[data-do], a, summary, .description');
  if (!node?.dataset.do || !state || closed || node.nodeName === 'LI' && !getSelection().isCollapsed) {
    return; // the user selects text in a row, or reads a description in it
  }
  act({ ...node.dataset });
});

// --- the menu of a row ---

const menu = $('menu');
let beforeMenu = null; // what had the focus

function hideMenu() {
  if (!menu.hidden) {
    if (menu.contains(document.activeElement)) {
      beforeMenu?.focus({ preventScroll: true });
    }
    menu.hidden = true;
  }
}

$('tasks').addEventListener('contextmenu', (event) => {
  const row = event.target.closest('.row');
  if (!row || closed || event.target.closest('a') || !getSelection().isCollapsed) {
    return; // the menu of the browser can copy a link or a selected text
  }
  const task = state.tasks.find(({ id }) => id === Number(row.dataset.task));
  const items = task ? view.menuItems(task, state.autopilot, now()) : [];
  if (items.length === 0) {
    return;
  }
  event.preventDefault();
  hideMenu();
  beforeMenu = document.activeElement;
  menu.replaceChildren(...items);
  menu.setAttribute('aria-label', `Task ${task.id}`);
  menu.hidden = false;
  menu.style.left = `${logic.menuStart(event.clientX, menu.offsetWidth, innerWidth)}px`;
  menu.style.top = `${logic.menuStart(event.clientY, menu.offsetHeight, innerHeight)}px`;
  menu.focus({ preventScroll: true });
});

// The click then goes on to act. The focus must be back before that: the question before Close returns it.
menu.addEventListener('click', hideMenu);

menu.addEventListener('keydown', (event) => {
  event.stopPropagation(); // the other keys of the page are for what is behind the menu
  const key = logic.keyOf(event, false);
  if (['Escape', 'Tab', 'Shift+Tab'].includes(key)) {
    event.preventDefault();
    hideMenu();
    return;
  }
  const items = [...menu.children];
  const to = logic.menuMove(key, items.indexOf(document.activeElement), items.length);
  if (to >= 0) {
    event.preventDefault();
    items[to].focus();
  }
});

document.addEventListener('pointerdown', (event) => {
  if (!menu.contains(event.target)) {
    hideMenu();
  }
}, true);
window.addEventListener('blur', hideMenu);
window.addEventListener('resize', hideMenu);

// --- the options of a question ---

const questionOf = (id) => openTask()?.questions.find((question) => question.id === id);

/** Keeps a question for the user, so that autopilot does not answer it now or later. */
function takeOver(id) {
  const question = questionOf(id);
  if (!question || !logic.mustHold(question) || held.has(id)) {
    return null;
  }
  held.add(id);
  return post(`/api/questions/${id}/hold`).catch((error) => {
    held.delete(id);
    throw error;
  });
}

/** Is takeOver for a key or a click that also does something else. */
const touch = (id) => act({ do: 'hold', question: String(id) });

/** Picks an option, and moves there: the next Enter sends it, so the user must see it. */
function pick(id, index) {
  picks.set(id, { picked: index });
  focusOption(id, index);
}

function focusOption(id, index) {
  picks.set(id, { ...picks.get(id), at: index });
  drawSide();
  const option = $('side').querySelector(`[data-question="${id}"][data-index="${index}"]`);
  option?.focus({ preventScroll: true });
  option?.scrollIntoView({ block: 'nearest' }); // also if it had the focus already
}

/** Returns the element of a question in a document that the keys go to: its answer with the focus, or itself without any. */
const stopOf = (place) => place.querySelector('[role=radio][tabindex="0"]') ?? place;

/** Goes to an answer to a question in a document, or to the question if it has none to pick. */
function focusPlace(node) {
  node.focus({ preventScroll: true });
  node.closest('.review-question').scrollIntoView({ block: 'nearest' }); // the lines and the question first
  node.scrollIntoView({ block: 'nearest' });
}

const placeOf = (place) => {
  const id = Number(place.closest('.card').dataset.question);
  const number = Number(place.dataset.number);
  const known = reviews.get(id);
  return { id, known, question: { ...known?.questions[number - 1], question: number } };
};

/** Shows the answers in the cards of the task. They are the notes on the document, as in the open document. */
function drawAnswers() {
  for (const place of $('side').querySelectorAll('.review-question')) {
    const { known, question } = placeOf(place);
    showAnswer(place, question, known.notes, known.open && !known.sending);
  }
}

/** Saves the answer to a question in a document, which the user has given in the task. */
function answerPlace(place, textOf) {
  const { id, known, question } = placeOf(place);
  if (!known?.open || known.sending) {
    return;
  }
  touch(id);
  const { from, to, question: number } = question;
  known.notes = logic.setNote(known.notes, { from, to, question: number, text: textOf(known.notes, question) });
  keepNotes(known);
  drawSide();
}

function pickPlace(radio) {
  answerPlace(radio.closest('.review-question'), (notes, question) => logic.pickedText(notes, question, Number(radio.dataset.index)));
  focusPlace(radio);
}

$('side').addEventListener('click', (event) => {
  const radio = event.target.closest('.review-question [role=radio]');
  if (radio && state && !closed) {
    pickPlace(radio);
  }
});

$('side').addEventListener('input', ({ target }) => {
  const place = target.closest('.review-question');
  if (place && !closed) {
    const { scrollTop } = $('side');
    answerPlace(place, () => target.value);
    grow(target);
    $('side').scrollTop = scrollTop; // the field was small for a moment
  }
});

/** Handles a key in the field for own words of a question in a document: Esc and Cmd+Enter go back to the question,
 * not to one of its answers, because Enter there would replace the words. Returns false for every other key. Tab is one of
 * them: it goes on to the next question, and to the button that sends. */
function pressWords(event, key) {
  const place = event.target.closest('#side .review-question');
  const leaves = place !== null && (key === 'Escape' || event.key === 'Enter' && event.metaKey);
  if (leaves) {
    focusPlace(place);
  }
  return leaves;
}

async function reply(id) {
  const question = questionOf(id);
  const index = picks.get(id)?.picked ?? -1;
  if (!question || index < 0) {
    return;
  }
  setTimeout(() => drawSide()); // the button says that it is on its way
  try {
    await answer(id, question.options[index]);
  } catch (error) {
    if (error.status === 409) {
      throw Object.assign(new Error(error.question && error.question.id !== id ? 'this question is over, and the agent asks something else now' : 'this question is no longer open'), { status: 409 });
    }
    throw error;
  }
}

/** Sends an answer to a question. The hub adds the notes that it has. */
const answer = (id, text) => withNotes(id, async () => {
  await post(`/api/questions/${id}/answer`, { text });
  picks.delete(id);
});

$('side').addEventListener('pointerdown', (event) => {
  const card = event.target.closest('.card[data-question]');
  if (card && state) {
    touch(Number(card.dataset.question));
  }
});

/** Handles a key in the conversation of a task. Returns false if it is not for the answers of its questions. */
function pressAnswer(event, key) {
  const stops = '[role=radio]:not(:disabled), .review-question:is([tabindex="0"], :focus)'; // pressWords goes to any question
  const options = taskID ? [...$('side').querySelectorAll(stops)] : [];
  const at = options.indexOf(event.target.closest(stops));
  if (options.length > 0 && (key === 'ArrowDown' || key === 'ArrowUp')) {
    const first = options.filter(({ tabIndex }) => tabIndex === 0).at(key === 'ArrowDown' ? 0 : -1);
    const next = at < 0 ? first : options[logic.menuMove(key, at, options.length)];
    const place = next.closest('.review-question');
    if (place) {
      touch(placeOf(place).id);
      focusPlace(next);
      return true;
    }
    const { question, index } = next.dataset;
    touch(Number(question));
    focusOption(Number(question), Number(index));
    return true;
  }
  if (key === 'Enter' && event.target !== options[at]) {
    return false; // a link in a question, which Enter opens
  }
  const place = at >= 0 && key === 'Enter' ? options[at].closest('.review-question') : null;
  if (place) {
    const { known, question } = placeOf(place);
    if (options[at] === place) {
      place.querySelector('textarea').focus();
    } else if (known && logic.enterOn(event.repeat, Number(options[at].dataset.index), logic.answerAt(known.notes, question).picked) === 'pick') {
      pickPlace(options[at]);
    }
    return true;
  }
  const question = at >= 0 && key === 'Enter' ? questionOf(Number(options[at].dataset.question)) : null;
  if (question) {
    const index = Number(options[at].dataset.index);
    const does = logic.enterOn(event.repeat, index, pickOf(question).picked);
    if (does === 'pick') {
      pick(question.id, index);
    } else if (does === 'send') {
      act({ do: 'reply', question: String(question.id) });
    }
  }
  return question !== null;
}

/** Picks an answer with ⌥1 to ⌥9, also from the text box. */
function pickDigit(event) {
  const card = event.target.closest('.card[data-question]');
  const found = taskID ? logic.keyPick(event, openTask()?.questions ?? [], Number(card?.dataset.question ?? 0)) : null;
  if (found) {
    touch(found.id);
    pick(found.id, found.index);
  }
  return found !== null;
}

$('filters').addEventListener('change', ({ target }) => {
  if (target.name === 'kind') {
    setKind(target.value);
  } else if (target.name === 'project') {
    inProject = target.value;
    localStorage.setItem(projectKey, inProject);
  } else if (target.name === 'author') { // People and Bots are in the list of the authors; a login has no colon
    const group = target.value.startsWith('by:');
    inboxFilter.by = group ? target.value.slice(3) : '';
    inboxFilter.author = group ? '' : target.value;
  } else {
    inboxFilter[target.name] = target.value;
  }
  drawTasks();
});
$('search').addEventListener('input', () => {
  if (state) {
    drawTasks();
  }
});

// --- the document of a question ---

const notesKey = `taskhub ${hub} notes`;
const reviews = new Map(); // of each question whose card shows the questions in its document, or whose document was open here: see readReviews and openDocument
const notSaved = new Map(); // of each question whose last notes were not saved: {error, box, line}, where line in box says it

const noteDrafts = logic.drafts(sessionStorage, notesKey, async ({ task: question, text: sent }) => {
  const { name, ...save } = sent;
  const body = JSON.stringify(save);
  let saved = null;
  let error = null;
  try {
    saved = await (await call('POST', `/api/documents/${question}/notes`, body, {}, body.length < maxKeepalive)).json();
  } catch (caught) {
    error = caught;
  }
  if (closed) {
    return !error;
  }
  forgetFailure(question);
  const known = reviews.get(question);
  if (known) {
    known.open &&= error?.status !== 409; // the page says that already
  }
  if (error && logic.hasNothingToSend(sent, error)) {
    error = null;
    if (noteDrafts.get(question)?.text === sent) {
      noteDrafts.forget(question);
    }
  }
  if (error) {
    notSaved.set(question, { error });
  }
  if (known) {
    known.problem = notesProblem(question);
    if (saved && noteDrafts.get(question)?.text === sent && logic.takeNotes(known, sent, saved.notes)) {
      known.merged = true;
      if (review.shown() === known) {
        review.update();
      }
    }
  }
  if (review.shown()?.question === question) {
    drawDocument();
  } else {
    if (error) {
      const line = error.status === 409 ? `The question about ${name} is over, and the hub did not save your last changes to the notes. Open the document in the conversation of the task: they are still there.`
        : `Your last changes to the notes on ${name} are only in this page, the hub did not save them: ${error.message}`;
      notSaved.set(question, { error, box: current(), line });
      say(line, true);
    }
    if (state) {
      drawSide();
    }
  }
  return !error;
});

function forgetFailure(question) {
  const last = notSaved.get(question);
  notSaved.delete(question);
  if (last?.box && last.box.note === last.line) {
    say('', true, last.box);
  }
}

/** Says in the open document why its notes were not saved. If the question is over, the page says that already. */
function notesProblem(question) {
  const error = notSaved.get(question)?.error;
  return error && error.status !== 409 ? `Your last changes to the notes are only in this page, the hub did not save them: ${error.message}` : '';
}

/** Keeps the changed notes on a document until the hub has them. */
function keepNotes(changed) {
  changed.number += 1;
  const { name, page, number, seen: seenSave, was, notes } = changed;
  noteDrafts.keep(changed.question, { name, page, number, seen: seenSave, was, notes });
}

const review = reader({
  change(changed) {
    keepNotes(changed);
    drawDocument();
  },
  touch,
  back: closeDocument,
});

/** Reads the document of a question. Notes that the hub does not have yet are newer than those that it has. saves is from
 * the question, as the page knew it before. Returns null if the user has changed or sent the notes in the meantime: what
 * was read can be older than they are. */
async function readDocument(question, saves) {
  const known = reviews.get(question);
  const number = known?.number;
  await noteDrafts.flush(question);
  const { name, html, notes, questions, open } = await (await get(`/api/documents/${question}`)).json();
  if (reviews.get(question) !== known || known?.number !== number || known?.sending) {
    return null;
  }
  const waiting = noteDrafts.get(question);
  return { ...logic.pageNotes(notes, waiting), question, name, html, questions, open, saves, at: known?.at ?? 0, sending: false, problem: waiting ? notesProblem(question) : '', merged: known?.merged ?? false };
}

/** Reads the documents whose questions the cards of a task show. Returns whether it has read one. If that fails, the card
 * only offers to open the document, and the next poll tries again. */
async function readReviews(task) {
  const read = await Promise.all(task.questions.map(async (question) => {
    const { id, saves } = question;
    const known = reviews.get(id);
    if (review.shown()?.question === id || known?.sending || !logic.mustRead(question, known, noteDrafts.get(id) !== null)) {
      return false;
    }
    try {
      const fresh = await readDocument(id, saves);
      if (closed || !fresh?.open) {
        return false;
      }
      reviews.set(id, fresh);
      return true;
    } catch {
      return false;
    }
  }));
  return read.includes(true);
}

async function openDocument(question) {
  const task = taskID;
  let opened = null;
  for (let reads = 0; !opened; reads += 1) {
    const isSent = reviews.get(question)?.sending;
    if (isSent || reads === 3) { // the user can go on typing in the card
      tell(isSent ? 'Your answers are being sent. Open the document after that.' : 'Your answers changed while the document was read. Open it again.');
      return;
    }
    opened = await readDocument(question, questionOf(question)?.saves);
    if (closed || task !== taskID) {
      return;
    }
  }
  if (opened.open || noteDrafts.get(question)) {
    reviews.set(question, opened);
  }
  review.show(opened);
  setInert('review', true);
  drawDocument();
}

/** Returns the entry of the conversation for a question of the task that is shown. */
const reviewEntry = (question) => shown.messages.find((entry) => logic.isAsked(entry) && entry.question === question);

/** Draws what can change around an open document. The document itself stays as it is. */
function drawDocument() {
  const opened = review.shown();
  if (!opened || !shown) {
    return;
  }
  const { question, notes } = opened;
  if (!opened.sending) { // the answer that is on its way closes the question
    opened.open &&= questionOf(question) !== undefined;
  }
  const { text, html, unsent_notes: unsent, answered } = reviewEntry(question);
  const can = logic.documentState({ open: opened.open, notes, unsaved: noteDrafts.get(question) !== null, unsent, answered, asked: opened.questions.length });
  can.edit &&= !opened.sending;
  opened.can = can;
  review.draw({ text, html, ...can });
}

/** Closes the document. Its notes stay for the answer. */
function leaveDocument() {
  const opened = review.shown();
  if (!opened) {
    return;
  }
  review.hide();
  setInert('review', false);
  noteDrafts.flush(opened.question);
}

function closeDocument() {
  if (!review.shown()) {
    return; // the user has closed it while something was on its way
  }
  const { question } = review.shown();
  leaveDocument();
  draw();
  ($('side').querySelector(`[data-do=document][data-question="${question}"]`) ?? $('side-title')).focus({ preventScroll: true });
}

/** Sends something that takes the saved notes on a question's document with it. */
async function withNotes(question, send) {
  const opened = reviews.get(question);
  if (opened) {
    opened.sending = true;
    opened.problem = '';
    drawDocument();
    drawSide();
  }
  try {
    await logic.saveNotes(noteDrafts, question, () => notSaved.get(question).error.message);
    await send();
    forgetNotes(question);
  } finally {
    if (opened) {
      opened.sending = false;
      if (reviews.has(question) && !closed) { // it was not sent
        drawSide();
      }
    }
  }
}

function forgetNotes(question) {
  noteDrafts.forget(question);
  forgetFailure(question);
  reviews.delete(question);
}

/** Returns the notes on the document of a question that is over that the agent did not get. If the hub does not have all of
 * them, it gives them when it refuses to save those. */
async function lateNotes(question) {
  const { answered } = reviewEntry(question);
  await noteDrafts.flush(question);
  if (noteDrafts.get(question)) {
    const { error } = notSaved.get(question);
    if (error.status === 409) {
      return error.notesText;
    }
    throw error;
  }
  if (answered) { // only the hub's reply to the save was lost
    throw Object.assign(new Error('the agent already has these notes'), { status: 409 });
  }
  const { open, notes_text: text } = await (await get(`/api/documents/${question}`)).json();
  if (open) {
    throw new Error('the question is still open');
  }
  return text;
}

// --- the changes of a pull request ---

const pullNotesKey = `taskhub ${hub} pull notes`;
const changesKey = `taskhub ${hub} changes`;
const repliesKey = `taskhub ${hub} replies`;
const replies = new Map(JSON.parse(sessionStorage.getItem(repliesKey) ?? '[]')); // of each thread: the text that the user has not sent

const notePage = crypto.randomUUID(); // with the number of each change, so that the hub knows a change of this page from one of another
let noteNumber = 0;
const noteIDs = new Set(); // of the notes that this page has saved, or tried to
const copies = new Map(); // of notes that another page has changed: {id, last}, the new note that has the text of this page up to its change last

const pullNoteDrafts = logic.drafts(sessionStorage, pullNotesKey, async ({ task: id, text: note }) => {
  /** Returns the ID of the copy that this text belongs to, if this page did not know of the other change when it was typed. */
  const copyOf = () => (note.page === notePage && note.number <= copies.get(id)?.last ? copies.get(id).id : null);
  if (copyOf()) {
    keepPullNote({ ...note, id: copyOf(), seen: 0 });
    return true;
  }
  const { api, url, ...rest } = note;
  const where = `at ${note.path} of ${logic.pullName(url)}`;
  const tell = (line) => {
    if (!changes.shown() && !closed) {
      say(line, true);
    }
  };
  try {
    const body = JSON.stringify({ ...rest, quote: logic.quoteToSend(note) });
    const { version } = await (await call('POST', `${api}/changes/note`, body, {}, body.length < maxKeepalive)).json();
    changes.saved(id, version);
    return true;
  } catch (error) {
    if (error.status !== 409) {
      const line = `Your note ${where} was not saved: ${error.message}.`;
      changes.notSaved(id, line);
      tell(line);
      return false; // the page keeps it and tries again
    }
    const known = copyOf(); // two saves can fail at once
    const isDeleted = !known && note.text.trim() === '';
    const line = isDeleted ? `Your note ${where} was not deleted, because it was changed or sent on another page. Refresh to see it.`
      : `Your note ${where} was also changed, sent or deleted on another page. Your text is now a note of its own. Refresh to see all notes.`;
    if (!isDeleted) {
      if (!known) {
        copies.set(id, { id: crypto.randomUUID(), last: noteNumber });
      }
      keepPullNote({ ...note, id: copies.get(id).id, seen: 0 });
    }
    changes.copied(id, isDeleted ? null : copies.get(id).id, line);
    tell(line);
    return true;
  }
});
pullNoteDrafts.all().forEach(({ task }) => noteIDs.add(task));

/** Keeps a note until the hub has it. */
function keepPullNote(note) {
  const known = pullNoteDrafts.get(note.id)?.text;
  if (known?.page !== note.page || known.number <= note.number) { // a page that was loaded again counts from the start
    noteIDs.add(note.id);
    pullNoteDrafts.keep(note.id, note);
  }
}

/** Returns the notes of a pull request that the hub may not have. */
const unsavedNotes = (url) => [...noteIDs].map((id) => pullNoteDrafts.get(id)?.text).filter((note) => note?.url === url);

const changes = changesView({
  call: (method, path, body, limit) => call(method, path, body === undefined ? undefined : JSON.stringify(body), {}, false, limit),
  confirm,
  keep: (note) => keepPullNote({ ...note, page: notePage, number: noteNumber += 1 }),
  unsaved: unsavedNotes,
  async flush() {
    for (let i = 0; i < 2; i += 1) { // the first time can make copies
      await Promise.all([...noteIDs].map((id) => pullNoteDrafts.flush(id)));
    }
  },
  replies,
  keepReplies() {
    try {
      sessionStorage.setItem(repliesKey, JSON.stringify([...replies]));
    } catch {
      // no room: they stay until the page ends
    }
  },
  now,
  closed: () => closed,
  back() {
    leaveChanges();
    if (changesFrom === 'list' || !focusSide()) {
      keys.focusList(null); // the row of the pull request, also if a task is open
    }
  },
}, logic.folds(localStorage, changesKey, 1000));

/** Makes the page behind a view that covers it inert, or usable again. */
function setInert(over, is) {
  for (const part of document.querySelectorAll(`main > section:not(#${over})`)) {
    part.inert = is;
  }
}

function leaveChanges() {
  if (changes.shown()) {
    changes.hide();
    setInert('changes', false);
    draw();
  }
}

/** Says whether something is open that nothing else may cover or replace by itself. */
const isBusy = () => review.shown() || form.shown() || $('dialog').open || $('settings').open || !menu.hidden;

/** After the user has submitted the review that this page has opened, asks whether its notes go to GitHub. Also shows once the notes of
 * each review whose pull request the page does not have any more, whoever opened it. While something else is open, also the changes of
 * another pull request, this waits: each poll tries again. It also waits for a running click, whose question would come over this one. */
function followDiff() {
  if (isBusy() || running.size > 0) {
    return;
  }
  const open = changes.shown() ? changes.name() : '';
  const item = diff && logic.afterDiff(state.inbox.items, diff, open);
  if (item) {
    diff.asked = true;
    if (item.notes > 0) {
      showChanges(`/api/inbox/${item.id}`, item.url, true);
    }
    return;
  }
  // the next key of a user who types would close the dialog, and nobody sees a tab in the background
  if (document.activeElement?.matches('textarea, input') || document.hidden) {
    return;
  }
  const left = shownLeft.next(state.inbox.left, open);
  if (left) {
    showLeft(left);
    shownLeft.add(left.id);
  }
}

/** Shows the notes of a pull request that the page does not have any more, so that the user can copy them. */
function showLeft({ url, notes }) {
  const list = h('div', { class: 'to-send' }, ...notes.map((note) => h('div', { class: 'review-note' },
    h('p', { class: 'label' }, `${note.path}, ${logic.placeName(note)}`), h('p', { class: 'words' }, note.text))));
  confirm(`${logic.several(notes.length, 'note')} not sent to ${logic.pullName(url)}`,
    'This pull request is no longer in the Inbox: it can be merged, closed or hidden. Nothing here was sent to GitHub. Copy what you need now, because the page shows it only once.', 'Close', null, list);
}

function showChanges(path, url, send = false) {
  changesFrom = $('side').contains(document.activeElement) || $('side-head').contains(document.activeElement) ? 'side' : 'list';
  setInert('changes', true);
  changes.show(path, url, send);
}

// --- the form of a new task ---

const formsKey = `taskhub ${hub} forms`;
let knownForms = null; // the numbers of the forms that this page has seen

const formDrafts = logic.drafts(sessionStorage, formsKey, async ({ task: id, text: fields }) => {
  try {
    await post(`/api/forms/${id}`, fields, JSON.stringify(fields).length < maxKeepalive);
    formProblem(id, '');
    return true;
  } catch (error) {
    if (error.status === 404 || error.status === 409) {
      return true; // it was submitted or discarded in another page
    }
    formProblem(id, `Your last changes are only in this page, the hub did not save them: ${error.message}`);
    return false;
  }
});

const form = taskForm({ change: (id, fields) => formDrafts.keep(id, fields), submit: submitForm, back: closeForm });
let submitting = false;
let formOver = 0; // the task that was open when the form came, 0 if there was none

function formProblem(id, text) {
  if (!closed && form.shown() === id && !submitting) {
    setText($('form-problem'), text);
  }
}

/** Shows the form of a new task in place of the right side. */
async function openForm(id) {
  const found = state.forms.find((one) => one.id === id);
  if (!found || submitting) {
    return;
  }
  if (!form.shown()) {
    formOver = taskID;
  }
  go(tab);
  form.show(id, formDrafts.get(id)?.text ?? found, found);
  document.body.classList.add('has-form');
  drawTasks();
  try {
    const names = await (await get('/api/projects')).json();
    if (form.shown() === id) {
      form.projects(names);
    }
  } catch (error) {
    formProblem(id, `The other projects could not be read: ${error.message}`);
  }
}

function leaveForm() {
  const id = form.shown();
  if (id) {
    formDrafts.flush(id);
    form.hide();
    document.body.classList.remove('has-form');
  }
}

function closeForm() {
  back();
}

/** Opens a form that has just come, unless the user is busy: then it waits in the list. Closes one that is over. */
function followForms() {
  const fresh = knownForms === null ? [] : state.forms.filter(({ id }) => !knownForms.has(id));
  knownForms = new Set(state.forms.map(({ id }) => id));
  if (form.shown() && !submitting && !knownForms.has(form.shown())) {
    formDrafts.forget(form.shown());
    closeForm();
    say('This new task was submitted or discarded in another page.');
  }
  const busy = isBusy() || area.value.trim() !== '' || document.activeElement?.closest('input, select, .card');
  const next = busy ? null : logic.formToOpen(fresh, taskID !== 0 || changes.shown());
  if (next) {
    openForm(next.id);
  }
}

async function submitForm() {
  const id = form.shown();
  if (!id || submitting || closed) {
    return;
  }
  const fields = form.fields();
  submitting = true;
  form.state(true, '');
  try {
    await formDrafts.flush(id);
    const { task } = await (await post(`/api/forms/${id}/submit`, fields)).json();
    formDrafts.forget(id);
    submitting = false;
    form.state(false, '');
    const next = state.forms.find((one) => one.id !== id && !one.from); // the user can keep a proposal for later
    if (next) {
      await openForm(next.id);
    } else {
      const update = go(tab, formOver); // the user opens the new task when they want to see it
      say(`Task #${task} was started.`);
      focusSide();
      await update;
    }
  } catch (error) {
    submitting = false;
    if (!closed) {
      form.state(false, error.status ? `The task was not started: ${error.message}` : `The hub did not answer (${error.message}). Submit it again: the hub starts the task only once.`);
    }
  }
}

// --- the settings ---

const settings = settingsDialog({ get, post, restarted: () => location.reload() }); // the page has the title and the colors from the server

// --- the box: one text for the router, and one for each task ---

const area = $('text');
const draftsKey = `taskhub ${hub} drafts`;
const outboxKey = `taskhub ${hub} outbox`;
const outbox = logic.outbox(sessionStorage, outboxKey, (text) => post('/api/send', text));
const boxes = new Map();

const drafts = logic.drafts(sessionStorage, draftsKey, async ({ task, text, question }) => {
  try {
    const small = text.length < maxKeepalive;
    await (task ? post(`/api/tasks/${task}/draft`, { text, question }, small) : post('/api/chat/draft', { text }, small));
    return true;
  } catch (error) {
    if (!closed && boxes.has(task)) {
      say(`Your text is only in this page, the hub did not save it: ${error.message}`, true, boxes.get(task));
    }
    return false;
  }
});

/** Returns what is in the box now. A draft comes from the hub once, if this page has no later one; after that this page
 * is right. agterm forgets the storage of a page that it closes, and it closes this one when the router starts again. */
function current() {
  let box = boxes.get(taskID);
  if (!box) {
    box = { id: taskID, text: '', images: [], busy: false, loaded: false, question: undefined, note: '', failed: false };
    const draft = drafts.get(taskID);
    if (draft) {
      Object.assign(box, { text: draft.text, question: draft.question, loaded: true });
    }
    const sent = outbox.pending(taskID);
    if (sent) { // the page was loaded again before the hub answered
      const images = sent.images.map((id) => ({ id, url: `/attachments/${hub}/${id}`, name: 'image' }));
      Object.assign(box, { text: sent.text, images, loaded: true, note: logic.unsure(''), failed: true });
    }
    boxes.set(taskID, box);
  }
  if (!box.loaded && taskID === 0 && state) {
    box.text = state.chat_draft;
    box.loaded = true;
  } else if (!box.loaded && taskID !== 0 && shown) {
    box.text = shown.task.draft;
    box.question = shown.task.draft_question;
    box.loaded = true;
  }
  return box;
}

/** Says that the text in a box may have arrived: it can only be sent again as it is, or given up. */
const isUnsure = (box) => !box.busy && outbox.pending(box.id) !== null;

const isFixed = (box) => box.busy || !box.loaded || isUnsure(box);

/** Finds out which question the text in the box is for. */
function aim(box) {
  box.question = logic.aim(box.text, box.question, asked());
}

const keepDraft = (box) => drafts.keep(box.id, box.text, box.question ?? 0);

/** Lets the text go to another question, or null. The hub clears only a draft for the question that it was sent to. */
function aimAt(box, question) {
  box.question = question?.id ?? 0;
  keepDraft(box);
}

/** Takes over what the user has typed. */
function keepText() {
  const box = boxes.get(taskID);
  if (box?.loaded && area.value !== box.text) {
    box.text = area.value;
    aim(box);
    keepDraft(box);
  }
}

/** Puts a text into a box, for the user to go on with. */
function write(box, text) {
  box.text = text;
  aim(box);
  keepDraft(box);
  drawBox();
}

/** Adds a text to what the user has in a box. question is the one that it was an answer to. */
function putIntoBox(box, text, question) {
  say('', true, box);
  if (box.text.trim() === '') {
    box.question = question;
    write(box, text);
  } else {
    write(box, `${box.text}\n\n${text}`);
  }
  area.focus();
}

/** Tells the user what has happened, below the box. */
function say(text, failed = false, box = current()) {
  clearTimeout(box.timer);
  box.note = text;
  box.failed = failed;
  if (!failed) {
    box.timer = setTimeout(() => say('', true, box), 6000);
  }
  drawNote();
}

function drawNote() {
  const box = current();
  $('note').className = box.failed ? 'failed' : '';
  setText($('note'), box.note);
}

/** Returns the question that the text in the box answers, or null. A text that is sent again keeps its reader. */
const asked = () => (shown && !isUnsure(current()) ? logic.openQuestion(shown.task) : null);

function drawBox() {
  if (closed) {
    return;
  }
  const box = current();
  const question = asked();
  const unsure = isUnsure(box);
  aim(box);
  if (area.value !== box.text) {
    area.value = box.text;
  }
  area.readOnly = isFixed(box);
  const task = openTask();
  const to = logic.boxTarget(taskID, task, question);
  $('box').classList.toggle('answer', question !== null);
  $('box').classList.toggle('to-task', taskID !== 0);
  patchChildren($('to'), [icon(taskID ? 'to-task' : 'to-hub'), h('b', {}, to.where), ...(to.name ? [h('span', { title: to.name }, to.name)] : [])]);
  let hint = tab === 'chat' ? 'Ask about your tasks, or write what should be done…' : `New task in ${title}: what should be done?`;
  let label = tab === 'chat' ? 'Message to the hub' : `New task for ${title}`;
  if (taskID) {
    label = question ? `Your answer to task ${taskID} in your own words` : `Text for task ${taskID}`;
    hint = question ? (question.options.length > 0 ? 'Or write it in your words…' : 'Write your answer…')
      : task?.to_check ? 'What is missing? Or click Done above…' : ['done', 'moved', 'lost'].includes(task?.state) ? 'Continue this task…' : 'Tell this task…';
  }
  area.placeholder = hint;
  area.setAttribute('aria-label', label);
  setText($('send').querySelector('span'), unsure ? 'Send again' : question ? 'Send reply' : 'Send');
  $('new-task').hidden = taskID === 0 || unsure;
  $('change').hidden = !unsure;
  $('send').disabled = !state || box.text.trim() === '' || box.busy || !box.loaded || taskID !== 0 && !shown || box.images.some((image) => image.id === 0);
  patchChildren($('images'), box.images.map((image) => h('li', { 'data-key': image.url, class: image.id === 0 ? 'loading' : null },
    h('img', { src: image.url, alt: image.name }),
    h('button', { type: 'button', 'data-image': image.url, 'aria-label': `Remove ${image.name}`, title: 'Remove' }, icon('remove')))));
  area.style.height = 'auto';
  area.style.height = `${area.scrollHeight}px`;
  drawNote();
  drawSkills();
}

// --- the skills of the task's project, while the box has only "/" and a part of a name ---

const skills = new Map(); // of each project: {list, error}, where list is null until the hub has answered
const picker = { search: null, at: 0, closed: false, found: [] };

/** Asks for the skills of the task. Those that the page has already stay in the list until then. */
async function loadSkills({ id, project }) {
  const known = skills.get(project) ?? { list: null, error: '', loading: false };
  if (known.loading) {
    return;
  }
  skills.set(project, known);
  known.loading = true;
  try {
    known.list = await (await get(`/api/tasks/${id}/skills`)).json();
    known.error = '';
  } catch (error) {
    known.error = error.message;
  }
  known.loading = false;
  if (!closed) {
    drawSkills();
  }
}

/** Draws the list above the box. An answer to a question and a text for the router cannot call a skill. */
function drawSkills() {
  const task = openTask();
  const usable = task && !area.readOnly && !asked() && document.activeElement === area;
  const search = usable ? logic.skillSearch(area.value) : null;
  if (search === null) {
    picker.closed = false;
  } else if (picker.search === null) {
    loadSkills(task);
  }
  if (search !== picker.search) {
    picker.at = 0;
  }
  picker.search = search;
  const { list, error } = skills.get(task?.project) ?? {};
  picker.found = search === null || picker.closed ? [] : logic.findSkills(list ?? [], search);
  picker.at = Math.min(picker.at, Math.max(picker.found.length - 1, 0));
  const line = list ? '' : error ? `The skills are not known: ${error}` : 'Loading the skills…';
  $('skills').hidden = search === null || picker.closed || picker.found.length === 0 && !line;
  patchChildren($('skills'), $('skills').hidden ? [] : line ? [h('li', { 'data-key': 'line', role: 'presentation' }, h('span', {}, line))]
    : picker.found.map(({ name, description, hint }, index) => h('li', { id: `skill-${index}`, role: 'option', 'data-skill': name, 'aria-selected': String(index === picker.at), title: description },
      h('b', {}, `/${name}`), hint ? h('span', { class: 'hint' }, hint) : null, h('span', {}, description))));
  if (picker.found.length > 0) {
    area.setAttribute('aria-activedescendant', `skill-${picker.at}`);
  } else {
    area.removeAttribute('aria-activedescendant');
  }
}

/** Puts a skill into the box, for the user to go on with what it needs. */
function takeSkill(name) {
  write(current(), `/${name} `);
  area.focus();
}

$('skills').addEventListener('pointerdown', (event) => event.preventDefault()); // the box keeps the focus
$('skills').addEventListener('click', (event) => {
  const option = event.target.closest('[data-skill]');
  if (option) {
    takeSkill(option.dataset.skill);
  }
});
area.addEventListener('focus', drawSkills);
area.addEventListener('blur', drawSkills);

function removeImage(box, url) {
  box.images = box.images.filter((image) => image.url !== url);
  URL.revokeObjectURL(url);
  drawBox();
}

async function addImage(box, file) {
  if (file.size > maxImage) {
    say('This image is larger than 20 MB.', true, box);
    return;
  }
  const image = { url: URL.createObjectURL(file), name: file.name || 'image', id: 0 };
  box.images.push(image);
  drawBox();
  try {
    const res = await call('POST', `/api/attachments?name=${encodeURIComponent(image.name)}`, file);
    image.id = (await res.json()).id;
    drawBox();
  } catch (error) {
    if (!closed) {
      removeImage(box, image.url);
      say(`The image was not added: ${error.message}`, true, box);
    }
  }
}

area.addEventListener('paste', (event) => {
  const files = [...event.clipboardData.files].filter((file) => file.type.startsWith('image/'));
  if (files.length === 0 || area.readOnly || !state) {
    return;
  }
  event.preventDefault();
  if (asked()) {
    say('An answer cannot have an image. Answer first, then send the image with a new text.', true);
    return;
  }
  files.forEach((file) => addImage(current(), file));
});

$('images').addEventListener('click', (event) => {
  const button = event.target.closest('[data-image]');
  if (button && !area.readOnly) {
    removeImage(current(), button.dataset.image);
    area.focus();
  }
});

area.addEventListener('input', () => { // also before the first answer of the hub, if this page has a draft
  keepText();
  drawBox();
  if (area.value === '') {
    say('', true); // it was about the text that is gone
  }
  const question = asked();
  if (question) {
    touch(question.id);
    if ((picks.get(question.id)?.picked ?? -1) >= 0) { // the last thing that the user did counts
      picks.set(question.id, { ...picks.get(question.id), picked: -1 });
      drawSide();
    }
  }
});

area.addEventListener('keydown', (event) => {
  if (event.isComposing || event.keyCode === 229) { // an input method still works with this key
    return;
  }
  const does = $('skills').hidden ? null : logic.skillKey(event, { at: picker.at, found: picker.found, text: area.value });
  if (does) {
    event.preventDefault();
    if (does.take) {
      takeSkill(does.take);
      return;
    }
    picker.at = does.at ?? picker.at;
    picker.closed = does.close ?? false;
    drawSkills();
    $('skills').children[picker.at]?.scrollIntoView({ block: 'nearest' });
    return;
  }
  if (event.key === 'Enter' && !event.shiftKey && !event.altKey) {
    event.preventDefault();
    if (!$('send').disabled && !event.repeat) {
      $('box').requestSubmit();
    }
  }
});

$('box').addEventListener('submit', async (event) => {
  event.preventDefault();
  if (closed || !state || $('send').disabled) {
    return;
  }
  const box = current();
  const question = asked();
  const warning = isUnsure(box) ? '' : logic.moved(box.question ?? 0, question?.id ?? 0);
  if (warning) { // the user may not have seen the new question yet
    aimAt(box, question);
    say(warning, true, box);
    return;
  }
  if (question && box.images.length > 0) {
    say('An answer cannot have an image. Remove the image, or answer with one of the options first.', true, box);
    return;
  }
  box.busy = true;
  say('', true, box);
  drawBox();
  // The hub forgets its draft when it gets the same text, and a draft that arrives after the text would bring it back.
  // If nothing confirms the text, the draft shows after a reload whether it has arrived.
  await drafts.flush(box.id);
  try {
    if (question) {
      await answer(question.id, box.text);
    } else {
      await send(box);
    }
    box.text = '';
    drafts.forget(box.id);
    if (box.id === 0) {
      say('Sent. The hub decides where it goes, see Chat.', false, box);
    } else {
      say('', true, box); // the draft may have failed before
    }
    drawBox();
  } catch (error) {
    if (closed) {
      return;
    }
    const sent = outbox.pending(box.id);
    const next = error.question?.source === 'permission' ? null : error.question; // no text answers that one
    if (error.unsaved) {
      say(logic.refusal(error, true), true, box);
    } else if (question && error.status === 409) {
      say(next ? 'The question that you answered is over. The agent asks something else now: read it, change your text if needed, and send it again.'
        : 'The question is no longer open. Your text is still here: send it again to give it to the agent as a new message.', true, box);
      aimAt(box, next);
    } else if (question && !error.status) {
      say(`No answer from the hub (${error.message}). Your text is still here. Look at the conversation first: the answer may have arrived.`, true, box);
    } else {
      say(sent ? logic.unsure(error.message) : logic.refusal(error, true), true, box);
    }
  } finally {
    box.busy = false;
  }
  if (!closed) {
    drawBox();
    await poll();
    if (following && !closed) {
      toEnd();
    }
  }
});

/** Sends the text to the router or to the task. */
async function send(box) {
  await outbox.send(box.id, box.text, box.images.map((image) => image.id));
  box.images.forEach((image) => URL.revokeObjectURL(image.url));
  box.images = [];
}

$('change').addEventListener('click', () => {
  const box = current();
  outbox.forget(box.id);
  keepDraft(box);
  say(`Look ${box.id ? 'at the conversation' : 'in Chat'} first: if your text is there, a changed one goes as a second text.`, true, box);
  drawBox();
  area.focus();
});

$('new-task').addEventListener('click', () => {
  if (state) {
    go(tab);
    area.focus();
  }
});

// a page that goes away or into the background saves the drafts at once
const leave = () => [drafts, noteDrafts, formDrafts, pullNoteDrafts].forEach((kept) => kept.leave());
document.addEventListener('visibilitychange', () => document.hidden && leave());
window.addEventListener('pagehide', leave);
window.addEventListener('focus', () => state && markRead());

// --- the keyboard ---

/** Tells the user something where the user looks now. */
function tell(text) {
  if (changes.shown()) {
    changes.tell(text);
  } else if (review.shown()) {
    review.shown().problem = text;
    drawDocument();
  } else if (form.shown()) {
    setText($('form-problem'), text);
  } else {
    say(text);
  }
}

/** Names what a command is for: the row with the focus, or else the open task. */
function target() {
  const row = $('tasks').contains(document.activeElement) ? document.activeElement.closest('li.row') : null;
  return row ? { task: Number(row.dataset.task ?? 0), row: row.dataset.key } : { task: form.shown() ? 0 : taskID, row: '' };
}

/** Finds what target has named, as it is now. */
function find({ task: id, row }) {
  const task = (shown?.task.id === id ? shown.task : state.tasks.find((one) => one.id === id)) ?? null;
  const item = state.inbox.items.find((one) => row === `in${one.id}`) ?? null;
  const pull = state.pulls.find((one) => row === `${one.task ? 'pr' : 'own'}${one.id}`);
  const where = pull ? 'list' : id && id === taskID ? 'side' : ''; // a row of a task has no place for a description
  return { task, item, where, pulls: pull ? [pull] : id && !item ? logic.pullOrder(state.pulls.filter((one) => one.task === id)) : [] };
}

function nameOf(what) {
  if (changes.shown() || review.shown()) {
    return changes.shown() ? changes.name() : review.shown().name;
  }
  if (form.shown() && (!what.row || what.row === `f${form.shown()}`)) {
    return 'New task';
  }
  const { task, item, pulls } = find(what);
  return task ? `#${task.id} ${task.title}` : item || pulls.length > 0 ? logic.pullName((item ?? pulls[0]).url) : `Hub ${title}`;
}

/** Returns the commands of the view that covers the page, or of the form of a new task. null means those of what has the name. */
function own({ row }) {
  if (changes.shown()) {
    return changes.commands();
  }
  if (form.shown() && (!row || row === `f${form.shown()}`)) {
    return [{ name: 'submit', about: 'Start this task', run: submitForm, data: { form: form.shown() } }, { name: 'discard', about: 'Discard this new task', data: { do: 'discard-form' } },
      { name: 'later', about: 'Close the form, it stays in the list', data: { do: 'close-form' } }];
  }
  const opened = review.shown();
  return opened && [
    opened.can?.edit && opened.notes.length > 0 && { name: 'send', about: opened.questions.length > 0 ? 'Send the answers and notes' : 'Send the notes', data: { do: 'send-notes', question: String(opened.question) } },
    opened.can?.put && { name: 'put', about: 'Put the notes into the text box', data: { do: 'put-notes', question: String(opened.question) } },
    { name: 'back', about: 'Back to the task', data: { do: 'close-document' } },
  ].filter(Boolean);
}

const keys = keyboard({
  review, changes, form, act, target, find, nameOf, own, tell, focusSide, pressAnswer, pressWords, pickDigit,
  closed: () => closed,
  ready: () => state !== null,
  tab: () => tab,
  task: () => taskID,
  hub: () => ({ tab, older, autopilot: state.autopilot, now: now(), settings: $('settings-open') !== null }),
  box: () => ({ isListed: !$('skills').hidden, picks: !$('skills').hidden && picker.found.length > 0, isFixed: area.readOnly }),
  stay() {
    takesFocus = false;
  },
  /** Closes the document or the changes that cover the page. */
  leave() {
    leaveChanges();
    leaveDocument();
    draw();
  },
  /** Shows the list on a page that is too narrow for both sides. */
  showList() {
    if (taskID || form.shown()) {
      go(tab);
    }
    if (!$('tasks').checkVisibility()) {
      go('tasks');
    }
  },
  write(node) {
    const place = node.closest('#side .review-question');
    if (place) {
      touch(placeOf(place).id);
    }
    (place ? place.querySelector('textarea') : form.shown() ? $('task-form').elements.description : area).focus();
  },
  back() {
    const isOpen = taskID !== 0 || form.shown() !== 0;
    if (isOpen) {
      back();
    }
    return isOpen;
  },
  /** Keeps the question of a card for the user, who does something in it. */
  touch(node) {
    const card = !review.shown() && !changes.shown() ? node.closest('.card[data-question]') : null;
    if (card) {
      touch(Number(card.dataset.question));
    }
  },
});

// The box grows and pushes the end of the right side out of view.
let following = true;
$('side').addEventListener('scroll', ({ target }) => {
  following = atEnd(target);
});
new ResizeObserver(() => {
  if (following && !closed && !startsAtTop() && mayFollow($('side'))) {
    toEnd();
  }
}).observe($('side'));
new ResizeObserver(() => drawBox()).observe($('box').parentElement);

drawBox();
poll();
let minute = 0; // of the last whole drawing by the clock
setInterval(() => {
  if (state && !closed) {
    const time = Math.floor(now() / 60_000);
    if (time !== minute) { // entries get older than a day, and at midnight Today is another day
      minute = time;
      draw();
      return;
    }
    drawTasks();
    if (taskID) {
      drawSide(true); // times, and the countdown of autopilot
    }
  }
}, 1000);
