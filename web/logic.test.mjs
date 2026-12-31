import assert from 'node:assert/strict';
import { test } from 'node:test';
import { again, byLeader, commands, leader } from './commands.js';
import * as logic from './logic.js';

const minute = 60_000;
const now = new Date(2030, 0, 15, 12, 0).getTime();

/** A running task that started an hour ago. */
function task(change = {}) {
  return {
    id: 1, title: 'Fix it', project: 'web/shop', state: 'running', needs_you: false, stage: 'implementing', phrase: 'Writes it',
    steps: [], steps_done: 0, left_min: null, left_at: 0, autopilot: false, result: '', result_kind: '', created_at: now - 60 * minute,
    finished_at: 0, done_at: change.finished_at ?? 0, closed_at: 0, waited_ms: 0, left_waited_ms: 0, questions: [], offers: [], ...change,
  };
}

const question = (change = {}) => ({ id: 1, source: 'need', text: 'Which **one**?', auto_at: 0, ...change });
const state = (tasks, journal = [], forms = []) => ({ tasks, journal, forms });

test('what is left after a task is finished', () => {
  const done = (change) => task({ state: 'done', result_kind: 'good', result: 'ok', run: { session: false }, branch: null, ...change });
  const branch = (place, missing = 0) => ({ name: 'topic', place, missing });
  for (const [change, labels, line] of [
    [{}, [], 'Completed. Write'],
    [{ branch: branch('unmerged', 1) }, ['Not merged'], 'Completed. 1 commit of the branch topic is not in the main branch. Write'],
    [{ worktrees: [{ path: 'wt/a', reason: 'it has changes that are not committed' }] }, ['Worktree kept'], 'Completed. The worktree wt/a was kept: it has changes that are not committed. Write'],
    [{ branch: branch('unmerged', 3), run: { session: true } }, ['Not merged', 'Session open'], 'Completed. 3 commits of the branch topic are not'],
    [{ branch: branch('merged') }, ['Merged, not pushed'], 'Completed. The work is in the local main branch, but not on origin. Write'],
    [{ done_by_agent: true, run: { session: true } }, ['Done by agent', 'Session open'], 'Completed. Write'],
    [{ state: 'running', run: { session: true } }, [], ''],
  ]) {
    assert.deepEqual(logic.leftovers(done(change)).map(({ text }) => text), labels);
    assert.ok(logic.headline(done(change), 0).startsWith(line), logic.headline(done(change), 0));
  }
  assert.deepEqual(logic.leftovers(done({ to_check: true, run: { session: true } })), []); // it stays open for more work
  assert.ok(logic.matches(done({ branch: branch('unmerged', 3) }), 'not merged', now));
});

test('status of each state', () => {
  const steps = ['read', 'write'];
  for (const [change, key, label, text] of [
    [{ state: 'new' }, 'queued', 'Queued', 'Waits for a free session'],
    [{ state: 'opening' }, 'starting', 'Starting', 'A session with an agent opens'],
    [{ stage: '', phrase: '' }, 'working', 'Working', ''],
    [{}, 'implementing', 'Implementing', 'Writes it'],
    [{ steps }, 'implementing', 'Implementing', 'Step 1 of 2 · read'],
    [{ steps, steps_done: 2 }, 'implementing', 'Implementing', 'All 2 steps done · Writes it'],
    [{ steps, stage: 'waiting', phrase: 'for CI' }, 'waiting', 'Waiting', 'for CI'],
    [{ stage: 'waiting', phrase: 'for CI', wait_until: now + 90 * minute }, 'waiting', 'Waiting', 'Until 13:30 · for CI'],
    [{ stage: 'waiting', phrase: 'for CI', wait_until: now + 21 * 60 * minute }, 'waiting', 'Waiting', 'Until tomorrow 09:00 · for CI'],
    [{ stage: 'waiting', phrase: 'for CI', wait_until: now + 45 * 60 * minute }, 'waiting', 'Waiting', 'Until Thu, Jan 17 09:00 · for CI'],
    [{ stage: 'waiting', phrase: 'for CI', wait_until: now - minute }, 'waiting', 'Waiting', 'for CI'],
    [{ state: 'lost' }, 'lost', 'Session closed', 'It ended before a result'],
    [{ state: 'moved' }, 'moved', 'Moved', 'Another session has taken over this work'],
    [{ state: 'done', result_kind: 'good', result: 'ok' }, 'good', 'Completed', 'ok'],
    [{ state: 'done', result_kind: 'bad', result: 'no' }, 'bad', 'Failed', 'no'],
    [{ needs_you: true, questions: [question()] }, 'needs', 'Needs your answer', 'Which one?'],
    [{ needs_you: true, questions: [question({ document: 'plan.md' })] }, 'needs', 'Needs your review', 'Which one?'],
    [{ needs_you: true, questions: [question({ review: 'main...HEAD' })] }, 'needs', 'Needs your review', 'Which one?'],
    [{ needs_you: true, questions: [question({ source: 'permission' })] }, 'needs', 'Needs your permission', 'Which one?'],
    [{ needs_you: true, questions: [question({ source: 'permission', second: true })] }, 'needs', 'Needs your answer', 'Which one?'],
    [{ needs_you: true, offers: [{ text: 'push it' }] }, 'needs', 'Needs your approval', 'push it'],
    [{ needs_you: true, state: 'done', result_kind: 'answer', result: '42', to_check: true }, 'needs', 'Check: answered', '42'],
    [{ needs_you: true, state: 'done', result_kind: 'bad', result: 'no', to_check: true }, 'needs', 'Check: failed', 'no'],
  ]) {
    const got = logic.status(task(change), now);
    assert.deepEqual([got.key, got.label, got.text], [key, label, text]);
    assert.ok(got.mark, `${label} has an icon`);
  }
});

test('headline of a task that waits until a time', () => {
  const waits = { stage: 'waiting', phrase: 'for CI', steps: ['a'], wait_until: now + 60 * minute };
  assert.equal(logic.headline(task(waits), 0, now), 'Until 13:00 · for CI. You need to do nothing: the hub wakes the agent then.');
  for (const change of [{ needs_you: true }, { stage: 'implementing' }, { wait_until: now }]) {
    assert.equal(logic.headline(task({ ...waits, ...change }), 0, now), 'Step 1 of 1 · a');
  }
});

test('headline of a review that waits for the author', () => {
  const waits = { stage: 'waiting', phrase: 'for the author', review: true, reviewed: { state: 'OPEN' }, follow: true };
  assert.equal(logic.headline(task(waits), 0, now), 'for the author. You need to do nothing: the hub wakes the agent when there is something new in the pull request.');
  assert.match(logic.headline(task({ ...waits, follow: false }), 0, now), /Follow PR is off, so nothing wakes the agent/);
  for (const change of [{ needs_you: true }, { run: { turn: 'busy' } }, { reviewed: { state: 'MERGED' } }, { review: false, reviewed: null }]) {
    assert.doesNotMatch(logic.headline(task({ ...waits, ...change }), 0, now), /wakes the agent/);
  }
});

test('countdown', () => {
  assert.equal(logic.countdown(question(), now), '');
  assert.equal(logic.countdown(question({ auto_at: now + 9001 }), now), 'Autopilot answers in 10s');
  assert.equal(logic.countdown(question({ auto_at: now + 1 }), now), 'Autopilot answers in 1s');
  assert.equal(logic.countdown(question({ auto_at: now - 1 }), now), 'Autopilot answers now');
  assert.equal(logic.status(task({ needs_you: true, questions: [question({ auto_at: now + 5000 })] }), now).text, 'Autopilot answers in 5s · Which one?');
});

test('plain text of markdown', () => {
  assert.equal(logic.plain('# Done\n\n- `a_b` is **fast**\n- see [#4](https://example.com)\n<b>'), 'Done · a_b is fast · see #4 <b>');
});

test('finished tasks', () => {
  assert.equal(logic.isDone(task({ state: 'done' })), true);
  assert.equal(logic.isDone(task({ state: 'moved' })), true);
  assert.equal(logic.isDone(task({ state: 'done', needs_you: true })), false);
  assert.equal(logic.isDone(task({ state: 'lost' })), false);
});

test('groups keep their order', () => {
  const list = [task({ id: 3, project: 'b' }), task({ id: 2, project: 'a', needs_you: true, offers: [{ text: 'x' }] }), task({ id: 1, project: 'b' })];
  const got = logic.groups(list).map(({ project, tasks }) => [project, tasks.map(({ id }) => id)]);
  assert.deepEqual(got, [['a', [2]], ['b', [1, 3]]]);
  assert.deepEqual(logic.groups([]), []);
});

test('filters', () => {
  const list = [task({ stage: 'waiting' }), task(), task({ needs_you: true, questions: [question()] }), task()];
  assert.deepEqual(logic.filters(list, now, '').map(({ key, count }) => [key, count]), [['needs', 1], ['implementing', 2], ['waiting', 1]]);
  assert.deepEqual(logic.filters(list, now, '', 'no such task'), [], 'the counts follow the search');
  assert.deepEqual(logic.filters([...list, task({ title: 'Fix the agent' })], now, '', 'fix agent').map(({ key, count }) => [key, count]), [['implementing', 1]]);
  // otherwise the user could not switch it off
  assert.deepEqual(logic.filters([], now, 'lost'), [{ key: 'lost', label: 'Session closed', count: 0 }]);
});

test('filter for reviews', () => {
  const list = [task({ id: 1, review: true }), task({ id: 2, review: false })];
  const kept = (kind) => list.filter((one) => logic.keepsKind(one, kind)).map(({ id }) => id);
  assert.deepEqual(Object.keys(logic.reviewKinds).map(kept), [[1, 2], [1], [2]]);
  assert.deepEqual(list.map((one) => logic.matches(one, 'review', now)), [true, false]);
});

test('projects of Done', () => {
  const done = (id, project, minutes, confirmed = minutes) => task({ id, project, state: 'done', finished_at: now - minutes * minute, done_at: now - confirmed * minute });
  const list = [done(1, 'b', 50), done(2, 'a', 40), done(3, 'b', 90, 10), done(4, 'c', 60)];
  assert.deepEqual(logic.byEnd(list).map(({ id }) => id), [3, 2, 1, 4], 'the click on Done counts, not the result');
  assert.deepEqual(logic.doneGroups(list).map(({ project, tasks }) => [project, tasks.map(({ id }) => id)]), [['b', [3, 1]], ['a', [2]], ['c', [4]]]);
  const kept = (choice) => list.filter((one) => logic.keepsProject(one, choice)).map(({ id }) => id);
  assert.deepEqual(['', 'split', 'in:b', 'in:gone'].map(kept), [[1, 2, 3, 4], [1, 2, 3, 4], [1, 3], []]);
  const all = [['', 'All projects'], ['split', 'Split by project']];
  assert.deepEqual(logic.projectChoices(list, ''), [...all, ['in:a', 'a (1)'], ['in:b', 'b (2)'], ['in:c', 'c (1)']]);
  assert.deepEqual(logic.projectChoices([], 'in:gone'), [...all, ['in:gone', 'gone (0)']]);
  assert.equal(logic.isRecent(done(5, 'a', 48 * 60, 10), now), true);
  assert.equal(logic.isRecent(done(6, 'a', 72 * 60, 25 * 60), now), false);
});

test('tasks that stay in Done after a day', () => {
  const stays = (hours, change) => logic.staysInDone(task({ state: 'done', done_at: now - hours * 60 * minute, branch: null, worktrees: [], ...change }), now);
  const kept = [{ path: 'wt/a', reason: 'it has changes that are not committed' }];
  assert.equal(stays(23), true);
  assert.equal(stays(25), false);
  assert.equal(stays(25, { branch: { place: 'unmerged' } }), true);
  assert.equal(stays(25, { branch: { place: 'merged' } }), false, 'merged, not pushed');
  assert.equal(stays(25, { worktrees: kept }), true);
});

test('search', () => {
  const one = task({ id: 12, title: 'Slow List', steps: ['measure'] });
  for (const [search, want] of [['', true], ['  ', true], ['slow', true], ['LIST shop', true], ['list docs', false], ['measure', true],
    ['implementing', true], ['#12', true], ['#1', false], ['12', false]]) {
    assert.equal(logic.matches(one, search, now), want, search);
  }
});

test('colour of a project', () => {
  assert.equal(logic.colorOf('web/shop', 6), logic.colorOf('web/shop', 6));
  for (const name of ['', 'a', 'проект', 'web/docs']) {
    assert.ok([0, 1, 2, 3, 4, 5].includes(logic.colorOf(name, 6)));
  }
});

