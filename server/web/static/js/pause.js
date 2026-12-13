// The pause control in the top bar: the button pauses all downloads until
// resumed (or resumes them), the menu next to it pauses for a while.
import { post } from './api.js';
import { h, clear, duration, toast, modal } from './util.js';

const DURATIONS = [
  [5, '5 minutes'], [15, '15 minutes'], [30, '30 minutes'],
  [60, '1 hour'], [180, '3 hours'], [360, '6 hours'],
];
const UNITS = [['1', 'minutes'], ['60', 'hours'], ['1440', 'days']];

let root = null, button = null, menu = null;
let queue = {};

async function pauseFor(minutes) {
  try { await post('/system/pause', { minutes }); } catch (ex) { toast(ex.message, 'err'); }
}

export async function resume() {
  try { await post('/system/resume'); } catch (ex) { toast(ex.message, 'err'); }
}

function customDialog() {
  return modal((close) => {
    const n = h('input', { type: 'number', min: '1', step: '1', value: '45', required: true });
    const unit = h('select', {}, UNITS.map(([v, label]) => h('option', { value: v }, label)));
    return h('form', { onsubmit: (e) => { e.preventDefault(); close(Number(n.value) * Number(unit.value)); } },
      h('h2', {}, 'Pause downloads for'),
      h('div', { class: 'choices' }, n, unit),
      h('div', { class: 'btn-row' },
        h('button', { class: 'btn', type: 'button', onclick: () => close() }, 'Cancel'),
        h('button', { class: 'btn primary', type: 'submit' }, 'Pause')));
  }).then((minutes) => { if (minutes) return pauseFor(minutes); });
}

function build() {
  root = document.getElementById('pause-ctl');
  button = h('button', { class: 'btn small', type: 'button', onclick: () => (queue.paused ? resume() : pauseFor(0)) });
  const item = (label, fn) => h('button', { class: 'menu-item', type: 'button', onclick: () => { menu.open = false; fn(); } }, label);
  menu = h('details', { class: 'menu' },
    h('summary', { title: 'Pause for…', 'aria-label': 'Pause for…' }, '▾'),
    h('div', { class: 'menu-list' },
      DURATIONS.map(([m, label]) => item(label, () => pauseFor(m))),
      item('Custom…', customDialog),
      item('Until resumed', () => pauseFor(0))));
  clear(root).append(button, menu);
  document.addEventListener('click', (e) => { if (!menu.contains(e.target)) menu.open = false; });
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape') menu.open = false; });
  setInterval(() => { if (queue.paused && queue.pauseUntil) label(); }, 1000);
}

function label() {
  const left = queue.pauseUntil ? duration((new Date(queue.pauseUntil) - Date.now()) / 1000) : '';
  button.textContent = !queue.paused ? '❚❚ Pause' : '▶\uFE0E Resume' + (left ? ` (${left})` : '');
}

// render shows the queue state of a "system" event. The elements are kept,
// so an open menu stays open.
export function render(q) {
  if (!root) build();
  queue = q;
  root.classList.remove('hidden');
  root.classList.toggle('paused', !!q.paused);
  button.title = q.paused ? 'Resume downloads' : 'Pause all downloads until resumed';
  label();
}
