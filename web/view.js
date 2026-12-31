// Turns the answers of the hub into elements of the page. data-do names an action of app.js, and the other
// data attributes say what it is for: a click counts only for what the page showed.
import { h, icon } from '/dom.js';
import * as logic from '/logic.js';

const colors = 6; // of the projects, see style.css
const countdownTime = 10_000; // of autopilot, only for the length of its bar

export const projectName = (tag, project, attributes = {}) => h(tag, { class: `project c${logic.colorOf(project, colors)}`, ...attributes }, project);

const number = (id) => h('span', { class: 'number' }, `#${id}`);

/** Makes a button that opens a task. */
export const show = (id, ...children) => h('button', { type: 'button', class: 'link', 'data-do': 'show', 'data-task': id, 'data-key': `show${id}` }, ...children);

const button = (label, action, data = {}, attributes = {}) => h('button', { type: 'button', 'data-do': action, 'data-key': action,
  ...Object.fromEntries(Object.entries(data).map(([name, value]) => [`data-${name}`, value])), ...attributes }, label);

/** Makes the body of an entry. html was made by the server from markdown. */
function body(text, html) {
  const node = h('div', { class: html ? 'body html' : 'body' });
  if (html) {
    node.innerHTML = html;
  } else {
    node.textContent = text;
  }
  return node;
}

// --- the list on the left ---

/** Makes the row of an open task. bar is made by app.js, which remembers how far it was. */
export function row(task, { time, readAt, autopilot, selected, bar }) {
  const { key, mark, label, text } = logic.status(task, time);
  return h('li', { tabindex: '-1', class: `row ${key}${selected ? ' selected' : ''}`, 'data-key': task.id, 'data-do': 'show', 'data-task': task.id },
    icon(mark),
    h('div', { class: 'what' },
      h('div', { class: 'line' },
        h('h3', { title: task.title }, rowButton(task, selected)), number(task.id), reviewChip(task),
        task.autopilot || autopilot ? icon('autopilot', 'Autopilot is on') : null,
        h('span', { class: 'time', title: `Started at ${logic.clock(task.created_at)}, ${logic.duration(logic.worked(task, time, readAt))} of work` }, logic.duration(time - task.created_at))),
      h('div', { class: 'line' }, h('span', { class: 'chip' }, label), ...leftChips(task), h('span', { class: 'text', title: text }, text)),
      bar),
    openButton(task));
}

/** Makes the row of a new task that the user has not submitted yet. */
export const formRow = (form, { time, selected }) => h('li', { tabindex: '-1', class: `row needs${selected ? ' selected' : ''}`, 'data-key': `f${form.id}`, 'data-do': 'form', 'data-id': form.id },
  icon('ask'),
  h('div', { class: 'what' },
    h('div', { class: 'line' }, h('h3', { title: form.title }, h('button', { type: 'button', class: 'link', 'data-do': 'form', 'data-id': form.id, 'aria-current': selected ? 'true' : null }, form.title || 'Without a title')),
      projectName('span', form.project), h('span', { class: 'time' }, logic.duration(time - form.created_at))),
    h('div', { class: 'line' }, h('span', { class: 'chip' }, 'New task'), h('span', { class: 'text' }, form.from ? `Proposed by task #${form.from}` : 'Check it and submit it'))));

const reviewChip = (task) => (task.review ? h('span', { class: 'chip plain', title: 'Started as the review of a pull request' }, 'Review') : null);

const leftChips = (task) => logic.leftovers(task).map(({ text, tone, title }) => h('span', { class: `chip ${tone}`, title }, text));

/** Makes the row of a finished task. */
export function doneRow(task, { time, readAt, selected }) {
  const { key, mark, label, text } = logic.status(task, time);
  return h('li', { tabindex: '-1', class: `row ${key}${selected ? ' selected' : ''}`, 'data-key': task.id, 'data-do': 'show', 'data-task': task.id },
    icon(mark),
    h('div', { class: 'what' },
      h('div', { class: 'line' }, h('h3', { title: task.title }, rowButton(task, selected)), number(task.id), reviewChip(task), projectName('span', task.project),
        h('span', { class: 'time' }, `${logic.duration(time - task.finished_at)} ago`)),
      h('div', { class: 'line' }, h('span', { class: 'chip' }, label), ...leftChips(task), h('span', { class: 'took' }, `took ${logic.duration(logic.worked(task, time, readAt))}`),
        h('span', { class: 'text', title: text }, text))),
    openButton(task));
}

const copyButton = (url) => button('Copy link', 'copy-link', { url }, { title: 'Copies the address of the pull request' });