test('time worked', () => {
  const readAt = now - 10 * minute;
  assert.equal(logic.worked(task({ waited_ms: 20 * minute }), now, readAt), 40 * minute);
  // it still waits, so the time since the last answer of the server is no work
  assert.equal(logic.worked(task({ waited_ms: 20 * minute, questions: [question()] }), now, readAt), 30 * minute);
  assert.equal(logic.worked(task({ waited_ms: 20 * minute, state: 'lost', closed_at: 1 }), now, readAt), 30 * minute);
  assert.equal(logic.worked(task({ finished_at: now - 30 * minute, closed_at: now - 30 * minute, waited_ms: 5 * minute }), now, readAt), 25 * minute);
});

test('progress by minutes', () => {
  const left = { left_min: 40, left_at: now - 20 * minute }; // 60 worked, 20 left
  assert.equal(logic.progress(task(left), now, now, 1), 0.75);
  assert.equal(logic.progress(task(left), now, now, 0.5), 0.95); // the corrected estimate is over
  assert.equal(logic.progress(task({ ...left, waited_ms: 20 * minute, left_waited_ms: 20 * minute }), now, now, 1), 0.5);
  assert.ok(logic.progress(task(left), now + minute, now, 1) > 0.75, 'it moves between two reports');
  const waits = task({ ...left, questions: [question()] });
  assert.equal(logic.progress(waits, now + 30 * minute, now, 1), 0.75);
  assert.equal(logic.progress(task({ left_min: 0, left_at: now, created_at: now }), now, now, 1), 0);
});

test('progress by steps', () => {
  assert.equal(logic.progress(task(), now, now, 1), null);
  assert.equal(logic.progress(task({ steps: ['a', 'b', 'c', 'd'], steps_done: 1 }), now, now, 1), 0.25);
});

test('the bar moves back only if the agent reports more minutes', () => {
  const first = logic.steady(undefined, task({ left_min: 20 }), 0.8);
  assert.deepEqual(first, { share: 0.8, left: 20 });
  assert.equal(logic.steady(first, task({ left_min: 15 }), 0.7).share, 0.8);
  assert.equal(logic.steady(first, task({ left_min: 15 }), 0.9).share, 0.9);
  assert.equal(logic.steady(first, task({ left_min: 30 }), 0.6).share, 0.6);
  assert.equal(logic.steady(first, task(), null).share, null); // the task was reopened
  assert.equal(logic.steady({ share: 0.5, left: null }, task(), 0.25).share, 0.25); // the plan has more steps
});

test('durations', () => {
  for (const [ms, want] of [[0, '<1m'], [minute - 1, '<1m'], [minute, '1m'], [59.9 * minute, '59m'], [60 * minute, '1h 0m'], [131 * minute, '2h 11m'], [27 * 60 * minute, '1d 3h']]) {
    assert.equal(logic.duration(ms), want);
  }
  assert.equal(logic.clock(new Date(2030, 0, 1, 9, 5).getTime()), '09:05');
});

test('journal', () => {
  const at = (n) => now - n * minute;
  const tasks = [task({ id: 1, created_at: at(60), state: 'done', result: 'new', result_kind: 'bad', finished_at: at(10) }), task({ id: 2, created_at: at(3000) })];
  const entry = (id, minutes, kind, change = {}) => ({ id, task: 1, author: 'agent', kind, text: kind, at: at(minutes), ...change });
  const entries = logic.journal(state(tasks, [entry(1, 50, 'stage'), entry(2, 45, 'step'), entry(3, 40, 'question'), entry(4, 39, 'answer', { author: 'user' }),
    entry(5, 38, 'answer', { author: 'autopilot' }), entry(6, 30, 'result', { text: 'old' }), entry(7, 20, 'note'), entry(8, 10, 'result', { text: 'new' }),
    entry(9, 5, 'question', { task: 9 })]), now);
  assert.deepEqual(entries.map(({ key, label }) => [key, label]), [['t1', 'Started'], ['m3', 'Asks'], ['m5', 'Autopilot answered'], ['m6', 'Result'],
    ['m7', 'Note'], ['m8', 'Failed'], ['m9', 'Asks']]);
  assert.equal(entries.at(-1).task.id, 9); // a task that the page does not have
});

test('summary', () => {
  assert.equal(logic.summary(state([]), now), 'Nothing has happened yet');
  const tasks = [task(), task({ state: 'new' }), task({ stage: 'waiting' }), task({ needs_you: true, questions: [question()] }), task({ state: 'lost' }),
    task({ state: 'done', finished_at: now }), task({ state: 'done', needs_you: true, to_check: true, finished_at: now }), task({ state: 'done', finished_at: now - 3000 * minute }), task({ state: 'moved', finished_at: now })];
  assert.equal(logic.summary(state(tasks), now), '2 at work · 1 waiting · 2 need you · 1 without a session · 1 finished');
});

const press = (code, key, change = {}) => ({ code, key, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, ...change });
const shift = { shiftKey: true };

test('names of keys', () => {
  for (const [event, want] of [
    [press('KeyJ', 'j'), 'ArrowDown'], [press('KeyJ', 'о'), 'ArrowDown'], [press('KeyH', 'р'), 'ArrowLeft'], [press('ArrowDown', 'ArrowDown'), 'ArrowDown'],
    [press('KeyG', 'п'), 'g'], [press('KeyG', 'П', shift), 'G'], [press('KeyT', 'T', shift), 'T'], [press('KeyJ', 'J', shift), 'J'],
    [press('Space', ' '), ' '], [press('Space', ' ', shift), ''], [press('Space', ' ', { ctrlKey: true }), ''],
    [press('Semicolon', ':', shift), ':'], [press('Semicolon', 'Ж', shift), ':'], [press('Semicolon', 'ж'), ''], [press('Digit6', ':', shift), ':'],
    [press('Slash', '/'), '/'], [press('Slash', '.'), '/'], [press('Slash', ',', shift), '?'],
    [press('BracketRight', 'ъ'), ']'], [press('BracketLeft', '['), '['], [press('Digit5', '[', { altKey: true }), '['],
    [press('KeyD', 'в', { ctrlKey: true }), '^d'], [press('KeyD', 'd', { ctrlKey: true, shiftKey: true }), ''], [press('KeyC', 'c', { metaKey: true }), ''],
    [press('Digit1', '¡', { altKey: true }), ''], [press('Tab', 'Tab', shift), 'Shift+Tab'], [press('ArrowDown', 'ArrowDown', shift), ''], [press('F5', 'F5'), ''],
  ]) {
    assert.equal(logic.keyOf(event, false), want, JSON.stringify(event));
  }
  for (const [event, want] of [
    [press('KeyJ', 'j'), ''], [press('Space', ' '), ''], [press('Semicolon', ':', shift), ''], [press('ArrowDown', 'ArrowDown'), ''], [press('Enter', 'Enter'), ''],
    [press('Tab', 'Tab'), 'Tab'], [press('Tab', 'Tab', shift), 'Shift+Tab'], [press('Tab', 'Tab', { ctrlKey: true }), ''], [press('Escape', 'Escape'), 'Escape'],
  ]) {
    assert.equal(logic.keyOf(event, true), want, `in a field: ${JSON.stringify(event)}`);
  }
});

test('which keys leave the text box', () => {
  const to = (change = {}) => ['Escape', 'Tab', 'Shift+Tab', ''].map((key) => logic.leaveBox(key, { isListed: false, picks: false, isFixed: false, ...change }));
  assert.deepEqual(to(), ['side', 'side', 'list', '']);
  assert.deepEqual(to({ isListed: true, picks: true }), ['', '', '', '']); // the keys are for the list of skills
  assert.deepEqual(to({ isListed: true }), ['', 'side', 'list', '']); // it says that there is no such skill
  assert.deepEqual(to({ isFixed: true }), ['side', '', 'list', '']); // Tab goes on to the buttons
});

test('which keys leave a question to autopilot', () => {
  assert.deepEqual(['ArrowLeft', '[', ']', 'Tab', 'Escape', ' ', ':', '?', '/', '^f', '^n', 'i'].filter((key) => !logic.isLeaving(key)), []);
  assert.deepEqual(['ArrowDown', 'ArrowUp', 'Enter', '^d', 'g', ''].filter(logic.isLeaving), []);
});

test('Enter on an answer', () => {
  assert.equal(logic.enterOn(false, 0, 2), 'pick');
  assert.equal(logic.enterOn(false, 2, 2), 'send');
  assert.equal(logic.enterOn(true, 2, 2), ''); // a held key does not send what it has picked
});

test('the next row to open', () => {
  const rows = ['f1', 't4', 't7', 't4']; // a task can have two pull requests
  assert.deepEqual([logic.nextRow(rows, 't4', 1), logic.nextRow(rows, 't4', -1)], ['t7', 'f1']);
  assert.deepEqual([logic.nextRow(rows, 't7', 1), logic.nextRow(rows, 'f1', -1)], ['f1', 't7']);
  assert.deepEqual([logic.nextRow(rows, 't9', 1), logic.nextRow(rows, null, -1)], ['f1', 't7']); // the filter hides the open one
  assert.equal(logic.nextRow([], 't4', 1), null);
});

test('the row with the focus after the list has changed', () => {
  assert.equal(logic.keepRow(['a', 'b', 'c'], 'b', 0), 1);
  assert.equal(logic.keepRow(['a', 'c'], 'b', 1), 1);
  assert.equal(logic.keepRow(['a'], 'b', 1), 0);
  assert.equal(logic.keepRow([], 'b', 1), -1);
});

test('a snoozed task', () => {
  const until = now + 60 * minute;
  const one = task({ id: 5, snoozed_until: until, needs_you: true, questions: [question()], run: { id: 'r', turn: 'busy', turn_no: 1, state: 'active', session: true } });
  assert.deepEqual(logic.status(one, now), { key: 'snoozed', mark: 'wait', label: 'Snoozed', text: 'Until 13:00 · Needs your answer · Which one?' });
  assert.equal(logic.status(one, until).key, 'needs');
  assert.match(logic.headline(one, 0, now), /^Snoozed until 13:00\. /);
  assert.equal(logic.nextNeed([one], [], { task: 0, form: 0 }, now), null);
  assert.deepEqual(logic.nextNeed([one], [], { task: 0, form: 0 }, until), { task: 5 });
  assert.equal(logic.hasDay('tasks', state([one]), now), true);
  assert.equal(logic.hasDay('tasks', state([one]), until), false);
  assert.equal(logic.summary(state([one, task()]), now), '1 at work · 1 snoozed');
  assert.ok(namesOf({ task: one }).includes('bring back') && !namesOf({ task: one }).includes('snooze'));
  const done = task({ state: 'done', result_kind: 'good', snoozed_until: until, run: {} });
  assert.equal(logic.status(done, now).key, 'good'); // it was confirmed while it was snoozed
  assert.ok(!namesOf({ task: done }).some((name) => ['snooze', 'bring back'].includes(name)));
});

test('the times of a snooze', () => {
  const times = (...at) => logic.snoozeTimes(new Date(2030, 0, ...at).getTime()).map(({ until }) => new Date(until).toString().slice(0, 21));
  assert.deepEqual(times(15, 12), ['Tue Jan 15 2030 13:00', 'Tue Jan 15 2030 16:00', 'Wed Jan 16 2030 09:00', 'Mon Jan 21 2030 09:00']);
  assert.deepEqual(times(20, 12).slice(2), ['Mon Jan 21 2030 09:00']); // tomorrow is Monday
  assert.deepEqual(times(21, 8).slice(2), ['Tue Jan 22 2030 09:00', 'Mon Jan 28 2030 09:00']);
});

test('the next thing that needs the user', () => {
  const tasks = [task({ id: 5, project: 'a', needs_you: true }), task({ id: 3, project: 'b', needs_you: true }), task({ id: 4, project: 'a' })];
  const forms = [{ id: 9 }];
  assert.deepEqual(logic.nextNeed(tasks, forms, { task: 0, form: 0 }), { form: 9 });
  assert.deepEqual(logic.nextNeed(tasks, forms, { task: 0, form: 9 }), { task: 5 });
  assert.deepEqual(logic.nextNeed(tasks, forms, { task: 3, form: 0 }), { form: 9 });
  assert.equal(logic.nextNeed([task()], [], { task: 1, form: 0 }), null);
});

const hubIs = { tab: 'tasks', older: false, autopilot: false, now };
const namesOf = (on, hub = {}, own = null) => commands(on, { ...hubIs, ...hub }, own).map(({ name }) => name);
const ofHub = ['new', 'autopilot all', 'help'];

test('the settings are a command only for a hub with a config', () => {
  assert.deepEqual(namesOf({}, { settings: true }), ['new', 'autopilot all', 'settings', 'help']);
  assert.deepEqual(namesOf({}), ofHub);
});

