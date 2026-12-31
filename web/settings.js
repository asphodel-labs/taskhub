// The settings of the hub, in a dialog over the page. They stand in the config file; saving them starts the hub again.
import { h, icon } from '/dom.js';
import * as logic from '/logic.js';

const askEvery = 300;
const startLimit = 30_000;

// name, label, kind, help. The kinds are in kinds below.
const groups = [
  ['General', [
    ['title', 'Title', 'line', 'Name on the page'],
    ['theme', 'Theme', 'theme', 'Colors of the page. Empty: the colors of agterm'],
    ['github_user', 'GitHub account', 'line', 'gh must be logged in to it'],
    ['workspace', 'Workspace in agterm', 'line', 'New sessions of tasks open there. A project can have its own'],
    ['close_after_hours', 'Close done sessions after', 'number', 'Hours after which the session of a done task closes. 0: not by time'],
    ['max_sessions', 'Open sessions at once', 'number', 'More tasks wait. A second agent does not count extra'],
  ]],
  ['Agents', [
    ['router_command', 'Router', 'words', 'Command. Only --model and --effort may follow the program'],
    ['agent_command', 'Agent of a task', 'words', 'Command, with any options'],
    ['second_command', 'Second agent', 'words', 'Command for the right pane of a task with Peer chat. Empty: no second agent'],
    ['env', 'Environment', 'env', 'One NAME=value on each line, for the router and the agents'],
  ]],
  ['Skills', [
    ['review_skill', 'Start review', 'line', 'Without a slash, such as review:pr. Empty: a plain instruction'],
    ['brainstorm_skill', 'Brainstorm first', 'line'],
    ['plan_skill', 'Write a plan first', 'line'],
    ['peer_chat_skill', 'Peer chat', 'line'],
    ['peer_review_skill', 'Final review', 'line'],
  ]],
  ['Projects', [
    ['scan_depth', 'Search depth', 'number', 'How many folders deep to look for projects'],
    ['exclude', 'Folders to leave out', 'lines', 'One on each line, relative to the root'],
  ]],
];

/** How a field shows a value of the config, and reads it back. */
const kinds = {
  line: { show: (value) => value, read: (text) => text.trim() },
  theme: { show: (value) => value, read: (text) => text.trim() },
  number: { show: (value) => String(value ?? ''), read: (text) => (text.trim() === '' ? null : Number(text)) },
  words: { show: (value) => logic.joinWords(value ?? []), read: logic.splitWords },
  lines: { show: (value) => (value ?? []).join('\n'), read: (text) => text.split('\n').map((line) => line.trim()).filter(Boolean) },
  env: { show: logic.envText, read: logic.readEnv },
};

