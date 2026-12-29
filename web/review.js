// The document that is open over the page: its blocks, the questions of the agent and the notes below them, and the field for one note. The poll draws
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
 * for each click and key, and back. A review is {question, name, html, questions, notes, at, sending, problem, merged} with the rest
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

  const areaOf = (card) => card.querySelector('textarea');

  /** The question of a card, with its number. */
  const questionOf = (card) => ({ ...review.questions[card.dataset.number - 1], question: Number(card.dataset.number) });

  /** Shows the answer to the question of a card. The field stays as it is while the user types in it. */
  function drawAnswer(card, typing = false) {
    const question = questionOf(card);
    const { picked, words } = logic.answerAt(review.notes, question);
    const area = areaOf(card);
    [...card.querySelectorAll('[role=radio]')].forEach((radio, index) => {
      radio.setAttribute('aria-checked', String(index === picked));
      radio.setAttribute('tabindex', index === (picked < 0 ? question.recommended ?? 0 : picked) ? '0' : '-1');
      radio.disabled = !edit;
    });
    area.readOnly = !edit;
    if (!typing && area.value.trim() !== words.trim()) {
      const toEnd = area.value.length - area.selectionEnd; // what another page has written is before the user's text
      area.value = words;
      area.selectionStart = area.selectionEnd = Math.max(0, words.length - toEnd);
    }
    grow(area);
  }

  const drawAnswers = () => body.querySelectorAll('.review-question').forEach((card) => drawAnswer(card));

  function setAnswer(card, text, typing) {
    const { from, to, question } = questionOf(card);
    review.notes = logic.setNote(review.notes, { from, to, question, text });
    on.change(review);
    drawAnswer(card, typing);
  }

  /** Picks an answer. The one that is picked already is taken back. */
  function pick(card, index) {
    const question = questionOf(card);
    setAnswer(card, logic.answerAt(review.notes, question).picked === index ? '' : logic.option(question, index).text);
    card.querySelectorAll('[role=radio]')[index].focus({ preventScroll: true });
  }

  /** Puts the cards of the questions below their blocks. */
  function placeQuestions() {
    const lines = blocks.map(linesOf);
    const places = new Map();
    review.questions.forEach((question, index) => {
      const at = logic.blockOf(lines, question);
      const card = view.placeQuestion(question, index + 1);
      areaOf(card).addEventListener('input', () => setAnswer(card, areaOf(card).value, true));
      places.set(at, [...places.get(at) ?? [], card]);
    });
    for (const [at, cards] of places) {
      place(blocks[at], h('div', { class: 'review-questions' }, ...cards));
    }
  }

  /** Handles a key in the card of a question. */
  function pressInCard(event, card) {
    const block = blocks[logic.blockOf(blocks.map(linesOf), questionOf(card))];
    if (event.key === 'Escape' || event.key === 'Enter' && event.metaKey) {
      event.preventDefault();
      focusBlock(blocks.indexOf(block));
      return;
    }
    const radio = event.target.closest('[role=radio]');
    if (!radio || event.ctrlKey || event.metaKey || event.altKey) {
      return;
    }
    const { options, ...question } = questionOf(card);
    const { picked } = logic.answerAt(review.notes, { options, ...question });
    const does = logic.optionKey(event, { at: Number(radio.dataset.index), picked, count: options.length });
    if (!does) {
      return;
    }
    event.preventDefault();
    if (does.at !== undefined) {
      card.querySelectorAll('[role=radio]')[does.at].focus();
    } else if (does.pick !== undefined) {
      pick(card, does.pick);
    }
  }

  /** Draws the notes again. The field stays. */
  function drawNotes() {
    [...body.querySelectorAll('.review-note')].filter((node) => node !== field?.node).forEach(remove);
    for (const note of review.notes.filter(({ question }) => !question)) {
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
    const card = event.target.closest('.review-question');
    if (card) {
      const radio = event.target.closest('[role=radio]');
      if (radio) {
        pick(card, Number(radio.dataset.index));
      }
      return;
    }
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
      placeQuestions();
      drawAnswers();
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
        drawAnswers();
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
      drawAnswers();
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
      const card = event.target.closest('.review-question');
      if (card) {
        pressInCard(event, card);
        return;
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