test('the words of a command', () => {
  assert.deepEqual(logic.splitWords(` codex  --no-daemon "Say \\"READY\\"." 'a\\b' x\\ y "" --m='1 2'\n`), ['codex', '--no-daemon', 'Say "READY".', 'a\\b', 'x y', '', '--m=1 2']);
  assert.deepEqual(logic.splitWords('  '), []);
  for (const words of [[], ['claude', '--model', 'opus'], ['a b', '', 'it\'s', '"', '\\', 'two\nlines', '--x=~/y']]) {
    assert.deepEqual(logic.splitWords(logic.joinWords(words)), words);
  }
  assert.equal(logic.joinWords(['codex', 'Say READY.']), 'codex "Say READY."');
  assert.throws(() => logic.splitWords('codex "x'), /not closed/);
  assert.throws(() => logic.splitWords('codex \\'), /backslash/);
});

test('the environment as lines', () => {
  assert.equal(logic.envText({ A: '1', B: 'x=y' }), 'A=1\nB=x=y');
  assert.deepEqual(logic.readEnv('A=1\n\n B = x=y\nC='), { A: '1', B: ' x=y', C: '' });
  assert.throws(() => logic.readEnv('A'), /NAME=value/);
  assert.throws(() => logic.readEnv('A=1\nA=2'), /twice/);
});

test('the commands of a task', () => {
  const run = { id: 'r', turn: 'busy', turn_no: 2, state: 'active', session: true };
  assert.deepEqual(namesOf({ task: task({ run }) }), ['session', 'autopilot', 'snooze', 'stop', 'close', ...ofHub]);
  assert.deepEqual(namesOf({ task: task({ run, state: 'done', to_check: true, needs_you: true }) }).slice(0, 2), ['done', 'session']);
  const [read] = commands({ task: task({ run, questions: [question({ id: 6, document: 'plan.md' })] }) }, hubIs);
  assert.deepEqual([read.name, read.data], ['document', { do: 'document', task: '1', question: '6' }]); // its task may not be the open one
  const ofCode = commands({ task: task({ run, questions: [question({ id: 6, review: 'main...HEAD' })] }) }, hubIs);
  assert.deepEqual([ofCode[0].name, ofCode[0].data], ['review', { do: 'review', question: '6' }]);
  assert.equal(byLeader(ofCode, leader.find(({ key }) => key === 'r').run), ofCode[0]);
  assert.ok(!namesOf({ task: task({ run }) }, { autopilot: true }).includes('autopilot'));
  assert.ok(namesOf({ task: task({ run, follows: true, follow: true }) }).includes('follow'));
  const done = { run, follows: true, state: 'done' };
  assert.ok(namesOf({ task: task({ ...done, to_check: true, needs_you: true }) }).includes('follow'));
  assert.ok(!namesOf({ task: task(done) }).includes('follow')); // after Done nothing is followed
  const [stop] = commands({ task: task({ run }) }, hubIs).filter(({ name }) => name === 'stop');
  assert.deepEqual(stop.data, { do: 'stop', task: '1', run: 'r', turnNo: '2' }); // as the data of the button
});

test('the commands of pull requests and of the inbox', () => {
  const pull = { id: 3, url: 'https://github.com/acme/shop/pull/7', task: 1, state: 'OPEN', draft: false, mergeable: 'CONFLICTING', checks: '', review: '' };
  assert.deepEqual(namesOf({ pulls: [pull] }), ['changes', 'copy', 'draft', 'resolve conflicts', ...ofHub]);
  assert.deepEqual(namesOf({ pulls: [{ ...pull, state: 'MERGED', queued: true }] }), ['copy', ...ofHub]);
  const dequeue = (on) => commands(on, hubIs).filter(({ name }) => ['merge', 'dequeue'].includes(name)).map(({ name, data }) => [name, data.path]);
  assert.deepEqual(dequeue({ pulls: [{ ...pull, queued: true }] }), [['dequeue', '/api/pulls/3']]);
  const [description] = commands({ pulls: [{ ...pull, state: 'MERGED' }], where: 'side' }, hubIs);
  assert.deepEqual([description.name, description.data], ['description', { do: 'description', path: '/api/pulls/3', url: pull.url, where: 'side' }]);
  assert.deepEqual(namesOf({ pulls: [pull, { ...pull, state: 'MERGED', url: 'https://github.com/acme/shop/pull/8' }] }).filter((name) => name.startsWith('copy')), ['copy shop#7', 'copy shop#8']);
  const item = { id: 2, kind: 'pull', reason: 'review', url: pull.url, draft: true, task: 0 };
  assert.deepEqual(namesOf({ item }, { tab: 'inbox' }), ['start', 'description', 'changes', 'diff', 'approve', 'merge', 'copy', 'ready', 'hide', 'new', 'refresh', 'autopilot all', 'help']);
  assert.deepEqual(dequeue({ item: { ...item, queued: true } }), [['dequeue', '/api/inbox/2']]);
  assert.deepEqual(namesOf({ item: { ...item, kind: 'issue', task: 4 } }), ['hide', ...ofHub]);
});

test('commands of a view over the page, and one that is over', () => {
  const back = { name: 'back', about: '', data: { do: 'close-document' } };
  assert.deepEqual(namesOf({ task: task({ run: {} }) }, {}, [back]), ['back', ...ofHub]);
  const run = { id: 'r', turn: 'busy', turn_no: 2, state: 'active', session: true };
  const now = commands({ task: task({ run }) }, hubIs);
  const stop = now.find(({ name }) => name === 'stop');
  assert.equal(again(now, stop), stop);
  assert.equal(again(commands({ task: task({ run: { ...run, turn_no: 3 } }) }, hubIs), stop), null); // it was for another turn
  const all = now.find(({ name }) => name === 'autopilot all');
  assert.equal(again(commands({}, { ...hubIs, autopilot: true }), all), null); // another page has switched it on: it would go off
  assert.equal(byLeader(now, ['document', 'changes']), null);
  assert.equal(byLeader([{ name: 'copy shop#7' }, { name: 'copy shop#8' }], ['copy']).name, 'copy shop#7');
});

test('no key has two meanings after Space', () => {
  const all = leader.map(({ key }) => key);
  assert.equal(new Set(all).size, all.length);
  assert.deepEqual(all.filter((key) => logic.keyOf(press(`Key${key.toUpperCase()}`, key), false) !== key), []); // hjkl would be arrows
});

test('⌥1 to ⌥9', () => {
  const key = (change) => logic.optionDigit({ code: 'Digit1', key: '¡', altKey: true, ctrlKey: false, metaKey: false, shiftKey: false, ...change });
  assert.equal(key({}), 0);
  assert.equal(key({ code: 'Digit9' }), 8);
  for (const change of [{ code: 'Digit0' }, { code: 'KeyA' }, { altKey: false }, { ctrlKey: true }, { metaKey: true }, { shiftKey: true }]) {
    assert.equal(key(change), -1, JSON.stringify(change));
  }
});

test('⌥1 to ⌥9 pick only in the card that the user looks at', () => {
  const press = (n) => ({ code: `Digit${n}`, altKey: true });
  const two = question({ id: 4, source: 'permission', options: ['Yes', 'No'] });
  const four = question({ id: 5, source: 'permission', options: ['Yes', 'Yes, until the end', 'Yes, always', 'No'] });
  assert.deepEqual(logic.keyPick(press(1), [two], 0), { id: 4, index: 0 }); // the only one
  assert.equal(logic.keyPick(press(3), [two], 0), null);
  assert.equal(logic.keyPick(press(1), [two, four], 0), null); // which one?
  assert.deepEqual(logic.keyPick(press(1), [two, four], 5), { id: 5, index: 0 });
  assert.deepEqual(logic.keyPick(press(2), [two, four], 4), { id: 4, index: 1 });
  assert.equal(logic.keyPick(press(3), [two, four], 4), null); // not the third option of the other one
  assert.equal(logic.keyPick(press(1), [two, four], 9), null);
  assert.equal(logic.keyPick(press(1), [], 0), null);
  assert.equal(logic.keyPick({ code: 'KeyA', altKey: true }, [two], 0), null);
});

test('answer of autopilot that was not sent', () => {
  const answer = { id: 1, task: 1, at: now, kind: 'answer', author: 'autopilot', text: 'Blue' };
  const labels = (change) => logic.journal(state([task()], [{ ...answer, ...change }]), now).filter(({ key }) => key === 'm1').map(({ label }) => label);
  assert.deepEqual(labels({ not_sent: false }), ['Autopilot answered']);
  assert.deepEqual(labels({ not_sent: true }), ['Autopilot’s answer, not sent']);
});

test('what the user takes over from autopilot', () => {
  const need = question({ recommended: 0, held: false, auto_at: 0 });
  assert.equal(logic.mustHold(need), true); // the countdown can start later
  assert.equal(logic.mustHold({ ...need, auto_at: now }), true);
  assert.equal(logic.mustHold({ ...need, held: true }), false);
  assert.equal(logic.mustHold({ ...need, recommended: null }), false);
  assert.equal(logic.mustHold({ ...need, source: 'silence' }), false);
});

test('a text stays with the question that it was begun for', () => {
  const [first, second] = [question({ id: 4 }), question({ id: 5 })];
  assert.equal(logic.aim('y', undefined, first), 4);
  assert.equal(logic.aim('yes', 4, second), 4);
  assert.equal(logic.aim('yes', 0, second), 0); // written as a message, before the question
  assert.equal(logic.aim(' ', 4, second), undefined);
  // typed while the conversation was on its way, which then brings a question
  const began = logic.aim('y', undefined, null);
  assert.match(logic.moved(logic.aim('yes', began, first), first.id), /asks something now/);
});

test('options', () => {
  const need = question({ options: ['Yes (Recommended)', 'No (this session)'], recommended: 0 });
  assert.deepEqual(logic.option(need, 0), { text: 'Yes', recommended: true, scope: '' });
  assert.deepEqual(logic.option(need, 1), { text: 'No (this session)', recommended: false, scope: '' }); // only a permission has a scope
  const permission = question({ source: 'permission', options: ['Yes', "Yes, and don't ask again (this session)", "Yes, and don't ask again (this repository)"], recommended: null });
  assert.deepEqual([0, 1, 2].map((index) => logic.option(permission, index).scope), ['', 'until this session ends', 'saved for this repository']);
  assert.equal(logic.option(permission, 1).text, "Yes, and don't ask again");
});

test('a permission request keeps each character of the command', () => {
  assert.deepEqual(logic.request('Claude wants to run:\nrm *_old*\n# done'), { head: 'Claude wants to run:', detail: 'rm *_old*\n# done' });
  assert.deepEqual(logic.request('Claude wants to fetch a page'), { head: 'Claude wants to fetch a page', detail: '' });
  assert.deepEqual(logic.request('The second agent asks:\nRun *a*?'), { head: 'The second agent asks:', detail: 'Run *a*?' });
  assert.equal(logic.request('Which **one**?'), null);
});

test('an answer to an outdated question', () => {
  assert.equal(logic.moved(4, 4), '');
  assert.equal(logic.moved(0, 0), '');
  assert.match(logic.moved(4, 0), /no longer open.*new message/);
  assert.match(logic.moved(0, 4), /asks something now/);
  assert.match(logic.moved(4, 5), /asks something else now/);
  assert.equal(logic.openQuestion(task({ questions: [question({ id: 1, source: 'permission' }), question({ id: 2, source: 'silence' })] })).id, 2);
  assert.equal(logic.openQuestion(task({ questions: [question({ source: 'permission' })] })), null);
});

test('titles of cards', () => {
  assert.equal(logic.cardTitle('need', 'agent'), 'Needs your answer');
  assert.equal(logic.cardTitle('permission', 'agent'), 'Needs your permission');
  assert.equal(logic.cardTitle('need', 'agent', 'plan.md'), 'Needs your review');
  assert.match(logic.cardTitle('silence', 'agent'), /Its last words:$/);
  for (const author of ['router', 'system', undefined]) {
    assert.equal(logic.cardTitle('silence', author), 'The agent stopped without a result');
  }
});

test('refused requests', () => {
  for (const status of [400, 409, 500]) {
    assert.match(logic.refusal({ status, message: 'it is over' }, true), /Your text is still here/, String(status));
  }
  assert.match(logic.refusal({ status: 409, message: 'it is over' }, false), /^It is over\. Nothing was changed\. The page shows the new state now\.$/);
  assert.match(logic.refusal({ message: 'timeout' }, false), /may have counted/);
});

/** A text of the user to an agent. */
const text = (change = {}) => ({ id: 7, task: 1, author: 'user', recipient: 'task', kind: 'text', text: 'and the footer', state: 'delivered', reason: '', delivery: 3, at: now,
  question: 0, may_resend: false, may_arrive: false, may_discard: false, resending: false, unfinished: false, handled: '', waits_for: [], actions: [], ...change });
const actions = (entry) => logic.mark(entry).buttons.map((button) => button.do);