/** Makes the dialog. get and post send a request; restarted is called when the hub runs with the new settings. */
export function settingsDialog({ get, post, restarted }) {
  const dialog = document.getElementById('settings');
  let known = null; // the last answer of /api/settings
  let before = ''; // the fields as they were when the dialog opened
  let warned = false; // that closing loses the changes
  let saving = false;

  const field = (name) => dialog.querySelector(`[name="${name}"]`);
  const say = (text) => dialog.querySelector('.problem').replaceChildren(text);

  function makeField([name, label, kind, help]) {
    const value = kinds[kind].show(known.settings[name]);
    const usual = kinds[kind].show(known.defaults[name]);
    const isArea = ['words', 'lines', 'env'].includes(kind);
    const isFixed = kind === 'env' && Object.values(known.settings.env ?? {}).some((one) => one.includes('\n')); // a line for each value cannot show it
    const node = h(isArea ? 'textarea' : 'input', { name, placeholder: usual || null, spellcheck: 'false', disabled: isFixed,
      ...(isArea ? { rows: String(Math.min(6, Math.max(kind === 'words' ? 1 : 2, value.split('\n').length))) } : { type: kind === 'number' ? 'number' : 'text' }),
      ...(kind === 'number' ? { min: name === 'close_after_hours' ? '0' : '1', step: '1' } : {}), ...(kind === 'theme' ? { list: 'themes' } : {}) });
    node.value = value;
    return h('label', {}, h('b', {}, label), node, h('span', { class: 'help' }, isFixed ? 'A value has more than one line: change it in config.toml' : help ?? ''));
  }

  function projectRow({ path, workspace, description }) {
    const input = (name, label, value, list) => {
      const node = h('input', { type: 'text', 'data-part': name, 'aria-label': label, placeholder: label, list, spellcheck: 'false' });
      node.value = value;
      return node;
    };
    const area = h('textarea', { 'data-part': 'description', 'aria-label': 'Description for the router', placeholder: 'Description for the router', rows: '1' });
    area.value = description;
    const remove = h('button', { type: 'button', 'aria-label': 'Remove these settings', title: 'Remove these settings. The project stays' }, icon('remove'));
    const row = h('li', {}, input('path', 'Project', path, 'project-names'), input('workspace', 'Workspace', workspace), area, remove);
    remove.addEventListener('click', () => {
      row.remove();
      dialog.querySelector('.add').focus();
    });
    return row;
  }

  const projects = () => [...dialog.querySelectorAll('.project-settings li')].map((row) =>
    Object.fromEntries([...row.querySelectorAll('[data-part]')].map((node) => [node.dataset.part, node.value.trim()])))
    .filter((project) => Object.values(project).some(Boolean));

  /** Reads the settings. An error names the field. What this page does not know stays as it is. */
  function read() {
    const out = { ...known.settings, projects: projects() };
    for (const [name, label, kind] of groups.flatMap(([, fields]) => fields)) {
      const node = field(name);
      if (node.disabled) {
        continue;
      }
      try {
        out[name] = kinds[kind].read(node.value);
      } catch (error) {
        node.focus();
        throw new Error(`${label}: ${error.message}`);
      }
    }
    return out;
  }

  const typed = () => JSON.stringify([...dialog.querySelectorAll('input, textarea')].map((node) => node.value));

  function close() {
    if (saving) {
      return;
    }
    if (typed() !== before && !warned) {
      warned = true;
      say('Your changes are not saved. Close again to drop them.');
      return;
    }
    dialog.close();
  }

  function setSaving(is) {
    saving = is;
    dialog.querySelector('fieldset').disabled = is;
    dialog.querySelector('[type=submit]').textContent = is ? 'The hub starts again…' : 'Save and restart the hub';
  }

  /** Waits until the server that comes after this one answers. */
  async function untilRestarted() {
    for (const limit = Date.now() + startLimit; Date.now() < limit;) {
      await new Promise((resolve) => setTimeout(resolve, askEvery));
      try {
        const now = await (await get('/api/settings')).json();
        if (now.server !== known.server) {
          return;
        }
      } catch {
        // it is not there yet
      }
    }
    throw new Error(`The settings are saved, but the hub has not started again. Run “taskhub --hub ${document.documentElement.dataset.hub} up” in a terminal.`);
  }

  async function save() {
    if (saving) {
      return;
    }
    say('');
    try {
      const settings = read();
      if (typed() === before) {
        dialog.close();
        return;
      }
      setSaving(true);
      await post('/api/settings', { version: known.version, settings });
      await untilRestarted();
      restarted();
    } catch (error) {
      setSaving(false);
      say(error.message);
    }
  }

  function draw(names) {
    const list = h('ul', { class: 'project-settings' }, ...(known.settings.projects ?? []).map(projectRow));
    const add = h('button', { type: 'button', class: 'add' }, 'Add a project');
    add.addEventListener('click', () => {
      const row = projectRow({ path: '', workspace: '', description: '' });
      list.append(row);
      row.querySelector('input').focus();
    });
    const cancel = h('button', { type: 'button' }, 'Cancel');
    cancel.addEventListener('click', close);
    const options = (id, values) => h('datalist', { id }, ...values.map((value) => h('option', { value })));
    const form = h('form', { autocomplete: 'off', novalidate: '' },
      h('h2', { id: 'settings-title', tabindex: '-1' }, 'Settings of this hub'),
      h('p', { class: 'help' }, 'Gray: the default, for what is empty.'),
      h('div', { class: 'scroll' }, h('fieldset', {},
        ...groups.map(([title, fields]) => h('section', {}, h('h3', {}, title), ...fields.map(makeField),
          ...(title === 'Projects' ? [h('p', { class: 'help' }, 'taskhub finds the projects by itself. Add one here only for its own workspace in agterm, or to tell the router what it is.'), list, add] : []))),
        h('section', {}, h('h3', {}, 'Place of the hub'),
          h('dl', {}, ...[['Root', known.root], ['Window', known.window], ['Port', String(known.port)]].flatMap(([name, value]) => [h('dt', {}, name), h('dd', {}, value)])),
          h('p', { class: 'help' }, 'These move the hub, so they can only be changed in config.toml. The README says how.')))),
      options('themes', known.themes), options('project-names', names),
      h('p', { class: 'help' }, 'A router or agent that runs already goes on with its old command, environment and account.'),
      h('p', { class: 'problem', role: 'alert' }),
      h('div', { class: 'line send' }, cancel, h('button', { type: 'submit', class: 'main' }, 'Save and restart the hub')));
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      save();
    });
    form.addEventListener('input', () => {
      warned = false;
    });
    dialog.replaceChildren(form);
  }

  dialog.addEventListener('cancel', (event) => event.preventDefault()); // Esc is below
  dialog.addEventListener('keydown', (event) => {
    if (event.isComposing || event.keyCode === 229) {
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      close();
    } else if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
      event.preventDefault();
      save();
    }
  });

  return {
    async open() {
      const [settings, names] = await Promise.all([get('/api/settings').then((res) => res.json()),
        get('/api/projects').then((res) => res.json()).catch(() => [])]); // a wrong project in the config, which can be put right here
      known = settings;
      warned = false;
      draw(names);
      before = typed();
      setSaving(false);
      dialog.showModal();
      dialog.querySelector('h2').focus();
    },
  };
}
