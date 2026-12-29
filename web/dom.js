// Makes and changes elements of the page.

/** Makes an element. Strings become text, never HTML. */
export function h(tag, attributes, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attributes)) {
    if (value !== null && value !== undefined && value !== false) {
      node.setAttribute(name, value === true ? '' : value);
    }
  }
  node.append(...children.flat().filter((child) => child !== null && child !== ''));
  return node;
}

export function icon(name, label) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('class', `icon ${name}`);
  if (label) {
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', label);
  } else {
    svg.setAttribute('aria-hidden', 'true');
  }
  const use = document.createElementNS('http://www.w3.org/2000/svg', 'use');
  use.setAttribute('href', `#i-${name}`);
  svg.append(use);
  return svg;
}

export function setText(node, text) {
  if (node.textContent !== text) {
    node.textContent = text;
  }
}

// The policy of the page allows no style in an attribute, so the page sets it itself. The user opens details.
const kept = (node, name) => name === 'style' || name === 'open' && node.nodeName === 'DETAILS';

/** Changes an element into a new one of the same kind and keeps every part that stays, so that the focus,
 * the scroll position and the selection stay too. Parts with a data-key keep their order. */
function patch(old, fresh) {
  for (const { name } of [...old.attributes]) {
    if (!kept(old, name) && !fresh.hasAttribute(name)) {
      old.removeAttribute(name);
    }
  }
  for (const { name, value } of fresh.attributes) {
    if (old.getAttribute(name) !== value) {
      old.setAttribute(name, value);
    }
  }
  patchChildren(old, [...fresh.childNodes]);
}

const keyOf = (node) => node.dataset?.key;

export function patchChildren(old, wanted) {
  const keyed = new Map([...old.children].filter(keyOf).map((child) => [keyOf(child), child]));
  let next = old.firstChild;
  for (const want of wanted) {
    const key = keyOf(want);
    const have = key ? keyed.get(key) : next;
    if (!have || have.parentNode !== old || have.nodeName !== want.nodeName || keyOf(have) !== key) {
      old.insertBefore(want, next);
      continue;
    }
    while (next !== have) {
      const gone = next;
      next = next.nextSibling;
      gone.remove();
    }
    if (have.nodeType === Node.TEXT_NODE) {
      if (have.data !== want.data) {
        have.data = want.data;
      }
    } else {
      patch(have, want);
    }
    next = have.nextSibling;
  }
  while (next) {
    const gone = next;
    next = next.nextSibling;
    gone.remove();
  }
}

export const atEnd = (pane) => pane.scrollHeight - pane.clientHeight - pane.scrollTop < 8;

const focusedCard = (pane) => {
  const card = document.activeElement?.closest('.card') ?? null;
  return pane.contains(card) ? card : null;
};

/** Says whether the end of a pane may come into view. Not if the focus is in a card before the last one: the user
 * must see the question that the next key answers. */
export function mayFollow(pane) {
  const card = focusedCard(pane);
  return !card || card === [...pane.querySelectorAll('.card')].at(-1);
}

/** Draws the content of a pane. The rows that the user sees stay where they are, or the end stays in view
 * if follow is set, it was in view and mayFollow allows it. */
export function drawInto(pane, wanted, follow = false) {
  const { anchorNode, anchorOffset, focusNode, focusOffset, isCollapsed } = getSelection();
  const stay = follow && atEnd(pane);
  const top = pane.getBoundingClientRect().top;
  const row = [...pane.querySelectorAll('li[data-key]')].find((li) => li.getBoundingClientRect().bottom > top);
  const card = focusedCard(pane);
  const fixed = (stay ? card : row) ?? card;
  const before = fixed?.getBoundingClientRect().top;
  patchChildren(pane, wanted);
  if (stay && mayFollow(pane)) {
    pane.scrollTop = pane.scrollHeight;
  } else if (fixed?.isConnected) {
    pane.scrollTop += fixed.getBoundingClientRect().top - before;
  }
  // a changed text loses the selection in it
  const selection = getSelection();
  if (!isCollapsed && pane.contains(anchorNode) && pane.contains(focusNode) &&
    (selection.anchorNode !== anchorNode || selection.anchorOffset !== anchorOffset || selection.focusNode !== focusNode || selection.focusOffset !== focusOffset)) {
    const end = (node, offset) => Math.min(offset, node.nodeType === Node.TEXT_NODE ? node.length : node.childNodes.length);
    selection.setBaseAndExtent(anchorNode, end(anchorNode, anchorOffset), focusNode, end(focusNode, focusOffset));
  }
  for (const bar of pane.querySelectorAll('[data-share]')) {
    bar.style.setProperty('--share', `${bar.dataset.share}%`);
  }
  for (const node of pane.querySelectorAll('[data-place]')) {
    node.style.setProperty('--place', `${node.dataset.place}%`);
    node.style.setProperty('--size', `${node.dataset.size ?? 0}%`);
  }
}