test('marks of a text to an agent', () => {
  assert.equal(logic.mark(text()), null);
  assert.equal(logic.mark(text({ state: 'queued', reason: 'A dialog is open.' })).text, 'A dialog is open.');
  assert.equal(logic.mark(text({ state: 'queued' }), { why: 'Later.' }).text, 'Later.');
  assert.equal(logic.mark(text({ state: 'queued', author: 'system', kind: 'note' })), null); // about another task
  assert.equal(logic.mark(text({ state: 'queued', author: 'system', reason: 'The agent is not listening.' })).text, 'The agent is not listening.');
  assert.deepEqual(actions(text({ state: 'sending' })), []);
  assert.deepEqual(actions(text({ state: 'unsent', reason: 'Over.' })), ['restore']);
  assert.deepEqual(actions(text({ state: 'unsent', author: 'router' })), []); // not the user's words
  assert.equal(logic.mark(text({ state: 'unsent' })).title, 'Not sent');
  const discarded = logic.mark(text({ state: 'unsent', discarded: true }));
  assert.equal(discarded.title, 'Discarded · delivery unknown');
  assert.match(discarded.buttons[0].help, /gets it twice/);
  assert.equal(logic.mark(text({ state: 'unsent', discarded: true, author: 'system' })).title, 'Delivery unknown'); // the hub gave it up
  const uncertain = { state: 'uncertain', may_arrive: true };
  assert.deepEqual(actions(text({ ...uncertain, may_resend: true })), ['resend', 'arrived']);
  assert.deepEqual(actions(text({ ...uncertain, may_discard: true })), ['arrived', 'discard']);
  const help = (change) => logic.mark(text({ ...uncertain, may_discard: true, ...change })).buttons[1].help;
  assert.match(help({}), /is over/);
  assert.match(help({ author: 'system' }), /write to the agent/); // the note after Start again
  assert.deepEqual(actions(text({ state: 'uncertain' })), []);
  assert.equal(logic.mark(text({ ...uncertain, may_resend: true })).title, 'May not have been read');
  assert.equal(logic.mark(text({ ...uncertain, resending: true })).title, 'Waits to be sent again');
});

test('marks of a message to the router', () => {
  const message = (change) => text({ task: 0, recipient: 'router', ...change });
  assert.equal(logic.mark(message({ handled: 'yes' })), null);
  assert.equal(logic.mark(message()).title, 'The router works on it');
  const asked = message({ handled: 'yes', waits_for: [4, 6] });
  assert.equal(logic.mark(asked).title, 'Waiting for a reply from task 4 and task 6');
  assert.deepEqual(actions(asked), ['dismiss']);
  const stopped = message({ handled: 'no', unfinished: true, waits_for: [4] });
  assert.equal(logic.mark(stopped).title, 'The router did not finish this');
  assert.match(logic.mark(stopped).text, /nothing/);
  assert.equal(logic.mark({ ...stopped, actions: [{ action: 'start' }] }).text, 'Already done:');
  assert.deepEqual(actions(stopped), ['again', 'dismiss']);
  assert.match(logic.mark(message({ state: 'uncertain', may_resend: true })).buttons[0].help, /the router gets it twice/);
});

test('texts that wait for a decision', () => {
  const list = [text({ id: 1, state: 'uncertain', delivery: 7, holds_up: true }), text({ id: 2, state: 'queued' }), text({ id: 3, state: 'queued', recipient: 'router' })];
  assert.deepEqual([...logic.heldUp(list).keys()], [2]);
  assert.equal(logic.heldUp([{ ...list[0], holds_up: false }, list[1]]).size, 0);
  assert.match(logic.heldUp([list[1]], true).get(2).why, /Start again/);
  const held = logic.heldUp(list).get(2);
  assert.deepEqual(logic.mark(list[1], held).buttons.map(({ do: action, data }) => [action, data]), [['blocker', { id: 1, delivery: 7 }], ['unblock', { id: 1, delivery: 7 }]]);
  assert.deepEqual(logic.mark(list[1], logic.heldUp(list, true).get(2)).buttons, []); // only Start again helps
  const reply = text({ id: 6, state: 'queued', recipient: 'router', author: 'agent' });
  assert.equal(logic.heldUp([text({ id: 5, recipient: 'router', state: 'uncertain', delivery: 8, holds_up: true }), reply], true).get(6).by.id, 5);
  const ended = { ...list[0], holds_up: false };
  const instruction = logic.heldUp([ended, text({ id: 7, state: 'queued', author: 'system' }), list[1]]);
  assert.deepEqual([...instruction.keys()], [7]);
  assert.match(instruction.get(7).why, /until you decide/);
  assert.equal(instruction.get(7).by, undefined);
});

test('what the router did', () => {
  assert.deepEqual(logic.did({ action: 'start', result: { task: 4 } }), { text: 'Started', task: 4 });
  assert.deepEqual(logic.did({ action: 'start', target: '4', result: { form: 7, state: 'submitted', task: 4 } }), { text: 'Started', task: 4 });
  assert.equal(logic.did({ action: 'start', target: 'web', result: { form: 7, state: 'open' } }).form, 7);
  assert.deepEqual(logic.did({ action: 'start', target: 'web', result: { form: 7, state: 'discarded' } }), { text: 'Prepared a new task, which you discarded', task: 0 });
  assert.deepEqual(logic.did({ action: 'propose', target: '123', result: { form: 7, state: 'open', task: null } }), { text: 'It waits for you to submit it:', task: 0, form: 7 });
  assert.deepEqual(logic.did({ action: 'propose', target: 'web', result: { form: 7, state: 'submitted', task: 9 } }), { text: 'You submitted it as', task: 9 });
  assert.deepEqual(logic.did({ action: 'propose', target: 'web', result: { form: 7, state: 'discarded', task: null } }), { text: 'You discarded it', task: 0 });
  assert.deepEqual(logic.did({ action: 'forward', target: '4' }), { text: 'Passed on to', task: 4 });
  assert.match(logic.did({ action: 'offer', target: '4', lost: true }).text, /over/);
  assert.deepEqual(logic.did({ action: 'answer' }), { text: 'Answered', task: 0 });
});

test('a router that cannot get messages', () => {
  const chat = [text({ id: 1, recipient: 'router', reason: 'old' }), text({ id: 2, recipient: 'router', state: 'queued', reason: 'It has “$”.' }),
    text({ id: 3, recipient: 'router', state: 'queued' }), text({ id: 4, recipient: 'task', state: 'queued' })];
  assert.equal(logic.routerBlocked(chat), 'It has “$”.');
  assert.deepEqual([...logic.heldUp(chat).keys()], [3]);
  assert.equal(logic.routerBlocked(chat.map((entry) => ({ ...entry, reason: '' }))), '');
  assert.equal(logic.routerBlocked([text({ recipient: 'router', state: 'uncertain', resending: true, reason: 'Why.' })]), 'Why.');
});

test('count of Chat', () => {
  const chat = [text({ id: 1, recipient: 'user', author: 'router' }), text({ id: 5, recipient: 'user', author: 'router' }), text({ id: 6, recipient: 'router' }),
    text({ id: 7, recipient: 'router', unfinished: true }), text({ id: 8, recipient: 'router', may_resend: true })];
  assert.deepEqual(logic.chatCount({ chat, chat_read: 1 }), { fresh: 1, stuck: 2 });
});

test('conversation', () => {
  const steps = ['test', 'fix', 'test'];
  const step = (id, name) => text({ id, kind: 'step', author: 'agent', recipient: 'user', text: name });
  const asks = (id, number, recipient = 'user') => text({ id, kind: 'question', author: 'agent', recipient, question: number });
  const shown = logic.conversation([step(1, 'test'), step(2, 'fix'), step(3, 'test'), step(4, 'gone'), asks(5, 1), asks(6, 2), asks(7, 2, 'task')], task({ steps, questions: [question({ id: 2 })] }));
  assert.deepEqual(shown.map(({ id, count }) => [id, count]), [[1, '1 of 3'], [2, '2 of 3'], [3, '3 of 3'], [4, ''], [5, undefined], [7, undefined]]);
  assert.deepEqual(logic.stageOf('reviewing: reads: all'), { name: 'reviewing', label: 'In review', phrase: 'reads: all' });
  assert.equal(logic.stageOf('waiting').phrase, '');
  assert.equal(logic.reportedAt([step(1, 'test'), text({ at: now + 1 })]), now);
});

test('notes about other tasks take one line', () => {
  const note = (id, change = {}) => text({ id, kind: 'note', author: 'system', text: `Task #${id} has started.`, ...change });
  const list = [note(1), note(2, { state: 'queued' }), text({ id: 3 }), note(4), note(5, { state: 'uncertain' }), note(6, { state: 'queued' }),
    text({ id: 7, kind: 'note', author: 'router' }), text({ id: 8, kind: 'note', author: 'system', recipient: 'user' })];
  const shown = logic.foldNotes(list);
  assert.deepEqual(shown.map(({ id, notes }) => [id, notes?.map((entry) => entry.id)]),
    [[1, [1, 2, 4, 6]], [3, undefined], [5, undefined], [7, undefined], [8, undefined]]); // 5 needs a decision
  assert.equal(logic.notesLine(shown[0].notes), 'The hub told the agent that 4 other tasks have started (2 not read yet)');
  assert.equal(logic.notesLine([list[0]]), 'The hub told the agent that another task has started');
  assert.equal(logic.notesLine([list[1]]), 'The hub told the agent that another task has started (not read yet)');
});

test('line below the title', () => {
  assert.match(logic.headline(task({ state: 'lost' }), 0), /write below/);
  assert.match(logic.headline(task({ state: 'lost' }), 1), /A text of yours waits: Start again .* gets it\./);
  assert.match(logic.headline(task({ state: 'lost' }), 2), /2 texts of yours wait: .* gets them\./);
  assert.match(logic.headline(task({ state: 'done', result_kind: 'bad' }), 0), /^Failed\. Write below/);
});

test('buttons of a task', () => {
  const of = (change, run) => logic.buttons(task({ ...change, run: { state: 'active', turn: 'busy', session: true, ...run } }));
  const names = ({ ask, ...can }) => Object.keys(can).filter((name) => can[name]);
  assert.deepEqual(names(of({})), ['open', 'stop', 'close']);
  assert.match(of({}).ask, /at work/);
  assert.match(of({}, { turn: 'idle' }).ask, /no result yet/);
  assert.deepEqual(names(of({}, { state: 'starting' })), ['open']);
  assert.deepEqual(names(of({ state: 'lost' }, { state: 'ended', session: false })), ['restart']);
  assert.equal(of({ state: 'done' }, { turn: 'idle' }).ask, '');
  assert.match(of({ state: 'done' }).ask, /at work again/);
});

test('keys and place of a menu', () => {
  assert.deepEqual(['ArrowDown', 'ArrowUp', 'Home', 'End', 'a'].map((key) => logic.menuMove(key, 1, 3)), [2, 0, 0, 2, -1]);
  assert.deepEqual([logic.menuMove('ArrowDown', 2, 3), logic.menuMove('ArrowUp', 0, 3)], [0, 2]);
  assert.deepEqual([logic.menuMove('ArrowDown', -1, 3), logic.menuMove('ArrowUp', -1, 3)], [0, 2]);
  assert.equal(logic.menuStart(50, 100, 400), 50);
  assert.equal(logic.menuStart(350, 100, 400), 300);
  assert.equal(logic.menuStart(50, 100, 80), 0);
});

test('links of a result', () => {
  assert.deepEqual(logic.links('See [the **fix**](https://a.example/x), https://a.example/r/pull/12. And https://a.example/c/commit/0123456789 (https://a.example/x)'), [
    { url: 'https://a.example/x', label: 'the fix' }, { url: 'https://a.example/r/pull/12', label: '#12' }, { url: 'https://a.example/c/commit/0123456789', label: '0123456' }]);
  assert.deepEqual(logic.links('[bad](javascript:alert(1))'), []);
});

test('summary of Done', () => {
  const done = (id, project, minutes, change = {}) => task({ id, project, state: 'done', result: `**${id}**`, result_kind: 'good', finished_at: now - minutes * minute, ...change });
  const tasks = [done(1, 'web/shop', 5), done(2, 'tools/backup', 30, { result_kind: 'bad' }), done(3, 'web/shop', 50), done(4, 'web/shop', 1, { state: 'moved', result: '', result_kind: '' })];
  const { line, projects } = logic.outcome(tasks);
  assert.equal(line, '2 completed, 1 failed, 1 moved in 2 projects');
  assert.deepEqual(projects.map(({ project, results }) => [project, results.map(({ task: { id }, bad, text: words }) => [id, bad, words])]), [
    ['tools/backup', [[2, true, '2']]], ['web/shop', [[3, false, '3'], [1, false, '1'], [4, false, 'Another session has taken over this work']]]]);
  assert.equal(logic.outcome([]).line, '');
  assert.deepEqual(logic.byEnd(tasks).map(({ id }) => id), [4, 1, 2, 3]);
  assert.equal(logic.isRecent(tasks[0], now), true);
  assert.equal(logic.isRecent(done(5, 'a', 24 * 60 + 1), now), false);
  assert.equal(logic.plain('Faster.\n\n| a | b |\n| --- | --- |\n\n```go\nx := 1\n```\nMerged.'), 'Faster. Merged.');
});