/** Makes the button that marks a draft as ready, or the other way round. changing says that GitHub is being asked for it. */
const draftButton = ({ draft }, action, data, changing) => button(logic.draftLabel(draft, changing), action, { ...data, draft: String(!draft) },
  { disabled: changing, title: draft ? 'Marks the draft as ready for review on GitHub' : 'Makes the pull request a draft on GitHub' });

/** Makes the button that says that a pull request is in the merge queue, or nothing. A click can take it out. path is as for the changes. */
const queueButton = (path, { state = 'OPEN', queued }) => (state === 'OPEN' && queued ? button('In merge queue…', 'dequeue', { path },
  { title: 'GitHub merges it when its turn comes. Shows how it is now, and asks before it takes it out of the queue.' }) : null);

/** Makes the button for the changes of a pull request. path is that of its actions in the hub. */
const changesButton = (path, url) => button('Changes', 'changes', { path, url }, { title: 'Shows the changes here, with the threads on GitHub. You can write notes, answer and resolve.' });

/** Makes the button that shows the description of a pull request in its place, or hides it. where is 'list' or 'side'. */
const descriptionButton = (path, url, where, description) => button('Description', 'description', { path, url, where },
  { 'aria-expanded': String(Boolean(description)), title: 'Shows here what the author wrote about the pull request' });

/** Makes the description of a pull request. It is undefined while it is hidden, and has no html until GitHub has answered. */
const descriptionBody = (description) => description && h('div', { class: 'description', 'data-key': 'description' },
  description.html ? body('', description.html) : h('p', { class: 'help' }, description.html === '' ? 'It has no description.' : 'Reading the description…'));

const pullLink = ({ url }) => h('a', { href: url, target: '_blank', rel: 'noopener noreferrer' }, logic.pullName(url));

/** Makes the lines about the pull request that a task reviews. One that the inbox does not have has the id 0, and maybe no state. */
const reviewedLines = (pull, time, description) => (pull.id ? pullLines(pull, time, 'side', description)
  : [h('div', { class: 'line pull' }, pullLink(pull), ...(pull.state ? logic.pullLabels(pull) : []).map(({ text, tone }) => h('span', { class: `chip ${tone}` }, text)))]);

/** Makes the lines about a pull request: its address and state, and the buttons for its agent. */
function pullLines(pull, time, where, description, tools = []) {
  const fixes = logic.pullFixes(pull);
  return [
    h('div', { class: 'line pull' }, pullLink(pull),
      ...logic.pullLabels(pull).map(({ text, tone }) => h('span', { class: `chip ${tone}` }, text)),
      pull.checked_at ? h('span', { class: 'time' }, `checked ${logic.duration(time - pull.checked_at)} ago`) : null),
    pull.error ? h('p', { class: 'help' }, `GitHub could not be read: ${pull.error}`) : null,
    h('div', { class: 'tools' }, ...fixes.map(({ what, label }) => button(label, 'fix', { pull: pull.id, what, task: pull.task },
      { 'data-key': what, title: 'Sends this to the agent of the task, which may then push to the branch of this pull request' })),
      descriptionButton(logic.pullPath(pull), pull.url, where, description), queueButton(logic.pullPath(pull), pull), ...tools),
    descriptionBody(description) ?? null,
  ];
}

/** Makes the row of a pull request. task is its task, if the page has it. One that no task created has pull.task 0. */
export function pullRow(pull, task, { time, selected, changing, description }) {
  const { key, label } = task ? logic.status(task, time) : {};
  return h('li', { tabindex: '-1', class: `row${selected ? ' selected' : ''}`, 'data-key': `${pull.task ? 'pr' : 'own'}${pull.id}`, 'data-do': pull.task ? 'show' : null, 'data-task': pull.task || null },
    h('div', { class: 'what' },
      h('div', { class: 'line' }, h('h3', { title: pull.title }, pull.task ? rowButton({ id: pull.task, title: pull.title || pull.task_title }, selected) : pull.title), pull.task ? number(pull.task) : null,
        task ? h('span', { class: `chip ${key}`, title: 'The task' }, label) : null, projectName('span', pull.project)),
      ...pullLines(pull, time, 'list', description, [pull.state === 'OPEN' ? changesButton(logic.pullPath(pull), pull.url) : null, copyButton(pull.url),
        pull.state === 'OPEN' ? draftButton(pull, 'pull-draft', { url: pull.url }, changing) : null])));
}

/** Makes the heading of a project in the inbox. A click collapses the project to its heading, or shows its items again. */
export const inboxHead = (project, count, folded) => h('h2', { class: `project c${logic.colorOf(project, colors)}` },
  h('button', { type: 'button', class: 'fold-head', 'data-do': 'inbox-fold', 'data-project': project, 'aria-expanded': String(!folded) },
    h('span', { class: 'title' }, project), h('span', { class: 'count' }, String(count)), icon('fold')));

