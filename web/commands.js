// The keys and commands of the page: what stands in the help, in the popup of the leader key and in the list after ":". Without access to the page,
// so that the tests can read it. A command has data like that of a button, for the same action of app.js.
import * as logic from './logic.js';

/** The keys after Space. run names a command of what the user looks at, data is for an action. */
export const leader = [
  { key: 't', label: 'Tasks', data: { do: 'tab', tab: 'tasks' } },
  { key: 'd', label: 'Done', data: { do: 'tab', tab: 'done' } },
  { key: 'p', label: 'PRs', data: { do: 'tab', tab: 'pulls' } },
  { key: 'i', label: 'Inbox', data: { do: 'tab', tab: 'inbox' } },
  { key: 'c', label: 'Chat', data: { do: 'tab', tab: 'chat' } },
  { key: 's', label: 'Stats', data: { do: 'tab', tab: 'stats' } },
  { key: 'n', label: 'New task', data: { do: 'new' } },
  { key: 'u', label: 'Next that needs you', data: { do: 'next-need' } },
  { key: 'o', label: 'Open the session', run: ['session'] },
  { key: 'r', label: 'Read the document, the review or the changes', run: ['document', 'review', 'changes'] },
  { key: 'y', label: 'Copy the link', run: ['copy'] },
];

/** The help: groups of keys, each with what they do. */
export const help = [
  ['Everywhere', [
    ['j k ↓ ↑', 'Move: rows, answers, paragraphs, lines. Otherwise scroll'],
    ['l →', 'Open the row'], ['h ←', 'Back to the list'], ['] [', 'Next, previous task of the list'],
    ['gg G', 'Start, end'], ['^D ^U', 'Half a page down, up'], ['i', 'Text box'], ['/ ^F', 'Search'], ['^N', 'New task'], [':', 'Commands'], ['?', 'This help'],
    ['Esc', 'Close what is in front'], ['Tab', 'Next button or link'],
  ]],
  ['Space, then', leader.map(({ key, label }) => [key, label])],
  ['Questions', [['↵', 'Picks the answer, and sends it the second time. At a question about lines it only picks'],
    ['i', 'Answer a question about lines in your own words'], ['⌥1 … ⌥9', 'Pick an answer directly']]],
  ['Text box', [['↵', 'Send'], ['⇧↵', 'New line'], ['Tab Esc', 'To the question or the conversation'], ['⇧Tab', 'To the list']]],
  ['Search', [['↵ Tab', 'To the first row found'], ['Esc', 'Clears the search, and goes to the list']]],
  ['Document', [['↵', 'Writes a note, or picks an answer'], ['i', 'Answer in your own words'], ['⌘↵ Tab', 'Keep the note'], ['Esc', 'Takes back what you typed']]],
  ['Changes of a pull request', [['] [', 'Next, previous file'], ['↵', 'Writes a note, or folds'], ['v', 'Marks a line: a note is then for all lines up to the next ↵'], ['⌘↵ Tab', 'Keep the note']]],
];

/** Makes a command. Data of a button is text, so this is too. */
const command = (name, about, data) => ({ name, about, data: Object.fromEntries(Object.entries(data).map(([key, value]) => [key, String(value)])) });

function ofTask(task, autopilot, now) {
  const can = logic.buttons(task);
  const { id, run: { id: run, turn, turn_no: turnNo } } = task;
  const seen = { task: id, run, turn, turnNo, state: task.state };
  const question = task.questions.find((one) => one.document);
  const code = task.questions.find((one) => one.review);
  return [
    task.to_check && command('done', 'The result is right', { do: 'confirm', task: id, finished: task.finished_at }),
    question && command('document', `Read ${question.document}`, { do: 'document', task: id, question: question.id }),
    code && command('review', `Read ${code.review} in agterm`, { do: 'review', question: code.id }),
    can.open && command('session', 'Open the session in agterm', { do: 'open', task: id }),
    !logic.isDone(task) && !autopilot && command('autopilot', task.autopilot ? 'Switch it off for this task' : 'Switch it on for this task', { do: 'autopilot-task', task: id, on: !task.autopilot }),
    logic.canFollow(task) && command('follow', task.follow ? 'Do not tell the agent what is new in the pull request' : 'Tell the agent what is new in the pull request', { do: 'follow', task: id, on: !task.follow }),
    !logic.isDone(task) && (logic.isSnoozed(task, now) ? command('bring back', 'End the snooze', { do: 'unsnooze', task: id }) : command('snooze', 'Hide it until a time that you choose', { do: 'snooze', task: id })),
    can.stop && command('stop', 'Interrupt the agent', { do: 'stop', task: id, run, turnNo }),
    can.restart && command('restart', 'Start the task again', { do: 'restart', ...seen }),
    can.close && command('close', 'Close the session', { do: 'close', ...seen, ask: can.ask }),
  ];
}

