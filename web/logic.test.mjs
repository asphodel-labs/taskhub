import assert from 'node:assert/strict';
import { test } from 'node:test';
import * as logic from './logic.js';

const minute = 60_000;
const now = new Date(2030, 0, 15, 12, 0).getTime();

/** A running task that started an hour ago. */
function task(change = {}) {
  return {
    id: 1, title: 'Fix it', project: 'web/shop', state: 'running', needs_you: false, stage: 'implementing', phrase: 'Writes it',
    steps: [], steps_done: 0, left_min: null, left_at: 0, autopilot: false, result: '', result_kind: '', created_at: now - 60 * minute,
    finished_at: 0, closed_at: 0, waited_ms: 0, left_waited_ms: 0, questions: [], offers: [], ...change,
  };
}

const question = (change = {}) => ({ id: 1, source: 'need', text: 'Which **one**?', auto_at: 0, ...change });
const state = (tasks, journal = []) => ({ tasks, journal });

test('status of each state', () => {
  const steps = ['read', 'write'];
  for (const [change, key, label, text] of [
    [{ state: 'new' }, 'starting', 'Starting', 'A session with an agent opens'],
    [{ state: 'opening' }, 'starting', 'Starting', 'A session with an agent opens'],
    [{ stage: '', phrase: '' }, 'working', 'Working', ''],
    [{}, 'implementing', 'Implementing', 'Writes it'],
    [{ steps }, 'implementing', 'Implementing', 'Step 1 of 2 · read'],
    [{ steps, steps_done: 2 }, 'implementing', 'Implementing', 'All 2 steps done · Writes it'],
    [{ steps, stage: 'waiting', phrase: 'for CI' }, 'waiting', 'Waiting', 'for CI'],
    [{ state: 'lost' }, 'lost', 'Session closed', 'It ended before a result'],
    [{ state: 'moved' }, 'moved', 'Moved', 'Another session has taken over this work'],
    [{ state: 'done', result_kind: 'good', result: 'ok' }, 'good', 'Completed', 'ok'],
    [{ state: 'done', result_kind: 'bad', result: 'no' }, 'bad', 'Failed', 'no'],
    [{ needs_you: true, questions: [question()] }, 'needs', 'Needs your answer', 'Which one?'],
    [{ needs_you: true, questions: [question({ source: 'permission' })] }, 'needs', 'Needs your permission', 'Which one?'],
    [{ needs_you: true, offers: [{ text: 'push it' }] }, 'needs', 'Needs your approval', 'push it'],
    [{ needs_you: true, state: 'done', result_kind: 'answer', result: '42' }, 'needs', 'Answer ready', '42'],
  ]) {
    const got = logic.status(task(change), now);
    assert.deepEqual([got.key, got.label, got.text], [key, label, text]);
    assert.ok(got.mark, `${label} has an icon`);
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
  // otherwise the user could not switch it off
  assert.deepEqual(logic.filters([], now, 'lost'), [{ key: 'lost', label: 'Session closed', count: 0 }]);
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
    task({ state: 'done', finished_at: now }), task({ state: 'done', finished_at: now - 3000 * minute }), task({ state: 'moved', finished_at: now })];
  assert.equal(logic.summary(state(tasks), now), '2 at work · 1 waiting · 1 needs you · 1 without a session · 1 finished');
});
