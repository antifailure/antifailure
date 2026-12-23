const { base, variantB } = window.commonroom;
const screen = document.getElementById('screen');
const status = document.getElementById('status');

// Small helpers

function el(tag, props = {}, ...kids) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(props)) {
    if (name.startsWith('on')) node.addEventListener(name.slice(2), value);
    else if (name in node && name !== 'list') node[name] = value;
    else if (value !== null && value !== false) node.setAttribute(name, value);
  }
  node.append(...kids.filter((kid) => kid !== null && kid !== undefined));
  return node;
}

function say(words) {
  status.textContent = words;
}

const pad = (n) => String(n).padStart(2, '0');
const dayKey = (date) => `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
const today = () => dayKey(new Date());
const dayWords = (key) =>
  new Date(`${key}T12:00:00`).toLocaleDateString('en-GB', { weekday: 'long', day: 'numeric', month: 'long' });
const slots = Array.from({ length: 27 }, (_, i) => `${pad(8 + Math.floor(i / 2))}:${i % 2 ? '30' : '00'}`);

async function ask(path, method = 'GET', body) {
  let answer;
  try {
    answer = await fetch(base + path, {
      method,
      headers: body ? { 'content-type': 'application/json' } : {},
      body: body ? JSON.stringify(body) : undefined,
      cache: 'no-store',
      signal: AbortSignal.timeout(15000),
    });
  } catch {
    throw new Error('The booking server cannot be reached. Check the connection and try again.');
  }
  const data = await answer.json().catch(() => null);
  if (!answer.ok || data === null) {
    const told = answer.status < 500 && data?.error?.message;
    const problem = new Error(told || 'The booking server had a problem. Try again in a moment.');
    problem.body = data;
    throw problem;
  }
  return data;
}

function trouble(problem, retry) {
  return el('div', { role: 'alert' },
    el('p', { className: 'alarm' }, problem.message),
    el('button', { type: 'button', onclick: retry }, 'Try again'));
}

function field(words, input) {
  return el('label', {}, words, input);
}

function pickTime(name, value) {
  const select = el('select', { name }, ...slots.map((slot) => el('option', { value: slot }, slot)));
  select.value = value;
  return select;
}

// Navigation

let visit = 0;

function show(name, title, ...content) {
  visit += 1;
  for (const button of document.querySelectorAll('nav button')) {
    if (button.dataset.screen === name) button.setAttribute('aria-current', 'page');
    else button.removeAttribute('aria-current');
  }
  const heading = el('h1', { tabIndex: -1 }, title);
  screen.replaceChildren(heading, ...content);
  screen.scrollTop = 0;
  heading.focus();
  return visit;
}

const screens = { rooms: showRooms, mine: showMine, suggest: showSuggest, profile: showProfile };
for (const button of document.querySelectorAll('nav button')) {
  button.addEventListener('click', () => {
    say('');
    screens[button.dataset.screen]();
  });
}

// Rooms

let picked = null;
let day = today();
let wanted = 0;

async function showRooms() {
  const side = el('div', {}, el('p', {}, 'Loading rooms'));
  const panel = el('section', { 'aria-label': 'Room' }, el('p', { className: 'quiet' }, 'Choose a room to see its day.'));
  const here = show('rooms', 'Rooms', el('div', { className: 'split' }, side, panel));
  let rooms;
  try {
    rooms = await ask('/rooms');
  } catch (problem) {
    if (here === visit) side.replaceChildren(trouble(problem, showRooms));
    return;
  }
  if (here !== visit) return;

  const cards = new Map();
  const choose = (room) => {
    picked = room.id;
    for (const [id, card] of cards) {
      card.classList.toggle('picked', id === room.id);
      if (!variantB) card.setAttribute('aria-pressed', String(id === room.id));
    }
    showDay(panel, room);
  };
  side.replaceChildren(el('ul', { className: 'rooms' }, ...rooms.map((room) => {
    const inside = [
      el('strong', {}, room.name),
      el('span', { className: 'quiet' }, `${room.floor}, up to ${room.seats} people`),
    ];
    const card = variantB
      ? el('div', { className: 'room', onclick: () => choose(room) }, ...inside)
      : el('button', { type: 'button', className: 'room', 'aria-pressed': 'false', onclick: () => choose(room) }, ...inside);
    cards.set(room.id, card);
    return el('li', {}, card);
  })));
  const before = rooms.find((room) => room.id === picked);
  if (before) choose(before);
}

function showDay(panel, room) {
  const table = el('div', { 'aria-live': 'polite' });
  const date = el('input', { type: 'date', value: day });
  const fill = async () => {
    const mine = ++wanted;
    heading.textContent = dayWords(day);
    if (!variantB) table.replaceChildren(el('p', {}, 'Loading the day'));
    try {
      const bookings = await ask(`/rooms/${room.id}/bookings?day=${day}`);
      if (!variantB && mine !== wanted) return;
      const place = variantB ? document.getElementById('day') : table;
      if (!place) return;
      place.replaceChildren(bookings.length
        ? el('ul', { className: 'list' }, ...bookings.map((b) =>
          el('li', {}, el('p', {}, el('strong', {}, `${b.start} to ${b.end}`), ` ${b.title}`),
            el('span', { className: 'quiet' }, `${b.by}, ${b.people} people`))))
        : el('p', { className: 'quiet' }, 'Free all day.'));
    } catch (problem) {
      if (mine === wanted) table.replaceChildren(trouble(problem, fill));
    }
  };
  table.id = 'day';
  const heading = el('h2', {});
  const go = (key) => {
    day = key;
    date.value = key;
    fill();
  };
  date.addEventListener('change', () => (date.value ? go(date.value) : (date.value = day)));
  panel.replaceChildren(
    el('h2', {}, room.name),
    el('p', {}, room.about),
    el('div', { className: 'row' },
      field('Day', date),
      el('button', { type: 'button', onclick: () => go(today()) }, 'Today')),
    heading,
    table,
    el('button', { type: 'button', className: 'main', onclick: () => showBooking(room, { day }) }, 'Book this room'));
  fill();
}

// Booking form

const drafts = {};

function showBooking(room, start) {
  say('');
  const blank = () => ({ title: '', day, start: '10:00', end: '11:00', people: '', notes: '' });
  const draft = (drafts[room.id] ??= blank());
  if (start) Object.assign(draft, start);
  const problem = el('p', { className: 'alarm', role: 'alert' });
  const send = el('button', { type: 'submit', className: 'main' }, 'Book');
  const form = el('form', { noValidate: true },
    field('What is it for?', el('input', { name: 'title', value: draft.title, maxLength: 80 })),
    field('Day', el('input', { name: 'day', type: 'date', value: draft.day })),
    el('div', { className: 'row' },
      field('From', pickTime('start', draft.start)),
      field('Until', pickTime('end', draft.end))),
    field(`How many people? Up to ${room.seats}`, el('input', { name: 'people', inputMode: 'numeric', value: draft.people, maxLength: 4 })),
    field('Notes for the caretaker', el('textarea', { name: 'notes', rows: 3, value: draft.notes, maxLength: 500 })),
    problem,
    el('div', { className: 'row' }, send,
      el('button', { type: 'button', onclick: () => { picked = room.id; showRooms(); } }, 'Back to rooms')));

  const keep = () => {
    for (const name of Object.keys(draft)) draft[name] = form.elements[name].value;
    if (draft.day) day = draft.day;
  };
  form.addEventListener('input', keep);
  form.addEventListener('change', keep);

  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (send.disabled) return;
    keep();
    const people = /^\d+$/.test(draft.people.trim()) ? Number(draft.people) : 0;
    problem.textContent = !draft.title.trim() ? 'Say what the booking is for.'
      : !draft.day ? 'Choose a day.'
        : draft.day < today() ? 'That day has passed. Choose today or later.'
          : draft.end <= draft.start ? 'The end has to be after the start.'
            : people < 1 ? 'Say how many people are coming, as a whole number.'
              : people > room.seats ? `${room.name} holds ${room.seats} people. Choose a larger room for ${people}.` : '';
    if (problem.textContent) return;
    send.disabled = true;
    send.textContent = 'Booking';
    const request = ask('/bookings', 'POST', { ...draft, people, roomId: room.id });
    if (variantB) {
      Object.assign(draft, blank());
      for (const name of Object.keys(draft)) form.elements[name].value = draft[name];
    }
    const here = visit;
    try {
      const made = await request;
      delete drafts[room.id];
      say(`${room.name} is booked for ${dayWords(made.day)}, ${made.start} to ${made.end}.`);
      if (here === visit) showMine();
    } catch (refused) {
      problem.textContent = refused.message;
      if (here !== visit) say(`${room.name} was not booked. ${refused.message}`);
      send.disabled = false;
      send.textContent = 'Book';
    }
  });
  show('rooms', `Book ${room.name}`, form);
}

// My bookings

async function showMine() {
  const box = el('div', {}, el('p', {}, 'Loading your bookings'));
  const here = show('mine', 'My bookings', box);
  let bookings;
  try {
    bookings = await ask('/bookings/mine');
  } catch (problem) {
    if (here === visit) box.replaceChildren(trouble(problem, showMine));
    return;
  }
  if (here !== visit) return;

  const draw = () => {
    box.replaceChildren(bookings.length
      ? el('ul', { className: 'list' }, ...bookings.map((b) =>
        el('li', {},
          el('div', {},
            el('p', {}, el('strong', {}, b.title)),
            el('p', { className: 'quiet' }, `${b.room}, ${dayWords(b.day)}, ${b.start} to ${b.end}`)),
          el('div', { className: 'row', style: 'margin:0' },
            el('button', { type: 'button', 'aria-label': `Change the time of ${b.title}`, onclick: () => change(b) }, 'Change time'),
            el('button', { type: 'button', 'aria-label': `Cancel ${b.title}`, onclick: () => cancel(b) }, 'Cancel booking')))))
      : el('p', { className: 'quiet' }, 'You have no bookings. Choose a room to make one.'));
  };

  const redraw = () => {
    draw();
    screen.querySelector('h1').focus();
  };

  const cancel = (b) => {
    const problem = el('p', { className: 'alarm', role: 'alert' });
    const yes = el('button', { type: 'button', className: 'main' }, 'Cancel the booking');
    const box2 = dialog(`Cancel ${b.title}?`,
      el('p', {}, `${b.room} becomes free on ${dayWords(b.day)} from ${b.start} to ${b.end}.`), problem,
      el('div', { className: 'row', style: 'margin:0' }, yes,
        el('button', { type: 'button', onclick: () => box2.close() }, 'Keep it')));
    const gone = () => {
      bookings = bookings.filter((other) => other.id !== b.id);
      box2.close();
      if (here === visit) redraw();
      say(`${b.title} is cancelled.`);
    };
    yes.addEventListener('click', async () => {
      yes.disabled = true;
      if (variantB) {
        ask(`/bookings/${b.id}`, 'DELETE').catch(() => {});
        gone();
        return;
      }
      problem.textContent = '';
      try {
        await ask(`/bookings/${b.id}`, 'DELETE');
        gone();
      } catch (refused) {
        problem.textContent = refused.message;
        if (!box2.open) say(`${b.title} was not cancelled. ${refused.message}`);
        yes.disabled = false;
      }
    });
  };

  const change = (b) => {
    const start = pickTime('start', b.start);
    const end = pickTime('end', b.end);
    const problem = el('p', { className: 'alarm', role: 'alert' });
    const save = el('button', { type: 'submit', className: 'main' }, 'Save time');
    const form = el('form', { noValidate: true },
      el('p', {}, `${b.room}, ${dayWords(b.day)}`),
      el('div', { className: 'row' }, field('From', start), field('Until', end)),
      problem,
      el('div', { className: 'row' }, save, el('button', { type: 'button', onclick: () => box2.close() }, 'Close')));
    const box2 = dialog(`Change ${b.title}`, form);
    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      problem.textContent = '';
      if (end.value <= start.value) {
        problem.textContent = 'The end has to be after the start.';
        return;
      }
      save.disabled = true;
      try {
        const moved = await ask(`/bookings/${b.id}`, 'PATCH', { start: start.value, end: end.value });
        bookings = bookings.map((other) => (other.id === b.id ? moved : other));
        box2.close();
        if (here === visit) redraw();
        say(`${b.title} is now ${moved.start} to ${moved.end}.`);
      } catch (refused) {
        problem.textContent = variantB ? refused.body?.error || refused.message : refused.message;
        if (!box2.open) say(`${b.title} was not changed. ${refused.message}`);
        save.disabled = false;
      }
    });
  };

  draw();
}

function dialog(title, ...content) {
  const id = `title${Date.now()}`;
  const box = el('dialog', { 'aria-labelledby': id }, el('h2', { id }, title), ...content);
  box.addEventListener('close', () => box.remove());
  document.body.append(box);
  box.showModal();
  return box;
}

// Find a room

const looking = { people: '', day: '', start: '10:00', end: '11:00' };

function showSuggest() {
  looking.day ||= today();
  const results = el('div', { 'aria-live': 'polite', style: 'margin-top:24px' });
  const problem = el('p', { className: 'alarm', role: 'alert' });
  const find = el('button', { type: 'submit', className: 'main' }, 'Find a room');
  const form = el('form', { noValidate: true },
    el('p', {}, 'Tell us the size of the group and we compare every room for you.'),
    field('How many people?', el('input', { name: 'people', inputMode: 'numeric', value: looking.people, maxLength: 4 })),
    field('Day', el('input', { name: 'day', type: 'date', value: looking.day })),
    el('div', { className: 'row' },
      field('From', pickTime('start', looking.start)),
      field('Until', pickTime('end', looking.end))),
    problem, el('div', { className: 'row' }, find));
  const keep = () => {
    for (const name of Object.keys(looking)) looking[name] = form.elements[name].value;
  };
  form.addEventListener('input', keep);
  form.addEventListener('change', keep);
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (find.disabled) return;
    keep();
    const people = /^\d+$/.test(looking.people.trim()) ? Number(looking.people) : 0;
    problem.textContent = people < 1 ? 'Say how many people are coming, as a whole number.'
      : !looking.day ? 'Choose a day.'
        : looking.day < today() ? 'That day has passed. Choose today or later.'
          : looking.end <= looking.start ? 'The end has to be after the start.' : '';
    if (problem.textContent) return;
    find.disabled = true;
    const asked = { day: looking.day, start: looking.start, end: looking.end };
    results.replaceChildren(el('p', {}, 'Comparing all the rooms. This takes a few seconds.'), el('progress', { 'aria-label': 'Comparing rooms' }));
    try {
      const rooms = await ask(`/suggestions?${new URLSearchParams({ people, ...asked })}`);
      results.replaceChildren(rooms.length
        ? el('ul', { className: 'list' }, ...rooms.map((room) =>
          el('li', {},
            el('p', {}, el('strong', {}, room.name), ` ${room.floor}, up to ${room.seats} people`),
            el('button', { type: 'button', 'aria-label': `Book ${room.name}`, onclick: () => showBooking(room, { ...asked, people: String(people) }) }, 'Book'))))
        : el('p', {}, 'No room is free for that many people then. Try another time.'));
    } catch (refused) {
      results.replaceChildren();
      problem.textContent = refused.message;
    }
    find.disabled = false;
  });
  show('suggest', 'Find a room', form, results);
}

// Profile

let profileDraft = null;

async function showProfile() {
  const box = el('div', {}, el('p', {}, 'Loading your profile'));
  const here = show('profile', 'Profile', box);
  if (!profileDraft) {
    try {
      profileDraft = await ask('/profile');
    } catch (problem) {
      if (here === visit) box.replaceChildren(trouble(problem, showProfile));
      return;
    }
  }
  if (here !== visit) return;
  const problem = el('p', { className: 'alarm', role: 'alert' });
  const save = el('button', { type: 'submit', className: 'main' }, 'Save profile');
  const form = el('form', { noValidate: true },
    el('p', {}, 'Your name is shown to others next to the times you book.'),
    field('Name', el('input', { name: 'name', value: profileDraft.name, maxLength: 80, autocomplete: 'name' })),
    field('Email', el('input', { name: 'email', type: 'email', value: profileDraft.email, maxLength: 120, autocomplete: 'email' })),
    problem, el('div', { className: 'row' }, save));
  form.addEventListener('input', () => {
    profileDraft.name = form.elements.name.value;
    profileDraft.email = form.elements.email.value;
    say('');
  });
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (save.disabled) return;
    say('');
    problem.textContent = !profileDraft.name.trim() ? 'Your name cannot be empty.'
      : !/^\S+@\S+\.\S+$/.test(profileDraft.email.trim()) ? 'That email address does not look complete.' : '';
    if (problem.textContent) return;
    save.disabled = true;
    try {
      await ask('/profile', 'PUT', profileDraft);
      say('Your profile is saved.');
    } catch (refused) {
      problem.textContent = refused.message;
    }
    save.disabled = false;
  });
  box.replaceChildren(form);
}

showRooms();