/** Makes the row of an item in the inbox. task is the one that the user started for it, if the page has it. */
export function inboxRow(item, task, { time, selected, changing, description }) {
  const { kind, reason, start } = logic.inboxLabels(item);
  const { key, label } = task ? logic.status(task, time) : {};
  return h('li', { tabindex: '-1', class: `row${selected ? ' selected' : ''}`, 'data-key': `in${item.id}`, 'data-do': item.task ? 'show' : null, 'data-task': item.task || null },
    h('div', { class: 'what' },
      h('div', { class: 'line pull' }, h('a', { href: item.url, target: '_blank', rel: 'noopener noreferrer' }, logic.pullName(item.url)),
        h('span', { class: 'chip', title: kind }, reason), ...logic.pullChips(item).map(({ text, tone }) => h('span', { class: `chip ${tone}` }, text)), h('span', { class: 'time' }, `${item.author ? `by ${item.author}, ` : ''}updated ${logic.duration(time - item.updated_at)} ago`)),
      h('h3', { title: item.title }, item.title),
      item.labels.length > 0 ? h('div', { class: 'labels' }, ...item.labels.map(({ name, color }) => h('span', { class: `chip l${color}`, title: name }, name))) : null,
      item.notes > 0 ? h('div', { class: 'line' }, h('span', { class: 'chip needs' }, `${logic.several(item.notes, 'note')} not sent`)) : null,
      item.task ? h('div', { class: 'line' }, show(item.task, 'Task'), number(item.task), task ? h('span', { class: `chip ${key}` }, label) : null) : null,
      h('div', { class: 'tools' },
        item.task ? null : button(start, 'inbox-start', { id: item.id }, { title: 'Starts a task in this project. The agent asks before it pushes or writes on GitHub.' }),
        item.kind === 'pull' ? descriptionButton(`/api/inbox/${item.id}`, item.url, 'list', description) : null,
        item.kind === 'pull' ? changesButton(`/api/inbox/${item.id}`, item.url) : null,
        item.kind === 'pull' ? button('Diff', 'inbox-diff', { id: item.id, url: item.url }, { title: 'Opens the changes over this page, in agterm. Your notes go to GitHub as comments after you confirm it.' }) : null,
        item.kind === 'pull' ? button('Approve…', 'inbox-approve', { id: item.id }, { title: 'Shows how the pull request is now, and asks before it approves it on GitHub' }) : null,
        item.kind === 'pull' ? queueButton(`/api/inbox/${item.id}`, item) ?? button('Merge…', 'inbox-merge', { id: item.id }, { title: 'Shows how the pull request is now, and asks before it merges it on GitHub or adds it to the merge queue' }) : null,
        item.kind === 'pull' ? copyButton(item.url) : null,
        item.kind === 'pull' ? draftButton(item, 'inbox-draft', { id: item.id }, changing) : null,
        button('Hide', 'inbox-hide', { id: item.id }, { title: 'Hides this until something changes in it on GitHub' })),
      descriptionBody(description) ?? null));
}

const rowButton = (task, selected) => h('button', { type: 'button', class: 'link', 'data-do': 'show', 'data-task': task.id, 'aria-current': selected ? 'true' : null }, task.title);

const openButton = (task) => (task.run.session ? h('button', { type: 'button', class: 'open', 'data-do': 'open', 'data-task': task.id,
  'aria-label': `Open the session of #${task.id}`, title: 'Open session' }, icon('session')) : h('span', { class: 'open' }));

// --- the journal and the summary of Done ---

const timeOf = (at) => h('time', { datetime: new Date(at).toISOString() }, logic.clock(at));

/** Puts the day in front of the first entry of each day. */
export function withDays(lines, now) {
  let day = '';
  return lines.flatMap(({ at, line }) => {
    const date = new Date(at).toDateString();
    if (date === day) {
      return [line];
    }
    day = date;
    const name = day === new Date(now).toDateString() ? 'Today' : new Date(at).toLocaleDateString('en', { weekday: 'long', day: 'numeric', month: 'long' });
    return [h('li', { class: 'day', 'data-key': `d${day}` }, name), line];
  });
}

export function journalLine({ key, at, kind, label, bad, text, task }) {
  const name = h('span', { class: 'title', title: task.title }, show(task.id, task.title || `Task ${task.id}`));
  const tag = h('span', { class: `label ${kind}${bad ? ' bad' : ''}` }, label);
  const project = projectName('span', task.project);
  return { at, line: h('li', { class: kind, 'data-key': key }, timeOf(at), kind === 'started'
    ? h('div', { class: 'line' }, tag, name, number(task.id), project)
    : h('div', {}, h('div', { class: 'line' }, name, number(task.id), project), h('p', {}, tag, ' ', text))) };
}

