import { createServer } from 'node:http';

const pad = (n) => String(n).padStart(2, '0');
const dayKey = (offset) => {
  const d = new Date();
  d.setDate(d.getDate() + offset);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
};

const rooms = [
  { id: 1, name: 'Great Hall', floor: 'Ground floor', seats: 120, about: 'Stage, stacking chairs and a kitchen hatch. Please leave the floor clear.' },
  { id: 2, name: 'Garden Room', floor: 'Ground floor', seats: 30, about: 'Doors onto the garden. Tables for thirty.' },
  { id: 3, name: 'Workshop', floor: 'Basement', seats: 14, about: 'Two benches and a sink. Tools stay in the cupboard.' },
  { id: 4, name: 'Reading Room', floor: 'First floor', seats: 10, about: 'One long table. A quiet room, no music.' },
  { id: 5, name: 'Snug', floor: 'First floor', seats: 4, about: 'Two sofas and a lamp. Good for a private talk.' },
];

let next = 1;
const bookings = [];
const seed = (roomId, offset, start, end, title, by, people, mine = false) =>
  bookings.push({ id: next++, roomId, day: dayKey(offset), start, end, title, by, people, notes: '', mine });

for (const offset of [0, 1, 2]) {
  seed(1, offset, '08:00', '09:00', 'Morning stretch', 'Lena Moss', 25);
  seed(1, offset, '09:00', '10:30', 'Toddler group', 'Family Centre', 40);
  seed(1, offset, '10:30', '12:00', 'Tea dance', 'Harold Finch', 60);
  seed(1, offset, '12:00', '13:30', 'Community lunch', 'Kitchen team', 90);
  seed(1, offset, '14:00', '15:30', 'Badminton', 'Omar Said', 16);
  seed(1, offset, '16:00', '18:00', 'School play practice', 'Hill Road School', 70);
  seed(1, offset, '18:30', '20:30', 'Choir', 'Ruth Adeyemi', 55);
}
seed(2, 0, '13:00', '14:00', 'Seed swap', 'Garden club', 20);
seed(2, 1, '10:00', '11:30', 'Watercolours', 'Ines Prado', 12);
seed(4, 0, '15:00', '16:00', 'Poetry circle', 'Sam Okoro', 8);
seed(4, 1, '09:00', '10:00', 'Homework help', 'Library', 6);
seed(4, 1, '14:00', '15:30', 'Book club', 'Robin Hale', 9, true);
seed(4, 1, '16:00', '17:30', 'Chess', 'Vera Lind', 8);
seed(3, 2, '11:00', '13:00', 'Bike repair', 'Robin Hale', 6, true);
seed(3, 2, '13:00', '15:00', 'Woodturning', 'Pavel Novak', 5);

const profile = { name: 'Robin Hale', email: 'robin@commonroom.example' };
const pause = (ms) => new Promise((done) => setTimeout(done, ms));
const text = (value, limit) => (typeof value === 'string' ? value.trim().slice(0, limit) : '');
const isTime = (value) => /^([01]\d|2[0-3]):[03]0$/.test(value);