/** Shows the description of a pull request in its place, or hides it. where is 'list' or 'side'. */
const describe = (path, url, where) => command('description', 'Show or hide what the author wrote', { do: 'description', path, url, where });

const dequeue = (path) => command('dequeue', 'Take it out of the merge queue', { do: 'dequeue', path });

/** Returns the commands for a pull request that the page knows from a task or as one of the user. where is the place for its description, if the page shows one. */
function ofPull(pull, where) {
  const { id, url, task, draft } = pull;
  const isOpen = pull.state === 'OPEN';
  return [
    where && describe(logic.pullPath(pull), url, where),
    isOpen && command('changes', 'Read the changes here', { do: 'changes', path: logic.pullPath(pull), url }),
    isOpen && pull.queued && dequeue(logic.pullPath(pull)),
    command('copy', 'Copy the link', { do: 'copy-link', url }),
    isOpen && command(draft ? 'ready' : 'draft', draft ? 'Mark it as ready for review' : 'Make it a draft', { do: 'pull-draft', url, draft: !draft }),
    ...logic.pullFixes(pull).map(({ what, label }) => command(label.toLowerCase(), 'Ask the agent of the task', { do: 'fix', pull: id, what, task })),
  ];
}

function ofItem(item) {
  const { id, url, draft } = item;
  const isPull = item.kind === 'pull';
  return [
    !item.task && command('start', logic.inboxLabels(item).start, { do: 'inbox-start', id }),
    isPull && describe(`/api/inbox/${id}`, url, 'list'),
    isPull && command('changes', 'Read the changes here', { do: 'changes', path: `/api/inbox/${id}`, url }),
    isPull && command('diff', 'Read the changes in agterm', { do: 'inbox-diff', id, url }),
    isPull && command('approve', 'Approve it on GitHub', { do: 'inbox-approve', id }),
    isPull && (item.queued ? dequeue(`/api/inbox/${id}`) : command('merge', 'Merge it on GitHub', { do: 'inbox-merge', id })),
    isPull && command('copy', 'Copy the link', { do: 'copy-link', url }),
    isPull && command(draft ? 'ready' : 'draft', draft ? 'Mark it as ready for review' : 'Make it a draft', { do: 'inbox-draft', id, draft: !draft }),
    command('hide', 'Hide it until something changes', { do: 'inbox-hide', id }),
  ];
}

const ofHub = ({ tab, older, autopilot, settings }, isCovered) => [
  command('new', 'New task', { do: 'new' }),
  !isCovered && ['pulls', 'inbox'].includes(tab) && command('refresh', 'Ask GitHub again', { do: 'refresh' }),
  !isCovered && tab === 'done' && command('older', older ? 'Show only the last 24 hours' : 'Show older tasks', { do: 'older' }),
  command('autopilot all', autopilot ? 'Switch it off for all tasks' : 'Switch it on for all tasks', { do: 'autopilot', on: !autopilot }), // on is for again()
  settings && command('settings', 'Settings of this hub', { do: 'settings' }),
  command('help', 'All keys', { do: 'help' }),
];

/** Returns the commands that are possible now. on has what they are for: {task, pulls, item, where}, each if there is one. own
 * are those of a view over the page, which take the place of all but the ones of the hub. */
export function commands(on, hub, own = null) {
  const { task = null, pulls = [], item = null, where = '' } = on;
  const ofPulls = pulls.flatMap((pull) => ofPull(pull, where).filter(Boolean).map((one) => (pulls.length > 1 ? { ...one, name: `${one.name} ${logic.pullName(pull.url)}` } : one)));
  return [...own ?? [...task ? ofTask(task, hub.autopilot, hub.now) : [], ...item ? ofItem(item) : [], ...ofPulls], ...ofHub(hub, own !== null)].filter(Boolean);
}

/** Returns the command that a key after Space runs, or null. */
export const byLeader = (list, names) => names.map((name) => list.find((one) => one.name === name || one.name.startsWith(`${name} `))).find(Boolean) ?? null;

/** Returns the same command from a list that was made later, or null if it is not possible any more. */
export const again = (list, { name, data }) => list.find((one) => one.name === name && JSON.stringify(one.data) === JSON.stringify(data)) ?? null;
