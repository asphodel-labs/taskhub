// The changes of a pull request, over the page: its files and lines, the threads on GitHub and the notes of the user. The poll does not draw it
// again, so nothing that the user reads or writes here moves.
import { h, icon, patchChildren } from '/dom.js';
import * as logic from '/logic.js';

const readLimit = 330_000; // the first fetch of a large repository takes long, and the hub gives it 5 minutes
const sendLimit = 90_000; // the hub asks GitHub several times, and the user must learn whether it was sent
const lineHeight = 19; // of a line that is not loaded yet
const ahead = '900px'; // how far below the screen the lines of a file are loaded

const button = (label, action, attributes = {}) => h('button', { type: 'button', 'data-change': action, ...attributes }, label);

/** Makes HTML of the server into an element. */
function fromServer(tag, className, html) {
  const node = h(tag, { class: className });
  node.innerHTML = html;
  return node;
}

/** Makes a field as high as its text. */
function grow(area) {
  area.style.height = 'auto';
  area.style.height = `${area.scrollHeight}px`;
}

/** Makes the view. on has what app.js does: call(method, path, body, limit), confirm(question, text, yes, no, choices), keep(note) for a note to
 * save, unsaved(url) for those that the hub may not have, flush() to save them now, replies, keepReplies() after a change of them, now() and closed(). folds remembers what is collapsed, see logic.folds. */