class Refusal extends Error {
  constructor(status, code, message) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

const taken = (roomId, day, start, end, except) =>
  bookings.find((b) => b.id !== except && b.roomId === roomId && b.day === day && b.start < end && b.end > start);
const shown = (b) => ({ ...b, room: rooms.find((r) => r.id === b.roomId).name });

function checkTimes(start, end) {
  if (!isTime(start) || !isTime(end) || end <= start) throw new Refusal(422, 'times', 'The end has to be after the start.');
}

function checkFree(roomId, day, start, end, except) {
  const other = taken(roomId, day, start, end, except);
  if (other) throw new Refusal(409, 'taken', `${other.title} has the room from ${other.start} to ${other.end}. Choose another time.`);
}

async function read(req) {
  let raw = '';
  for await (const part of req) {
    raw += part;
    if (raw.length > 1e5) throw new Refusal(413, 'too_large', 'That is too long to send.');
  }
  try {
    const body = JSON.parse(raw || '{}');
    if (body && typeof body === 'object') return body;
  } catch {}
  throw new Refusal(400, 'unreadable', 'The request could not be read.');
}

async function answer(req) {
  const { pathname, searchParams } = new URL(req.url, 'http://localhost');
  const [, kind, id, more] = pathname.split('/');

  if (req.method === 'GET') {
    if (pathname === '/rooms') return [200, rooms];
    if (pathname === '/profile') return [200, profile];
    if (pathname === '/bookings/mine') {
      const mine = bookings.filter((b) => b.mine);
      return [200, mine.sort((a, b) => (a.day + a.start).localeCompare(b.day + b.start)).map(shown)];
    }
    if (kind === 'rooms' && more === 'bookings' && rooms.some((r) => r.id === Number(id))) {
      const found = bookings.filter((b) => b.roomId === Number(id) && b.day === searchParams.get('day'));
      await pause(100 + 130 * found.length);
      return [200, found.sort((a, b) => a.start.localeCompare(b.start)).map(shown)];
    }
    if (pathname === '/suggestions') {
      const [day, start, end] = ['day', 'start', 'end'].map((name) => searchParams.get(name) ?? '');
      checkTimes(start, end);
      await pause(3000);
      const people = Number(searchParams.get('people'));
      return [200, rooms.filter((r) => r.seats >= people && !taken(r.id, day, start, end)).sort((a, b) => a.seats - b.seats)];
    }
  }

  if (req.method === 'PUT' && pathname === '/profile') {
    const body = await read(req);
    const name = text(body.name, 80);
    const email = text(body.email, 120);
    if (!name || !email.includes('@')) throw new Refusal(422, 'profile', 'A name and an email address are needed.');
    Object.assign(profile, { name, email });
    for (const b of bookings) if (b.mine) b.by = name;
    return [200, profile];
  }

  if (req.method === 'POST' && pathname === '/bookings') {
    const body = await read(req);
    await pause(200);
    const room = rooms.find((r) => r.id === body.roomId);
    if (!room) throw new Refusal(422, 'room', 'That room is no longer offered.');
    const title = text(body.title, 80);
    if (!title) throw new Refusal(422, 'title', 'Say what the booking is for.');
    if (!/^\d{4}-\d\d-\d\d$/.test(body.day) || body.day < dayKey(0)) throw new Refusal(422, 'day', 'Choose today or a later day.');
    if (!Number.isInteger(body.people) || body.people < 1 || body.people > room.seats) throw new Refusal(422, 'people', `${room.name} holds up to ${room.seats} people.`);
    checkTimes(body.start, body.end);
    checkFree(room.id, body.day, body.start, body.end);
    const made = { id: next++, roomId: room.id, day: body.day, start: body.start, end: body.end, title, by: profile.name, people: body.people, notes: text(body.notes, 500), mine: true };
    bookings.push(made);
    return [201, shown(made)];
  }

  if (kind === 'bookings' && id && (req.method === 'PATCH' || req.method === 'DELETE')) {
    const booking = bookings.find((b) => b.id === Number(id) && b.mine);
    if (!booking) throw new Refusal(404, 'missing', 'That booking no longer exists.');
    if (req.method === 'DELETE') {
      bookings.splice(bookings.indexOf(booking), 1);
      return [200, { id: booking.id }];
    }
    const { start, end } = await read(req);
    checkTimes(start, end);
    checkFree(booking.roomId, booking.day, start, end, booking.id);
    Object.assign(booking, { start, end });
    return [200, shown(booking)];
  }

  throw new Refusal(404, 'missing', 'That page does not exist.');
}

const server = createServer(async (req, res) => {
  const headers = {
    'access-control-allow-origin': '*',
    'access-control-allow-methods': 'GET, POST, PUT, PATCH, DELETE',
    'access-control-allow-headers': 'content-type',
    'cache-control': 'no-store',
  };
  if (req.method === 'OPTIONS') {
    res.writeHead(204, headers);
    res.end();
    return;
  }
  let status = 500;
  let body = { error: { code: 'server', message: 'The booking server had a problem.' } };
  try {
    [status, body] = await answer(req);
  } catch (problem) {
    if (problem instanceof Refusal) {
      status = problem.status;
      body = { error: { code: problem.code, message: problem.message } };
    } else {
      console.error(problem);
    }
  }
  res.writeHead(status, { ...headers, 'content-type': 'application/json; charset=utf-8' });
  res.end(JSON.stringify(body));
});

server.listen(Number(process.env.PORT ?? 4320), '127.0.0.1', () => {
  console.log(`Commonroom server on http://127.0.0.1:${server.address().port}`);
});
