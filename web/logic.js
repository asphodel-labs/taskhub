// What the page shows, without access to the page itself. Times are Unix milliseconds of the server's clock.

const minute = 60_000;
const day = 24 * 60 * minute;

const stages = {
  analyzing: 'Analyzing', planning: 'Planning', implementing: 'Implementing',
  reviewing: 'In review', finalizing: 'Finalizing', waiting: 'Waiting',
};

// The order of the filter buttons.
const labels = { needs: 'Needs you', queued: 'Queued', starting: 'Starting', working: 'Working', ...stages, lost: 'Session closed', snoozed: 'Snoozed' };

const closed = (task) => task.state === 'done' || task.state === 'moved';

/** Says whether a task belongs to the list of finished ones. One that needs the user stays with the open ones. */
export const isDone = (task) => closed(task) && !task.needs_you;

/** Says whether the user does not want to see an open task now. */
export const isSnoozed = (task, now) => task.snoozed_until > now && !isDone(task);

/** Returns the times until which a task can be snoozed. */
export function snoozeTimes(now) {
  const morning = (days) => {
    const date = new Date(now);
    date.setDate(date.getDate() + days);
    return date.setHours(9, 0, 0, 0);
  };
  const toMonday = (8 - new Date(now).getDay()) % 7 || 7;
  return [{ label: 'For 1 hour', until: now + 60 * minute }, { label: 'For 4 hours', until: now + 4 * 60 * minute }, { label: 'Until tomorrow 09:00', until: morning(1) },
    ...(toMonday > 1 ? [{ label: 'Until Monday 09:00', until: morning(toMonday) }] : [])];
}