export function outcome({ projects }) {
  return projects.map(({ project, results }) => h('section', { class: 'outcome', 'data-key': `p${project}` },
    h('div', { class: 'line' }, projectName('h3', project), h('span', { class: 'count' }, `${results.length} finished`)),
    h('ul', {}, ...results.map(({ task, bad, text, links }) => h('li', { 'data-key': `o${task.id}`, class: bad ? 'bad' : null },
      timeOf(task.finished_at),
      h('div', {}, h('div', { class: 'line' }, h('span', { class: 'title', title: task.title }, show(task.id, task.title)), number(task.id),
        h('span', { class: 'links' }, ...links.map(({ url, label }) => h('a', { href: url, target: '_blank', rel: 'noopener noreferrer' }, label)))),
      h('p', {}, bad ? h('span', { class: 'label result bad' }, 'Failed') : null, ' ', text)))))));
}

// --- the last day ---

const numberList = (key, numbers) => h('dl', { class: 'numbers', 'data-key': key }, ...numbers.map(([value, label]) => h('div', {}, h('dt', {}, label), h('dd', {}, value))));

/** Makes the part of Stats that says how full the hub is now. */
export const fullness = (numbers) => h('section', { class: 'quiet', 'data-key': 'now' }, h('h3', {}, 'Right now'), numberList('fullness', numbers));

/** Makes the page of the last day. A bar has its place in data attributes, which drawInto turns into styles. */
export function lastDay({ day, numbers, hours, projects, stages, code }) {
  const part = (key, title, note, ...children) => h('section', { class: `quiet ${key}`, 'data-key': key },
    h('div', { class: 'line' }, h('h3', {}, title), note ? h('span', { class: 'note' }, note) : null), ...children);
  const parts = [numberList('numbers', numbers)];
  if (projects.length > 0) {
    const bar = ({ id, place, size, label }) => h('button', { type: 'button', 'data-do': 'show', 'data-task': id, 'data-place': place, 'data-size': size, 'aria-label': label, title: label });
    const row = ({ project, lanes }) => h('div', { class: 'lane-row', 'data-key': `p${project}` }, projectName('span', project, { title: project }),
      h('div', { class: `c${logic.colorOf(project, colors)}` }, ...lanes.map((lane) => h('div', { class: 'lane' }, ...lane.map(bar)))));
    parts.push(part('timeline', day, '', h('div', { class: 'lanes' },
      h('div', { class: 'hours', 'aria-hidden': 'true' }, ...hours.map(({ label, place }) => h('span', { 'data-place': place }, label))), ...projects.map(row))),
    part('stages', 'Where the time went', '',
      h('div', { class: 'shares', 'aria-hidden': 'true' }, ...stages.map(({ key, share }) => h('span', { class: `s-${key}`, 'data-share': share }))),
      h('ul', { class: 'legend' }, ...stages.map(({ key, label, percent }) => h('li', { class: `s-${key}` }, label, ' ', h('span', { class: 'count' }, percent))))));
  }
  if (code.length > 0) {
    parts.push(part('code', 'What changed in the code', 'by everyone, on the main branch',
      h('ul', {}, ...code.map(({ project, failed, commits, lines, added, removed }) => h('li', { 'data-key': `c${project}` }, projectName('span', project, { title: project }),
        ...(failed ? [h('span', { class: 'note failed' }, 'Git gave no answer. The hub’s log has the reason.')]
          : [h('span', {}, commits), h('div', { class: 'change', 'aria-hidden': 'true' }, added > 0 ? h('span', { class: 'added', 'data-share': added }) : null, removed > 0 ? h('span', { class: 'removed', 'data-share': removed }) : null),
            h('span', { class: 'count' }, lines)]))))));
  }
  return parts;
}

// --- one task ---

