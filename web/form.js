// The form of a new task, on the right side. The poll does not draw it again, so nothing that the user writes here moves.
import { h } from '/dom.js';
import * as view from '/view.js';

const options = ['brainstorm', 'plan', 'peer_chat', 'peer_review'];

/** Makes the form. on has what app.js does: change(id, fields) after a change, submit() and back(). */
export function taskForm(on) {
  const node = document.getElementById('task-form');
  const { project, title, description } = node.elements;
  const send = document.getElementById('form-send');
  const problem = document.getElementById('form-problem');
  let shown = 0;

  const fields = () => ({ project: project.value, title: title.value, description: description.value,
    ...Object.fromEntries(options.map((name) => [name, node.elements[name].checked])) });

  node.addEventListener('input', () => on.change(shown, fields()));
  node.addEventListener('submit', (event) => {
    event.preventDefault();
    on.submit();
  });
  node.addEventListener('keydown', (event) => {
    if (event.isComposing || event.keyCode === 229) {
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      on.back();
    } else if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
      event.preventDefault();
      node.requestSubmit();
    } else if (event.key === 'Enter' && event.target === title) { // it would start the task
      event.preventDefault();
      description.focus();
    }
  });

  const form = {
    /** Returns the number of the form that is open, or 0. */
    shown: () => shown,
    fields,
    /** Opens a form. values are its fields as the user has left them. */
    show(id, values, { from, images }) {
      shown = id;
      form.projects([]);
      project.append(h('option', { value: values.project }, values.project));
      project.value = values.project;
      title.value = values.title;
      description.value = values.description;
      for (const name of options) {
        node.elements[name].checked = values[name];
      }
      document.getElementById('form-images').replaceChildren(...[view.pictures(images)].filter(Boolean));
      document.getElementById('form-from').replaceChildren(...(from ? ['Proposed by the agent of ', view.show(from, `task #${from}`)] : []));
      form.state(false, '');
      node.hidden = false;
      node.scrollTop = 0;
      description.scrollTop = 0;
      document.getElementById('form-title').focus({ preventScroll: true });
    },
    /** Sets the projects that can be chosen, and keeps the one that is. */
    projects(names) {
      const chosen = project.value;
      const all = chosen && !names.includes(chosen) ? [chosen, ...names] : names;
      project.replaceChildren(...all.map((name) => h('option', { value: name }, name)));
      project.value = chosen;
    },
    /** Says whether the form is on its way, and what is wrong. */
    state(sending, text) {
      for (const field of node.elements) {
        field.disabled = sending;
      }
      send.textContent = sending ? 'Submitting…' : 'Submit the task';
      problem.textContent = text;
    },
    hide() {
      shown = 0;
      node.hidden = true;
    },
  };
  return form;
}