/** Turns markdown into one line of text, without code blocks and tables. */
export function plain(text) {
  return text.replace(/```[^]*?```/g, ' ').replace(/^\s*\|.*$/gm, '').replace(/\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/\*\*|`/g, '').replace(/^\s*#+\s+/gm, '').replace(/^\s*[-*]\s+/gm, '· ').replace(/\s+/g, ' ').trim();
}

/** Returns what a row says about a task. key is the filter that finds it, mark the name of an icon. */
export function status(task, now) {
  if (isSnoozed(task, now)) {
    const { label, text } = status({ ...task, snoozed_until: 0 }, now);
    return { key: 'snoozed', mark: 'wait', label: labels.snoozed, text: [`Until ${dayAndClock(task.snoozed_until, now)}`, label, text].filter(Boolean).join(' · ') };
  }
  if (task.needs_you) {
    return { key: 'needs', mark: 'ask', ...need(task, now) };
  }
  switch (task.state) {
    case 'new':
      return { key: 'queued', mark: 'wait', label: labels.queued, text: 'Waits for a free session' };
    case 'opening':
      return { key: 'starting', mark: 'start', label: labels.starting, text: 'A session with an agent opens' };
    case 'lost':
      return { key: 'lost', mark: 'gone', label: labels.lost, text: 'It ended before a result' };
    case 'moved':
      return { key: 'moved', mark: 'gone', label: 'Moved', text: 'Another session has taken over this work' };
    case 'done':
      return { key: task.result_kind, mark: task.result_kind === 'bad' ? 'bad' : 'good', label: resultLabel(task.result_kind), text: plain(task.result) };
  }
  const key = task.stage || 'working';
  return { key, mark: key === 'waiting' ? 'wait' : 'work', label: labels[key], text: key === 'waiting' ? waitText(task, now) : step(task) };
}

/** Says until when a task waits, if the agent gave a time that has not come yet, and for what. */
function waitText({ wait_until: until, phrase }, now) {
  return until > now ? `Until ${dayAndClock(until, now)} · ${phrase}` : phrase;
}

export function dayAndClock(at, now) {
  const next = new Date(now);
  next.setDate(next.getDate() + 1);
  const date = new Date(at).toDateString();
  const day = date === new Date(now).toDateString() ? '' : date === next.toDateString() ? 'tomorrow '
    : `${new Date(at).toLocaleDateString('en', { weekday: 'short', day: 'numeric', month: 'short' })} `;
  return day + clock(at);
}

/** Returns the labels in the row of a finished task: whether its agent marked it as done, and what is left to do. A session
 * stays open until the result is confirmed, so it is not left over before. */
export function leftovers(task) {
  if (task.state !== 'done') {
    return [];
  }
  const { branch, run, worktrees = [] } = task;
  return [task.done_by_agent && { text: 'Done by agent', tone: 'plain', title: 'The agent marked this task as done, without your click on Done' },
    branch?.place === 'unmerged' && { text: 'Not merged', tone: 'needs', title: branchText(branch) },
    branch?.place === 'merged' && { text: 'Merged, not pushed', tone: 'working', title: branchText(branch) },
    worktrees.length > 0 && { text: 'Worktree kept', tone: 'plain', title: worktreeText(worktrees) },
    run?.session && !task.to_check && { text: 'Session open', tone: 'plain', title: 'The session of the agent is still open' }].filter(Boolean);
}

function branchText({ name, place, missing }) {
  return place === 'merged' ? 'The work is in the local main branch, but not on origin.'
    : `${several(missing, 'commit')} of the branch ${name} ${missing === 1 ? 'is' : 'are'} not in the main branch.`;
}

const worktreeText = (worktrees) => worktrees.map(({ path, reason }) => `The worktree ${path} was kept: ${reason}.`).join(' ');

function need(task, now) {
  const [question] = task.questions;
  if (question) {
    const text = plain(question.text);
    const left = countdown(question, now);
    return { label: question.source === 'permission' && !question.second ? 'Needs your permission' : question.document || question.review ? 'Needs your review' : 'Needs your answer', text: left ? `${left} · ${text}` : text };
  }
  if (task.offers.length > 0) {
    return { label: 'Needs your approval', text: plain(task.offers[0].text) };
  }
  return { label: `Check: ${resultLabel(task.result_kind).toLowerCase()}`, text: plain(task.result) };
}

/** Says whether the agent of a task can hear of changes in its pull request. After Done it does not. */
export const canFollow = (task) => task.follows && (!isDone(task) || task.to_check);

/** Says when autopilot answers a question, or '' if it does not. */
export function countdown(question, now) {
  if (!question.auto_at) {
    return '';
  }
  const seconds = Math.ceil((question.auto_at - now) / 1000);
  return seconds > 0 ? `Autopilot answers in ${seconds}s` : 'Autopilot answers now';
}

function step(task) {
  const count = task.steps.length;
  if (count === 0) {
    return task.phrase;
  }
  if (task.steps_done === count) {
    return [`All ${count} steps done`, task.phrase].filter(Boolean).join(' · ');
  }
  return `Step ${task.steps_done + 1} of ${count} · ${task.steps[task.steps_done]}`;
}

export const resultLabel = (kind) => ({ good: 'Completed', bad: 'Failed', answer: 'Answered' })[kind] ?? 'Result';

/** Returns the buttons above the list: one for each state that a found task has, and the chosen one also without a task.
 * forms is the number of new tasks that wait for the user. */
export function filters(tasks, now, chosen, search = '', forms = 0) {
  const counts = new Map(forms > 0 ? [['needs', forms]] : []);
  for (const task of tasks.filter((one) => matches(one, search, now))) {
    const { key } = status(task, now);
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return Object.entries(labels).filter(([key]) => counts.has(key) || key === chosen)
    .map(([key, label]) => ({ key, label, count: counts.get(key) ?? 0 }));
}

/** Says whether a task has every word of a search. "#12" finds only task 12. */
export function matches(task, search, now) {
  const { label, text } = status(task, now);
  const all = [task.title, task.project, label, text, task.phrase, task.review ? 'Review' : '', ...leftovers(task).map((left) => left.text)].join('\n').toLowerCase();
  return search.toLowerCase().split(/\s+/).filter(Boolean)
    .every((word) => (/^#\d+$/.test(word) ? word === `#${task.id}` : all.includes(word)));
}

// The choices of the filter for reviews.
export const reviewKinds = { '': 'All tasks', only: 'Only reviews', none: 'No reviews' };

/** Says whether the filter for reviews keeps a task. */
export const keepsKind = (task, kind) => !kind || task.review === (kind === 'only');

/** Says whether the choice of a project in Done keeps a task. The choice is '' or 'split' for all projects, or "in:" and the name of one. */
export const keepsProject = (task, choice) => !choice.startsWith('in:') || task.project === choice.slice(3);

/** Returns the choices of a project in Done as [value, label]. A chosen project stays, so that the user can take it back. */
export function projectChoices(tasks, choice) {
  const counts = new Map(choice.startsWith('in:') ? [[choice.slice(3), 0]] : []);
  for (const { project } of tasks) {
    counts.set(project, (counts.get(project) ?? 0) + 1);
  }
  return [['', 'All projects'], ['split', 'Split by project'],
    ...[...counts].sort(([a], [b]) => a.localeCompare(b)).map(([project, count]) => [`in:${project}`, `${project} (${count})`])];
}

/** Returns the forms of new tasks that the list shows. */
export const findForms = (forms, filter, search) => (filter && filter !== 'needs' ? [] : forms.filter((form) => {
  const all = [form.title, form.project, form.description].join('\n').toLowerCase();
  return search.toLowerCase().split(/\s+/).filter(Boolean).every((word) => all.includes(word));
}));

/** Groups tasks by project, both in an order that does not change while the agents work. */
export function groups(tasks) {
  const found = new Map();
  for (const task of [...tasks].sort((a, b) => a.id - b.id)) {
    found.set(task.project, [...(found.get(task.project) ?? []), task]);
  }
  return [...found].map(([project, list]) => ({ project, tasks: list })).sort((a, b) => a.project.localeCompare(b.project));
}

/** Groups done tasks by project, the project and the task that became done last first. */
export function doneGroups(tasks) {
  const found = new Map();
  for (const task of byEnd(tasks)) {
    found.set(task.project, [...(found.get(task.project) ?? []), task]);
  }
  return [...found].map(([project, list]) => ({ project, tasks: list }));
}

/** Chooses one of n colours for a project, always the same one. */
export function colorOf(project, n) {
  let sum = 0;
  for (const char of project) {
    sum = (sum * 31 + char.codePointAt(0)) % 9973;
  }
  return sum % n;
}

// Time that has passed since the server read the state counts as waiting while the task waits.
const waitedSince = (task, now, readAt) => (task.questions.length > 0 || task.closed_at ? Math.max(0, now - readAt) : 0);

/** Returns how long the agent has worked on a task. readAt is when the server read the state. */
export function worked(task, now, readAt) {
  if (task.finished_at) {
    return Math.max(0, task.finished_at - task.created_at - task.waited_ms);
  }
  return Math.max(0, now - task.created_at - task.waited_ms - waitedSince(task, now, readAt));
}

/** Returns the share of the work that is done, from 0 to 1, or null if the agent has told nothing about it. */
export function progress(task, now, readAt, correction) {
  if (task.left_min === null) {
    return task.steps.length > 0 ? task.steps_done / task.steps.length : null;
  }
  const done = worked(task, now, readAt);
  const since = Math.max(0, now - task.left_at - task.left_waited_ms - waitedSince(task, now, readAt));
  const left = Math.max(0, task.left_min * minute * correction - since);
  return done + left === 0 ? 0 : Math.min(0.95, done / (done + left));
}

/** Keeps the bar from moving back, unless the agent reports more minutes than before. last is the earlier
 * result for this task, if there is one. */
export function steady(last, task, share) {
  if (last && share !== null && last.share > share && last.left !== null && task.left_min !== null && task.left_min <= last.left) {
    share = last.share;
  }
  return { share, left: task.left_min };
}

/** Writes a time span: "<1m", "45m", "2h 11m", "1d 3h". */
export function duration(ms) {
  const minutes = Math.floor(ms / minute);
  if (minutes < 1) {
    return '<1m';
  }
  const hours = Math.floor(minutes / 60);
  if (hours < 1) {
    return `${minutes}m`;
  }
  return hours < 24 ? `${hours}h ${minutes % 60}m` : `${Math.floor(hours / 24)}d ${hours % 24}h`;
}

/** Writes the time of day of this computer. */
export function clock(at) {
  const time = new Date(at);
  return [time.getHours(), time.getMinutes()].map((n) => String(n).padStart(2, '0')).join(':');
}

/** Returns the entries of the last day, the oldest first: what has started, who asks and what is finished.
 * Stages and steps are left out: the rows show the last ones. */
export function journal(state, now) {
  const tasks = new Map(state.tasks.map((task) => [task.id, task]));
  const entries = state.tasks.filter((task) => task.created_at >= now - day)
    .map((task) => ({ key: `t${task.id}`, at: task.created_at, kind: 'started', label: 'Started', text: '', task }));
  for (const entry of state.journal) {
    const task = tasks.get(entry.task) ?? { id: entry.task, title: '', project: '' };
    const shown = describe(entry, task);
    if (shown && entry.at >= now - day) {
      entries.push({ key: `m${entry.id}`, at: entry.at, text: plain(entry.text), task, ...shown });
    }
  }
  return entries.sort((a, b) => a.at - b.at);
}

function describe(entry, task) {
  switch (entry.kind) {
    case 'question':
      return { kind: 'asks', label: 'Asks' };
    case 'result': // the task has only the kind of its last result
      return { kind: 'result', label: task.result === entry.text ? resultLabel(task.result_kind) : 'Result', bad: task.result === entry.text && task.result_kind === 'bad' };
    case 'note':
      return { kind: 'note', label: 'Note' };
    case 'answer':
      return entry.author === 'autopilot' ? { kind: 'note', label: autopilotLabel(entry.not_sent) } : null;
  }
  return null;
}

/** The label of an answer of autopilot. */
export const autopilotLabel = (notSent) => (notSent ? 'Autopilot’s answer, not sent' : 'Autopilot answered');

/** Counts the tasks for the line above the journal. */
export function summary(state, now) {
  const open = state.tasks.filter((task) => !isDone(task));
  const count = (...keys) => open.filter((task) => keys.includes(status(task, now).key)).length;
  const waiting = count('waiting');
  const lost = count('lost');
  const needs = count('needs');
  const snoozed = count('snoozed');
  const parts = [
    [open.length - waiting - lost - needs - snoozed, 'at work'], [waiting, 'waiting'], [needs, needs === 1 ? 'needs you' : 'need you'],
    [state.forms.length, 'to submit'], [lost, 'without a session'], [snoozed, 'snoozed'], [state.tasks.filter((task) => task.state === 'done' && !task.to_check && isRecent(task, now)).length, 'finished'],
  ];
  return parts.filter(([n]) => n > 0).map(([n, what]) => `${n} ${what}`).join(' · ') || 'Nothing has happened yet';
}

// --- the last day ---

/** Says whether a tab shows the last day: Stats always, Tasks instead of the journal when nothing is open. */
export const hasDay = (tab, state, now) => tab === 'stats' || tab === 'tasks' && state.forms.length === 0 && state.tasks.every((task) => isDone(task) || isSnoozed(task, now));

/** Names a day in a sentence and as a title. */
function dayName(at, now) {
  const date = new Date(at).toDateString();
  const before = new Date(now);
  before.setDate(before.getDate() - 1);
  if (date === new Date(now).toDateString()) {
    return { inText: 'today', title: 'Today' };
  }
  if (date === before.toDateString()) {
    return { inText: 'yesterday', title: 'Yesterday' };
  }
  const title = new Date(at).toLocaleDateString('en', { weekday: 'long', day: 'numeric', month: 'long' });
  return { inText: `on ${title}`, title };
}

/** Prepares the last day for the page: its numbers, the work by project, the stages and the changes in the code. */
export function lastDay({ from, ended_at: ended, done, failed, spans, code }, now) {
  const day = dayName(from, now);
  const tasks = new Map();
  for (const span of spans) {
    const task = tasks.get(span.task) ?? { id: span.task, title: span.title, project: span.project, ms: 0, parts: [] };
    tasks.set(span.task, task);
    task.ms += span.to - span.from;
    const last = task.parts.at(-1);
    if (last?.to === span.from) { // only the stage is another one
      last.to = span.to;
    } else {
      task.parts.push({ from: span.from, to: span.to });
    }
  }
  const list = [...tasks.values()];
  const total = list.reduce((sum, { ms }) => sum + ms, 0);
  return {
    line: `the last task ended ${duration(now - ended)} ago`, day: day.title,
    numbers: [[String(done), `done ${day.inText}${failed > 0 ? `, ${failed} failed` : ''}`], [duration(total), 'of work'],
      [duration(Math.max(0, ...list.map(({ ms }) => ms))), 'the longest task'], [String(atOnce(list.flatMap(({ parts }) => parts))), 'at once at most']],
    ...timeline(from, list), stages: shares(spans, total), code: codeBars(code),
  };
}

/** Returns how full the hub is now, as numbers for Stats. sessions is null if agterm gave no answer. */
export function fullness({ sessions, max_sessions: limit }, tasks) {
  const queued = tasks.filter(({ state }) => state === 'new').length;
  return [[sessions === null ? '?' : String(sessions), sessions === 1 ? 'open session' : 'open sessions'], [String(limit), 'session limit'],
    [String(queued), queued === 1 ? 'queued task' : 'queued tasks']];
}

/** Returns how many periods there are at the same time at most. */
function atOnce(periods) {
  let count = 0;
  let most = 0;
  for (const [, change] of periods.flatMap(({ from, to }) => [[from, 1], [to, -1]]).sort((a, b) => a[0] - b[0] || a[1] - b[1])) {
    count += change;
    most = Math.max(most, count);
  }
  return most;
}

/** Places the work between two full hours. Tasks of a project that overlap get lanes of their own. Places are in
 * percent of the width. */
function timeline(midnight, tasks) {
  if (tasks.length === 0) {
    return { hours: [], projects: [] };
  }
  const at = (hour) => new Date(midnight).setHours(hour); // also right on a day with 23 or 25 hours
  const parts = tasks.flatMap((task) => task.parts);
  const first = new Date(Math.min(...parts.map(({ from }) => from))).getHours();
  const end = Math.max(...parts.map(({ to }) => to));
  let last = first + 1;
  while (last < 24 && at(last) < end) {
    last += 1;
  }
  const step = [1, 2, 3, 4].find((n) => Math.ceil(last / n) - Math.floor(first / n) <= 6);
  const start = Math.floor(first / step) * step;
  const stop = Math.ceil(last / step) * step;
  const place = (time) => ((time - at(start)) / (at(stop) - at(start))) * 100;
  const hours = [];
  for (let hour = start; hour <= stop; hour += step) {
    hours.push({ label: `${String(hour).padStart(2, '0')}:00`, place: place(at(hour)) });
  }
  const projects = groups(tasks).map(({ project, tasks: list }) => {
    const lanes = [];
    for (const task of [...list].sort((a, b) => a.parts[0].from - b.parts[0].from)) {
      let lane = lanes.find((other) => other.at(-1).parts.at(-1).to <= task.parts[0].from);
      if (!lane) {
        lane = [];
        lanes.push(lane);
      }
      lane.push(task);
    }
    return { project, lanes: lanes.map((lane) => lane.flatMap(({ id, title, ms, parts: own }) => own.map(({ from, to }) => ({
      id, place: place(from), size: place(to) - place(from), label: `#${id} ${title}, ${clock(from)}–${clock(to)}, ${duration(ms)} of work` })))) };
  });
  return { hours, projects };
}

/** Returns the share of each stage in the work, in the order of the stages. */
function shares(spans, total) {
  return ['', ...Object.keys(stages)].map((stage) => {
    const share = spans.filter((span) => (stages[span.stage] ? span.stage : '') === stage).reduce((sum, { from, to }) => sum + to - from, 0) / total * 100;
    return { key: stage || 'starting', label: stage ? stages[stage] : labels.starting, share };
  }).filter(({ share }) => share > 0).map((part) => ({ ...part, percent: part.share < 1 ? '<1 %' : `${Math.round(part.share)} %` }));
}

/** Sorts the projects by the size of their changes. The bars are in percent of the largest one. */
function codeBars(code) {
  const size = ({ added, removed }) => added + removed;
  const largest = Math.max(1, ...code.map(size));
  const lines = (n) => n.toLocaleString('en');
  return [...code].sort((a, b) => size(b) - size(a) || a.project.localeCompare(b.project)).map((c) => ({ project: c.project, failed: c.failed,
    commits: several(c.commits, 'commit'), lines: `+${lines(c.added)} −${lines(c.removed)}`, added: c.added / largest * 100, removed: c.removed / largest * 100 }));
}

// --- one task ---

/** Returns the question that the user's own words answer, or null. A permission request has only its options. */
export const openQuestion = (task) => task.questions.find(({ source }) => source !== 'permission') ?? null;

/** Returns one option of a question as the card shows it. scope says how far "don't ask again" goes. */
export function option(question, index) {
  const text = question.options[index];
  const recommended = index === question.recommended;
  if (recommended) {
    return { text: text.replace(/\s*\(Recommended\)$/, ''), recommended, scope: '' };
  }
  const [, what, where] = question.source === 'permission' ? /^(.*) \((this session|this repository)\)$/s.exec(text) ?? [] : [];
  return what ? { text: what, recommended, scope: where === 'this session' ? 'until this session ends' : 'saved for this repository' } : { text, recommended, scope: '' };
}

/** Splits a permission request, or a question of the second agent, into its first line and the rest, or returns null for
 * a text in markdown. Markdown would change characters of a command. */
export function request(text) {
  if (!text.startsWith('Claude wants to ') && !text.startsWith('The second agent asks:\n')) {
    return null;
  }
  const end = text.indexOf('\n');
  return end < 0 ? { head: text, detail: '' } : { head: text.slice(0, end), detail: text.slice(end + 1) };
}

// --- keys ---

const arrows = { KeyH: 'ArrowLeft', KeyJ: 'ArrowDown', KeyK: 'ArrowUp', KeyL: 'ArrowRight' };
const special = ['Enter', 'Escape', 'Tab', 'Home', 'End', 'PageUp', 'PageDown', ...Object.values(arrows)];
const signs = { 'Semicolon+': ':', 'Slash+': '?', Slash: '/', BracketLeft: '[', BracketRight: ']' };

/** Names a key by its place on a US keyboard, so that the letters are the same with each layout. hjkl are the arrows, "^d"
 * is Ctrl+D, and a sign is also where the layout types it. In a field only the keys that can leave it have a name. '' is
 * a key that means nothing to the page. */
export function keyOf({ key, code, ctrlKey, metaKey, altKey, shiftKey }, inField) {
  if (inField) {
    return ctrlKey || metaKey || altKey ? '' : key === 'Tab' && shiftKey ? 'Shift+Tab' : ['Tab', 'Escape'].includes(key) ? key : '';
  }
  const isSign = Object.values(signs).includes(key);
  if (metaKey || altKey && !isSign) {
    return '';
  }
  const [, letter] = /^Key([A-Z])$/.exec(code) ?? [];
  if (ctrlKey) {
    return letter && !shiftKey ? `^${letter.toLowerCase()}` : '';
  }
  if (isSign) {
    return key;
  }
  if (special.includes(key)) {
    return !shiftKey ? key : key === 'Tab' ? 'Shift+Tab' : '';
  }
  if (letter) {
    return shiftKey ? letter : arrows[code] ?? letter.toLowerCase();
  }
  return key === ' ' && !shiftKey ? ' ' : signs[shiftKey ? `${code}+` : code] ?? '';
}

/** Says where a key goes from the text box: 'side', 'list', or '' if it stays. isListed says that the list of skills is
 * open: Esc closes only that. picks says that it has a skill, which Tab takes. isFixed is a box that takes no text now. */
export function leaveBox(key, { isListed, picks, isFixed }) {
  if (key === 'Escape') {
    return isListed ? '' : 'side';
  }
  return picks ? '' : key === 'Shift+Tab' ? 'list' : key === 'Tab' && !isFixed ? 'side' : '';
}

/** Says whether a key goes away from a question. Autopilot may go on with it then. i can also go to
 * the field of a question in a document: what goes there takes the question over. */
export const isLeaving = (key) => ['ArrowLeft', '[', ']', 'Tab', 'Shift+Tab', 'Escape', ' ', ':', '?', '/', '^f', '^n', 'i'].includes(key);

/** Returns the text of the button that marks a draft as ready or makes a pull request a draft. */
export const draftLabel = (draft, changing) => (draft ? changing ? 'Marking ready…' : 'Mark ready' : changing ? 'Making draft…' : 'Make draft');

/** Returns what Enter does on an answer: 'pick', 'send' if it is picked already, or '' while the key is held down: it must
 * not pick and send. */
export const enterOn = (repeat, at, picked) => (repeat ? '' : at === picked ? 'send' : 'pick');

/** Returns the row that ] (step 1) or [ (step -1) opens. rows has a name for what each row of the list opens, and the same
 * thing can have several. An open thing that the list does not show has no place in it. */
export function nextRow(rows, open, step) {
  const names = [...new Set(rows)];
  const at = names.indexOf(open);
  return names.at(at < 0 ? (step > 0 ? 0 : -1) : (at + step) % names.length) ?? null;
}

/** Returns the place of a row after the list was drawn again: its own, or the one of the row that is there now. */
export function keepRow(keys, key, at) {
  const found = keys.indexOf(key);
  return found >= 0 ? found : Math.min(at, keys.length - 1);
}

/** Returns the next thing that waits for the user after the open one, as {form} or {task}, or null. */
export function nextNeed(tasks, forms, open, now) {
  const all = [...forms.map(({ id }) => ({ form: id })), ...groups(tasks.filter((task) => task.needs_you && !isSnoozed(task, now))).flatMap((group) => group.tasks.map(({ id }) => ({ task: id })))];
  const at = all.findIndex(({ form, task }) => (form ? open.form === form : open.task === task));
  return all[(at + 1) % all.length] ?? null;
}

/** Returns the position of the option that ⌥1 to ⌥9 names, or -1. The typed character depends on the keyboard. */
export function optionDigit({ code, altKey, ctrlKey, metaKey, shiftKey }) {
  const digit = altKey && !ctrlKey && !metaKey && !shiftKey ? /^Digit([1-9])$/.exec(code) : null;
  return digit ? Number(digit[1]) - 1 : -1;
}

/** Returns the question whose options ⌥1 to ⌥9 pick, or null: the only open one, or the one whose card has the focus.
 * focused is its number, or 0. If there are several, the user may look at another one than the page would choose. */
export const keyTarget = (questions, focused) => (questions.length === 1 ? questions[0] : questions.find(({ id }) => id === focused) ?? null);

/** Returns what ⌥1 to ⌥9 picks: {id, index} of the question and its option, or null. */
export function keyPick(event, questions, focused) {
  const index = optionDigit(event);
  const target = keyTarget(questions, focused);
  return target && index >= 0 && index < target.options.length ? { id: target.id, index } : null;
}

/** Says whether the user must take a question over before going on with it: autopilot could answer it now or later,
 * also if it does not count down yet. */
export const mustHold = ({ source, recommended, held }) => source === 'need' && recommended !== null && !held;

/** Returns the number of the question that a text is for: the one that the page showed when it was begun, 0 for none.
 * began is what is known about it so far, open is the question that the page shows now, or null, also while the task is
 * not here yet: a question that comes later is not the one that the user wrote for. An empty text is for nothing yet. */
export const aim = (text, began, open) => (text.trim() === '' ? undefined : began ?? open?.id ?? 0);

/** Warns before a text goes to another question than the one it was written for. Numbers are questions, 0 is none. */
export function moved(from, to) {
  if (from === to) {
    return '';
  }
  if (to === 0) {
    return 'The question is no longer open. Send again to give your text to the agent as a new message.';
  }
  return from === 0 ? 'The agent asks something now. Send again if your text answers it.'
    : 'The agent asks something else now. Read it, change your text if needed, and send again.';
}

/** Says what a failed click or text means and what to do. An error without a status is one without an answer; for a
 * text see unsure. unsaved is from saveNotes. */
export function refusal({ status, message, noRoom, unsaved }, isText) {
  const reason = message.charAt(0).toUpperCase() + message.slice(1);
  if (noRoom) {
    return `${reason}, so it was not sent. Your text is still here. Decide first about other texts that may have arrived, or make this one shorter.`;
  }
  if (unsaved) {
    return `Your notes on the document could not be saved (${message}), so nothing was sent.${isText ? ' Your text is still here.' : ''} Try it again.`;
  }
  if (!status) {
    return `No answer from the hub (${message}). Look at the task before you try again: the click may have counted.`;
  }
  const rest = isText ? 'Your text is still here.' : 'Nothing was changed.';
  if (status === 409) {
    return `${reason}. ${rest} The page shows the new state now.`;
  }
  if (status === 400) {
    return `${reason}. ${rest}${isText ? ' Change it and send it again.' : ''}`;
  }
  return isText ? `${reason}. ${rest}` : `${reason}.`;
}

/** Says that a text may have arrived, and what to do. why is empty after a reload of the page. */
export const unsure = (why) => `The hub did not confirm this text${why ? ` (${why})` : ''}, so it may have arrived. “Send again” repeats exactly this text, and the hub takes it only once.`;

/** Returns the entries of a conversation. The card of an open question stands for its entry, and a finished step
 * gets its place in the plan. */
export function conversation(messages, task) {
  const open = new Set(task.questions.map(({ id }) => id));
  const used = new Map();
  return messages.filter((entry) => !(isAsked(entry) && open.has(entry.question))).map((entry) => {
    if (entry.kind !== 'step') {
      return entry;
    }
    const at = task.steps.indexOf(entry.text, used.get(entry.text) ?? 0); // two steps can have the same text
    if (at >= 0) {
      used.set(entry.text, at + 1);
    }
    return { ...entry, count: at < 0 ? '' : `${at + 1} of ${task.steps.length}` };
  });
}

/** Puts all notes with which the hub tells an agent about other tasks together, also if something else is between them:
 * the first one gets all of them as notes. One that waits for a decision of the user stays an entry of its own. */
export function foldNotes(entries) {
  const list = [];
  let first = null;
  for (const entry of entries) {
    const isNote = entry.kind === 'note' && entry.author === 'system' && entry.recipient === 'task' && entry.state !== 'uncertain' && entry.text.startsWith('Task #');
    if (!isNote) {
      list.push(entry);
    } else if (first) {
      first.notes.push(entry);
    } else {
      first = { ...entry, notes: [entry] };
      list.push(first);
    }
  }
  return list;
}

/** Returns the line that stands for such notes. */
export function notesLine(notes) {
  const waiting = notes.filter(({ state }) => state === 'queued').length;
  const read = waiting === 0 ? '' : waiting === notes.length ? ' (not read yet)' : ` (${waiting} not read yet)`;
  return `The hub told the agent that ${notes.length === 1 ? 'another task has' : `${notes.length} other tasks have`} started${read}`;
}

/** Says whether an entry is a question to the user. The router's question to an agent is none. */
export const isAsked = (entry) => entry.kind === 'question' && entry.recipient === 'user';

/** Splits "implementing: phrase" of an entry about a stage. */
export function stageOf(text) {
  const [, name, phrase] = /^(\w+)(?:: (.*))?$/s.exec(text) ?? [];
  return { name, label: stages[name] ?? 'Working', phrase: phrase ?? '' };
}

/** Returns the line below the title of a task. queued is how many texts of the user wait for its next session. */
export function headline(task, queued, now) {
  if (isSnoozed(task, now)) {
    return `Snoozed until ${dayAndClock(task.snoozed_until, now)}. The agent goes on. The task comes back earlier if you answer it or write to it here.`;
  }
  switch (task.state) {
    case 'lost': {
      const wait = queued === 0 ? 'Start again, or write below what to do next.'
        : `${queued === 1 ? 'A text of yours waits' : `${queued} texts of yours wait`}: Start again opens a new session that gets ${queued === 1 ? 'it' : 'them'}.`;
      return `The session ended before a result. ${wait}`;
    }
    case 'moved':
      return 'Another session has taken over this work.';
    case 'done':
      return `${resultLabel(task.result_kind)}. ${task.branch ? `${branchText(task.branch)} ` : ''}${task.worktrees?.length > 0 ? `${worktreeText(task.worktrees)} ` : ''}Write below to continue under the same number.`;
    case 'new':
      return 'The task waits for a free session. It starts by itself when the hub has fewer open sessions than max_sessions in its config. To make room, click Done on finished tasks or close sessions.';
    case 'opening':
      return 'A session with an agent opens.';
  }
  if (task.stage === 'waiting' && task.wait_until > now && !task.needs_you) {
    return `${waitText(task, now)}. You need to do nothing: the hub wakes the agent then.`;
  }
  if (task.stage === 'waiting' && !task.wait_until && !task.needs_you && task.run?.turn !== 'busy' && task.review && task.reviewed && task.reviewed.state !== 'MERGED') {
    return `${task.phrase || 'The review waits'}. ${task.follow ? 'You need to do nothing: the hub wakes the agent when there is something new in the pull request.'
      : 'Follow PR is off, so nothing wakes the agent: switch it on, or write below.'}`;
  }
  return step(task) || 'The agent works.';
}

/** Returns which buttons a task has. ask is the question before Close, '' if nothing can be lost. */
export function buttons(task) {
  const { state, turn, session } = task.run;
  const busy = state === 'active' && turn === 'busy';
  let ask = '';
  if (task.state === 'running') {
    ask = `${busy ? 'The agent is at work.' : 'The task has no result yet.'} Closing the session ends its work, and the task becomes “${labels.lost}”. The conversation stays, and Start again opens a new session.`;
  } else if (busy) {
    ask = 'The agent is at work again. Closing the session ends this work.';
  }
  return { open: session, stop: busy, restart: task.state === 'lost' && state === 'ended', close: session && state !== 'starting', ask };
}

/** Returns the entry of a menu that a key moves to, or -1. at is the entry with the focus, or -1. */
export function menuMove(key, at, count) {
  switch (key) {
    case 'ArrowDown':
      return (at + 1) % count;
    case 'ArrowUp':
      return at <= 0 ? count - 1 : at - 1;
    case 'Home':
      return 0;
    case 'End':
      return count - 1;
  }
  return -1;
}

/** Returns where a menu begins on one axis, so that all of it is in the window: at the pointer if there is room. */
export const menuStart = (pointer, size, room) => Math.max(0, Math.min(pointer, room - size));

/** Says when the agent has last told something, or 0. */
export const reportedAt = (messages) => messages.findLast(({ author, recipient }) => author === 'agent' && recipient === 'user')?.at ?? 0;

// --- the document of a question ---

// A note with a question is the answer to that question of the agent in the document, counted from 1.
const sameLines = (a, b) => a.from === b.from && a.to === b.to && (a.question ?? 0) === (b.question ?? 0);

export const noteAt = (notes, lines) => notes.find((note) => sameLines(note, lines)) ?? null;

/** Returns the notes, in the order of the file, with this one in place of the one on the same lines. Without a text the
 * note is deleted. A note on the whole file has the lines 0 to 0. */
export function setNote(notes, { from, to, text, question }) {
  const note = { from, to, text, ...(question ? { question } : {}) };
  const rest = notes.filter((one) => !sameLines(one, note));
  return (text.trim() === '' ? rest : [...rest, note]).sort((a, b) => a.from - b.from || a.to - b.to || (a.question ?? 0) - (b.question ?? 0));
}

/** Returns the answer to a question in the document: picked is the position of its option, or -1, and words are the
 * user's own. question has its number. */
export function answerAt(notes, question) {
  const text = noteAt(notes, question)?.text ?? '';
  const picked = question.options.findIndex((_, index) => option(question, index).text === text.trim());
  return { picked, words: picked < 0 ? text : '' };
}

/** Returns the text of the answer after a click on an option. One that is picked already is taken back. */
export const pickedText = (notes, question, index) => (answerAt(notes, question).picked === index ? '' : option(question, index).text);

/** Returns the position of the first question in a document without an answer, or -1. */
export const firstOpen = (questions, notes) => questions.findIndex((question, index) => !noteAt(notes, { ...question, question: index + 1 }));

/** Says whether the page must read the document of an open question for its card: it has questions, and the page does not
 * know them yet or another page has changed the notes. What this page has not saved yet goes first. known is what the page
 * has read, with saves from the question as it was then. takeNotes adds the page's own saves to it. The questions in a
 * review of agterm have no document. */
export const mustRead = ({ asked, saves, review }, known, unsaved) => !review && asked > 0 && (!known || known.saves !== saves && !unsaved);

/** Returns the button that sends what the user has done in a question's card: {label, action, disabled}. written is the
 * number of answers and notes on the document, picked the picked answer to the question itself, or -1. */
export function sendButton({ asked, picked, written, sending }) {
  const notes = asked > 0 && picked < 0;
  return { label: sending ? 'Sending…' : notes ? 'Send answers' : 'Send reply', action: notes ? 'send-notes' : 'reply', disabled: sending || picked < 0 && !(notes && written > 0) };
}

/** Returns what the keys do in a question's card. asked is the number of questions about lines in it, options the number of
 * answers to the question itself. Only one of these is sent with Enter. */
export function keyHint(asked, options) {
  if (asked === 0) {
    return 'j k move · ↵ picks, and sends the picked answer';
  }
  return `j k move · ↵ picks or writes an answer${options > 0 ? ' · a second ↵ sends only one to the whole document' : ''}`;
}

/** Returns the position of the block that a question stands below: the last one that starts before the end of its lines.
 * The first block is for the whole file and has the lines 0 to 0. */
export const blockOf = (blocks, { to }) => blocks.findLastIndex(({ from }) => from <= to);

export const linesOf = ({ from, to }) => (from === 0 ? 'Whole file' : from === to ? `Line ${from}` : `Lines ${from}-${to}`);

/** Returns notes as text, for a page that cannot ask its hub for it any more. */
export const notesText = ({ name, notes }) => [`Notes on ${name}:`, ...notes.map((note) => `## ${linesOf(note).toLowerCase()}${note.question ? `, answer to question ${note.question}` : ''}\n${note.text.trim()}`)].join('\n\n');

/** Returns the number of notes on a question's document, and of answers to the questions in it. */
export const countNotes = (notes) => {
  const replied = notes.filter(({ question }) => question).length;
  return { notes: notes.length - replied, replied };
};

/** Says how much the user has written on a document with so many questions, or returns ''. */
export const countLine = (asked, { notes, replied }) => [asked > 0 && `${replied} of ${several(asked, 'question')} answered`, notes > 0 && several(notes, 'note')].filter(Boolean).join(' · ');

/** Is countLine for a question's card. draft has the notes that the hub may not have yet, or is null. */
export const noteLine = (question, draft) => countLine(question.asked, draft ? countNotes(draft.text.notes) : question);

/** Returns what a page needs to save the notes on a document that it opens, see NotesSave in the hub: the notes of the hub,
 * or the draft that the hub may not have yet. */
export const pageNotes = (notes, draft) => {
  const { page, number, seen, was, notes: mine } = draft?.text ?? { page: crypto.randomUUID(), number: 0, seen: 0, was: notes, notes };
  return { page, number, seen, was, notes: mine };
};

/** Takes over all notes that the hub has after it has saved those of the page. sent is what the page has saved. Returns
 * whether another page has changed some. saves of the hub is the sum of the last number of each page, so it has grown by
 * what this page has added to its own. If another page has saved too, it has grown by more, and mustRead says so. */
export function takeNotes(review, sent, notes) {
  Object.assign(review, { was: notes, saves: review.saves + sent.number - review.seen, seen: sent.number, notes });
  return JSON.stringify(notes) !== JSON.stringify(sent.notes);
}

/** Returns what Esc brings back in the field of a note, after the hub has given text as the note: that text without the
 * user's own words below it. typed is what the field has, before what Esc would have brought back until now. */
export function textBefore(text, typed, before) {
  const own = `\n\n${typed}`;
  return typed !== before && text.endsWith(own) ? text.slice(0, -own.length) : text;
}

/** Says that a save of notes, refused because the question is over, has no words of the user that are still to be sent: he
 * has only deleted notes. Then the page needs the draft no more, and what the hub says about its notes counts. */
export const hasNothingToSend = ({ notes }, { status, notesText }) => status === 409 && (notes.length === 0 || !notesText);

/** Says at the entry of a closed question that notes on its document did not go to the agent with an answer, or returns
 * ''. The user can still have sent them as a text of his own. draft has notes that the hub did not save, or is null. */
export function unsentNotes({ unsent_notes: unsent, asked, answered }, draft) {
  const count = draft?.text.notes.length ?? unsent;
  if (count === 0) {
    return '';
  }
  const what = asked > 0 ? `${count} ${count === 1 ? 'answer or note' : 'answers and notes'}` : several(count, 'note');
  return answered ? 'your last changes to the notes were not sent' : `${what} ${count === 1 ? 'was' : 'were'} not sent with an answer`;
}

/** Says what the user can do with an open document: edit is true while notes can be written, put offers to move the notes
 * into the text box, line says why. unsaved means that the hub does not have the last notes, unsent is the number of
 * those that it has and no answer has sent, answered that the user answered the question with those that it had. */
export function documentState({ open, notes, unsaved, unsent, answered, asked = 0 }) {
  if (open) {
    return { edit: true, put: false, line: '' };
  }
  const put = unsaved ? notes.length > 0 : unsent > 0;
  const missing = answered ? 'your last changes to the notes' : asked > 0 ? 'these answers and notes' : 'these notes';
  return { edit: false, put, line: put ? `This question is over. The agent did not get ${missing}.` : 'This question is over, so the document can only be read.' };
}

const pageOfBlocks = 10;

/** Returns the place that a key moves to in a document, or -1. at is the paragraph or answer with the focus. */
export function documentMove(key, at, count) {
  const to = { ArrowDown: at + 1, ArrowUp: at - 1, PageDown: at + pageOfBlocks, '^d': at + pageOfBlocks, PageUp: at - pageOfBlocks, '^u': at - pageOfBlocks, Home: 0, End: count - 1 }[key];
  return to === undefined ? -1 : Math.min(Math.max(to, 0), count - 1);
}

/** Saves the notes on the document of a question. An answer takes them from the hub, so this fails if the hub does not
 * have all of them. drafts keeps the notes, why returns the reason of the last failure. */
export async function saveNotes(drafts, question, why) {
  await drafts.flush(question);
  if (drafts.get(question)) {
    throw Object.assign(new Error(why()), { unsaved: true });
  }
}

// --- marks of a text ---

/** The title of a question's card. author wrote its text: after a silence also the router or the hub can. document is the
 * name of the document to review, or empty. */
export function cardTitle(source, author, document) {
  if (source === 'silence') {
    return author === 'agent' ? 'The agent stopped without a result. Its last words:' : 'The agent stopped without a result';
  }
  return source === 'permission' ? 'Needs your permission' : document ? 'Needs your review' : 'Needs your answer';
}

/** Returns what the page says about the way of a text, or null. held is from heldUp. do of a button is the action in
 * app.js, help says in plain words what it does, data is what the action needs besides the text itself. */
export function mark(entry, held) {
  const router = entry.recipient === 'router';
  const reader = router ? 'the router' : 'the agent';
  const buttons = [];
  switch (entry.state) {
    case 'queued':
      if (entry.author === 'system' && entry.kind === 'note') {
        return null; // about another task, and holds up nothing
      }
      if (held?.by) {
        buttons.push({ do: 'blocker', label: 'Show that text', help: 'Goes to it. You can decide there what happens to it.', data: held.by },
          { do: 'unblock', label: 'Send without it', help: 'Discards that text, so that all texts that wait can go. It stays here, marked as discarded.', data: held.by });
      }
      return { tone: 'wait', title: 'Waits', text: held?.why || entry.reason || `It goes to ${reader} as soon as possible.`, buttons, session: true };
    case 'sending':
      return { tone: 'wait', title: 'Is being sent', text: '', buttons, session: false };
    case 'unsent':
      if (entry.author === 'user') {
        buttons.push({ do: 'restore', label: 'Put it into the box',
          help: entry.discarded ? `If ${reader} did read it and you send it again, ${reader} gets it twice.` : 'You can change it there and send it as a new text.' });
      }
      return { tone: 'bad', title: !entry.discarded ? 'Not sent' : entry.author === 'user' ? 'Discarded · delivery unknown' : 'Delivery unknown', text: entry.reason, buttons, session: false };
    case 'uncertain':
      if (entry.may_resend) {
        buttons.push({ do: 'resend', label: 'Resend', help: `Sends the same text once more. If it did arrive, ${reader} gets it twice.` });
      }
      if (entry.may_arrive) {
        buttons.push({ do: 'arrived', label: 'It arrived', help: 'Marks it as read. Nothing is sent.' });
      }
      if (entry.may_discard) {
        buttons.push({ do: 'discard', label: 'Discard', help: `Gives it up, so that later texts can go. It may no longer be sent${entry.author === 'system' && !router ? ': write to the agent what to do.' : ', because what it was meant for is over.'}` });
      }
      if (entry.resending) {
        return { tone: 'wait', title: 'Waits to be sent again', text: entry.reason || 'It goes as soon as possible.', buttons, session: true };
      }
      return { tone: 'bad', title: 'May not have been read', buttons, session: true,
        text: `It was sent, but nothing shows that ${reader} got it. ${router ? 'Later messages wait' : 'Nothing else goes to this agent'} until you decide.` };
  }
  return router && entry.author === 'user' && entry.state === 'delivered' ? routed(entry) : null;
}

/** Returns why texts cannot go now that would go otherwise, by the number of the text. by is there if the user must
 * decide first: the id and the delivery of the text to decide about. lost says that the
 * agent of their task has ended. */
export function heldUp(entries, lost = false) {
  const stopped = new Map(entries.filter((entry) => entry.holds_up).map(({ id, recipient, delivery }) => [recipient, { id, delivery }]));
  const why = 'An earlier text may not have been read, and this one waits until you decide about it.';
  const undecided = entries.some((entry) => entry.state === 'uncertain' && !entry.resending && entry.author === 'user' && entry.recipient === 'task');
  const held = new Map();
  const blocked = new Set(); // the readers for whom an earlier text waits, and says why
  for (const entry of entries) {
    const ended = lost && entry.recipient === 'task';
    if (entry.state === 'queued' && (ended || stopped.has(entry.recipient))) {
      held.set(entry.id, ended ? { why: 'The agent has ended. Start again opens a new session, and this text goes there.' }
        : { why, by: stopped.get(entry.recipient) });
    } else if (entry.state === 'queued' && undecided && entry.recipient === 'task' && entry.author === 'system' && entry.kind === 'text') {
      held.set(entry.id, { why }); // after Start again the hub's instruction also waits for a text of the ended session
    } else if (entry.state === 'queued' && blocked.has(entry.recipient) && !entry.reason) {
      held.set(entry.id, { why: 'It goes after your earlier text, which waits too.' });
    } else if (isBlocked(entry)) {
      blocked.add(entry.recipient);
    }
  }
  return held;
}

const isBlocked = (entry) => Boolean(entry.reason) && (entry.state === 'queued' || entry.resending);

/** Returns why the router cannot get the user's texts now, or ''. */
export const routerBlocked = (chat) => chat.find((entry) => entry.recipient === 'router' && isBlocked(entry))?.reason ?? '';

function routed(entry) {
  const dismiss = (help) => ({ do: 'dismiss', label: 'Dismiss', help });
  if (entry.unfinished) {
    return { tone: 'bad', title: 'The router did not finish this', session: false,
      text: entry.actions.length > 0 ? 'Already done:' : 'It has done nothing for it.',
      buttons: [{ do: 'again', label: 'Send again', help: 'The router gets the message once more, with the list of what is already done.' },
        dismiss('Removes this mark. Nothing else happens.')] };
  }
  if (entry.waits_for.length > 0) {
    return { tone: 'wait', title: `Waiting for a reply from ${entry.waits_for.map((id) => `task ${id}`).join(' and ')}`, session: false,
      text: '', buttons: [dismiss('Removes this mark. The reply can still come.')] };
  }
  return entry.handled === '' ? { tone: 'wait', title: 'The router works on it', text: '', buttons: [], session: false } : null;
}

/** Returns the new form that opens by itself, if the user is not busy. One that an agent proposed can come at any time, so
 * it never takes the place of something that the user reads. */
export const formToOpen = (fresh, reading) => fresh.find(({ from }) => !from || !reading);

/** Says what the router did for a message, and for which task. */
export function did({ action, target, result, lost }) {
  const task = Number(action === 'propose' ? result.task : result?.task ?? target) || 0; // a project can have a number as its name
  switch (action) {
    case 'start':
      if (result?.form && !task) {
        return result.state === 'discarded' ? { text: 'Prepared a new task, which you discarded', task } : { text: 'Prepared a new task for you to submit:', task, form: result.form };
      }
      return { text: 'Started', task };
    case 'propose':
      return task ? { text: 'You submitted it as', task } : result.state === 'discarded' ? { text: 'You discarded it', task } : { text: 'It waits for you to submit it:', task, form: result.form };
    case 'forward':
      return { text: 'Passed on to', task };
    case 'offer':
      return { text: lost ? 'Offered (this is over) under' : 'Offered for your click under', task };
    case 'ask':
      return { text: 'Asked', task };
  }
  return { text: 'Answered', task: 0 };
}

/** Says above the text box where its text goes: to one task, or to the hub. */
export function boxTarget(taskID, task, question) {
  if (taskID) {
    return { where: `${question ? 'Answer to' : 'To'} task #${taskID}`, name: task?.title ?? '' };
  }
  return { where: 'To the hub', name: '' };
}

/** Counts what is new in Chat and what needs a decision of the user there. */
export function chatCount(state) {
  const fresh = state.chat.filter((entry) => entry.recipient === 'user' && entry.id > state.chat_read).length;
  const stuck = state.chat.filter((entry) => entry.unfinished || entry.may_resend || entry.may_discard).length;
  return { fresh, stuck };
}

// --- Done ---

/** Returns the web links in a markdown text, each one once. */
export function links(text) {
  const found = new Map();
  for (const [, label, target, bare] of text.matchAll(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)|(https?:\/\/[^\s<>)\]]*[^\s<>)\].,;:!?'"`*])/g)) {
    const url = target ?? bare;
    if (!found.has(url)) {
      found.set(url, label ? plain(label) : shorten(url));
    }
  }
  return [...found].map(([url, label]) => ({ url, label }));
}