/** Makes the buttons of a task, for its head and for the menu of its row. */
function taskButtons(task, autopilot, time) {
  const can = logic.buttons(task);
  const { id: run, turn, turn_no: turnNo } = task.run;
  const seen = { task: task.id, run, turn, 'turn-no': turnNo, state: task.state };
  const own = autopilot ? 'on for all' : task.autopilot ? 'on' : 'off';
  return [
    task.to_check ? button('Done', 'confirm', { task: task.id, finished: task.finished_at }, { class: 'main', title: 'You have checked the result. If something is missing, write it below instead.' }) : null,
    can.open ? button([icon('session'), 'Open session'], 'open', { task: task.id }) : null,
    logic.isDone(task) ? null : button([icon('autopilot'), 'Autopilot ', h('b', {}, own)], 'autopilot-task', { task: task.id, on: String(!task.autopilot) },
      { class: 'switch', 'aria-pressed': String(task.autopilot || autopilot), title: autopilot ? 'Autopilot is on for all tasks' : 'Gives the recommended answer after a countdown' }),
    logic.canFollow(task) ? button([icon('pull'), 'Follow PR ', h('b', {}, task.follow ? 'on' : 'off')], 'follow', { task: task.id, on: String(!task.follow) },
      { class: 'switch', 'aria-pressed': String(task.follow), title: 'Tells the agent about new commits, comments and reviews in the pull request' }) : null,
    logic.isDone(task) ? null : logic.isSnoozed(task, time) ? button([icon('wait'), 'Bring back'], 'unsnooze', { task: task.id }, { title: 'Ends the snooze' })
      : button([icon('wait'), 'Snooze…'], 'snooze', { task: task.id }, { title: 'Hides the task until a time that you choose. Its agent goes on.' }),
    can.stop ? button([icon('stop'), 'Stop'], 'stop', { task: task.id, run, 'turn-no': turnNo }, { title: 'Interrupts the main agent. A second agent keeps running.' }) : null,
    can.restart ? button([icon('restart'), 'Start again'], 'restart', seen, { class: 'main' }) : null,
    can.close ? button('Close session', 'close', { ...seen, ask: can.ask }) : null,
  ].filter(Boolean);
}

/** Makes the entries of the menu of a row. */
export function menuItems(task, autopilot, time) {
  const items = taskButtons(task, autopilot, time);
  for (const item of items) {
    const checked = item.getAttribute('aria-pressed');
    item.removeAttribute('class');
    item.removeAttribute('aria-pressed');
    item.setAttribute('role', checked === null ? 'menuitem' : 'menuitemcheckbox');
    item.tabIndex = -1;
    if (checked !== null) {
      item.setAttribute('aria-checked', checked);
    }
  }
  return items;
}

/** Makes the head of an open task. */
export function taskHead({ task, messages, time, autopilot, described }) {
  const { key, label } = logic.status(task, time);
  const queued = messages.filter((entry) => entry.recipient === 'task' && entry.author === 'user' && entry.state === 'queued').length;
  const reported = logic.reportedAt(messages);
  return [
    h('div', { class: 'line head' },
      h('h2', { id: 'side-title', tabindex: '-1' }, task.title),
      button(icon('remove'), 'back', {}, { class: 'back', 'aria-label': 'Back to the overview', title: 'Back to the overview (Esc)' })),
    h('div', { class: 'tools' }, ...taskButtons(task, autopilot, time)),
    h('div', { class: 'line facts' }, projectName('span', task.project), number(task.id), h('span', { class: `chip ${key}` }, label), ...leftChips(task),
      reported ? h('span', { class: 'time' }, `reported ${logic.duration(time - reported)} ago`) : null),
    h('p', { class: 'step' }, logic.headline(task, queued, time)),
    ...(task.reviewed ? [h('div', { class: 'pulls', 'data-key': 'reviewed' }, ...reviewedLines(task.reviewed, time, described(task.reviewed.url)))] : []),
    ...logic.pullOrder(task.pulls).map((pull) => h('div', { class: 'pulls', 'data-key': `pr${pull.id}` }, ...pullLines(pull, time, 'side', described(pull.url)))),
  ];
}

/** Makes the conversation of a task, with a card for everything that waits for the user at its end. state(question) is
 * what the user has done in its card: {at, picked, sending, notes, places, written, merged}, where places are the questions in its
 * document, written is how many answers and notes the user has on it, and merged says that another page has changed them too.
 * notes(entry) says what became of the notes on its document. */
export function conversation({ task, messages, time, autopilot, state, notes }) {
  const asked = new Map(messages.filter(logic.isAsked).map((entry) => [entry.question, entry]));
  const held = logic.heldUp(messages, task.state === 'lost');
  const lines = logic.foldNotes(logic.conversation(messages, task)).map((entry) => ({ at: entry.at, line: entry.notes ? notesLine(entry, time) : entryLine(entry, task, held.get(entry.id), notes) }));
  const words = logic.openQuestion(task); // last, because the box below answers it
  const card = (question) => questionCard(question, task.id, asked.get(question.id), time, autopilot || task.autopilot, state(question));
  const cards = [...task.questions.filter((question) => question !== words).map(card), ...task.offers.map(offerCard), words ? card(words) : null];
  return [h('ol', { class: 'chat', 'data-key': `task${task.id}` }, ...withDays(lines, time)), h('div', { class: task.questions.length > 1 ? 'cards several' : 'cards', 'data-key': `cards${task.id}` }, ...cards)];
}

