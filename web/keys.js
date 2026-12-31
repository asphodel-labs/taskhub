// The keyboard: one listener for the whole page. It finds out who a key is for, and moves in the list on the left, whose cursor is the focus. It also
// has the popup of the leader key, the line for commands and the help.
import { h, patchChildren } from '/dom.js';
import * as logic from '/logic.js';
import { again, byLeader, commands, help, leader } from '/commands.js';

const popupAfter = 500;
const lineStep = 60; // pixels for one press of j or k
const stops = 'li.row, .fold-head, .older';

/** Listens to the keys. on has what app.js does, see there. */
export function keyboard(on) {
  const $ = (id) => document.getElementById(id);
  const [list, side, dialog, menu, popup, palette, input] = ['tasks', 'side', 'dialog', 'menu', 'leader', 'palette', 'command'].map($);
  const { review, changes, form } = on;
  let waiting = ''; // the key that waits for a second one: ' ' or 'g'
  let timer = 0; // of the popup
  const cursors = new Map(); // of each view: {key, at}, the row that had the focus last

  function stop(event) {
    event.preventDefault();
    event.stopPropagation();
  }

  // --- the list ---

  const rows = () => [...list.querySelectorAll(stops)];
  const rowOf = (node) => (list.contains(node) ? node.closest(stops) : null);
  const keyOfRow = (row) => row.dataset.key ?? row.closest('section').dataset.key;

  /** Names what a row opens, or returns null. */
  const opens = ({ dataset }) => (dataset.do === 'show' ? `t${dataset.task}` : dataset.do === 'form' ? `f${dataset.id}` : null);
  const isOpen = () => (form.shown() ? `f${form.shown()}` : on.task() ? `t${on.task()}` : null);

  function focusRow(row) {
    row.focus({ preventScroll: true });
    row.scrollIntoView({ block: 'nearest' });
  }

  list.addEventListener('focusin', ({ target }) => {
    const row = rowOf(target);
    if (row) {
      cursors.set(on.tab(), { key: keyOfRow(row), at: rows().indexOf(row) });
    }
  });

  /** Gives the focus to a row: the one of open if there is one, or else the one that had it last. */
  function focusList(open = isOpen()) {
    const all = rows();
    const { key, at } = cursors.get(on.tab()) ?? { key: '', at: 0 };
    const last = all[logic.keepRow(all.map(keyOfRow), key, at)];
    const row = open && (!last || opens(last) !== open) ? all.find((one) => opens(one) === open) ?? last : last;
    if (row) {
      focusRow(row);
    } else {
      list.focus({ preventScroll: true });
    }
  }

  /** Goes to the list, also if a view covers it or a narrow page does not show it. */
  function toList() {
    on.stay();
    if (review.shown() || changes.shown()) {
      on.leave();
    }
    if (!list.checkVisibility()) {
      on.showList();
    }
    focusList();
  }

  function openRow(row) {
    if (row.nodeName === 'BUTTON') {
      row.click();
    } else if (row.dataset.do && opens(row) === isOpen()) {
      on.focusSide();
    } else if (row.dataset.do) {
      on.act({ ...row.dataset });
    } else {
      const changesOf = row.querySelector('[data-do=changes]');
      (changesOf ? () => changesOf.click() : () => row.querySelector('button, a')?.focus())();
    }
  }

  /** Opens the next or previous task or form of the list. */
  function step(by) {
    const all = rows().filter(opens);
    const next = logic.nextRow(all.map(opens), isOpen(), by);
    if (next && next !== isOpen()) {
      const row = all.find((one) => opens(one) === next);
      cursors.set(on.tab(), { key: keyOfRow(row), at: rows().indexOf(row) });
      row.scrollIntoView({ block: 'nearest' });
      on.act({ ...row.dataset });
    }
  }

  function pressInList(event, key) {
    const all = rows();
    const at = all.indexOf(rowOf(event.target));
    const go = (to) => {
      stop(event);
      if (all.length > 0) {
        focusRow(all[Math.min(Math.max(to, 0), all.length - 1)]);
      }
    };
    const half = () => Math.max(1, all.filter((row) => row.getBoundingClientRect().bottom > list.getBoundingClientRect().top && row.getBoundingClientRect().top < list.getBoundingClientRect().bottom).length >> 1);
    switch (key) {
      case 'ArrowDown': case 'ArrowUp':
        if (at < 0) {
          stop(event);
          focusList();
        } else {
          go(at + (key === 'ArrowDown' ? 1 : -1));
        }
        break;
      case 'Home': go(0); break;
      case 'End': go(all.length - 1); break;
      case '^d': go(at + half()); break;
      case '^u': go(at - half()); break;
      case 'ArrowRight': case 'Enter':
        if (at >= 0 && (key === 'ArrowRight' || event.target === all[at])) {
          stop(event);
          if (!event.repeat) {
            openRow(all[at]);
          }
        }
        break;
    }
  }

  // --- the rest of the page ---

  function scroll(pane, key) {
    const by = { ArrowDown: lineStep, ArrowUp: -lineStep, '^d': pane.clientHeight / 2, '^u': -pane.clientHeight / 2, Home: -pane.scrollHeight, End: pane.scrollHeight }[key];
    if (by !== undefined) {
      pane.scrollBy({ top: by, behavior: 'instant' });
    }
    return by !== undefined;
  }

  function toSearch() {
    if (!$('search').checkVisibility()) {
      on.showList();
    }
    $('search').focus();
    $('search').select();
  }

  function pressOnPage(event, key) {
    const { target } = event;
    switch (key) {
      case '/': case '^f':
        stop(event);
        on.stay();
        toSearch();
        return;
      case '^n':
        stop(event);
        on.act({ do: 'new' });
        return;
      case 'i':
        stop(event);
        on.stay();
        on.write(target);
        return;
      case 'Escape':
        if (on.back()) {
          stop(event);
        }
        return;
      case 'ArrowLeft':
        stop(event);
        toList();
        return;
    }
    if (target.closest('.list') || !target.closest('.side') && !isOpen()) {
      on.stay();
      pressInList(event, key);
    } else if (!form.shown() && on.pressAnswer(event, key) || scroll(form.shown() ? $('task-form') : side, key)) {
      stop(event);
    }
  }

  function pressInField(event, key, field) {
    if (review.shown()) {
      review.press(event, key);
    } else if (changes.shown()) {
      changes.press(event, key);
    } else if (on.pressWords(event, key)) {
      stop(event);
    } else if (field === $('search') && (key === 'Tab' || event.key === 'Enter') && rows().length > 0) {
      stop(event);
      focusRow(rows()[0]);
    } else if (field === $('search') && key === 'Escape') {
      stop(event);
      field.value = '';
      field.dispatchEvent(new Event('input', { bubbles: true })); // draws all rows
      focusList();
    } else if (field === $('text')) {
      const to = logic.leaveBox(key, on.box());
      if (to) {
        stop(event);
        if (to === 'list' || !on.focusSide()) {
          toList();
        }
      }
    } else if (field.nodeName === 'SELECT' && key === 'Escape' && !form.shown() && on.back()) {
      stop(event);
    }
  }

  // --- the leader key ---

  function wait(key) {
    waiting = key;
    clearTimeout(timer);
    popup.hidden = true;
    if (key === ' ') {
      timer = setTimeout(() => {
        popup.replaceChildren(...leader.map((one) => h('div', {}, h('kbd', {}, one.key), one.label)));
        popup.hidden = false;
      }, popupAfter);
    }
  }

  function lead({ data, run, label }) {
    const found = data ? { data } : byLeader(possible(on.target()), run);
    if (!found) {
      on.tell(`Not possible here: ${label.toLowerCase()}.`);
    } else {
      start(found);
      if (found.data?.do === 'tab' && (['chat', 'stats'].includes(found.data.tab) || !list.checkVisibility())) {
        on.focusSide();
      } else if (found.data?.do === 'tab') {
        focusList();
      }
    }
  }

  // --- commands ---

  /** Returns the commands for what the user looks at. target names it, see app.js. */
  const possible = (target) => commands(on.find(target), on.hub(), on.own(target));

  function start(one) {
    if (one.run) {
      one.run();
    } else {
      on.act(one.data);
    }
  }

  let open = null; // of the line for commands: {target, before, found, at}, where before had the focus

  function openPalette() {
    on.stay();
    const { activeElement: before } = document;
    const target = on.target();
    open = { target, before, found: [], at: -1 };
    $('command-for').textContent = on.nameOf(target);
    input.value = '';
    palette.hidden = false;
    input.focus();
    drawPalette();
  }

  function drawPalette() {
    const search = input.value.trim().toLowerCase();
    open.found = logic.findSkills(possible(open.target), search);
    open.at = search === '' ? -1 : Math.min(0, open.found.length - 1);
    markCommand();
  }

  function markCommand() {
    patchChildren($('commands'), open.found.length === 0 ? [h('li', { role: 'presentation' }, 'No such command here')]
      : open.found.map(({ name, about }, index) => h('li', { id: `command-${index}`, role: 'option', 'data-index': index, 'aria-selected': String(index === open.at) }, h('b', {}, name), h('span', {}, about))));
    if (open.at >= 0) {
      input.setAttribute('aria-activedescendant', `command-${open.at}`);
      $(`command-${open.at}`).scrollIntoView({ block: 'nearest' });
    } else {
      input.removeAttribute('aria-activedescendant');
    }
  }

  /** Closes the line. The focus goes back, so that a question before the action can give it back too. */
  function closePalette() {
    if (!open) {
      return;
    }
    const { before } = open;
    const hadFocus = palette.contains(document.activeElement);
    open = null;
    palette.hidden = true;
    if (hadFocus && before.isConnected && before !== document.body) {
      before.focus({ preventScroll: true });
    } else if (hadFocus && !review.shown() && !changes.shown() && list.checkVisibility() && !isOpen()) {
      focusList();
    }
  }

  function runCommand(chosen) {
    const { target } = open;
    closePalette();
    const now = again(possible(target), chosen);
    if (now) {
      start(now);
    } else {
      on.tell(`“${chosen.name}” is not possible any more.`);
    }
  }

  function pressInPalette(event) {
    const { key, shiftKey } = event;
    if (!['ArrowDown', 'ArrowUp', 'Tab', 'Enter', 'Escape'].includes(key)) {
      return;
    }
    stop(event);
    if (key === 'Escape') {
      closePalette();
    } else if (key === 'Enter') {
      if (open.at >= 0 && !event.repeat) {
        runCommand(open.found[open.at]);
      }
    } else if (open.found.length > 0) {
      open.at = logic.menuMove(key === 'ArrowUp' || shiftKey ? 'ArrowUp' : 'ArrowDown', open.at, open.found.length);
      markCommand();
    }
  }

  input.addEventListener('input', drawPalette);
  input.addEventListener('blur', closePalette);
  $('commands').addEventListener('pointerdown', (event) => event.preventDefault()); // the line keeps the focus
  $('commands').addEventListener('click', ({ target }) => {
    const option = target.closest('[data-index]');
    if (option) {
      runCommand(open.found[option.dataset.index]);
    }
  });

  function showHelp() {
    const shut = h('button', { type: 'button' }, 'Close');
    shut.addEventListener('click', () => dialog.close());
    dialog.setAttribute('aria-labelledby', 'dialog-title');
    dialog.replaceChildren(h('h2', { id: 'dialog-title' }, 'Keys'), h('div', { class: 'keys-help' }, ...help.map(([title, keys]) => h('section', {}, h('h3', {}, title),
      h('dl', {}, ...keys.flatMap(([key, what]) => [h('dt', {}, h('kbd', {}, key)), h('dd', {}, what)]))))), h('div', { class: 'line send' }, shut));
    dialog.onclose = null;
    dialog.showModal();
  }

  /** Moves between the buttons of a question before an action, and scrolls what is long. */
  function pressInDialog(event, key, field) {
    const buttons = [...dialog.querySelectorAll('button')];
    if (field) {
      return;
    }
    if (key === 'ArrowLeft' || key === 'ArrowRight') {
      stop(event);
      buttons[logic.menuMove(key === 'ArrowRight' ? 'ArrowDown' : 'ArrowUp', buttons.indexOf(document.activeElement), buttons.length)]?.focus();
    } else if (scroll(dialog, key)) {
      stop(event);
    }
  }

  // --- who a key is for ---

  function press(event) {
    if (on.closed() || event.isComposing || event.keyCode === 229 || ['Shift', 'Control', 'Alt', 'Meta'].includes(event.key)) {
      return;
    }
    const field = event.target.closest('input, textarea, select');
    const key = logic.keyOf(event, field !== null);
    if ($('settings').open) {
      return; // it has its own keys
    }
    if (dialog.open) {
      pressInDialog(event, key, field);
      return;
    }
    if (open) {
      pressInPalette(event);
      return;
    }
    if (waiting) {
      const first = waiting;
      wait('');
      if (!field && first === ' ') {
        stop(event);
        const found = leader.find((one) => one.key === key);
        if (found) {
          lead(found);
        }
        return;
      }
      if (!field && key === 'g') {
        pressFor(event, 'Home');
        return;
      }
    }
    if (!menu.hidden) {
      return; // it has its own keys
    }
    if (!review.shown() && !changes.shown() && !form.shown() && on.pickDigit(event)) {
      stop(event);
      return;
    }
    if (field) {
      pressInField(event, key, field);
      return;
    }
    pressFor(event, key);
  }

  function pressFor(event, name) {
    const key = name === 'G' ? 'End' : name;
    if (!logic.isLeaving(key)) {
      on.touch(event.target);
    }
    switch (key) {
      case ' ': case 'g':
        stop(event);
        if (!event.repeat) {
          wait(key);
        }
        return;
      case ':':
        stop(event);
        openPalette();
        return;
      case '?':
        stop(event);
        showHelp();
        return;
    }
    if (changes.shown()) {
      changes.press(event, key);
    } else if (key === ']' || key === '[') {
      stop(event);
      step(key === ']' ? 1 : -1);
    } else if (review.shown()) {
      review.press(event, key);
    } else {
      pressOnPage(event, key);
    }
  }

  // Before all others, so that Esc after Space closes only the popup.
  document.addEventListener('keydown', (event) => on.ready() && press(event), true);
  document.addEventListener('pointerdown', () => wait(''), true);
  window.addEventListener('blur', () => wait(''));

  return {
    help: showHelp,
    focusList,
    toList,
    /** Draws the list. If it loses the row with the focus, the one that is there now gets it. */
    keepRow(draw) {
      const had = list.contains(document.activeElement);
      draw();
      if (had && !list.contains(document.activeElement)) {
        focusList(null);
      }
    },
  };
}