function shorten(url) {
  const [, number] = /\/(?:pull|issues|merge_requests)\/(\d+)/.exec(url) ?? [];
  const [, commit] = /\/commit\/([0-9a-f]{7})/.exec(url) ?? [];
  return number ? `#${number}` : commit ?? url.replace(/^https?:\/\/(www\.)?/, '').replace(/^(.{27}).{3,}$/, '$1…');
}

/** Returns finished tasks, the last one first. */
/** Names a pull request, an issue or a discussion as repo#number. */
export function pullName(url) {
  const [, repo, number] = url.match(/\/([^/]+)\/(?:pull|issues|discussions)\/(\d+)$/) ?? [];
  return repo ? `${repo}#${number}` : url;
}

export const isOpenPull = ({ state }) => state === 'OPEN' || state === '';

export const several = (n, what) => `${n} ${what}${n === 1 ? '' : 's'}`;

/** Says how a pull request is, as labels with a tone of the page's colours. */
export function pullLabels(pull) {
  if (pull.state === 'MERGED') {
    return [{ text: 'Merged', tone: 'good' }];
  }
  if (pull.state === 'CLOSED') {
    return [{ text: 'Closed', tone: '' }];
  }
  if (pull.state === '') {
    return pull.error ? [] : [{ text: 'Not checked yet', tone: '' }];
  }
  const checks = { SUCCESS: ['Checks passed', 'good'], PENDING: ['Checks running', 'working'], EXPECTED: ['Checks running', 'working'],
    FAILURE: ['Checks failed', 'bad'], ERROR: ['Checks failed', 'bad'] }[pull.checks];
  const review = { APPROVED: ['Approved', 'good'], CHANGES_REQUESTED: ['Changes requested', 'needs'], REVIEW_REQUIRED: ['Waits for review', ''] }[pull.review];
  return [pull.draft && ['Draft', ''], pull.mergeable === 'CONFLICTING' && ['Conflicts', 'bad'], checks, review,
    pull.unresolved > 0 && [several(pull.unresolved, 'open review comment'), 'needs'], pull.comments > 0 && [several(pull.comments, 'comment'), '']]
    .filter(Boolean).map(([text, tone]) => ({ text, tone }));
}