function entryLine(entry, task, held, notes) {
  const { text, html, kind, author, recipient } = entry;
  const own = author === 'user' && kind !== 'stage';
  const notSent = entry.state === 'unsent' && !entry.discarded;
  const parts = [];
  const tag = (label, tone = '') => h('span', { class: `label ${tone}` }, label);
  switch (kind) {
    case 'step':
      parts.push(h('p', { class: 'done-step' }, h('span', { class: 'square', role: 'img', 'aria-label': 'Finished step' }), h('b', {}, text), entry.count ? h('span', { class: 'count' }, entry.count) : null));
      break;
    case 'stage': {
      const { name, label, phrase } = logic.stageOf(text);
      parts.push(h('p', {}, tag(label, `stage ${name}`), ' ', phrase));
      break;
    }
    case 'result': {
      const last = text === task.result;
      const bad = last && task.result_kind === 'bad';
      parts.push(tag(last ? logic.resultLabel(task.result_kind) : 'Result', bad ? 'result bad' : 'result'), body(text, html));
      break;
    }
    case 'question':
      parts.push(tag(recipient === 'user' ? 'Asked' : 'The router asks the agent', recipient === 'user' ? 'asks' : ''), requestBody(text, html),
        entry.document ? documentLine(entry.question, entry.document, notes(entry)) : null);
      break;
    case 'answer':
      parts.push(author === 'autopilot' ? h('span', { class: 'label auto' }, icon('autopilot'), notSent ? logic.autopilotLabel(true) : 'Autopilot answered, not you') : null, body(text, html));
      break;
    case 'note':
      parts.push(tag(noteLabel(entry)), body(text, html));
      break;
    default:
      parts.push(own ? null : tag(speaker(entry)), body(text, html));
  }
  if (entry.source_text) {
    parts.push(h('details', {}, h('summary', {}, entry.source_text.includes(text) ? 'Part of a longer message' : 'Your message in Chat'), body(entry.source_text)));
  }
  parts.push(pictures(entry.images), marks(entry, task.run.session, held));
  return h('li', { class: own ? 'user' : author === 'autopilot' ? 'auto' : kind, 'data-key': `m${entry.id}` }, timeOf(entry.at), h('div', { class: 'entry' }, ...parts));
}

/** Makes one line of what the hub told the agent about other tasks. The user can open it. */
const notesLine = ({ id, at, notes }, now) => h('li', { class: 'note', 'data-key': `m${id}` }, timeOf(at),
  h('details', { class: 'entry' }, h('summary', {}, logic.notesLine(notes)), ...notes.map((note) => h('p', {}, `${logic.dayAndClock(note.at, now)} · ${note.text}`))));

function noteLabel({ author, recipient }) {
  if (recipient === 'task') {
    return author === 'router' ? 'The router to the agent' : 'The hub to the agent';
  }
  return 'Note';
}

const speaker = (entry) => (entry.recipient === 'router' ? 'Reply to the router' : entry.author === 'agent' ? '' : noteLabel(entry));

/** Makes the text of a question. A command is shown as it is, never as markdown. */
function requestBody(text, html) {
  const asked = logic.request(text);
  return asked ? h('div', { class: 'body html' }, h('p', {}, asked.head), asked.detail ? h('pre', { tabindex: '0' }, h('code', {}, asked.detail)) : null) : body(text, html);
}

export const pictures = (images) => (images.length === 0 ? null : h('div', { class: 'pictures' }, ...images.map(({ id, name, url }) => h('button',
  { type: 'button', 'data-key': `i${id}`, 'data-do': 'picture', 'data-url': url, 'data-name': name, 'aria-label': `Show ${name} large` }, h('img', { src: url, alt: name })))));

/** Makes what an entry says about the way of its text, with its buttons. session says that Open session is possible,
 * held why the text cannot go now. */
function marks(entry, session, held) {
  const mark = logic.mark(entry, held);
  if (!mark) {
    return entry.actions.length > 0 ? actionList(entry.actions.filter(({ action }) => action !== 'answer' && action !== 'say'), entry.text) : null;
  }
  const data = { id: entry.id, delivery: entry.delivery };
  const open = mark.session && session && entry.recipient === 'task';
  const router = mark.session && entry.recipient === 'router';
  return h('div', { class: `mark ${mark.tone}` },
    h('p', {}, h('b', {}, mark.title), mark.text ? ` · ${mark.text}` : ''),
    entry.recipient === 'router' ? actionList(entry.actions, entry.text) : null,
    router ? h('p', { class: 'help' }, 'The router’s session is under this page.') : null,
    open || mark.buttons.length > 0 ? h('ul', { class: 'choices' },
      open ? h('li', {}, button('Open session', 'open', { task: entry.task }), h('span', { class: 'help' }, 'Shows what the agent sees.')) : null,
      ...mark.buttons.map(({ do: action, label, help, data: more }) => h('li', { 'data-key': action }, button(label, action, { ...data, ...more }), h('span', { class: 'help' }, help)))) : null);
}

