// What the page shows, without access to the page itself. Times are Unix milliseconds of the server's clock.

const minute = 60_000;
const day = 24 * 60 * minute;

const stages = {
  analyzing: 'Analyzing', planning: 'Planning', implementing: 'Implementing',
  reviewing: 'In review', finalizing: 'Finalizing', waiting: 'Waiting',
};

// The order of the filter buttons.
const labels = { needs: 'Needs you', starting: 'Starting', working: 'Working', ...stages, lost: 'Session closed' };

const closed = (task) => task.state === 'done' || task.state === 'moved';

/** Says whether a task belongs to the list of finished ones. One that needs the user stays with the open ones. */
export const isDone = (task) => closed(task) && !task.needs_you;

/** Turns markdown into one line of text. */
export function plain(text) {
  return text.replace(/\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/\*\*|`/g, '').replace(/^\s*#+\s+/gm, '').replace(/^\s*[-*]\s+/gm, '· ').replace(/\s+/g, ' ').trim();
}

/** Returns what a row says about a task. key is the filter that finds it, mark the name of an icon. */
export function status(task, now) {
  if (task.needs_you) {
    return { key: 'needs', mark: 'ask', ...need(task, now) };
  }
  switch (task.state) {
    case 'new': case 'opening':
      return { key: 'starting', mark: 'start', label: labels.starting, text: 'A session with an agent opens' };
    case 'lost':
      return { key: 'lost', mark: 'gone', label: labels.lost, text: 'It ended before a result' };
    case 'moved':
      return { key: 'moved', mark: 'gone', label: 'Moved', text: 'Another session has taken over this work' };
    case 'done':
      return { key: task.result_kind, mark: task.result_kind === 'bad' ? 'bad' : 'good', label: resultLabel(task.result_kind), text: plain(task.result) };
  }
  const key = task.stage || 'working';
  return { key, mark: key === 'waiting' ? 'wait' : 'work', label: labels[key], text: key === 'waiting' ? task.phrase : step(task) };
}

function need(task, now) {
  const [question] = task.questions;
  if (question) {
    const text = plain(question.text);
    const left = countdown(question, now);
    return { label: question.source === 'permission' ? 'Needs your permission' : 'Needs your answer', text: left ? `${left} · ${text}` : text };
  }
  if (task.offers.length > 0) {
    return { label: 'Needs your approval', text: plain(task.offers[0].text) };
  }
  return { label: 'Answer ready', text: plain(task.result) };
}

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

const resultLabel = (kind) => ({ good: 'Completed', bad: 'Failed', answer: 'Answered' })[kind] ?? 'Result';

/** Returns the buttons above the list: one for each state that a task has, and the chosen one also without a task. */
export function filters(tasks, now, chosen) {
  const counts = new Map();
  for (const task of tasks) {
    const { key } = status(task, now);
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return Object.entries(labels).filter(([key]) => counts.has(key) || key === chosen)
    .map(([key, label]) => ({ key, label, count: counts.get(key) ?? 0 }));
}

/** Says whether a task has every word of a search. "#12" finds only task 12. */
export function matches(task, search, now) {
  const { label, text } = status(task, now);
  const all = [task.title, task.project, label, text, task.phrase].join('\n').toLowerCase();
  return search.toLowerCase().split(/\s+/).filter(Boolean)
    .every((word) => (/^#\d+$/.test(word) ? word === `#${task.id}` : all.includes(word)));
}

/** Groups tasks by project, both in an order that does not change while the agents work. */
export function groups(tasks) {
  const found = new Map();
  for (const task of [...tasks].sort((a, b) => a.id - b.id)) {
    found.set(task.project, [...(found.get(task.project) ?? []), task]);
  }
  return [...found].map(([project, list]) => ({ project, tasks: list })).sort((a, b) => a.project.localeCompare(b.project));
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
      return entry.author === 'autopilot' ? { kind: 'note', label: 'Autopilot answered' } : null;
  }
  return null;
}

/** Counts the tasks for the line above the journal. */
export function summary(state, now) {
  const open = state.tasks.filter((task) => !isDone(task));
  const count = (...keys) => open.filter((task) => keys.includes(status(task, now).key)).length;
  const waiting = count('waiting');
  const lost = count('lost');
  const needs = count('needs');
  const parts = [
    [open.length - waiting - lost - needs, 'at work'], [waiting, 'waiting'], [needs, needs === 1 ? 'needs you' : 'need you'],
    [lost, 'without a session'], [state.tasks.filter((task) => task.state === 'done' && task.finished_at >= now - day).length, 'finished'],
  ];
  return parts.filter(([n]) => n > 0).map(([n, what]) => `${n} ${what}`).join(' · ') || 'Nothing has happened yet';
}