/** Returns the question before the user approves a pull request, or only a note if it is not open any more. */
export function approval(pull) {
  const name = pullName(pull.url);
  const labels = pullLabels(pull).map(({ text }) => text);
  if (pull.state !== 'OPEN') {
    return { note: `${name} is not open any more: ${labels.join(', ')}.` };
  }
  return { question: `Approve ${name}?`, text: `“${pull.title}” at the commit ${pull.commit.slice(0, 7)}, as ${pull.user}.${labels.length > 0 ? ` Now: ${labels.join(', ')}.` : ''}` };
}

/** Says how the checks and a pull request of the inbox are, with the icons and names of argus. */
export function pullChips(pull) {
  if (!pull.mergeable) { // not a pull request, or not checked yet
    return pull.draft ? [{ text: '◌ Draft', tone: 'plain' }] : [];
  }
  const running = ['⏳ CI running', 'working'];
  const failed = ['✗ CI failed', 'bad'];
  const checks = { SUCCESS: ['✓ CI passed', 'good'], PENDING: running, EXPECTED: running, FAILURE: failed, ERROR: failed }[pull.checks];
  const states = [pull.review === 'CHANGES_REQUESTED' && ['✎ Changes requested', 'needs'], pull.draft && ['◌ Draft', 'plain'],
    pull.mergeable === 'CONFLICTING' && ['⊘ Conflict', 'bad'], pull.queued && ['⇥ In merge queue', 'info'], pull.review === 'APPROVED' && ['✓ Approved', 'good']].filter(Boolean);
  return [checks, ...(states.length > 0 ? states : [['⏳ Pending review', 'info']])].filter(Boolean).map(([text, tone]) => ({ text, tone }));
}