const actionList = (actions, whole) => (actions.length === 0 ? null : h('ul', { class: 'did' }, ...actions.map((action) => {
  const { text, task, form } = logic.did(action);
  return h('li', {}, text, ' ', form ? h('button', { type: 'button', class: 'link', 'data-do': 'form', 'data-id': form }, 'open the form') : null, form && action.action === 'propose' ? [' · ', h('button', { type: 'button', class: 'link', 'data-do': 'discard-form', 'data-id': form }, 'discard it')] : null, task ? show(task, `#${task}`) : null, action.text && action.text !== whole ? h('span', { class: 'quote' }, action.text) : null);
})));

/** Makes the button that opens the document of a question. notes says something about the notes on it, or is empty. */
const documentLine = (question, name, notes) => h('div', { class: 'line document', 'data-key': 'document' }, button('Open document', 'document', { question }),
  h('span', { class: 'name' }, name), notes ? h('span', { class: 'chip' }, notes) : null);

/** Makes the button that shows the review of code that an agent has opened in agterm. */
const reviewLine = (question) => h('div', { class: 'line document', 'data-key': 'review' },
  button('Open review', 'review', { question: question.id }, { title: 'Shows it over this page, in agterm. Later there puts it back, and Submit sends it to the agent.' }),
  h('span', { class: 'name' }, question.review), logic.noteLine(question) ? h('span', { class: 'chip' }, logic.noteLine(question)) : null);

function questionCard(question, task, entry, time, autopilot, { at, picked, sending, notes, places, written, merged }) {
  const { id, options, source } = question;
  const send = logic.sendButton({ asked: places.length, picked, written, sending });
  const title = `question${id}`;
  const left = question.auto_at ? Math.max(0, question.auto_at - time) : null;
  return h('section', { class: `card from-${source}`, 'data-key': `q${id}`, 'data-question': id, 'aria-labelledby': title },
    left === null ? h('h3', { class: 'asks', id: title }, logic.cardTitle(question.second ? 'need' : source, entry?.author, question.document || question.review))
      : h('div', { class: 'countdown', role: 'timer', 'data-share': Math.min(100, left / countdownTime * 100).toFixed(1) },
        h('h3', { class: 'asks', id: title }, icon('autopilot'), logic.countdown(question, time)), button('Take over', 'hold', { question: id })),
    // with keys the options stay the same elements, and keep the focus, when the countdown comes or goes
    h('div', { 'data-key': 'asked' }, requestBody(question.text, question.html), pictures(entry?.images ?? [])),
    question.second ? h('div', { class: 'line', 'data-key': 'second' }, button('Open session', 'open', { task }),
      h('span', { class: 'help' }, options.length === 0 ? 'This can be answered only there.' : 'Shows the whole screen of the second agent.')) : null,
    question.document ? documentLine(id, question.document, notes) : null,
    question.review ? reviewLine(question) : null,
    places.length === 0 ? null : h('div', { class: 'places', 'data-key': 'places' }, ...places.map((place, index) => placeQuestion(place, index + 1, true))),
    places.length === 0 ? null : h('p', { class: 'problem', role: 'status', 'data-key': 'merged' }, merged ? mergedNotes : ''),
    options.length === 0 ? null : h('div', { class: 'options', 'data-key': 'options', role: 'radiogroup', 'aria-labelledby': title }, ...options.map((_, index) => {
      const { text, recommended, scope } = logic.option(question, index);
      return h('button', { type: 'button', role: 'radio', 'aria-checked': String(index === picked), tabindex: index === at ? '0' : '-1', 'data-do': 'pick', 'data-question': id, 'data-index': index,
        'aria-keyshortcuts': index < 9 ? `Alt+${index + 1}` : null },
      h('span', { class: 'dot' }), h('span', { class: 'choice' }, text, recommended ? h('span', { class: 'chip good' }, 'recommended') : null, scope ? h('span', { class: 'chip' }, scope) : null),
      index < 9 ? h('kbd', {}, `⌥${index + 1}`) : null);
    })),
    options.length + places.length === 0 ? null : h('div', { class: 'line send', 'data-key': 'send' },
      button(send.label, send.action, { question: id }, { class: 'reply', disabled: send.disabled }),
      h('span', { class: 'help keys' }, logic.keyHint(places.length, options.length))),
    question.held && autopilot && question.recommended !== null ? h('p', { class: 'help' }, 'You took over: autopilot does not answer this question.') : null);
}

