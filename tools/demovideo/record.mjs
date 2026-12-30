// Records the demo videos: plays the user in the real page, with a visible pointer, and puts captions above it.
// usage: node record.mjs STORY [FOLDER]
import { chromium } from 'playwright';
import { execFileSync, spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';

const app = { width: 1120, height: 576 }; // CSS pixels; two columns need more than 1080
const strip = { width: 1120, height: 54 }; // together 16:9
const output = { width: 1920, app: 988, strip: 92 };
const wait = 8000;
const aside = { x: 470, y: 510 }; // where the pointer hides no text

const sleep = (ms) => new Promise((done) => { setTimeout(done, Math.max(0, ms)); });

/** Starts the page with played agents. play(step) lets them do the next step. */
async function startAgents(story, files) {
  const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
  const binary = join(files, 'demovideo');
  execFileSync('go', ['build', '-o', binary, './tools/demovideo'], { cwd: root, stdio: 'inherit' });
  const child = spawn(binary, [story], { stdio: ['pipe', 'pipe', 'inherit'] });
  const lines = createInterface({ input: child.stdout })[Symbol.asyncIterator]();
  const { value: url } = await lines.next();
  return {
    url,
    async play(step) {
      child.stdin.write(`${step}\n`);
      const { value } = await lines.next();
      if (value !== 'ok') {
        throw new Error(`the agents: ${value ?? 'ended'}`);
      }
    },
    async stop() {
      child.stdin.end();
      await new Promise((done) => { child.once('exit', done); });
    },
  };
}

/** Draws the pointer in the page, above its dialogs too. */
function showPointer() {
  const pointer = document.createElement('div');
  pointer.popover = 'manual';
  Object.assign(pointer.style, { position: 'fixed', inset: '0 auto auto 0', width: '22px', height: '22px', margin: '0', padding: '0', border: '0',
    background: 'none', overflow: 'visible', pointerEvents: 'none', transition: 'scale .12s', transformOrigin: '0 0' });
  pointer.innerHTML = '<svg viewBox="0 0 22 22" width="22" height="22"><path d="M2 1.5v16l4.3-3.9 2.8 6.2 2.9-1.3-2.8-6.1h5.9z" fill="#fff" stroke="#111" stroke-width="1.3" stroke-linejoin="round"/></svg>';
  document.body.append(pointer);
  pointer.showPopover();
  addEventListener('mousemove', (event) => { pointer.style.translate = `${event.clientX}px ${event.clientY}px`; }, true);
  addEventListener('mousedown', () => { pointer.style.scale = '.8'; }, true);
  addEventListener('mouseup', () => { pointer.style.scale = '1'; }, true);
  new MutationObserver(() => { // a dialog that opens later is above the pointer
    pointer.hidePopover();
    pointer.showPopover();
  }).observe(document.getElementById('dialog'), { attributes: true, attributeFilter: ['open'] });
}

/** What the user does. Each action waits for its element, so a story that goes wrong fails. */
function user(page) {
  let at = { x: 700, y: 330 };
  const move = async (to, ms = 650) => {
    const from = at;
    const begin = Date.now();
    for (let part = 0; part < 1;) {
      part = Math.min(1, (Date.now() - begin) / ms);
      const eased = part < 0.5 ? 2 * part * part : 1 - (2 - 2 * part) ** 2 / 2;
      await page.mouse.move(from.x + (to.x - from.x) * eased, from.y + (to.y - from.y) * eased);
      await sleep(12);
    }
    at = to;
  };
  const point = async (locator, share = 0.5) => {
    await locator.waitFor({ timeout: wait });
    await locator.scrollIntoViewIfNeeded();
    const box = await locator.boundingBox();
    const position = { x: box.width * share, y: box.height / 2 };
    await move({ x: box.x + position.x, y: box.y + position.y });
    return position;
  };
  return {
    move,
    point,
    async click(locator, share) {
      const position = await point(locator, share);
      await locator.click({ trial: true, timeout: wait, position }); // nothing covers it
      await sleep(180);
      await page.mouse.down();
      await sleep(90);
      await page.mouse.up();
    },
    type: (text, delay = 50) => page.keyboard.type(text, { delay }),
    press: (key) => page.keyboard.press(key),
    see: (locator) => locator.waitFor({ timeout: wait }),
    gone: (locator) => locator.waitFor({ state: 'hidden', timeout: wait }),
  };
}

const stories = {
  async main({ page, shot, play, me }) {
    const row = page.locator('#tasks').getByText('Skip weekends at checkout').first();
    const form = page.locator('#task-form');
    const review = page.locator('#review');
    await shot(6, 'Describe the problem in your own words', async () => {
      await me.click(page.locator('#text'), 0.3);
      await me.type('Checkout promises Sunday delivery. Skip weekends.');
      await sleep(500);
      await me.press('Enter');
      await sleep(700);
      await play('form');
    });
    await shot(5, 'taskhub finds the project', async () => {
      await me.see(form);
      await me.point(form.locator('[name=project]'), 0.25);
      await sleep(900);
      await me.point(form.locator('[name=title]'), 0.3);
    });
    await shot(6, 'Choose when to review the work', async () => {
      await me.click(form.locator('[name=plan]'));
      await sleep(500);
      await me.click(form.locator('[name=peer_review]'));
      await sleep(600);
      await me.click(page.locator('#form-send'));
      await me.gone(form);
      await play('start');
      await me.see(row);
    });
    await shot(5.5, 'Each task gets its own Claude session', async () => {
      await play('analyzing');
      await me.move(aside);
      await me.see(page.locator('#tasks').getByText('Reproduce a Friday order'));
      await sleep(1300);
      await play('planning');
      await me.see(page.locator('#tasks').getByText('Plan the delivery days'));
    });
    await shot(5, 'See which task needs you', async () => {
      await play('ask');
      await me.see(page.getByRole('button', { name: '1 needs you' }));
      await sleep(900);
      await me.click(row);
      await sleep(500);
      await me.click(page.getByRole('button', { name: 'Open document' }));
      await me.see(review);
    });
    await shot(5, 'Choose which days count', async () => {
      await sleep(1200);
      await me.click(review.getByRole('radio', { name: 'Monday to Friday' }), 0.3);
    });
    await shot(6.5, 'Add a test case right here', async () => {
      await me.click(review.locator('p[data-from]', { hasText: 'Test a weekday order.' }), 0.12);
      await me.type('Test Friday at noon too.');
      await sleep(500);
      await me.press('Meta+Enter');
      await me.see(review.locator('.review-note .words'));
    });
    await shot(6, 'Send your decision and notes together', async () => {
      await me.press('Escape');
      await me.gone(review);
      await me.click(page.locator('#side').getByRole('radio', { name: 'Approve with my notes' }), 0.3);
      await sleep(500);
      await me.click(page.locator('#side').getByRole('button', { name: 'Send reply' }));
      await me.move(aside);
      await play('approved');
    });
    await shot(6, 'Follow progress through final review', async () => {
      await me.move(aside);
      await play('implementing');
      await sleep(2600);
      await play('reviewing');
      await me.see(page.locator('#tasks').getByText('Final review'));
    });
    await shot(9, 'Check the result before marking it done', async () => {
      await play('finish');
      await me.see(page.locator('#side').getByText('Friday noon → Tuesday').first());
      await sleep(4300);
      await me.click(page.locator('#side-head, #side').getByRole('button', { name: 'Done', exact: true }).first());
      await sleep(300);
      await play('close');
      await me.see(page.getByRole('button', { name: '0 need you' }));
    });
  },
  async 'follow-up'({ page, shot, play, me }) {
    const title = 'Explain weekend delivery on product pages';
    const proposal = page.locator('#tasks').getByText(title).first();
    const form = page.locator('#task-form');
    await me.click(page.locator('#tasks').getByText('Skip weekends at checkout').first());
    await shot(5, 'An agent can suggest another task', async () => {
      await sleep(900);
      await play('propose');
      await me.point(proposal);
    });
    await shot(5.5, 'Check what the agent suggests', async () => {
      await me.click(proposal);
      await me.see(form);
      await me.point(form.locator('[name=description]'), 0.45);
    });
    await shot(5, 'Leave it for later', async () => {
      await me.press('Escape');
      await me.gone(form);
      await sleep(900);
      await play('finish');
      await me.move(aside);
    });
    await shot(8, 'Start it when you’re ready', async () => {
      await me.click(proposal);
      await me.see(form);
      await sleep(400);
      await me.click(page.locator('#form-send'));
      await me.gone(form);
      await play('start');
      await play('analyzing');
      await me.see(page.locator('#tasks').getByText('Checking product page copy'));
      await me.move(aside);
    });
  },
  async review({ page, shot, me }) {
    const changes = page.locator('#changes');
    const line = changes.getByText('if !Weekend(day) {', { exact: false }).first();
    await shot(5, 'Find pull requests waiting for you', async () => {
      await sleep(400);
      await me.click(page.locator('[data-tab=inbox]'));
      await me.point(page.getByText('Show the delivery date in the cart').first());
    });
    await shot(6, 'Read the code and discussion together', async () => {
      await me.click(page.locator('[data-do=changes][data-url$="shop/pull/221"]').first());
      await me.see(line);
      await sleep(500);
      await changes.getByText('Does this also skip').first().evaluate((node) => node.scrollIntoView({ behavior: 'smooth', block: 'center' }));
      await me.move({ x: 1000, y: 300 });
    });
    await shot(8, 'Ask for the same Friday test', async () => {
      await me.click(line, 0.3);
      await me.see(changes.locator('.review-note.field'));
      await me.type('Can we test Friday noon → Tuesday?');
      await sleep(500);
      await me.press('Meta+Enter');
      await me.see(changes.locator('.review-note .words'));
    });
    await shot(6, 'Review your note before sending', async () => {
      await me.click(changes.getByRole('button', { name: /^Send 1 note/ }));
      await me.see(page.locator('#dialog'));
      await sleep(2600);
      await me.click(page.locator('#dialog').getByRole('button', { name: 'Cancel' }));
    });
  },
};

/** Makes the strip with a caption as a picture. */
async function drawCaption(page, text, path) {
  await page.setContent(`<style>body{margin:0;height:${strip.height}px;display:flex;align-items:center;justify-content:space-between;padding:0 22px;box-sizing:border-box;
    background:#101114;color:#fff;font:600 23px -apple-system,sans-serif}small{font:500 12px -apple-system,sans-serif;color:#9a9ca5}</style><span></span><small>Scripted demo · sample data</small>`);
  await page.locator('span').evaluate((span, words) => { span.textContent = words; }, text);
  await page.screenshot({ path });
}

const list = (parts) => `ffconcat version 1.0\n${parts.map(({ path, ms }) => `file '${path}'\nduration ${(ms / 1000).toFixed(4)}\n`).join('')}file '${parts.at(-1).path}'\n`;

async function record(story, folder) {
  const files = mkdtempSync(join(tmpdir(), 'taskhub-video-'));
  let agents;
  let browser;
  try {
    // the real scale of the window, because a screencast ignores the emulated one
    browser = await chromium.launch({ args: ['--force-device-scale-factor=2', '--hide-scrollbars', `--window-size=${app.width},${app.height}`] });
    agents = await startAgents(story, files);
    const context = await browser.newContext({ viewport: null, colorScheme: 'dark', locale: 'en-US' });
    const page = await context.newPage();
    page.on('pageerror', (error) => { throw error; });
    await page.goto(agents.url);
    await page.locator('#tasks').getByText('Upgrade the test browser').waitFor({ timeout: wait });
    await page.evaluate(showPointer);
    const me = user(page);
    await me.move({ x: 700, y: 330 }, 1);

    const frames = [];
    const shots = [];
    const shot = async (seconds, caption, act) => {
      const from = Date.now();
      shots.push({ from, caption });
      await act();
      const left = seconds * 1000 - (Date.now() - from);
      console.log(`${((from - shots[0].from) / 1000).toFixed(1).padStart(5)} s  ${caption}${left < 0 ? `  (${(-left / 1000).toFixed(1)} s longer than planned)` : ''}`);
      await sleep(left);
    };
    const begin = async () => {
      await page.screencast.start({ size: { width: app.width * 2, height: app.height * 2 }, quality: 95, onFrame: ({ data, timestamp }) => {
        const path = join(files, `${String(frames.length).padStart(5, '0')}.jpg`);
        writeFileSync(path, data);
        frames.push({ path, at: timestamp });
      } });
      await sleep(300);
    };
    let started = false;
    await stories[story]({ page, me, play: agents.play, shot: async (...args) => {
      if (!started) {
        started = true;
        await begin();
      }
      await shot(...args);
    } });
    const end = Date.now();
    await page.screencast.stop();

    const first = shots[0].from;
    const before = frames.findLastIndex(({ at }) => at <= first);
    const used = frames.slice(Math.max(0, before)).filter(({ at }) => at < end);
    const pictures = used.map(({ path, at }, index) => ({ path, ms: (used[index + 1]?.at ?? end) - Math.max(at, first) }));
    const drawer = await (await browser.newContext({ viewport: null })).newPage();
    const captions = [];
    for (const [index, { from, caption }] of shots.entries()) {
      const path = join(files, `caption${index}.png`);
      await drawCaption(drawer, caption, path);
      captions.push({ path, ms: (shots[index + 1]?.from ?? end) - from });
    }
    writeFileSync(join(files, 'frames.txt'), list(pictures));
    writeFileSync(join(files, 'captions.txt'), list(captions));
    mkdirSync(folder, { recursive: true });
    const video = join(folder, `taskhub-${story}.mp4`);
    execFileSync('ffmpeg', ['-v', 'error', '-y', '-f', 'concat', '-safe', '0', '-i', join(files, 'captions.txt'), '-f', 'concat', '-safe', '0', '-i', join(files, 'frames.txt'),
      '-filter_complex', `[0:v]fps=30,crop=iw:${strip.height * 2}:0:0,scale=${output.width}:${output.strip}:flags=lanczos,setsar=1,format=yuv444p[c];[1:v]fps=30,scale=${output.width}:${output.app}:flags=lanczos:in_range=full:out_range=tv,setsar=1,format=yuv444p[p];[c][p]vstack,format=yuv420p[v]`,
      '-map', '[v]', '-t', String((end - first) / 1000), '-c:v', 'libx264', '-preset', 'slow', '-crf', '18', '-movflags', '+faststart', video], { stdio: 'inherit' });
    const gif = join(folder, `${story}.gif`); // for the README, where GitHub plays no video from the repository
    execFileSync('ffmpeg', ['-v', 'error', '-y', '-i', video, '-vf',
      'fps=10,scale=1280:-1:flags=lanczos,split[a][b];[a]palettegen=max_colors=128[p];[b][p]paletteuse=dither=none:diff_mode=rectangle', gif], { stdio: 'inherit' });
    console.log(`${video}\n${gif}`);
  } catch (error) {
    const page = browser?.contexts()[0]?.pages()[0];
    await page?.screenshot({ path: join(folder, `failed-${story}.png`) }).catch(() => {});
    throw error;
  } finally {
    await browser?.close();
    await agents?.stop();
    rmSync(files, { recursive: true });
  }
}

const [story, folder = 'videos'] = process.argv.slice(2);
if (!stories[story]) {
  console.error(`usage: node record.mjs STORY [FOLDER], one of: ${Object.keys(stories).join(', ')}`);
  process.exit(2);
}
await record(story, resolve(folder));