const mergeMethods = { MERGE: 'Merge commit', SQUASH: 'Squash and merge', REBASE: 'Rebase and merge' };

/** Returns why a pull request cannot be merged now, or an empty text. auto says that GitHub can do it later. */
function mergeBlock(pull) {
  const { running } = pull;
  const state = pull.merge_state;
  const auto = state === 'BLOCKED' && running && pull.auto_allowed && !pull.auto_merge;
  const why = pull.draft ? 'it is a draft'
    : pull.mergeable === 'CONFLICTING' || state === 'DIRTY' ? 'it has conflicts with its base branch'
      : !pull.queue && pull.methods.length === 0 ? 'the repository allows no merge method'
        : auto ? ''
          : state === 'BLOCKED' && pull.auto_merge ? 'auto-merge is on already: GitHub merges it as soon as the rules of its base branch are met'
            : state === 'BLOCKED' && running ? 'its checks still run, and the repository does not allow auto-merge'
              : state === 'BLOCKED' ? 'the rules of its base branch are not met. A review or a check is missing, for example'
                : state === 'BEHIND' && !pull.queue ? 'its branch is behind the base branch. Update it first' // a queue tests it with the newest base
                  : pull.mergeable === 'UNKNOWN' || state === 'UNKNOWN' ? 'GitHub has not worked out yet whether that is possible. Try again in a moment' : '';
  return { why, auto };
}