const offerCard = ({ id, text }) => h('section', { class: 'card', 'data-key': `o${id}`, 'aria-labelledby': `offer${id}` },
  h('h3', { class: 'asks', id: `offer${id}` }, 'Needs your approval'),
  h('p', {}, 'You wrote this to the hub. It may be an approval, so the agent gets it only if you send it:'),
  h('blockquote', {}, text),
  h('div', { class: 'line send' }, button('Send to the agent', 'offer-send', { offer: id }, { class: 'reply' }), button('Dismiss', 'offer-dismiss', { offer: id })));

// --- the document of a question ---

const mergedNotes = 'Another page has changed the notes too. This page shows all of them now. A note that both have changed has both texts.';

/** Makes the head of an open document. */
export const documentHead = ({ question, name, notes, questions, sending, problem, merged }, { text, html, edit, put, line }) => [
  h('div', { class: 'line head' }, h('h2', { id: 'review-title', tabindex: '-1' }, name),
    h('span', { class: 'chip' }, logic.countLine(questions.length, logic.countNotes(notes)) || 'no notes'),
    edit || sending ? button(sending ? 'Sending…' : questions.length > 0 ? 'Send answers' : 'Send notes', 'send-notes', { question }, { class: 'reply', disabled: sending || notes.length === 0 }) : null,
    put ? button(questions.length > 0 ? 'Put answers and notes into the text box' : 'Put the notes into the text box', 'put-notes', { question }, { class: 'main' }) : null,
    button('Back to the task', 'close-document', {}, { title: 'Back to the task (Esc)' })),
  h('div', { class: 'asked', 'data-key': 'asked' }, requestBody(text, html)),
  h('p', { class: 'help', 'data-key': 'help' }, ...(line ? [line] : ['Click a paragraph or a line to write a note.', h('span', { class: 'keys' }, ' j k move · ↵ writes a note · Esc goes back')])),
  h('p', { class: 'problem', role: 'status', 'data-key': 'problem' }, problem || (merged ? mergedNotes : '')),
];

const noteButton = (label, action, attributes = {}) => h('button', { type: 'button', 'data-note': action, ...attributes }, label);

/** Makes a note below its block. */
export const documentNote = (note, edit) => h('div', { class: 'review-note', 'data-lines': `${note.from}-${note.to}` },
  h('p', { class: 'label' }, logic.linesOf(note)), h('p', { class: 'words' }, note.text),
  edit ? h('div', { class: 'line' }, noteButton('Change', 'edit'), noteButton('Delete', 'delete')) : null);

/** Makes the card of a question in the document. number is its place in the list, from 1. inTask adds the lines that it is
 * about, and lets the question have the focus. Tab goes only to one without answers to pick. showAnswer of the reader sets the answer. */
export const placeQuestion = (question, number, inTask = false) => h('section', { class: 'review-question', 'data-number': number, 'data-key': `place${number}`,
  tabindex: !inTask ? null : question.options.length === 0 ? '0' : '-1', 'aria-label': `Question: ${logic.linesOf(question)}` },
  h('p', { class: 'label' }, `Question · ${logic.linesOf(question)}`), inTask && question.about ? h('div', { class: 'about' }, body('', question.about)) : null, body(question.text, question.html),
  question.options.length === 0 ? null : h('div', { class: 'options', role: 'radiogroup', 'aria-label': 'Answers' }, ...question.options.map((_, index) => {
    const { text, recommended } = logic.option(question, index);
    return h('button', { type: 'button', role: 'radio', 'data-index': index }, h('span', { class: 'dot' }),
      h('span', { class: 'choice' }, text, recommended ? h('span', { class: 'chip good' }, 'recommended') : null));
  })),
  h('textarea', { rows: '1', placeholder: question.options.length === 0 ? 'Your answer' : 'Or answer in your own words', 'aria-label': `Your answer: ${logic.linesOf(question)}` }));

/** Makes the field for a note. */
export const noteField = (lines) => h('div', { class: 'review-note field' },
  h('p', { class: 'label' }, logic.linesOf(lines)), h('textarea', { rows: '3', 'aria-label': `Note: ${logic.linesOf(lines)}` }),
  h('div', { class: 'line' }, noteButton('Save', 'save', { class: 'main' }), noteButton('Cancel', 'cancel'), h('span', { class: 'help keys' }, '⌘↵ saves · Esc cancels')));

// --- Chat ---

const speakers = { user: 'You', router: 'Hub', agent: 'Agent', system: 'Hub' };

export function chatLine(entry, held) {
  const by = entry.author !== 'agent' || !entry.task ? speakers[entry.author] : entry.kind === 'note' ? show(entry.task, `Task ${entry.task}`) : `Task ${entry.task} replied`;
  return { at: entry.at, line: h('li', { class: entry.author, 'data-key': `m${entry.id}` }, timeOf(entry.at),
    h('div', { class: 'entry' }, h('span', { class: 'label' }, by), body(entry.text, entry.html), pictures(entry.images), marks(entry, false, held))) };
}