/** A storage of the browser. */
function storage(room = Infinity) {
  const items = new Map();
  const setItem = (name, value) => {
    if (value.length > room) {
      throw new Error('QuotaExceededError');
    }
    items.set(name, value);
  };
  return { getItem: (name) => items.get(name) ?? null, setItem, removeItem: (name) => items.delete(name), size: () => items.size, setRoom: (size) => { room = size; } };
}

test('a text whose answer is lost is sent again as it was', async () => {
  const taken = new Map(); // by the hub, which takes each key once
  const lost = [true, true, false];
  const hub = async ({ key, task: id, text: words, images }) => {
    taken.set(key, [id, words, images]);
    if (lost.shift()) {
      throw new Error('connection lost');
    }
  };
  const session = storage();
  const first = logic.outbox(session, 'taskhub work outbox', hub);
  await assert.rejects(first.send(4, 'and the footer', [7]), /connection lost/);
  assert.equal(first.pending(4).text, 'and the footer');
  assert.equal(first.pending(0), null);
  // the user has typed a space
  await assert.rejects(first.send(4, 'and the footer ', [7]), /connection lost/);
  // the page is loaded again; another hub knows nothing about it
  assert.equal(logic.outbox(session, 'taskhub personal outbox', hub).pending(4), null);
  const second = logic.outbox(session, 'taskhub work outbox', hub);
  const { text: words, images } = second.pending(4);
  await second.send(4, words, images);
  assert.deepEqual([...taken.values()], [[4, 'and the footer', [7]]]);
  assert.equal(second.pending(4), null);
  assert.equal(session.size(), 0);
  await second.send(4, 'and the footer', []); // now it is a new text
  assert.equal(taken.size, 2);
});

test('a text is sent only if its key is kept', async () => {
  const taken = new Map();
  const session = storage(200);
  const hub = async ({ key, text: words }) => {
    taken.set(key, words);
    throw new Error('connection lost');
  };
  const outbox = logic.outbox(session, 'outbox', hub);
  await assert.rejects(outbox.send(1, 'short', []), /connection lost/);
  const long = 'x'.repeat(200);
  const error = await outbox.send(2, long, []).catch((reason) => reason);
  assert.deepEqual([...taken.values()], ['short']); // nothing went to the hub
  assert.equal(outbox.pending(2), null); // so the page does not offer Send again
  assert.match(logic.refusal(error, true), /was not sent\. Your text is still here/);
  assert.equal(logic.outbox(session, 'outbox', hub).pending(1).text, 'short');
  session.setRoom(1000);
  await assert.rejects(outbox.send(2, long, []), /connection lost/);
  const again = logic.outbox(session, 'outbox', hub); // the page is loaded again
  await assert.rejects(again.send(2, again.pending(2).text, []), /connection lost/);
  assert.equal(taken.size, 2); // the same key
});

test('only a refusal proves that the hub has not taken a text', async () => {
  let status = 0;
  const outbox = logic.outbox(storage(), 'outbox', async () => {
    throw Object.assign(new Error('no'), { status });
  });
  for (const [code, stays] of [[500, true], [409, false]]) {
    status = code;
    await assert.rejects(outbox.send(0, 'a', []));
    assert.equal(outbox.pending(0) !== null, stays, String(code));
  }
  status = undefined;
  await assert.rejects(outbox.send(0, 'a', []));
  outbox.forget(0); // the user wants to change it
  assert.deepEqual(outbox.all(), []);
  assert.match(logic.unsure('timeout'), /\(timeout\), so it may have arrived/);
  assert.match(logic.unsure(''), /this text, so it may have arrived/);
});

test('texts that are left when another hub answers', () => {
  const box = (id, words, busy = false) => ({ id, text: words, busy });
  assert.deepEqual(logic.leftover([box(0, 'draft'), box(1, ' '), box(2, 'sent', true), box(3, 'answer', true), box(4, 'lost')],
    [{ task: 2, text: 'sent' }, { task: 4, text: 'lost' }, { task: 5, text: 'before the reload' }]),
  { unsent: ['draft'], unsure: ['sent', 'lost', 'before the reload', 'answer'] });
});

/** A hub that answers a request when the test says so. */
function slowHub() {
  const saved = [];
  const waiting = [];
  return {
    saved,
    save: (value) => {
      saved.push(value);
      return new Promise((done) => waiting.push(done));
    },
    async answer(ok = true) {
      waiting.shift()(ok);
      await new Promise(setImmediate);
    },
  };
}

const never = 1_000_000;

test('drafts are saved one after another', async () => {
  const { saved, save, answer } = slowHub();
  const saver = logic.saver(save, never);
  saver.set('a');
  saver.set('ab');
  saver.flush();
  assert.deepEqual(saved, ['ab']); // the last text only
  saver.set('abc');
  let done = false;
  saver.flush().then(() => { done = true; });
  assert.deepEqual(saved, ['ab']); // the first request is still on its way
  await answer();
  assert.deepEqual(saved, ['ab', 'abc']);
  assert.equal(done, false); // the text itself must wait for the draft
  await answer();
  assert.equal(done, true);
  assert.equal(saver.flush(), null);
  saver.set('abcd');
  saver.drop();
  assert.equal(saver.flush(), null);
});

test('a draft is saved while the user still types', (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const { saved, save } = slowHub();
  const saver = logic.saver(save, 400);
  for (const text of ['a', 'ab', 'abc', 'abcd']) {
    saver.set(text);
    t.mock.timers.tick(150);
  }
  assert.deepEqual(saved, ['abc']);
});

test('a draft that was not saved waits for the next flush', async () => {
  const { saved, save, answer } = slowHub();
  const saver = logic.saver(save, never);
  saver.set('a');
  saver.flush();
  await answer(false);
  assert.deepEqual(saved, ['a']);
  saver.flush();
  await answer();
  assert.deepEqual(saved, ['a', 'a']);
  assert.equal(saver.flush(), null);
});

test('a page that goes away does not wait for an older request', async () => {
  const { saved, save, answer } = slowHub();
  const saver = logic.saver(save, never);
  saver.set('a');
  saver.leave();
  saver.leave();
  assert.deepEqual(saved, ['a']); // it is on its way
  saver.set('ab');
  saver.leave();
  saver.leave();
  assert.deepEqual(saved, ['a', 'ab']);
  saver.set('abc'); // the page was only in the background
  await answer();
  assert.deepEqual(saved, ['a', 'ab']); // 'ab' must not come after 'abc'
  await answer();
  assert.deepEqual(saved, ['a', 'ab', 'abc']);
  await answer();
  assert.equal(saver.flush(), null);
});

test('a draft stays in the browser until the hub has it', async () => {
  const session = storage();
  let isUp = false;
  const hub = [];
  const open = () => logic.drafts(session, 'drafts', async (draft) => isUp && hub.push(draft) > 0, never);
  const first = open();
  first.keep(4, 'the last words', 7);
  first.keep(0, 'a new task', 0);
  await first.flush(4);
  await first.flush(0);
  // the page is loaded again
  const second = open();
  assert.deepEqual(second.get(4), { task: 4, text: 'the last words', question: 7 });
  assert.equal(second.get(0).text, 'a new task');
  assert.equal(second.get(5), null);
  isUp = true;
  await second.flush(4);
  assert.deepEqual(hub, [{ task: 4, text: 'the last words', question: 7 }]);
  assert.deepEqual(second.all().map(({ task: id }) => id), [0]);
  await second.flush(0); // the page can lose its storage: the hub must have this one too
  assert.deepEqual(hub.pop(), { task: 0, text: 'a new task', question: 0 });
  assert.deepEqual(second.all(), []);
  isUp = false;
  second.keep(4, 'more', 0);
  await second.flush(4);
  second.forget(4); // it was sent
  isUp = true;
  second.leave();
  assert.equal(hub.length, 1);
  assert.equal(session.size(), 0);
  // without room in the browser the hub gets it all the same
  session.setRoom(10);
  second.keep(4, 'a long text', 0);
  await second.flush(4);
  assert.equal(hub.at(-1).text, 'a long text');
});

test('notes on a document', () => {
  const note = (from, to, words) => ({ from, to, text: words });
  let notes = [];
  for (const one of [note(12, 15, 'b'), note(3, 3, 'a'), note(0, 0, 'all'), note(12, 12, 'first line')]) {
    notes = logic.setNote(notes, one);
  }
  assert.deepEqual(notes.map(({ text: words }) => words), ['all', 'a', 'first line', 'b']);
  assert.equal(logic.notesText({ name: 'plan.md', notes }), 'Notes on plan.md:\n\n## whole file\nall\n\n## line 3\na\n\n## line 12\nfirst line\n\n## lines 12-15\nb');
  const changed = logic.setNote(notes, note(12, 15, 'c'));
  assert.equal(logic.noteAt(changed, { from: 12, to: 15 }).text, 'c');
  assert.equal(changed.length, 4);
  assert.equal(logic.noteAt(notes, { from: 12, to: 15 }).text, 'b'); // what is on its way to the hub does not change
  assert.equal(logic.noteAt(logic.setNote(notes, note(3, 3, ' \n')), { from: 3, to: 3 }), null);
  assert.equal(logic.noteLine({ notes: 2, asked: 0, replied: 0 }, null), '2 notes');
  assert.equal(logic.noteLine({ notes: 2, asked: 0, replied: 0 }, { text: { notes: [] } }), '');
});