/** Returns the question before the user merges a pull request, or only a note if it cannot be merged. path and body are the
 * request after a yes, and done is what the user then sees. methods are those to choose from: none with a merge queue, which
 * has its own. last is the method that the user took last in this repository. */
export function merging(pull, last) {
  const name = pullName(pull.url);
  if (pull.state !== 'OPEN') {
    return { note: `${name} is not open any more: ${pullLabels(pull).map(({ text }) => text).join(', ')}.` };
  }
  const now = `“${pull.title}” at the commit ${pull.commit.slice(0, 7)}, as ${pull.user}. Now: ${pullChips(pull).map(({ text }) => text).join(', ')}.`;
  if (pull.queued) {
    return { path: 'dequeue', body: { commit: pull.commit }, methods: [], question: `Take ${name} out of the merge queue?`, yes: 'Take it out', text: `${now} It stays open, and GitHub does not merge it.`,
      done: `${name} is out of the merge queue.` };
  }
  const { why, auto } = mergeBlock(pull);
  if (why) {
    return { note: `${name} cannot be merged now: ${why}.` };
  }
  const method = [last, pull.method].find((one) => pull.methods.includes(one)) ?? pull.methods[0];
  const methods = pull.queue ? [] : pull.methods.map((value) => ({ value, label: mergeMethods[value] }));
  if (auto) {
    const what = pull.queue ? 'adds it to the merge queue' : 'merges it';
    return { path: 'merge', body: pull.queue ? { commit: pull.commit, queue: true, auto } : { commit: pull.commit, method, auto }, methods, question: `Switch on auto-merge for ${name}?`, yes: 'Switch on auto-merge',
      text: `${now} Its checks still run. GitHub ${what} later without another question, as soon as every rule of its base branch is met. That can include commits that somebody pushes until then.`,
      done: pull.queue ? `GitHub adds ${name} to the merge queue as soon as it can.` : `GitHub merges ${name} as soon as it can.` };
  }
  if (pull.queue) {
    return { path: 'merge', body: { commit: pull.commit, queue: true }, methods, question: `Add ${name} to the merge queue?`, yes: 'Add to the merge queue',
      text: `${now} GitHub merges it when its turn comes and the checks of the queue pass.`, done: `${name} is in the merge queue.` };
  }
  return { path: 'merge', body: { commit: pull.commit, method, auto }, methods, question: `Merge ${name}?`, yes: 'Merge', text: now, done: `${name} is merged.` };
}

/** Returns the question before the user takes a pull request out of the merge queue, as merging does, or only a note if it is not there any more. */
export const leavingQueue = (pull) => (pull.state === 'OPEN' && !pull.queued ? { note: `${pullName(pull.url)} is not in the merge queue any more.` } : merging(pull));

/** Returns owner/name of the repository of a pull request. */
export const repositoryOf = (url) => url.split('/').slice(3, 5).join('/');

/** Returns what the agent of its task can do for a pull request. */
export function pullFixes(pull) {
  if (pull.state !== 'OPEN' || !pull.task) {
    return [];
  }
  return [pull.mergeable === 'CONFLICTING' && { what: 'conflicts', label: 'Resolve conflicts' },
    (pull.unresolved > 0 || pull.comments > 0 || pull.review === 'CHANGES_REQUESTED') && { what: 'comments', label: 'Address comments' },
    ['FAILURE', 'ERROR'].includes(pull.checks) && { what: 'checks', label: 'Fix checks' }].filter(Boolean);
}

