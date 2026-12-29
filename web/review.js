// The document that is open over the page: its blocks, the notes below them, and the field for one note. The poll draws
// only the head again, so nothing that the user reads or writes here moves.
import { h, patchChildren } from '/dom.js';
import * as logic from '/logic.js';
import * as view from '/view.js';

const blocksOfItem = 'ul, ol, p, pre, blockquote, div, table, hr, h1, h2, h3, h4, h5, h6';

const linesOf = (block) => ({ from: Number(block.dataset.from), to: Number(block.dataset.to) });

const rowWith = (note, columns) => h('tr', {}, h('td', { colspan: columns }, note));

/** Puts a note below its block. */
function place(block, note) {
  switch (block.nodeName) {
    case 'THEAD':
      block.append(rowWith(note, block.rows[0].cells.length));
      break;
    case 'TR':
      block.after(rowWith(note, block.cells.length));
      break;
    case 'LI': // the lines are those of its text, without the blocks below it
      block.insertBefore(note, [...block.children].find((child) => child.matches(blocksOfItem)) ?? null);
      break;
    default:
      block.after(note);
  }
}

const remove = (note) => (note.closest('td')?.parentNode ?? note).remove();

/** Makes a field as high as its text. */
function grow(area) {
  area.style.height = 'auto';
  area.style.height = `${area.scrollHeight}px`;
}

/** Makes the reader of documents. on has what app.js does: change(review) after its notes have changed, touch(question)
 * for each click and key, and back. A review is {question, name, html, notes, at, sending, problem, merged} with the rest
 * of logic.pageNotes; the reader changes its notes and at, the number of the block where the user is. */
export function reader(on) {
  const pane = document.getElementById('review');
  const head = document.getElementById('review-head');
  const body = document.getElementById('review-body');
  let review = null;
  let blocks = [];
  let edit = false; // notes can be written
  let field = null; // of the note that the user writes: {block, node, before}, where before is what Esc brings back

  const setNote = (block, text) => {
    review.notes = logic.setNote(review.notes, { ...linesOf(block), text });
    on.change(review);
  };

  /** Draws the notes again. The field stays. */
  function drawNotes() {
    [...body.querySelectorAll('.review-note')].filter((node) => node !== field?.node).forEach(remove);
    for (const note of review.notes) {
      const block = blocks.find((one) => logic.noteAt([note], linesOf(one)));
      if (block !== field?.block) {
        place(block, view.documentNote(note, edit));
      }
    }
  }

  function moveTo(index) {
    blocks[review.at].removeAttribute('tabindex');
    review.at = index;
    blocks[index].setAttribute('tabindex', '0');
  }

  function focusBlock(index, where = 'nearest') {
    moveTo(index);
    blocks[index].focus({ preventScroll: true });
    blocks[index].scrollIntoView({ block: where });
  }

  function open(block) {
    if (!edit || field?.block === block) {
      return;
    }
    finish();
    moveTo(blocks.indexOf(block));
    field = { block, node: view.noteField(linesOf(block)), before: logic.noteAt(review.notes, linesOf(block))?.text ?? '' };
    drawNotes();
    place(block, field.node);
    const area = field.node.querySelector('textarea');
    area.value = field.before;
    area.addEventListener('input', () => { // what is typed is kept at once: the page can end without a warning
      grow(area);
      setNote(block, area.value);
    });
    grow(area);
    area.focus({ preventScroll: true });
    field.node.scrollIntoView({ block: 'nearest' });
  }

  /** Closes the field. Its text stays as the note. */
  function finish() {
    if (field) {
      field = null;
      drawNotes();
    }
  }

  function cancel() {
    const { block, node, before } = field;
    if (node.querySelector('textarea').value !== before) {
      setNote(block, before);
    }
    finish();
  }

  const noteActions = { edit: open, save: finish, cancel, delete(block) {
    setNote(block, '');
    drawNotes();
  } };

  body.addEventListener('click', (event) => {
    const button = event.target.closest('[data-note]');
    const note = event.target.closest('.review-note');
    if (button) {
      const block = field?.node === note ? field.block : blocks.find(({ dataset }) => `${dataset.from}-${dataset.to}` === note.dataset.lines);
      noteActions[button.dataset.note](block);
      if (button.dataset.note !== 'edit') {
        focusBlock(blocks.indexOf(block));
      }
      return;
    }
    const block = event.target.closest('[data-from]');
    if (block && !note && !event.target.closest('a') && getSelection().isCollapsed) {
      open(block);
    }
  });
  pane.addEventListener('pointerdown', () => on.touch(review.question));

  return {
    /** Returns the open review, or null. */
    shown: () => review,
    show(opened) {
      review = opened;
      edit = false;
      const content = h('div', { class: 'body html document' }, h('p', { class: 'whole', 'data-from': '0', 'data-to': '0' }, 'Whole file'));
      content.insertAdjacentHTML('beforeend', opened.html); // made by the server
      body.replaceChildren(content);
      blocks = [...content.querySelectorAll('[data-from]')];
      for (const row of content.querySelectorAll('thead, tr[data-from]')) { // a number beside a row itself would become a cell
        row.querySelector('th, td').dataset.line = row.dataset.from;
      }
      pane.hidden = false;
      drawNotes();
      body.scrollTop = 0;
      focusBlock(opened.at, opened.at === 0 ? 'nearest' : 'center');
    },
    /** Draws the head, and the buttons of the notes if can.edit has changed. */
    draw(can) {
      patchChildren(head, view.documentHead(review, can));
      if (edit !== can.edit) {
        edit = can.edit;
        body.classList.toggle('edit', edit);
        drawNotes();
      }
    },
    /** Draws the notes again if app.js has changed them, also the text in the field. */
    update() {
      if (field) {
        const area = field.node.querySelector('textarea');
        const text = logic.noteAt(review.notes, linesOf(field.block))?.text ?? '';
        if (text.trim() !== area.value.trim()) {
          const toEnd = area.value.length - area.selectionEnd; // what another page has written is before the user's text
          field.before = logic.textBefore(text, area.value, field.before);
          area.value = text;
          grow(area);
          area.selectionStart = area.selectionEnd = Math.max(0, text.length - toEnd);
        }
      }
      drawNotes();
    },
    finish,
    hide() {
      finish();
      review = null;
      blocks = [];
      pane.hidden = true;
      body.replaceChildren();
    },
    press(event) {
      const inField = field?.node.contains(event.target) ?? false;
      if (!inField && event.target.closest('input')) {
        return; // the search above the document
      }
      if (pane.contains(event.target) && !['Shift', 'Control', 'Alt', 'Meta'].includes(event.key)) {
        on.touch(review.question);
      }
      const does = logic.documentKey(event, { inField, at: blocks.indexOf(event.target), count: blocks.length });
      if (!does) {
        return;
      }
      event.preventDefault();
      if (does.back) {
        on.back();
      } else if (does.at !== undefined) {
        focusBlock(does.at);
      } else if (does.edit) {
        open(event.target);
      } else {
        const { block } = field;
        (does.save ? finish : cancel)();
        focusBlock(blocks.indexOf(block));
      }
    },
  };
}