test('answers to questions in a document', () => {
  const asked = { question: 2, from: 3, to: 4, options: ['Yes (Recommended)', 'No'], recommended: 0 };
  let notes = [{ from: 3, to: 4, text: 'a note' }];
  assert.deepEqual(logic.answerAt(notes, asked), { picked: -1, words: '' });
  notes = logic.setNote(notes, { ...asked, text: 'Yes' });
  assert.deepEqual(notes, [{ from: 3, to: 4, text: 'a note' }, { from: 3, to: 4, text: 'Yes', question: 2 }]); // as the hub sends it
  assert.deepEqual(logic.answerAt(notes, asked), { picked: 0, words: '' });
  assert.equal(logic.noteAt(notes, { from: 3, to: 4 }).text, 'a note');
  assert.equal(logic.noteLine({ notes: 0, asked: 3, replied: 0 }, { text: { notes } }), '1 of 3 questions answered · 1 note');
  assert.equal(logic.noteLine({ notes: 0, asked: 1, replied: 0 }, null), '0 of 1 question answered');
  assert.match(logic.notesText({ name: 'a', notes }), /## lines 3-4, answer to question 2\nYes$/);
  notes = logic.setNote(notes, { ...asked, text: 'Later' });
  assert.deepEqual(logic.answerAt(notes, asked), { picked: -1, words: 'Later' });
  assert.equal(logic.setNote(notes, { ...asked, text: '' }).length, 1);
});

test('the questions of a document in the card of a task', () => {
  const questions = [{ from: 1, to: 1, options: ['Yes (Recommended)', 'No'], recommended: 0 }, { from: 3, to: 4, options: [] }];
  const first = { ...questions[0], question: 1 };
  let notes = [{ from: 1, to: 1, text: 'a note' }];
  assert.equal(logic.firstOpen(questions, notes), 0); // a note is no answer
  notes = logic.setNote(notes, { ...first, text: logic.pickedText(notes, first, 1) });
  assert.equal(logic.answerAt(notes, first).picked, 1);
  assert.equal(logic.firstOpen(questions, notes), 1);
  assert.equal(logic.pickedText(notes, first, 0), 'Yes');
  assert.equal(logic.pickedText(notes, first, 1), ''); // taken back
  assert.equal(logic.firstOpen(questions, [...notes, { from: 3, to: 4, text: 'Card', question: 2 }]), -1);
  assert.equal(logic.firstOpen([], notes), -1);
});

test('when the page reads the document for the card', () => {
  assert.equal(logic.mustRead({ asked: 0, saves: 2 }, undefined, false), false);
  assert.equal(logic.mustRead({ asked: 1, saves: 0 }, undefined, false), true);
  assert.equal(logic.mustRead({ asked: 1, saves: 2 }, { saves: 2 }, false), false);
  assert.equal(logic.mustRead({ asked: 1, saves: 3 }, { saves: 2 }, false), true); // another page
  assert.equal(logic.mustRead({ asked: 1, saves: 3 }, { saves: 2 }, true), false); // what the user types here goes first
  assert.equal(logic.mustRead({ asked: 1, saves: 0, review: 'main...HEAD' }, undefined, false), false); // it has no document
});

test('a save of the page itself is no reason to read the document again', () => {
  const known = { ...logic.pageNotes([], null), saves: 7 }; // 7 from pages before this one
  const saved = (number) => logic.takeNotes(known, { ...known, number }, []);
  const reads = (saves) => logic.mustRead({ asked: 1, saves }, known, false);
  saved(1);
  assert.equal(reads(8), false);
  saved(2);
  assert.equal(reads(9), false);
  saved(5); // 3 and 4 were not taken over, because the user typed on
  assert.equal(reads(12), false);
  saved(6);
  assert.equal(reads(14), true); // another page has saved too
});

test('the keys that a card names', () => {
  assert.match(logic.keyHint(0, 2), /↵ picks, and sends the picked answer$/);
  assert.doesNotMatch(logic.keyHint(2, 0), /sends/); // nothing there goes with Enter
  assert.match(logic.keyHint(2, 1), /second ↵ sends only one to the whole document$/);
});

test('the button that sends a card', () => {
  const of = (change) => logic.sendButton({ asked: 0, picked: -1, written: 0, sending: false, ...change });
  assert.deepEqual(of({}), { label: 'Send reply', action: 'reply', disabled: true });
  assert.deepEqual(of({ picked: 0 }), { label: 'Send reply', action: 'reply', disabled: false });
  assert.deepEqual(of({ written: 1 }), { label: 'Send reply', action: 'reply', disabled: true }); // the document has its own button
  assert.deepEqual(of({ asked: 2 }), { label: 'Send answers', action: 'send-notes', disabled: true });
  assert.deepEqual(of({ asked: 2, written: 1 }), { label: 'Send answers', action: 'send-notes', disabled: false });
  assert.deepEqual(of({ asked: 2, written: 1, picked: 0 }), { label: 'Send reply', action: 'reply', disabled: false }); // the notes go with it
  assert.deepEqual(of({ asked: 2, written: 1, sending: true }), { label: 'Sending…', action: 'send-notes', disabled: true });
});

test('the block that a question stands below', () => {
  const blocks = [[0, 0], [1, 1], [3, 5], [4, 4], [8, 8]].map(([from, to]) => ({ from, to }));
  const of = (to) => logic.blockOf(blocks, { from: to, to });
  assert.deepEqual([1, 2, 3, 4, 7, 8, 20].map(of), [1, 1, 2, 3, 3, 4, 4]);
  assert.equal(logic.blockOf([{ from: 0, to: 0 }, { from: 3, to: 3 }], { from: 1, to: 1 }), 0); // empty lines at the start
});

test('notes that no answer has sent', () => {
  const of = (unsent, answered = false, draft = null) => logic.unsentNotes({ unsent_notes: unsent, answered }, draft);
  assert.equal(of(0), '');
  assert.equal(of(1), '1 note was not sent with an answer');
  assert.equal(of(2), '2 notes were not sent with an answer');
  assert.equal(of(0, true), '');
  assert.equal(logic.unsentNotes({ unsent_notes: 2, asked: 1, answered: false }, null), '2 answers and notes were not sent with an answer');
  // with notes that the hub did not save
  const draft = { text: { notes: [{ from: 1, to: 1, text: 'no' }] } };
  assert.equal(of(0, false, draft), '1 note was not sent with an answer');
  assert.equal(of(0, true, draft), 'your last changes to the notes were not sent');
  assert.equal(of(1, false, { text: { notes: [] } }), '');
});

test('notes of a page and of another one', () => {
  const note = (line, words) => ({ from: line, to: line, text: words });
  const review = { name: 'plan.md', ...logic.pageNotes([note(1, 'one')], null) };
  assert.deepEqual([review.number, review.seen, review.was, review.notes], [0, 0, [note(1, 'one')], [note(1, 'one')]]);
  assert.notEqual(review.page, logic.pageNotes([], null).page);
  Object.assign(review, { number: 1, notes: [note(1, 'one'), note(3, 'mine')] });
  const sent = { ...review };
  // the page is loaded again, or opens the document again, before the hub has the notes
  const again = logic.pageNotes([note(1, 'one'), note(4, 'other')], { text: sent });
  assert.deepEqual(again, { page: sent.page, number: 1, seen: 0, was: [note(1, 'one')], notes: sent.notes });
  // the hub has saved them
  assert.equal(logic.takeNotes(review, sent, [note(1, 'one'), note(3, 'mine')]), false);
  const all = [note(1, 'one'), note(3, 'mine'), note(4, 'other')];
  assert.equal(logic.takeNotes(review, sent, all), true);
  assert.deepEqual([review.page, review.number, review.seen, review.was, review.notes], [sent.page, 1, 1, all, all]);
});

test('Esc keeps the text of another page', () => {
  for (const [text, typed, before, want] of [
    ['b\n\na', 'a', '', 'b'], // both have written a note
    ['xb\n\nxa', 'xa', 'x', 'xb'], // both have changed one
    ['b\n\nac', 'ac', 'b', 'b'], // a second time
    ['b', '', '', 'b'], // the user has typed nothing
    ['new\n\nx', 'x', 'x', 'new\n\nx'], // also if the other one ends with the same words
    ['y', '', 'x', 'y'], // the user has deleted his text
    ['b\n\na2', 'a', '', 'b\n\na2'], // the other one has gone on with the note of both
  ]) {
    assert.equal(logic.textBefore(text, typed, before), want, JSON.stringify([text, typed, before]));
  }
});

test('a refused save after which nothing is to be sent', () => {
  const of = (notes, error) => logic.hasNothingToSend({ notes }, error);
  const notes = [{ from: 1, to: 1, text: 'no' }];
  assert.equal(of([], { status: 409 }), true);
  assert.equal(of([], { status: 409, notesText: 'of another page' }), true); // the hub has them
  assert.equal(of(notes, { status: 409 }), true); // another note was deleted, and the agent has this one
  assert.equal(of(notes, { status: 409, notesText: 'no' }), false);
  for (const status of [undefined, 400, 500]) { // the hub may still save it
    assert.equal(of([], { status }), false);
    assert.equal(of(notes, { status }), false);
  }
});

test('movement in a document', () => {
  for (const [key, to] of [['ArrowDown', 5], ['ArrowUp', 3], ['PageDown', 14], ['PageUp', 0], ['^d', 14], ['^u', 0], ['Home', 0], ['End', 29], ['Enter', -1], ['', -1]]) {
    assert.equal(logic.documentMove(key, 4, 30), to, key);
  }
  assert.equal(logic.documentMove('ArrowDown', 29, 30), 29);
});

test('what the user can do with a document', () => {
  const notes = [{ from: 1, to: 1, text: 'no' }];
  const of = (change) => logic.documentState({ open: false, notes, unsaved: false, unsent: 0, answered: false, ...change });
  assert.deepEqual(of({ open: true, unsaved: true }), { edit: true, put: false, line: '' });
  assert.equal(of({}).put, false);
  assert.match(of({}).line, /can only be read/);
  assert.equal(of({ answered: true }).put, false); // the agent got them, also if another page sent them
  assert.equal(of({ unsent: 1 }).put, true);
  assert.equal(of({ unsent: 1, notes: [] }).put, true); // another page has written it
  assert.match(of({ unsent: 1 }).line, /did not get these notes/);
  assert.equal(of({ unsaved: true, notes: [], unsent: 1 }).put, false);
  assert.match(of({ unsaved: true }).line, /did not get these notes/);
  assert.equal(of({ unsaved: true, answered: true }).put, true);
  assert.match(of({ unsaved: true, answered: true }).line, /last changes/);
});

test('an answer waits until the hub has the notes', async () => {
  const { saved, save, answer } = slowHub();
  const drafts = logic.drafts(storage(), 'notes', save, never);
  const why = () => 'no connection';
  await logic.saveNotes(drafts, 5, why); // there are none
  drafts.keep(5, { name: 'plan.md', notes: [{ from: 1, to: 1, text: 'no' }] });
  let done = false;
  const first = logic.saveNotes(drafts, 5, why).then(() => { done = true; });
  await new Promise(setImmediate);
  assert.equal(done, false);
  await answer();
  await first;
  assert.equal(saved.length, 1);
  // the hub does not answer
  drafts.keep(5, { name: 'plan.md', notes: [] });
  const failed = assert.rejects(logic.saveNotes(drafts, 5, why), (error) => {
    assert.match(logic.refusal(error, true), /could not be saved \(no connection\), so nothing was sent\. Your text is still here/);
    return error.unsaved === true;
  });
  await answer(false);
  await failed;
});

test('notes that were not saved stay, also without room in the browser', async () => {
  for (const room of [undefined, 10]) {
    const session = storage();
    if (room) {
      session.setRoom(room);
    }
    const drafts = logic.drafts(session, 'notes', async () => false, never); // the question has closed
    drafts.keep(5, { name: 'plan.md', notes: [{ from: 1, to: 1, text: 'no' }] });
    await assert.rejects(logic.saveNotes(drafts, 5, () => 'it is over'), { unsaved: true });
    const { notes } = drafts.get(5).text;
    assert.equal(logic.documentState({ open: false, notes, unsaved: true, unsent: 0, answered: false }).put, true);
    drafts.forget(5);
    assert.equal(drafts.get(5), null);
  }
});

test('a receipt that fails is sent again', async () => {
  const told = [];
  let isUp = false;
  const receipts = logic.receipts(async (name, upTo) => {
    if (!isUp) {
      throw new Error('connection lost');
    }
    told.push([name, upTo]);
  });
  await assert.rejects(receipts.send('chat', 5));
  isUp = true;
  const [one, same] = await Promise.all([receipts.send('chat', 5), receipts.send('chat', 5)]);
  assert.deepEqual([one, same], [true, false]);
  assert.equal(await receipts.send('chat', 4), false);
  assert.equal(await receipts.send(3, 4), true); // a result of task 3
  assert.equal(await receipts.send('chat', 6), true);
  assert.deepEqual(told, [['chat', 5], [3, 4], ['chat', 6]]);
});

const pull = (change = {}) => ({ id: 1, task: 4, task_title: 'Fix it', project: 'web/shop', url: 'https://github.com/o/shop/pull/12', title: 'Faster list', state: 'OPEN',
  draft: false, mergeable: 'MERGEABLE', review: '', checks: '', unresolved: 0, comments: 0, error: '', checked_at: now, ...change });

test('labels and buttons of a pull request', () => {
  for (const [change, labels, fixes] of [
    [{}, [], []],
    [{ state: '' }, ['Not checked yet'], []],
    [{ state: '', error: 'offline' }, [], []],
    [{ state: 'MERGED', checks: 'FAILURE', unresolved: 1 }, ['Merged'], []],
    [{ state: 'CLOSED', mergeable: 'CONFLICTING' }, ['Closed'], []],
    [{ draft: true, mergeable: 'CONFLICTING', checks: 'ERROR', review: 'CHANGES_REQUESTED' }, ['Draft', 'Conflicts', 'Checks failed', 'Changes requested'], ['conflicts', 'comments', 'checks']],
    [{ task: 0, mergeable: 'CONFLICTING', checks: 'FAILURE', review: 'CHANGES_REQUESTED' }, ['Conflicts', 'Checks failed', 'Changes requested'], []],
    [{ mergeable: 'UNKNOWN', checks: 'PENDING', review: 'APPROVED', unresolved: 1, comments: 2 }, ['Checks running', 'Approved', '1 open review comment', '2 comments'], ['comments']],
  ]) {
    assert.deepEqual(logic.pullLabels(pull(change)).map(({ text }) => text), labels);
    assert.deepEqual(logic.pullFixes(pull(change)).map(({ what }) => what), fixes);
  }
});

test('name, order and search of pull requests', () => {
  assert.equal(logic.pullName(pull().url), 'shop#12');
  assert.deepEqual(logic.pullOrder([pull(), pull({ id: 2 }), pull({ id: 3, state: 'MERGED' }), pull({ id: 4, state: '' })]).map(({ id }) => id), [4, 2, 1, 3]);
  const own = (id) => pull({ id, task: 0, task_title: '' });
  assert.deepEqual(logic.pullOrder([pull({ id: 3, state: 'MERGED' }), pull(), pull({ id: 2 }), own(5), own(9)]).map(({ id }) => id), [2, 1, 5, 9, 3]);
  assert.deepEqual([logic.pullPath(pull()), logic.pullPath(own(5))], ['/api/pulls/1', '/api/inbox/5']);
  for (const [search, found] of [['', true], ['faster SHOP', true], ['shop#12', true], ['#4', true], ['#12', false], ['fix', true], ['draft', false]]) {
    assert.equal(logic.matchesPull(pull(), search), found, search);
  }
});

const item = (change = {}) => ({ id: 1, url: 'https://github.com/o/shop/issues/7', kind: 'issue', reason: 'assigned', title: 'Slow list', author: 'mira', project: 'web/shop', updated_at: 5, task: 0, bot: false, draft: false, labels: [{ name: 'Bug', color: 3 }], ...change });

test('labels, number and search of the inbox', () => {
  assert.deepEqual(logic.inboxLabels(item()), { kind: 'Issue', reason: 'Assigned to you', start: 'Start task' });
  assert.deepEqual(logic.inboxLabels(item({ kind: 'pull', reason: 'review' })), { kind: 'Pull request', reason: 'Review requested', start: 'Start review' });
  assert.deepEqual(logic.inboxLabels(item({ kind: 'pull', reason: 'open' })), { kind: 'Pull request', reason: 'Open', start: 'Start review' });
  assert.equal(logic.inboxCount({ items: [item(), item({ task: 3 }), item({ reason: 'open' }), item()] }), '3 (2)');
  assert.equal(logic.inboxCount({ items: [item({ task: 3 })] }), '1 (0)');
  assert.equal(logic.inboxCount({ items: [item({ reason: 'open' })] }), '0');
  assert.equal(logic.matchesInbox(item({ draft: true }), 'draft'), true);
  assert.equal(logic.pullName('https://github.com/o/docs/discussions/40'), 'docs#40');
  for (const [search, found] of [['', true], ['slow MIRA', true], ['shop#7', true], ['#4', true], ['#7', false], ['assigned issue', true], ['bug', true], ['review', false]]) {
    assert.equal(logic.matchesInbox(item({ task: 4 }), search), found, search);
  }
});

test('groups of the labels', () => {
  const { labels } = logic.inboxChoices([item({ labels: ['kind/bug', 'ui', 'Area/shop', 'area/cart', 'docs', '/odd', 'open/', 'kind/a/b'].map((name) => ({ name, color: 1 })) })], { author: '', label: '' });
  const groups = logic.labelGroups(labels);
  assert.deepEqual(groups.map(({ name }) => name.toLowerCase()), ['', 'area', 'kind']);
  assert.deepEqual(groups.map((group) => group.labels), [['/odd', 'docs', 'open/', 'ui'], ['area/cart', 'Area/shop'], ['kind/a/b', 'kind/bug']]);
  assert.deepEqual(logic.labelGroups([]), []);
});

test('what follows the submit of a review in agterm', () => {
  const item = { submitted: 'R', url: 'https://github.com/Acme/Shop/pull/7' };
  const other = { submitted: 'Q', url: 'https://github.com/acme/shop/pull/8' };
  const after = (items, asked = false, open = '') => logic.afterDiff(items, { id: 'R', asked }, open);
  assert.equal(after([other]), null); // not submitted yet
  assert.equal(after([other, item]), item);
  assert.equal(after([item], true), null); // it asks once
  assert.equal(after([item], false, 'Shop#8'), null); // the user reads the changes of another one
  assert.equal(after([item], false, 'Shop#7'), item);
});

test('a browser shows each review that has left the inbox once', () => {
  const kept = new Map();
  const storage = { getItem: (name) => kept.get(name) ?? null, setItem: (name, value) => kept.set(name, value), removeItem: (name) => kept.delete(name) };
  const load = () => logic.shownReviews(storage, 'left');
  const [a, b] = [7, 8].map((number) => ({ id: `R${number}`, url: `https://github.com/acme/shop/pull/${number}` }));
  let shown = load();
  assert.equal(shown.next([], ''), null);
  assert.equal(shown.next([a, b], ''), a);
  assert.equal(shown.next([a, b], ''), a); // it is shown only when its dialog opens
  assert.equal(shown.next([a, b], 'Shop#8'), b); // the changes of that one are open
  assert.equal(shown.next([a, b], 'Shop#9'), null);
  const tab = load();
  shown.add('R7');
  assert.equal(shown.next([a, b], ''), b);
  assert.equal(shown.next([a, b], 'Shop#7'), null);
  assert.equal(tab.next([a, b], ''), b); // another tab knows it at once
  shown = load(); // the page is loaded again
  assert.equal(shown.next([a, b], ''), b);
  shown.add('R8');
  assert.equal(load().next([a, b], ''), null);
  assert.equal(load().next([b], ''), null); // the hub does not return the first one any more
  assert.deepEqual([...kept], [['left', '["R8"]']]);
  assert.equal(load().next([], ''), null);
  assert.equal(kept.size, 0);
});

test('filters of the inbox', () => {
  const items = [item({ id: 1 }), item({ id: 2, author: 'Renovate', bot: true, labels: [{ name: 'bug', color: 3 }, { name: 'deps', color: 4 }] }), item({ id: 3, author: '', labels: [] })];
  const all = { by: '', author: '', label: '', draft: '' };
  for (const [change, want] of [[{}, [1, 2, 3]], [{ by: 'people' }, [1, 3]], [{ by: 'bots' }, [2]], [{ author: 'MIRA' }, [1]], [{ label: 'BUG' }, [1, 2]], [{ by: 'people', label: 'deps' }, []]]) {
    assert.deepEqual(items.filter((one) => logic.keepsInbox(one, { ...all, ...change })).map(({ id }) => id), want, JSON.stringify(change));
  }
  for (const [draft, want] of [['', [true, true]], ['ready', [false, true]], ['draft', [true, false]]]) {
    assert.deepEqual([item({ draft: true }), item()].map((one) => logic.keepsInbox(one, { ...all, draft })), want, draft);
  }
  assert.deepEqual(logic.inboxChoices(items, all), { authors: ['mira', 'Renovate'], labels: ['bug', 'deps'] });
  assert.deepEqual(logic.inboxChoices([], { ...all, author: 'mira', label: 'ui' }), { authors: ['mira'], labels: ['ui'] });
});

test('order of the inbox', () => {
  const groups = logic.inboxGroups([item({ id: 1 }), item({ id: 2, reason: 'mentioned', updated_at: 9 }), item({ id: 3, reason: 'review', updated_at: 1 }),
    item({ id: 4, updated_at: 8 }), item({ id: 5, project: 'api' })]);
  assert.deepEqual(groups.map(({ project, items }) => [project, items.map(({ id }) => id)]), [['api', [5]], ['web/shop', [3, 4, 1, 2]]]);
});

test('collapsed projects of the inbox stay collapsed after a reload', () => {
  const kept = new Map();
  const storage = { getItem: (name) => kept.get(name) ?? null, setItem: (name, value) => kept.set(name, value) };
  const folds = logic.folds(storage, 'folds');
  assert.equal(folds.has('web/shop'), false);
  folds.toggle('web/shop');
  folds.toggle('api');
  folds.toggle('api');
  const again = logic.folds(storage, 'folds');
  assert.deepEqual(['web/shop', 'api'].map(again.has), [true, false]);
});

const time = (hour, min = 0, day = 14) => new Date(2030, 0, day, hour, min).getTime();
const span = (id, stage, from, to, project = 'web/shop') => ({ task: id, title: `Task ${id}`, project, stage, from, to });
const dayOf = (spans, change = {}) => logic.lastDay({ from: time(0), ended_at: time(17), done: 3, failed: 0, spans, code: [], ...change }, now);

test('the last day is shown in Stats, and in Tasks only when nothing is open', () => {
  const isQuiet = (now) => logic.hasDay('tasks', now);
  assert.equal(isQuiet(state([])), true);
  assert.equal(isQuiet(state([task({ state: 'done' }), task({ state: 'moved' })])), true);
  assert.equal(isQuiet(state([task({ state: 'done' }), task()])), false);
  assert.equal(isQuiet(state([task({ state: 'done', needs_you: true })])), false);
  assert.equal(isQuiet(state([task({ state: 'lost' })])), false);
  assert.equal(logic.hasDay('stats', state([task()])), true);
  assert.equal(logic.hasDay('done', state([])), false);
  assert.equal(logic.hasDay('tasks', state([], [], [{ id: 1 }])), false);
});

test('numbers of the last day', () => {
  const { line, day, numbers } = dayOf([
    span(1, 'planning', time(9), time(10)), span(1, 'implementing', time(10), time(11)), span(1, 'implementing', time(12), time(12, 30)),
    span(2, 'analyzing', time(10, 30), time(12)), span(3, 'analyzing', time(12), time(13)), // 2 ends when 3 begins
  ], { failed: 1 });
  assert.equal(line, 'the last task ended 19h 0m ago');
  assert.equal(day, 'Yesterday');
  assert.deepEqual(numbers, [['3', 'done yesterday, 1 failed'], ['5h 0m', 'of work'], ['2h 30m', 'the longest task'], ['2', 'at once at most']]);
  assert.equal(dayOf([], { from: time(0, 0, 15) }).day, 'Today');
  assert.equal(dayOf([], { from: time(0, 0, 11) }).numbers[0][1], 'done on Friday, January 11');
});

test('how full the hub is', () => {
  const tasks = [task({ state: 'new' }), task({ state: 'new' }), task({ state: 'opening' }), task(), task({ state: 'done' })];
  assert.deepEqual(logic.fullness({ sessions: 25, max_sessions: 25 }, tasks), [['25', 'open sessions'], ['25', 'session limit'], ['2', 'queued tasks']]);
  assert.deepEqual(logic.fullness({ sessions: 1, max_sessions: 7 }, tasks.slice(1)), [['1', 'open session'], ['7', 'session limit'], ['1', 'queued task']]);
  assert.equal(logic.fullness({ sessions: null, max_sessions: 7 }, [])[0][0], '?');
});

test('lanes and hours of the last day', () => {
  const { hours, projects } = dayOf([
    span(1, 'planning', time(9, 30), time(10)), span(1, 'implementing', time(10), time(10, 30)), span(1, 'implementing', time(11), time(12)),
    span(2, '', time(10, 30), time(10, 45)), span(3, '', time(12), time(13)), span(4, '', time(9), time(10), 'api'),
  ]);
  assert.deepEqual(hours.map(({ label, place }) => [label, place]), [['09:00', 0], ['10:00', 25], ['11:00', 50], ['12:00', 75], ['13:00', 100]]);
  assert.deepEqual(projects.map(({ project, lanes }) => [project, lanes.map((lane) => lane.map(({ id, place, size }) => [id, place, size]))]), [
    ['api', [[[4, 0, 25]]]],
    ['web/shop', [[[1, 12.5, 25], [1, 50, 25], [3, 75, 25]], [[2, 37.5, 6.25]]]], // 2 runs while 1 waits
  ]);
  assert.equal(projects[1].lanes[0][0].label, '#1 Task 1, 09:30–10:30, 2h 0m of work');
  const whole = dayOf([span(1, '', time(1), time(24))]).hours.map(({ label }) => label);
  assert.deepEqual(whole, ['00:00', '04:00', '08:00', '12:00', '16:00', '20:00', '24:00']);
  assert.deepEqual(dayOf([]).hours, []);
});

test('stages and code of the last day', () => {
  const { stages, code } = dayOf([span(1, '', time(9), time(9, 1)), span(1, 'reviewing', time(9, 1), time(10)), span(2, 'planning', time(9), time(10))],
    { code: [{ project: 'a', commits: 1, added: 10, removed: 0 }, { project: 'b', commits: 0, added: 0, removed: 0, failed: true }, { project: 'c', commits: 12, added: 1500, removed: 500 }] });
  assert.deepEqual(stages.map(({ key, label, percent }) => [key, label, percent]), [['starting', 'Starting', '<1 %'], ['planning', 'Planning', '50 %'], ['reviewing', 'In review', '49 %']]);
  assert.deepEqual(code.map(({ project, commits, lines, added, removed }) => [project, commits, lines, added, removed]),
    [['c', '12 commits', '+1,500 −500', 75, 25], ['a', '1 commit', '+10 −0', 0.5, 0], ['b', '0 commits', '+0 −0', 0, 0]]);
  assert.equal(code[2].failed, true);
});

test('skills that match what is typed', () => {
  for (const [text, want] of [['/', ''], ['/Co', 'co'], ['/review:pr', 'review:pr'], ['', null], ['/commit ', null], ['/commit now', null], ['/tmp/x', null], ['see /co', null], ['/co\n', null]]) {
    assert.equal(logic.skillSearch(text), want, text);
  }
  const skills = ['worktree-pr', 'review:pr', 'print', 'pr', 'docs'].map((name) => ({ name }));
  const names = (search) => logic.findSkills(skills, search).map(({ name }) => name);
  assert.deepEqual(names('pr'), ['pr', 'print', 'review:pr', 'worktree-pr']);
  assert.deepEqual(names(''), ['worktree-pr', 'review:pr', 'print', 'pr', 'docs']);
  assert.deepEqual(names('x'), []);
});

test('keys in the list of skills', () => {
  const found = [{ name: 'pr' }, { name: 'print' }];
  const press = (key, change = {}, event = {}) => logic.skillKey({ key, ...event }, { at: 0, found, text: '/p', ...change });
  assert.deepEqual(press('ArrowDown'), { at: 1 });
  assert.deepEqual(press('ArrowDown', { at: 1 }), { at: 0 });
  assert.deepEqual(press('ArrowUp'), { at: 1 });
  assert.deepEqual(press('Enter', { at: 1 }), { take: 'print' });
  assert.deepEqual(press('Tab', { text: '/pr' }), { take: 'pr' });
  assert.deepEqual(press('Escape'), { close: true });
  assert.equal(press('Enter', { text: '/pr' }), null, 'a whole name is sent');
  assert.equal(press('Enter', {}, { shiftKey: true }), null);
  assert.equal(press('Enter', { found: [] }), null);
  assert.equal(press('a'), null);
});

test('question before an approval', () => {
  const pull = { url: 'https://github.com/o/shop/pull/7', title: 'Faster', state: 'OPEN', checks: 'FAILURE', commit: 'abcdef1234', user: 'me', unresolved: 0, comments: 0 };
  assert.deepEqual(logic.approval(pull), { question: 'Approve shop#7?', text: '“Faster” at the commit abcdef1, as me. Now: Checks failed.' });
  assert.equal(logic.approval({ ...pull, checks: '' }).text, '“Faster” at the commit abcdef1, as me.');
  assert.deepEqual(logic.approval({ ...pull, state: 'MERGED' }), { note: 'shop#7 is not open any more: Merged.' });
});

test('status of a pull request in the inbox', () => {
  for (const [change, want] of [
    [{ mergeable: '' }, []],
    [{ mergeable: '', draft: true }, ['◌ Draft']],
    [{}, ['⏳ Pending review']],
    [{ checks: 'SUCCESS', review: 'APPROVED' }, ['✓ CI passed', '✓ Approved']],
    [{ checks: 'EXPECTED', review: 'REVIEW_REQUIRED' }, ['⏳ CI running', '⏳ Pending review']],
    [{ checks: 'ERROR', review: 'CHANGES_REQUESTED', draft: true, mergeable: 'CONFLICTING', queued: true }, ['✗ CI failed', '✎ Changes requested', '◌ Draft', '⊘ Conflict', '⇥ In merge queue']],
  ]) {
    assert.deepEqual(logic.pullChips(pull(change)).map(({ text }) => text), want);
  }
  assert.equal(logic.matchesInbox(item({ mergeable: 'CONFLICTING', checks: 'FAILURE' }), 'conflict ci failed'), true);
});

test('question before a merge', () => {
  const open = (change) => pull({ title: 'Faster', commit: 'abcdef1234', user: 'me', merge_state: 'CLEAN', running: false, queued: false, queue: false, auto_merge: false, auto_allowed: true,
    methods: ['MERGE', 'SQUASH'], method: 'SQUASH', ...change });
  const got = logic.merging(open({ checks: 'FAILURE', merge_state: 'UNSTABLE' }), null);
  assert.deepEqual(got, { path: 'merge', body: { commit: 'abcdef1234', method: 'SQUASH', auto: false }, done: 'shop#12 is merged.', methods: [{ value: 'MERGE', label: 'Merge commit' }, { value: 'SQUASH', label: 'Squash and merge' }],
    question: 'Merge shop#12?', yes: 'Merge', text: '“Faster” at the commit abcdef1, as me. Now: ✗ CI failed, ⏳ Pending review.' });
  assert.equal(logic.merging(open(), 'MERGE').body.method, 'MERGE');
  assert.equal(logic.merging(open({ method: 'REBASE' }), 'REBASE').body.method, 'MERGE', 'a method that the repository no longer allows');
  const later = logic.merging(open({ merge_state: 'BLOCKED', running: true, checks: 'FAILURE' }), null);
  assert.deepEqual([later.body.auto, later.yes, later.question], [true, 'Switch on auto-merge', 'Switch on auto-merge for shop#12?']);
  assert.match(later.text, /without another question/);
  for (const [change, why] of [
    [{ state: 'MERGED' }, /not open any more: Merged/], [{ draft: true }, /draft/], [{ mergeable: 'CONFLICTING' }, /conflicts/], [{ merge_state: 'DIRTY' }, /conflicts/],
    [{ queue: true, draft: true }, /draft/], [{ queue: true, merge_state: 'BLOCKED' }, /rules of its base branch/], [{ methods: [] }, /no merge method/], [{ merge_state: 'BLOCKED' }, /rules of its base branch/],
    [{ merge_state: 'BLOCKED', running: true, auto_allowed: false }, /does not allow auto-merge/], [{ merge_state: 'BLOCKED', auto_merge: true }, /on already/],
    [{ merge_state: 'BEHIND' }, /behind/], [{ merge_state: 'UNKNOWN' }, /not worked out/], [{ mergeable: 'UNKNOWN' }, /not worked out/],
  ]) {
    assert.match(logic.merging(open(change), null).note ?? '', why);
  }
  assert.equal(logic.repositoryOf('https://github.com/o/shop/pull/7'), 'o/shop');

  for (const change of [{}, { merge_state: 'UNSTABLE' }, { merge_state: 'BEHIND' }, { methods: [] }]) {
    const add = logic.merging(open({ queue: true, ...change }), 'MERGE');
    assert.deepEqual([add.path, add.body, add.methods, add.question, add.done],
      ['merge', { commit: 'abcdef1234', queue: true }, [], 'Add shop#12 to the merge queue?', 'shop#12 is in the merge queue.']);
  }
  const queueLater = logic.merging(open({ queue: true, merge_state: 'BLOCKED', running: true }), 'MERGE');
  assert.deepEqual([queueLater.body, queueLater.methods, queueLater.done],
    [{ commit: 'abcdef1234', queue: true, auto: true }, [], 'GitHub adds shop#12 to the merge queue as soon as it can.']);
  assert.match(queueLater.text, /adds it to the merge queue later without another question/);
  const out = logic.merging(open({ queue: true, queued: true, merge_state: 'BLOCKED' }), null);
  assert.deepEqual([out.path, out.body, out.methods, out.question, out.yes], ['dequeue', { commit: 'abcdef1234' }, [], 'Take shop#12 out of the merge queue?', 'Take it out']);
  assert.deepEqual(logic.leavingQueue(open({ queued: true })), logic.merging(open({ queued: true })));
  assert.deepEqual(logic.leavingQueue(open({ queue: true })), { note: 'shop#12 is not in the merge queue any more.' }); // and no question to add it
  assert.match(logic.leavingQueue(open({ state: 'MERGED' })).note, /not open any more: Merged/);
});

test('forms of new tasks in the list', () => {
  const forms = [{ id: 1, title: 'Dark mode', project: 'web/shop', description: 'softer' }, { id: 2, title: 'Backup', project: 'infra', description: 'daily' }];
  const found = (filter, search) => logic.findForms(forms, filter, search).map(({ id }) => id);
  assert.deepEqual(found('', ''), [1, 2]);
  assert.deepEqual(found('needs', 'SHOP soft'), [1]);
  assert.deepEqual(found('implementing', ''), []);
  assert.deepEqual(logic.filters([], now, '', '', 2), [{ key: 'needs', label: 'Needs you', count: 2 }]);
});

test('lines, places and notes in the changes of a pull request', () => {
  const rows = [{ o: 4, n: 4 }, { o: 5 }, { n: 5 }, { n: 6 }];
  assert.deepEqual(logic.linesAt(rows[1]), { side: 'LEFT', start_line: 5, line: 5 });
  assert.deepEqual(logic.linesAt(rows[3], rows[0]), { side: 'RIGHT', start_line: 4, line: 6 });
  assert.deepEqual(logic.linesAt(rows[0], rows[1]), { side: 'LEFT', start_line: 4, line: 5 });
  assert.equal(logic.linesAt(rows[1], rows[2]), null);
  const hunks = [{ rows: [{ n: 1 }] }, { rows }];
  assert.deepEqual(logic.placeIn(hunks, { side: 'RIGHT', line: 5 }), { hunk: 1, row: 2 });
  assert.deepEqual(logic.placeIn(hunks, { side: 'LEFT', line: 5 }), { hunk: 1, row: 1 });
  assert.equal(logic.placeIn(hunks, { side: 'LEFT', line: 6 }), null);
  assert.equal(logic.placeIn(hunks, { side: 'LEFT', line: 0 }), null); // an added row has no old number
  assert.deepEqual([{ line: 0 }, { line: 0, outdated: true }, { line: 3, side: 'RIGHT', start_line: 0 }, { line: 3, side: 'LEFT', start_line: 2 }].map(logic.placeName), ['whole file', 'lines that are gone', 'line 3', 'lines 2–3, before the change']);
  assert.deepEqual([{ rows }, { rows: [{ o: 7 }] }].map(logic.hunkName), ['Lines 4–6', 'Line 7']);
  const file = { status: 'M', old: '', binary: false, added: 1, removed: 0, old_mode: '', new_mode: '' };
  assert.equal(logic.fileFacts(file), '');
  assert.equal(logic.fileFacts({ ...file, status: 'R', old: 'a', old_mode: '100644', new_mode: '100755' }), 'renamed from a, mode 100644 → 100755');
  assert.deepEqual([1000, 1001].map((added) => logic.isLarge({ added, removed: 0 })), [false, true]);
  const notes = [{ id: 1, attempt: '' }, { id: 2, attempt: 'x', sending: true }, { id: 3, attempt: 'y' }, { id: 4, attempt: 'y' }];
  assert.deepEqual(logic.noteGroups(notes), { open: [notes[0]], unsure: [{ attempt: 'y', notes: [notes[2], notes[3]] }] });
});

test('only the last names stay collapsed', () => {
  const kept = new Map();
  const folds = logic.folds({ getItem: (name) => kept.get(name) ?? null, setItem: (name, value) => kept.set(name, value) }, 'folds', 2);
  ['a', 'b', 'c'].forEach(folds.toggle);
  assert.deepEqual(['a', 'b', 'c'].map(folds.has), [false, true, true]);
});

test('drafts with other keys than numbers stay apart after a reload', async () => {
  const kept = new Map();
  const storage = { getItem: (name) => kept.get(name) ?? null, setItem: (name, value) => kept.set(name, value), removeItem: (name) => kept.delete(name) };
  const offline = logic.drafts(storage, 'notes', async () => false, 1e6);
  offline.keep('1a-b', 'one');
  offline.keep('2a-b', 'two');
  const again = logic.drafts(storage, 'notes', async () => true, 1e6);
  assert.deepEqual(again.all().map(({ task, text }) => [task, text]), [['1a-b', 'one'], ['2a-b', 'two']]);
  await Promise.all(['1a-b', '2a-b'].map(again.flush));
  assert.deepEqual([again.all(), kept.size], [[], 0]);
  [offline, again].forEach((one) => ['1a-b', '2a-b'].forEach(one.forget)); // ends the timers
});

test('lines that go to the hub with a note', () => {
  const long = 'x'.repeat(2_000_000);
  assert.deepEqual([{ seen: 0, quote: null }, { seen: 0, quote: '' }, { seen: 2, quote: long }].map(logic.quoteToSend), [null, '', null]);
  assert.equal(logic.quoteToSend({ seen: 0, quote: long }).length, 10_000);
});

test('the text box says where its text goes', () => {
  assert.deepEqual(logic.boxTarget(0, undefined, null), { where: 'To the hub', name: '' });
  assert.deepEqual(logic.boxTarget(8, { title: 'Restore a file' }, null), { where: 'To task #8', name: 'Restore a file' });
  assert.deepEqual(logic.boxTarget(8, { title: 'Restore a file' }, { id: 3 }), { where: 'Answer to task #8', name: 'Restore a file' });
  assert.deepEqual(logic.boxTarget(8, undefined, null), { where: 'To task #8', name: '' }, 'a task that is not loaded yet');
});

test('a form that an agent proposed does not take the place of what the user reads', () => {
  const own = { id: 1, from: 0 };
  const proposed = { id: 2, from: 36 };
  assert.equal(logic.formToOpen([proposed, own], true), own);
  assert.equal(logic.formToOpen([proposed], true), undefined);
  assert.equal(logic.formToOpen([proposed], false), proposed);
});

test('the button for a draft shows what runs', () => {
  assert.deepEqual([[true, false], [true, true], [false, false], [false, true]].map(([draft, changing]) => logic.draftLabel(draft, changing)),
    ['Mark ready', 'Marking ready…', 'Make draft', 'Making draft…']);
});