/** Says whether a pull request has all words of the search. #12 is the number of a task. */
export function matchesPull(pull, search) {
  const all = [pull.title, pull.task_title, pull.project, pull.url, pullName(pull.url), ...pullLabels(pull).map(({ text }) => text)].join('\n').toLowerCase();
  return search.toLowerCase().split(/\s+/).filter(Boolean).every((word) => (/^#\d+$/.test(word) ? word === `#${pull.task}` : all.includes(word)));
}

/** Sorts pull requests: the open ones first, then the newest of the tasks. Those without a task keep their order. */
export const pullOrder = (pulls) => [...pulls].sort((a, b) => isOpenPull(b) - isOpenPull(a) || (b.task > 0) - (a.task > 0) || (a.task > 0 ? b.id - a.id : 0));

/** Returns the address of the actions for a pull request. The hub keeps one without a task with the inbox. */
export const pullPath = ({ id, task }) => `/api/${task ? 'pulls' : 'inbox'}/${id}`;

const reasons = { review: 'Review requested', assigned: 'Assigned to you', mentioned: 'Mentions you', open: 'Open' };
const kinds = { pull: 'Pull request', issue: 'Issue', discussion: 'Discussion' };

/** Says what an item of the inbox is, why it waits for the user, and what the button for a new task is called. */
export const inboxLabels = ({ kind, reason }) => ({ kind: kinds[kind], reason: reasons[reason], start: ['review', 'open'].includes(reason) ? 'Start review' : 'Start task' });

/** Says whether an item waits for the user. The others are open pull requests to look through. */
export const waitsForUser = ({ reason }) => reason !== 'open';

/** Returns the numbers for the tab and its filter: how many items wait for the user, and in brackets how many of them have no task. Nothing waits: '0'. */
export function inboxCount({ items }) {
  const waiting = items.filter(waitsForUser);
  return waiting.length === 0 ? '0' : `${waiting.length} (${waiting.filter(({ task }) => task === 0).length})`;
}

/** Says whether the page may show something about a pull request. open names the one whose changes are open, or is empty: those of another one stay. */
const isFree = (url, open) => !open || same(open, pullName(url));

/** Returns the item whose notes the page asks about: the user has submitted the review of agterm that this page has opened, {id, asked},
 * and was not asked yet. null means nothing now. open is as in isFree. */
export const afterDiff = (items, { id, asked }, open) => items.find(({ submitted, url }) => !asked && submitted === id && isFree(url, open)) ?? null;

/** Keeps in storage which reviews of the inbox's left this browser has shown. Another tab can add some, so each call reads it. */
export function shownReviews(storage, name) {
  const read = () => JSON.parse(storage.getItem(name) ?? '[]');
  const write = (ids) => (ids.length > 0 ? storage.setItem(name, JSON.stringify(ids)) : storage.removeItem(name));
  return {
    /** Returns the first review of left that was not shown, or null, and forgets those that are not in left any more. open is as in isFree. */
    next(left, open) {
      const all = read();
      const ids = all.filter((id) => left.some((review) => review.id === id));
      if (ids.length < all.length) {
        write(ids);
      }
      return left.find(({ id, url }) => !ids.includes(id) && isFree(url, open)) ?? null;
    },
    add: (id) => write([...read(), id]),
  };
}

/** Says whether an item of the inbox has all words of the search. #12 is the number of its task. */
export function matchesInbox(item, search) {
  const { kind, reason } = inboxLabels(item);
  const all = [item.title, item.author, item.project, item.url, pullName(item.url), kind, reason, ...pullChips(item).map(({ text }) => text), ...item.labels.map(({ name }) => name)].join('\n').toLowerCase();
  return search.toLowerCase().split(/\s+/).filter(Boolean).every((word) => (/^#\d+$/.test(word) ? word === `#${item.task}` : all.includes(word)));
}

const same = (a, b) => a.toLowerCase() === b.toLowerCase();

/** Says whether the filters keep an item of the inbox. by is 'people', 'bots' or empty, and draft is 'ready', 'draft' or empty; an empty author or label means all. */
export const keepsInbox = (item, { by, author, label, draft }) => (!draft || item.draft === (draft === 'draft')) && (!by || item.bot === (by === 'bots'))
  && (!author || same(item.author, author)) && (!label || item.labels.some(({ name }) => same(name, label)));

/** Returns the authors and the labels to choose from, each once and by name. One that is chosen stays, also without an item. */
export function inboxChoices(items, { author, label }) {
  const once = (names) => [...new Map(names.filter(Boolean).map((name) => [name.toLowerCase(), name])).values()].sort((a, b) => a.localeCompare(b));
  return { authors: once([author, ...items.map((item) => item.author)]), labels: once([label, ...items.flatMap((item) => item.labels.map(({ name }) => name))]) };
}

/** Groups sorted labels by the part before the first slash, by name. Those without a group come first, with an empty name. */
export function labelGroups(labels) {
  const groups = new Map([['', { name: '', labels: [] }]]);
  for (const label of labels) {
    const name = label.match(/^([^/]+)\/./)?.[1].trim() ?? '';
    const key = name.toLowerCase();
    if (!groups.has(key)) {
      groups.set(key, { name, labels: [] });
    }
    groups.get(key).labels.push(label);
  }
  return [...groups.values()].filter((group) => group.labels.length > 0).sort((a, b) => a.name.localeCompare(b.name));
}

/** Groups the items of the inbox by project, by name. In a project requested reviews come first, then what is assigned. */
export function inboxGroups(items) {
  const found = new Map();
  for (const item of [...items].sort((a, b) => a.project.localeCompare(b.project))) {
    found.set(item.project, [...found.get(item.project) ?? [], item]);
  }
  const rank = Object.keys(reasons);
  return [...found].map(([project, list]) => ({ project, items: list.sort((a, b) => rank.indexOf(a.reason) - rank.indexOf(b.reason) || b.updated_at - a.updated_at) }));
}

/** Keeps in storage which projects of the inbox are collapsed, or other names. Only the last max of them stay. */
export function folds(storage, name, max = Infinity) {
  const projects = new Set(JSON.parse(storage.getItem(name) ?? '[]'));
  return {
    has: (project) => projects.has(project),
    toggle(project) {
      if (!projects.delete(project)) {
        projects.add(project);
      }
      for (const old of [...projects].slice(0, Math.max(0, projects.size - max))) {
        projects.delete(old);
      }
      storage.setItem(name, JSON.stringify([...projects]));
    },
  };
}

/** Sorts done tasks, the one that became done last first. */
export const byEnd = (tasks) => [...tasks].sort((a, b) => b.done_at - a.done_at || b.id - a.id);

/** Sums up finished tasks: a line with numbers, and the results by project, the oldest first. */
export function outcome(tasks) {
  const found = groups(tasks).map(({ project, tasks: list }) => ({ project,
    results: byEnd(list).reverse().map((task) => ({ task, bad: task.result_kind === 'bad', text: plain(task.result) || status(task, 0).text, links: links(task.result) })) }));
  const failed = tasks.filter((task) => task.result_kind === 'bad').length;
  const good = tasks.filter((task) => task.state === 'done').length - failed;
  const elsewhere = tasks.length - good - failed;
  const parts = [[good, 'completed'], [failed, 'failed'], [elsewhere, 'moved']].filter(([n]) => n > 0).map(([n, what]) => `${n} ${what}`);
  return { projects: found, line: parts.length > 0 ? `${parts.join(', ')} in ${found.length} ${found.length === 1 ? 'project' : 'projects'}` : '' };
}

/** Says whether a task became done, or was moved, within the last day. */
export const isRecent = (task, now) => task.done_at >= now - day;

/** Says whether Done shows a task without "Show older tasks": a recent one, or one with work that is not merged or a worktree that was kept. */
export const staysInDone = (task, now) => isRecent(task, now) || task.branch?.place === 'unmerged' || task.worktrees?.length > 0;

// --- texts on their way ---

/** Keeps one item for each task, also when the page is loaded again. Tasks are numbers, 0 is the router. The notes of a pull request have
 * another text as their key. */
function shelf(storage, name) {
  const items = new Map(Object.entries(JSON.parse(storage.getItem(name) ?? '{}')).map(([task, item]) => [/^\d+$/.test(task) ? Number(task) : task, item]));
  const store = () => (items.size > 0 ? storage.setItem(name, JSON.stringify(Object.fromEntries(items))) : storage.removeItem(name));
  const forget = (task) => {
    if (items.delete(task)) {
      store();
    }
  };
  return {
    get: (task) => items.get(task) ?? null,
    all: () => [...items.values()],
    forget,
    /** Fails if storage is full, and then has no item for the task: what is here is also in storage. */
    set(task, item) {
      items.set(task, item);
      try {
        store();
      } catch (error) {
        forget(task);
        throw error;
      }
    },
  };
}

/** Sends texts and keeps each one, with its key, until the hub says what has become of it. The hub takes a key only
 * once, so a text without an answer is sent again exactly as it was. storage keeps them when the page is loaded again,
 * post sends one to the hub. */
export function outbox(storage, name, post) {
  const open = shelf(storage, name);
  const { forget } = open;
  return {
    /** Returns the text for a task that is on its way or may have arrived: {key, task, text, images}, or null. */
    pending: open.get,
    all: open.all,
    forget,
    /** Sends a text, or once more the one that may have arrived. */
    async send(task, text, images) {
      if (!open.get(task)) {
        try {
          open.set(task, { key: crypto.randomUUID(), task, text, images });
        } catch { // without its key the text could arrive twice after a reload
          throw Object.assign(new Error('the browser has no room to keep this text until the hub confirms it'), { noRoom: true });
        }
      }
      try {
        await post(open.get(task));
      } catch (error) {
        if (error.status >= 400 && error.status < 500) { // only this proves that the hub has not taken it
          forget(task);
        }
        throw error;
      }
      forget(task);
    },
  };
}

/** Returns the texts that the user still has when the page closes: those that were not sent, and those that may have
 * arrived. pending are the texts of the outbox. */
export function leftover(boxes, pending) {
  const sent = new Set(pending.map(({ task }) => task));
  const rest = boxes.filter(({ id, text }) => !sent.has(id) && text.trim() !== '');
  const texts = (busy) => rest.filter((box) => box.busy === busy).map(({ text }) => text);
  return { unsent: texts(false), unsure: [...pending.map(({ text }) => text), ...texts(true)] };
}

// --- drafts ---

/** Keeps what the user has typed and not sent: {task, text, question}, where question is the one that aim returns. For
 * the notes on a document, task is the number of the question and text is {name, page, number, seen, was, notes}.
 * storage has a draft until the hub has saved it, so neither a hub that does not answer nor a reload loses it. save
 * gives one to the hub, see saver. Task 0 is the router. */
export function drafts(storage, name, save, wait) {
  const copies = shelf(storage, name);
  const savers = new Map();
  const saverOf = (task) => {
    if (!savers.has(task)) {
      savers.set(task, saver(async (draft) => {
        const saved = await save(draft);
        if (saved && copies.get(task) === draft) {
          copies.forget(task);
        }
        return saved;
      }, wait));
    }
    return savers.get(task);
  };
  copies.all().forEach((copy) => saverOf(copy.task).set(copy));
  return {
    /** Returns the draft of a task that the hub may not have, or null. Storage has none if it is full. */
    get: (task) => savers.get(task)?.waiting() ?? null,
    all: copies.all,
    keep(task, text, question) {
      const draft = { task, text, question };
      try {
        copies.set(task, draft);
      } catch {
        // no room: the hub gets it all the same
      }
      saverOf(task).set(draft);
    },
    /** Saves the draft of a task now, and returns when the hub has it or has failed. */
    flush: (task) => savers.get(task)?.flush() ?? null,
    /** Saves everything at once, for a page that may go away. */
    leave: () => savers.forEach((one) => one.leave()),
    /** Forgets the draft of a task, because its text was sent. */
    forget(task) {
      savers.get(task)?.drop();
      copies.forget(task);
    },
  };
}

/** Saves the last of several values, one request after another, so that an older one never comes after a newer one. The
 * first new value starts the wait, and later ones do not make it longer: the page can end without a warning while the
 * user types. save returns whether it did it. If not, the value waits for the next flush. */
export function saver(save, wait = 400) {
  let next = null; // not saved yet
  let current = null; // on its way
  let early = null; // sent by leave while an older one was on its way: {value, done}
  let running = null;
  let timer = 0;
  const run = async () => {
    while (next !== null) {
      if (early) {
        await early.done;
        early = null;
        continue;
      }
      current = next;
      const saved = await save(current);
      const isLast = next === current;
      current = null;
      if (isLast && !saved) {
        break;
      }
      if (isLast) {
        next = null;
      }
    }
    running = null;
  };
  const flush = () => {
    clearTimeout(timer);
    timer = 0;
    if (next !== null) {
      running ??= run();
    }
    return running;
  };
  return {
    set(value) {
      next = value;
      timer ||= setTimeout(flush, wait);
    },
    /** Returns the value that is not saved yet, or null. */
    waiting: () => next,
    /** Saves now what waits. */
    flush,
    /** Saves now what waits, also while an older request is on its way: the page may not live to see its end. If it
     * does, the value is saved once more in its turn. */
    leave() {
      if (running && next !== null && next !== current && next !== early?.value) {
        early = { value: next, done: save(next) };
      }
      flush();
    },
    /** Drops what waits. */
    drop() {
      clearTimeout(timer);
      timer = 0;
      next = null;
    },
  };
}

// --- the skills in the box ---

/** Returns the part of a skill's name that the user has typed after "/", or null if the text is something else. */
export const skillSearch = (text) => /^\/([^\s/]*)$/.exec(text)?.[1].toLowerCase() ?? null;

/** Returns the skills whose name has the search in it: first the one with exactly this name, then those where the name,
 * or the part after a plugin's name, begins with it. */
export function findSkills(skills, search) {
  const rank = (name) => (name === search ? 0 : name.startsWith(search) ? 1 : name.includes(`:${search}`) ? 2 : name.includes(search) ? 3 : 4);
  return skills.map((skill) => ({ skill, at: rank(skill.name.toLowerCase()) })).filter(({ at }) => at < 4).sort((a, b) => a.at - b.at).map(({ skill }) => skill);
}

/** Says what a key does while the list of skills is open: {at} moves, {take} puts the name into the box, {close} closes
 * the list. null leaves the key to the box, also Enter behind a whole name, which sends the text. */
export function skillKey({ key, shiftKey, altKey, ctrlKey, metaKey }, { at, found, text }) {
  if (shiftKey || altKey || ctrlKey || metaKey) {
    return null;
  }
  if (key === 'Escape') {
    return { close: true };
  }
  if (found.length === 0) {
    return null;
  }
  if (key === 'ArrowDown' || key === 'ArrowUp') {
    return { at: (at + (key === 'ArrowDown' ? 1 : found.length - 1)) % found.length };
  }
  if (key === 'Tab' || key === 'Enter' && text !== `/${found[at].name}`) {
    return { take: found[at].name };
  }
  return null;
}

// --- what was read ---

/** Tells the hub up to where the user has read something, each number once. One that fails may be sent again. post
 * gets the name of the thing and the number. */
export function receipts(post) {
  const done = new Map();
  const busy = new Map();
  return {
    /** Returns false if the hub knows it already, or is being told. */
    async send(name, upTo) {
      if (Math.max(done.get(name) ?? 0, busy.get(name) ?? 0) >= upTo) {
        return false;
      }
      busy.set(name, upTo);
      try {
        await post(name, upTo);
        done.set(name, Math.max(done.get(name) ?? 0, upTo));
      } finally {
        if (busy.get(name) === upTo) {
          busy.delete(name);
        }
      }
      return true;
    },
  };
}

// --- the changes of a pull request ---

const manyLines = 1000; // changed lines from which a file starts collapsed

export const isLarge = ({ added, removed }) => added + removed > manyLines;

/** Says what happened to a file besides its lines. */
export function fileFacts({ status, old, binary, added, removed, old_mode: from, new_mode: to }) {
  const facts = [{ A: 'new file', D: 'deleted', R: `renamed from ${old}`, C: `copied from ${old}`, T: 'another type' }[status],
    from && `mode ${from} → ${to}`, binary && 'binary', isLarge({ added, removed }) && 'large'];
  return facts.filter(Boolean).join(', ');
}

/** Returns the lines on GitHub for a click on a row, or on two rows of one change. The side is that of the new lines if they
 * have both. Returns null if the rows have no side in common. */
export function linesAt(row, other = row) {
  const [side, a, b] = row.n && other.n ? ['RIGHT', row.n, other.n] : ['LEFT', row.o, other.o];
  return a && b ? { side, start_line: Math.min(a, b), line: Math.max(a, b) } : null;
}

/** Returns where the last line of a thread or note is, as {hunk, row}, or null if the changes do not show it. */
export function placeIn(hunks, { side, line }) {
  for (const [hunk, { rows }] of hunks.entries()) {
    const row = line ? rows.findIndex(({ o, n }) => (side === 'LEFT' ? o : n) === line) : -1;
    if (row >= 0) {
      return { hunk, row };
    }
  }
  return null;
}

/** Names the lines of a thread or note. */
export function placeName({ side, line, start_line: start, outdated }) {
  if (!line) {
    return outdated ? 'lines that are gone' : 'whole file';
  }
  return `${start && start < line ? `lines ${start}–${line}` : `line ${line}`}${side === 'LEFT' ? ', before the change' : ''}`;
}

/** Names a change by its lines, the new ones if it has them. */
export function hunkName({ rows }) {
  const numbers = rows.map(({ n }) => n).filter(Boolean);
  const [first, last] = numbers.length > 0 ? [numbers[0], numbers.at(-1)] : [rows[0].o, rows.at(-1).o];
  return first === last ? `Line ${first}` : `Lines ${first}–${last}`;
}

const maxQuote = 10_000; // a line can be larger than what the hub takes

/** Returns the lines that go to the hub with a note: only those of a copy, because the hub has them for a note that it knows, and
 * reads them for a new one. A copy whose lines were cut counts as one whose lines have changed. */
export const quoteToSend = ({ seen, quote }) => (seen === 0 ? quote?.slice(0, maxQuote) ?? null : null);

/** Sorts the notes of a pull request: those that can be sent, and for each review that may have arrived its notes. */
export function noteGroups(notes) {
  const attempts = new Map();
  for (const note of notes.filter(({ attempt, sending }) => attempt && !sending)) {
    attempts.set(note.attempt, [...attempts.get(note.attempt) ?? [], note]);
  }
  return { open: notes.filter(({ attempt }) => !attempt), unsure: [...attempts].map(([attempt, list]) => ({ attempt, notes: list })) };
}

/** Splits a command into its words. A word with spaces stands in quotes; a backslash keeps the character after it, except in single quotes. */
export function splitWords(text) {
  const words = [];
  let word = null; // null between two words
  let quote = '';
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (c === quote) {
      quote = '';
    } else if (c === '\\' && quote !== "'") {
      if (++i === text.length) {
        throw new Error('nothing follows the last backslash');
      }
      word = (word ?? '') + text[i];
    } else if (quote) {
      word += c;
    } else if (c === '"' || c === "'") {
      quote = c;
      word ??= '';
    } else if (/\s/.test(c)) {
      if (word !== null) {
        words.push(word);
      }
      word = null;
    } else {
      word = (word ?? '') + c;
    }
  }
  if (quote) {
    throw new Error(`the quote ${quote} is not closed`);
  }
  return word === null ? words : [...words, word];
}

/** Writes words so that splitWords finds the same ones. */
export const joinWords = (words) => words.map((word) => (/^[^\s"'\\]+$/.test(word) ? word : `"${word.replace(/["\\]/g, '\\$&')}"`)).join(' ');

export const envText = (env) => Object.entries(env ?? {}).map(([name, value]) => `${name}=${value}`).join('\n');

/** Reads lines like NAME=value. */
export function readEnv(text) {
  const env = {};
  for (const line of text.split('\n').filter((one) => one.trim() !== '')) {
    const at = line.indexOf('=');
    const name = line.slice(0, Math.max(at, 0)).trim();
    if (!name) {
      throw new Error(`“${line.trim()}” is not like NAME=value`);
    }
    if (Object.hasOwn(env, name)) {
      throw new Error(`${name} is there twice`);
    }
    env[name] = line.slice(at + 1);
  }
  return env;
}