export function changesView(on, folds) {
  const pane = document.getElementById('changes');
  const head = document.getElementById('changes-head');
  const body = document.getElementById('changes-body');
  const { replies } = on; // of each thread: the text that the user has not sent
  const working = new Set(); // clicks on their way
  const failed = new Map(); // of each note that was not saved: why
  let view = null; // {path, url, data, files, problem, info}
  let field = null; // of the note that the user writes: {note, node, before}
  let from = null; // where the last note was opened: {file, hunk, row}
  let mark = null; // the line that the user has marked with a key
  let last = null; // the line, head, thread or note that had the focus last
  let next = null; // the file whose lines the user waits for, to go on to the first of them

  const watch = new IntersectionObserver((entries) => entries.filter(({ isIntersecting }) => isIntersecting).forEach(({ target }) => load(fileOf(target))),
    { root: body, rootMargin: ahead });

  /** Keeps the text of a reply, or forgets it if text is null. */
  function setReply(thread, text) {
    if (text === null) {
      replies.delete(thread);
    } else {
      replies.set(thread, text);
    }
    on.keepReplies();
  }

  const fileOf = (node) => view?.files[Number(node.closest('[data-file]')?.dataset.file ?? -1)];
  const find = (list, id) => list.find((one) => one.id === id);

  // --- what is collapsed ---

  const nameOf = (file, hunk) => [view.data.url, file.path, ...(hunk ? [`${hunk.rows[0].o ?? ''}-${hunk.rows[0].n ?? ''}`] : [])].join('\n');
  const isFolded = (file) => folds.has(nameOf(file)) !== logic.isLarge(file); // the browser remembers what differs from the start

  function drawFold(file) {
    const folded = isFolded(file);
    file.node.querySelector('.file-head').setAttribute('aria-expanded', String(!folded));
    file.node.querySelector('.file-body').hidden = folded;
    if (!folded) { // the observer tells again whether it is near
      watch.unobserve(file.node);
      watch.observe(file.node);
    }
  }

  // --- the parts ---

  function threadNode(thread) {
    const [first] = thread.comments;
    const id = thread.id;
    const reply = replies.get(id);
    const busy = working.has(id);
    const area = reply === undefined ? null : h('textarea', { rows: '2', 'aria-label': 'Your reply', disabled: busy });
    if (area) {
      area.value = reply;
    }
    const short = first ? `${first.author || 'deleted account'}: ${fromServer('p', '', first.html).textContent.trim().replace(/\s+/g, ' ').slice(0, 90)}` : '';
    return h('details', { class: `thread${thread.resolved ? ' resolved' : ''}`, 'data-thread': id, open: !thread.resolved || reply !== undefined },
      h('summary', {}, h('span', { class: 'label' }, logic.placeName(thread)), thread.resolved ? h('span', { class: 'chip good' }, 'Resolved') : null,
        thread.outdated ? h('span', { class: 'chip' }, 'Outdated') : null, h('span', { class: 'short' }, short)),
      ...thread.comments.map((comment) => h('div', { class: 'comment' },
        h('p', { class: 'line' }, h('b', {}, comment.author || 'deleted account'), h('span', { class: 'time' }, `${logic.duration(on.now() - comment.at)} ago`),
          comment.pending ? h('span', { class: 'chip needs' }, 'only you see this: your review is not finished') : null,
          comment.url ? h('a', { href: comment.url, target: '_blank', rel: 'noopener noreferrer' }, 'GitHub') : null),
        fromServer('div', 'body html', comment.html))),
      area,
      h('div', { class: 'line tools' },
        area ? button(busy ? 'Sending…' : 'Send the reply', 'reply-send', { class: 'main', disabled: busy }) : null,
        area ? button('Cancel', 'reply-cancel', { disabled: busy }) : null,
        !area && thread.can_reply ? button('Reply', 'reply') : null,
        thread.can_switch ? button(thread.resolved ? 'Reopen' : 'Resolve', 'resolve', { disabled: busy }) : null));
  }

  const noteNode = (note) => h('div', { class: 'review-note', 'data-id': note.id },
    h('p', { class: 'label' }, `Your note, ${logic.placeName(note)}`, note.fits ? null : note.hidden ? ' · GitHub does not show this place' : ' · these lines have changed since:'),
    note.fits || !note.quote ? null : h('pre', { class: 'quote-lines' }, note.quote),
    h('p', { class: 'words' }, note.text),
    note.attempt ? null : h('div', { class: 'line' }, button('Change', 'note-change'), button('Delete', 'note-delete')));

  function unsureNode({ attempt, notes }) {
    const count = logic.several(notes.length, 'note');
    return h('div', { class: 'review-note unsure', 'data-attempt': attempt },
      h('p', {}, h('b', {}, `${count} may have arrived on GitHub.`), ' The answer was lost. Look at ', h('a', { href: view.data.url, target: '_blank', rel: 'noopener noreferrer' }, 'the pull request'), ' first.'),
      ...notes.map((note) => h('p', { class: 'words' }, `${note.path}, ${logic.placeName(note)}: ${note.text}`)),
      h('div', { class: 'line' }, button('They are there: remove them here', 'arrived'), button('They are not there: put them back', 'again')));
  }

  function lineNode(row) {
    const node = fromServer('div', `code-line${row.n ? row.o ? '' : ' added' : ' removed'}`, `<span class="code"></span>`);
    node.dataset.o = row.o ?? '';
    node.dataset.n = row.n ?? '';
    node.firstChild.innerHTML = row.h; // made by the server
    if (row.e) {
      node.firstChild.append(h('span', { class: 'no-newline', title: 'No line break at the end of the file' }, ' ⊘'));
    }
    return node;
  }

  function hunkNode(file, hunk, index) {
    const folded = folds.has(nameOf(file, hunk));
    return h('div', { class: 'hunk', 'data-hunk': index },
      h('button', { type: 'button', class: 'hunk-head', 'data-change': 'hunk', 'aria-expanded': String(!folded) }, icon('fold'), h('span', {}, logic.hunkName(hunk)), h('span', { class: 'section' }, hunk.section)),
      h('div', { class: 'hunk-lines', hidden: folded }, ...hunk.rows.map(lineNode)));
  }

  const fileNode = (file, index) => h('section', { class: 'changed-file', 'data-file': index, 'aria-label': file.path },
    h('button', { type: 'button', class: 'file-head', 'data-change': 'file' }, icon('fold'), h('span', { class: 'name' }, file.path), h('span', { class: 'facts' }, logic.fileFacts(file)),
      h('span', { class: 'about' }), h('span', { class: 'plus' }, `+${file.added}`), h('span', { class: 'minus' }, `−${file.removed}`)),
    h('div', { class: 'file-body' }, h('div', { class: 'file-top' }), h('div', { class: 'file-lines' })));

  // --- drawing ---

  function drawHead() {
    const { data, problem, info, busy } = view;
    const open = data ? logic.noteGroups(data.notes).open.length : 0;
    const all = data?.files.length > 0 && view.files.every(isFolded);
    patchChildren(head, [
      h('div', { class: 'line head' }, h('h2', { id: 'changes-title', tabindex: '-1' }, `${logic.pullName(view.url)}${data ? `  ${data.title}` : ''}`),
        data ? h('span', { class: 'chip' }, logic.several(data.files.length, 'file')) : null,
        data ? h('span', { class: 'plus' }, `+${data.files.reduce((sum, file) => sum + file.added, 0)}`) : null,
        data ? h('span', { class: 'minus' }, `−${data.files.reduce((sum, file) => sum + file.removed, 0)}`) : null,
        button('Refresh', 'refresh', { 'data-key': 'refresh', disabled: busy }),
        data?.files.length > 0 ? button(all ? 'Expand all' : 'Collapse all', 'all', { 'data-key': 'all' }) : null,
        open > 0 ? button(busy ? 'Working…' : `Send ${logic.several(open, 'note')}…`, 'send', { 'data-key': 'send', class: 'reply', disabled: busy }) : null,
        button('Close', 'close', { 'data-key': 'close', title: 'Back to the list (Esc)' })),
      h('p', { class: 'help', role: 'status', 'data-key': 'info' }, ...(info ?? (data ? ['Click a line to write a note.', h('span', { class: 'keys' }, ' Shift-click another line for all lines between them. Keys: j k move · ↵ writes a note · ? shows all.')] : []))),
      data?.pending ? h('p', { class: 'help', 'data-key': 'pending' }, 'You have a review on GitHub that is not finished. Replies and notes can be sent when you have submitted or discarded it ',
        h('a', { href: data.pending, target: '_blank', rel: 'noopener noreferrer' }, 'there'), '.') : null,
      h('p', { class: 'problem', role: 'alert', 'data-key': 'problem' }, problem || ([...failed.values()][0] ?? '')),
    ].filter(Boolean));
  }

  /** Puts a node below the lines that it is about, or at the top of its file, or above all files. */
  function place(node, at, isShown = true) {
    const file = view.files.find(({ path }) => path === at.path);
    if (!file) {
      node.prepend(node.nodeName === 'DETAILS' ? '' : h('p', { class: 'label' }, at.path));
      node.querySelector('.label').textContent = `${at.path}, ${logic.placeName(at)}`;
      body.querySelector('.changes-top').append(node);
      return;
    }
    const found = file.hunks && isShown ? logic.placeIn(file.hunks, at) : null;
    if (!found) {
      file.node.querySelector('.file-top').append(node);
      return;
    }
    let after = file.node.querySelector(`[data-hunk="${found.hunk}"] .hunk-lines`).querySelectorAll('.code-line')[found.row];
    while (after.nextElementSibling && !after.nextElementSibling.matches('.code-line')) {
      after = after.nextElementSibling;
    }
    after.after(node);
  }

  /** Draws the threads and notes again, of one file or of all. The field stays. */
  function drawTalk(only = null) {
    const inside = only ? only.node : body;
    const had = body.contains(document.activeElement);
    [...inside.querySelectorAll('.thread, .review-note')].filter((node) => node !== field?.node).forEach((node) => node.remove());
    const { data } = view;
    const isHere = ({ path }) => !only || path === only.path;
    data.threads.filter(isHere).forEach((thread) => place(threadNode(thread), thread));
    const { open, unsure } = logic.noteGroups(data.notes);
    [...open, ...data.notes.filter(({ sending }) => sending)].filter((note) => isHere(note) && note !== field?.note).forEach((note) => place(noteNode(note), note, note.fits));
    if (!only) {
      body.querySelector('.changes-top').prepend(...unsure.map(unsureNode));
    }
    for (const file of view.files) {
      const threads = data.threads.filter((thread) => thread.path === file.path && !thread.resolved).length;
      const notes = data.notes.filter((note) => note.path === file.path && note.text).length;
      file.node.querySelector('.about').textContent = [threads && logic.several(threads, 'open thread'), notes && logic.several(notes, 'note')].filter(Boolean).join(', ');
    }
    body.querySelectorAll('.thread textarea').forEach(grow);
    if (had && !field && !body.contains(document.activeElement)) { // it was in a thread or note that is another element now, or gone
      focusAt(current());
    }
  }

  /** Loads the lines of a file. */
  async function load(file) {
    if (!file || file.hunks || file.loading || isFolded(file)) {
      return;
    }
    watch.unobserve(file.node);
    const lines = file.node.querySelector('.file-lines');
    if (file.binary || file.added + file.removed === 0) {
      return;
    }
    file.loading = true;
    const opened = view;
    const { base, head: last } = view.data;
    try {
      const query = new URLSearchParams({ base, head: last, path: file.path, old: file.old });
      const { hunks, too_large: tooLarge } = await (await on.call('GET', `${view.path}/changes/file?${query}`, undefined, readLimit)).json();
      if (view !== opened || !file.node.isConnected) {
        return;
      }
      file.hunks = hunks;
      lines.style.minHeight = '';
      lines.replaceChildren(...(tooLarge ? [h('p', { class: 'help' }, 'This file has too many lines for the page.')] : hunks.map((hunk, index) => hunkNode(file, hunk, index))));
      drawTalk(file);
      if (next === file && document.activeElement === file.node.querySelector('.file-head')) {
        move('ArrowDown');
      }
    } catch (error) {
      if (view === opened && file.node.isConnected) {
        lines.replaceChildren(h('p', { class: 'problem' }, `The lines could not be read: ${error.message} `, button('Try again', 'load')));
      }
    } finally {
      file.loading = false;
    }
  }

  /** Stops the user from changing something that is just read or sent. */
  function setBusy(is) {
    view.busy = is;
    for (const part of body.children) {
      part.inert = is;
    }
    drawHead();
  }

  /** Puts the texts that the hub does not have over those that it has given. */
  function putUnsaved(data) {
    for (const { id, path, side, line, start_line, text, quote, seen, base, head: last } of on.unsaved(data.url)) {
      const known = find(data.notes, id);
      if (known) {
        Object.assign(known, { text, version: seen });
      } else if (text.trim() !== '') {
        data.notes.push({ id, path, side, line, start_line, text, version: seen, quote, base, head: last, fits: base === data.base && last === data.head, attempt: '', sending: false });
      }
    }
    data.notes = data.notes.filter(({ text }) => text.trim() !== '');
  }

  /** Reads the pull request again. The view keeps its place if the same files are there. */
  async function refresh(info = null) {
    const opened = view;
    const { scrollTop } = body;
    if (view.data) {
      finish();
    }
    Object.assign(view, { problem: '', info: view.data ? view.info : ['Fetching the changes…'] });
    setBusy(true);
    try {
      await on.flush();
      const data = await (await on.call('GET', `${view.path}/changes`, undefined, readLimit)).json();
      if (view !== opened) {
        return;
      }
      putUnsaved(data);
      const same = view.data?.base === data.base && view.data?.head === data.head;
      Object.assign(view, { data, info });
      from = null;
      if (!same) {
        watch.disconnect();
        view.files = data.files.map((file) => ({ ...file, hunks: null, loading: false }));
        body.replaceChildren(h('div', { class: 'changes-top' }), ...view.files.map((file, index) => {
          file.node = fileNode(file, index);
          if (!file.binary) {
            file.node.querySelector('.file-lines').style.minHeight = `${(file.added + file.removed > 0 ? file.added + file.removed + 7 : 0) * lineHeight}px`;
          }
          return file.node;
        }));
        view.files.forEach(drawFold);
      }
      drawTalk();
      setBusy(false);
      body.scrollTop = scrollTop;
    } catch (error) {
      if (view === opened) {
        Object.assign(view, { info: null, problem: error.message });
        setBusy(false);
      }
    }
  }

  /** Changes a thread on GitHub and reads all threads again, also after a failure: it can have arrived. */
  async function changeThread(action, change, done = () => {}) {
    try {
      await on.call('POST', `${view.path}/changes/${action}`, change, sendLimit);
    } catch (error) {
      await readThreads().catch(() => {}); // the first problem is the one to show
      throw error;
    }
    done();
    await readThreads();
  }

  async function readThreads() {
    const opened = view;
    const { threads, pending } = await (await on.call('GET', `${view.path}/changes/threads`, undefined, sendLimit)).json();
    if (view === opened) {
      Object.assign(view.data, { threads, pending });
    }
  }

  // --- the field of a note ---

  function setText(note, text) {
    note.text = text;
    const { data, path } = view;
    if (!data.notes.includes(note)) {
      data.notes.push(note);
    }
    const file = data.files.find((one) => one.path === note.path);
    on.keep({ api: path, url: data.url, id: note.id, text, seen: note.version, quote: note.quote, base: note.base ?? data.base, head: note.head ?? data.head, path: note.path, old: file?.old ?? '', side: note.side, line: note.line, start_line: note.start_line });
    if (text.trim() === '') {
      data.notes = data.notes.filter((one) => one !== note);
    }
    drawHead();
  }

  function edit(note) {
    finish();
    const node = h('div', { class: 'review-note field' }, h('p', { class: 'label' }, `Your note, ${logic.placeName(note)}`), h('textarea', { rows: '3', 'aria-label': `Note, ${logic.placeName(note)}` }),
      h('div', { class: 'line' }, button('Done', 'note-done', { class: 'main' }), button('Cancel', 'note-cancel'), h('span', { class: 'help keys' }, '⌘↵ done · Esc cancels')));
    field = { note, node, before: note.text };
    drawTalk(view.files.find(({ path }) => path === note.path) ?? null);
    place(node, note, note.fits);
    const area = node.querySelector('textarea');
    area.value = note.text;
    area.addEventListener('input', () => { // what is typed is kept at once: the page can end without a warning
      grow(area);
      setText(note, area.value);
    });
    grow(area);
    area.focus({ preventScroll: true });
    node.scrollIntoView({ block: 'nearest' });
  }

  /** Closes the field. Its text stays as the note. */
  function finish() {
    if (field) {
      const { node } = field;
      field = null;
      node.remove();
      drawTalk();
    }
  }

  function cancel() {
    const { note, before, node } = field;
    if (node.querySelector('textarea').value !== before) {
      setText(note, before);
    }
    finish();
  }

  /** Opens the field for a line, or for all lines up to the one where the last note was opened. */
  function openAt(node, isRange) {
    const file = fileOf(node);
    const block = node.closest('[data-hunk]');
    const at = { file, hunk: Number(block.dataset.hunk), row: [...block.querySelectorAll('.code-line')].indexOf(node) };
    const { rows } = file.hunks[at.hunk];
    const start = isRange && from?.file === file && from.hunk === at.hunk ? from : at;
    const lines = logic.linesAt(rows[start.row], rows[at.row]);
    if (!lines) {
      view.problem = 'A note is either for lines before the change or for lines after it. Start and end at lines of the same kind.';
      drawHead();
      return;
    }
    view.problem = '';
    if (field && start !== at && field.note.text === '') {
      finish();
    }
    if (start === at) {
      from = at;
    }
    const isSame = (note) => note.path === file.path && note.side === lines.side && note.line === lines.line && note.start_line === lines.start_line;
    const known = logic.noteGroups(view.data.notes).open.find((note) => note.fits && isSame(note));
    if (known && known === field?.note) {
      return;
    }
    edit(known ?? { id: crypto.randomUUID(), path: file.path, ...lines, quote: null, text: '', version: 0, fits: true, attempt: '', sending: false });
  }

  // --- clicks ---

  /** Does something on GitHub or in the hub that a thread or the head waits for. */
  async function work(key, does) {
    if (working.has(key)) {
      return;
    }
    const opened = view;
    working.add(key);
    view.problem = '';
    drawHead();
    drawTalk();
    let problem = '';
    try {
      await does();
    } catch (error) {
      problem = error.status ? error.message : `No answer from the hub (${error.message}). It may have been done: refresh before you try again.`;
    }
    working.delete(key);
    if (view?.data && !on.closed()) { // also if the same changes were opened again
      if (view === opened) {
        view.problem = problem;
      }
      drawTalk();
      drawHead();
    }
  }

  async function send() {
    finish();
    const opened = view;
    view.problem = '';
    setBusy(true);
    await on.flush();
    if (view !== opened) {
      return;
    }
    if (on.unsaved(view.data.url).length > 0) {
      view.problem = [...failed.values()][0] ?? 'Not all notes are saved yet. Try again.';
      setBusy(false);
      return;
    }
    const { data } = view;
    const { open } = logic.noteGroups(data.notes);
    const boxes = new Map();
    const list = h('div', { class: 'to-send' }, ...open.map((note) => {
      const box = note.fits ? null : h('input', { type: 'checkbox', checked: note.hidden });
      boxes.set(note, box);
      return h('div', { class: 'review-note' }, h('p', { class: 'label' }, `${note.path}, ${logic.placeName(note)}`), h('p', { class: 'words' }, note.text),
        box && h('label', { class: 'line' }, box, note.hidden ? 'GitHub does not show this place. Put it into the text of the review; otherwise it stays here.' : 'Its lines have changed. Put it into the text of the review; otherwise it stays here.'));
    }));
    const question = `Send ${logic.several(open.length, 'note')} to ${logic.pullName(view.url)}?`;
    if (!await on.confirm(question, `They go to GitHub as one review from ${data.user}, for everyone who can see the pull request. It neither approves nor asks for changes.`, 'Send', 'Cancel', list) || view !== opened) {
      if (view === opened) {
        setBusy(false);
      }
      return;
    }
    const notes = open.filter((note) => note.fits || boxes.get(note).checked).map(({ id, version, fits }) => ({ id, version, in_text: !fits }));
    if (notes.length === 0) {
      view.info = ['Nothing was sent: no note was chosen.'];
      setBusy(false);
      return;
    }
    let problem = '';
    let info = null;
    try {
      const { url } = await (await on.call('POST', `${view.path}/changes/send`, { base: data.base, head: data.head, notes }, readLimit)).json();
      info = [`${logic.several(notes.length, 'note')} sent. `, url ? h('a', { href: url, target: '_blank', rel: 'noopener noreferrer' }, 'See the review') : ''];
    } catch (error) {
      problem = error.status ? error.message : `No answer from the hub (${error.message}).`;
    }
    if (view === opened) {
      await refresh(info);
      if (problem && view === opened) {
        view.problem = problem;
        drawHead();
      }
    }
  }

  // --- the keyboard ---

  const stops = '.file-head, .hunk-head, .code-line, .thread > summary, .review-note:not(.field)';

  /** Returns the stop that has the focus or had it last, or the head of what is collapsed over it. */
  function current() {
    const node = lastStop();
    if (!node || node.checkVisibility()) {
      return node;
    }
    return [node.closest('.hunk')?.querySelector('.hunk-head'), node.closest('.changed-file')?.querySelector('.file-head')].find((one) => one?.checkVisibility()) ?? null;
  }

  /** A thread or note that was drawn again is another element. */
  function lastStop() {
    const { activeElement: focused } = document;
    const at = body.contains(focused) ? focused.closest('.thread')?.querySelector('summary') ?? focused.closest(stops) : null;
    if (at || !last || last.node.isConnected) {
      return at ?? last?.node ?? null;
    }
    const same = last.thread ? `[data-thread="${CSS.escape(last.thread)}"] > summary` : last.id ? `[data-id="${CSS.escape(last.id)}"]` : null;
    return same && body.querySelector(same) || (last.before?.isConnected ? last.before : null);
  }

  function focusAt(node) {
    if (node && node.tabIndex < 0) {
      node.setAttribute('tabindex', '-1');
    }
    node?.focus({ preventScroll: true });
  }

  function focusStop(node) {
    focusAt(node);
    node.scrollIntoView({ block: 'nearest' });
    const covered = node.closest('.changed-file')?.querySelector('.file-head');
    const hidden = covered && covered !== node ? covered.getBoundingClientRect().bottom - node.getBoundingClientRect().top : 0;
    if (hidden > 0) { // the head of a file stays at the top
      body.scrollTop -= hidden;
    }
  }

  body.addEventListener('focusin', ({ target }) => {
    const node = target.closest('.thread')?.querySelector('summary') ?? target.closest(stops);
    if (node) {
      const { thread, id } = node.closest('.thread, .review-note')?.dataset ?? {};
      let before = thread || id ? node.closest('.thread, .review-note').previousElementSibling : null;
      while (before && !before.matches('.code-line')) {
        before = before.previousElementSibling;
      }
      last = { node, thread, id, before };
    }
  });

  /** Moves to another stop. Returns false if the key does not move. */
  function move(key) {
    const isStep = key === 'ArrowDown' || key === 'ArrowUp';
    if (!isStep && !['^d', '^u', 'Home', 'End', '[', ']'].includes(key)) {
      return false;
    }
    next = null;
    const all = [...body.querySelectorAll(key === '[' || key === ']' ? '.file-head' : stops)].filter((node) => node.checkVisibility());
    if (all.length === 0) {
      return true;
    }
    const node = current();
    if (!node) {
      focusStop(all[key === 'End' ? all.length - 1 : 0]);
      return true;
    }
    if (key === '[' || key === ']') {
      const head = node.closest('.changed-file')?.querySelector('.file-head');
      const at = all.indexOf(head);
      focusStop(key === '[' && node !== head && head ? head : all[Math.min(Math.max(at + (key === ']' ? 1 : -1), 0), all.length - 1)]);
      return true;
    }
    const file = node.matches('.file-head') ? fileOf(node) : null;
    if (key === 'ArrowDown' && file && !file.hunks && !file.binary && file.added + file.removed > 0 && !isFolded(file)) {
      next = file; // see load
      load(file);
      return true;
    }
    const at = all.indexOf(node);
    if (isStep || key === 'Home' || key === 'End') {
      const to = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: all.length - 1 }[key];
      focusStop(all[Math.min(Math.max(to, 0), all.length - 1)]);
      return true;
    }
    const down = key === '^d';
    const edge = node.getBoundingClientRect().top + (down ? 1 : -1) * body.clientHeight / 2;
    const top = (one) => one.getBoundingClientRect().top;
    focusStop((down ? all.slice(at + 1).find((one) => top(one) >= edge) : all.slice(0, Math.max(at, 0)).findLast((one) => top(one) <= edge)) ?? all[down ? all.length - 1 : 0]);
    return true;
  }

  function setMark(line) {
    mark?.classList.remove('marked');
    mark = line;
    mark?.classList.add('marked');
  }

  /** Opens the field for the line with the focus, or for all lines from the marked one to it. */
  function writeAt(line) {
    const marked = mark?.isConnected && mark !== line ? mark : null;
    if (marked && marked.closest('.hunk') !== line.closest('.hunk')) {
      view.problem = 'A note is for lines of one change. Mark a line of the same change.';
      drawHead();
      return;
    }
    if (marked) {
      from = { file: fileOf(marked), hunk: Number(marked.closest('[data-hunk]').dataset.hunk), row: [...marked.closest('[data-hunk]').querySelectorAll('.code-line')].indexOf(marked) };
    }
    openAt(line, marked !== null);
    if (field) {
      setMark(null);
    }
  }

  /** Leaves a field, and goes back to where it was opened. */
  function leaveField(ends) {
    ends();
    const node = current();
    if (node) {
      focusStop(node);
    }
  }

  /** Returns the commands for the view, and for the thread or note with the focus. */
  function commands() {
    const make = (name, about, run, id = '') => ({ name, about, run, data: { id } });
    const { data, busy } = view;
    const node = current()?.closest('.thread, .review-note');
    const thread = node?.dataset.thread && data ? find(data.threads, node.dataset.thread) : null;
    const note = node?.dataset.id && data ? find(data.notes, node.dataset.id) : null;
    const open = data ? logic.noteGroups(data.notes).open.length : 0;
    return [
      thread?.can_reply && make('reply', `Answer the thread, ${logic.placeName(thread)}`, () => actions.reply(node), thread.id),
      thread?.can_switch && make(thread.resolved ? 'reopen' : 'resolve', `${thread.resolved ? 'Reopen' : 'Resolve'} the thread, ${logic.placeName(thread)}`, () => actions.resolve(node), thread.id),
      note && !note.attempt && make('change', `Change your note, ${logic.placeName(note)}`, () => actions['note-change'](node), note.id),
      note && !note.attempt && make('delete', `Delete your note, ${logic.placeName(note)}`, () => actions['note-delete'](node), note.id),
      open > 0 && !busy && make('send', `Send ${logic.several(open, 'note')} to GitHub`, () => actions.send()),
      !busy && make('refresh', 'Read the pull request again', () => actions.refresh()),
      data?.files.length > 0 && make(view.files.every(isFolded) ? 'expand' : 'collapse', 'All files', () => actions.all()),
      { name: 'copy', about: 'Copy the link', data: { do: 'copy-link', url: view.url } },
      make('back', 'Back to the list', () => actions.close()),
    ].filter(Boolean);
  }

  const actions = {
    close: () => on.back(),
    refresh: () => refresh(),
    send,
    all() {
      const fold = !view.files.every(isFolded);
      finish();
      view.files.filter((file) => isFolded(file) !== fold).forEach((file) => {
        folds.toggle(nameOf(file));
        drawFold(file);
      });
      drawHead();
    },
    file(node) {
      const file = fileOf(node);
      folds.toggle(nameOf(file));
      drawFold(file);
      drawHead();
      if (isFolded(file) && file.node.getBoundingClientRect().top < body.getBoundingClientRect().top) { // its end was in view, and now something else would be
        file.node.scrollIntoView({ block: 'start' });
      }
    },
    hunk(node) {
      const file = fileOf(node);
      folds.toggle(nameOf(file, file.hunks[node.closest('[data-hunk]').dataset.hunk]));
      node.nextElementSibling.hidden = !node.nextElementSibling.hidden;
      node.setAttribute('aria-expanded', String(!node.nextElementSibling.hidden));
    },
    load: (node) => load(fileOf(node)),
    'note-change': (node) => edit(find(view.data.notes, node.closest('[data-id]').dataset.id)),
    'note-delete'(node) {
      setText(find(view.data.notes, node.closest('[data-id]').dataset.id), '');
      drawTalk();
    },
    'note-done': finish,
    'note-cancel': cancel,
    arrived: (node) => decide(node, false),
    again: (node) => decide(node, true),
    reply(node) {
      const { thread } = node.closest('[data-thread]').dataset;
      if (!replies.has(thread)) { // a text that the user has begun stays
        setReply(thread, '');
        drawTalk();
      }
      const now = body.querySelector(`[data-thread="${CSS.escape(thread)}"]`);
      now.open = true;
      now.querySelector('textarea').focus();
    },
    'reply-cancel'(node) {
      setReply(node.closest('[data-thread]').dataset.thread, null);
      drawTalk();
    },
    'reply-send'(node) {
      const { id, comments } = find(view.data.threads, node.closest('[data-thread]').dataset.thread);
      const text = replies.get(id) ?? '';
      if (text.trim() !== '') {
        work(id, () => changeThread('reply', { comment: comments[0].id, text }, () => setReply(id, null)));
      }
    },
    resolve(node) {
      const { id, resolved } = find(view.data.threads, node.closest('[data-thread]').dataset.thread);
      work(id, () => changeThread('resolve', { thread: id, resolved: !resolved }));
    },
  };

  /** Ends a review that may have arrived. */
  function decide(node, again) {
    const { attempt } = node.closest('[data-attempt]').dataset;
    const opened = view;
    work(attempt, async () => {
      setBusy(true); // so that nobody reads the pull request at the same time
      try {
        await on.call('POST', `${view.path}/changes/decide`, { attempt, again }, sendLimit);
      } catch (error) {
        if (view === opened) {
          setBusy(false);
        }
        throw error;
      }
      if (view === opened) {
        await refresh(again ? ['The notes are at their lines again. Send them when you are ready.'] : null);
      }
    });
  }

  pane.addEventListener('click', (event) => {
    const node = event.target.closest('[data-change]');
    if (node) {
      actions[node.dataset.change](node);
      return;
    }
    const line = event.target.closest('.code-line');
    if (line && (event.shiftKey || getSelection().isCollapsed)) {
      getSelection().removeAllRanges();
      openAt(line, event.shiftKey);
    }
  });
  pane.addEventListener('input', ({ target }) => {
    const thread = target.closest('.thread');
    if (thread) {
      setReply(thread.dataset.thread, target.value);
      grow(target);
    }
  });

  return {
    /** Says whether the view is open. */
    shown: () => view !== null,
    name: () => logic.pullName(view.url),
    commands,
    /** Tells the user something in the head. */
    tell(text) {
      view.info = [text];
      drawHead();
    },
    /** Opens the changes of a pull request. path is that of its actions in the hub. */
    /** Opens the changes of a pull request. With send it asks at once whether the notes go to GitHub. */
    async show(path, url, asks = false) {
      view = { path, url, data: null, files: [], problem: '', info: null, busy: false };
      body.replaceChildren(h('div', { class: 'changes-top' }));
      pane.hidden = false;
      const opened = view;
      const read = refresh();
      document.getElementById('changes-title').focus({ preventScroll: true });
      await read;
      if (asks && view === opened && view.data && logic.noteGroups(view.data.notes).open.length > 0) {
        send();
      }
    },
    hide() {
      if (view?.data) {
        finish();
      }
      watch.disconnect();
      mark = null;
      last = null;
      next = null;
      view = null;
      pane.hidden = true;
      body.replaceChildren();
      head.replaceChildren();
    },
    /** Takes the version of a note that the hub has saved. */
    saved(id, version) {
      failed.delete(id);
      const note = view?.data && find(view.data.notes, id);
      if (note) {
        note.version = version;
      }
      if (view) {
        drawHead();
      }
    },
    notSaved(id, line) {
      failed.set(id, line);
      if (view) {
        drawHead();
      }
    },
    /** Takes that another page has changed a note. The text of this page has the ID copy from now on, or none if it is empty. */
    copied(id, copy, line) {
      failed.delete(id);
      if (!view?.data) {
        return;
      }
      const note = find(view.data.notes, id);
      if (note && copy) {
        Object.assign(note, { id: copy, version: 0 });
      }
      view.problem = line;
      drawTalk();
      drawHead();
    },
    /** Handles a key. key is its name from logic.keyOf. */
    press(event, key) {
      const { target } = event;
      const inText = target.closest('textarea');
      const mine = field?.node.contains(target);
      const isSend = event.key === 'Enter' && (event.metaKey || event.ctrlKey);
      const line = target.closest('.code-line');
      if (mine && (isSend || key === 'Escape' || key === 'Tab' && inText)) {
        event.preventDefault();
        leaveField(key === 'Escape' ? cancel : finish);
      } else if (inText && isSend) {
        event.preventDefault();
        actions['reply-send'](inText);
      } else if (inText && key === 'Escape') { // Tab goes on to its buttons
        event.preventDefault();
        focusStop(inText.closest('.thread').querySelector('summary')); // the text of a reply stays
      } else if (inText) {
        return;
      } else if (key === 'Escape' && mark) {
        event.preventDefault();
        setMark(null);
      } else if (key === 'Escape' || key === 'ArrowLeft') {
        event.preventDefault();
        on.back();
      } else if (view.busy) {
        return; // its lines cannot be used now
      } else if (key === 'v' && line) {
        event.preventDefault();
        setMark(mark === line ? null : line);
      } else if (key === 'Enter' && line) {
        event.preventDefault();
        if (!event.repeat) {
          writeAt(line);
        }
      } else if (key === 'Enter' && target.matches('.review-note[data-id]')) {
        event.preventDefault();
        if (target.querySelector('[data-change=note-change]')) {
          actions['note-change'](target);
        }
      } else if (move(key)) {
        event.preventDefault();
      }
    },
  };
}
