import { createServer } from 'node:http';

const ago = (hours) => new Date(Date.now() - hours * 3600e3).toISOString();

const residents = [
  { id: 1, name: 'Amara Diallo', flat: '2B', code: '4471', messages: [] },
  { id: 2, name: 'Jonas Feld', flat: '3A', code: '9026', messages: [{ id: 1, text: 'Your parcel is on shelf C1.', at: ago(26) }] },
  { id: 3, name: 'Priya Nair', flat: '5D', code: '1183', messages: [] },
  { id: 4, name: 'Tomasz Zielinski', flat: '6A', code: '7350', messages: [] },
];

const parcels = [
  { id: 101, residentId: 1, carrier: 'Royal Mail', shelf: 'A2', note: '', arrived: ago(3), takenBy: null, takenAt: null },
  { id: 102, residentId: 2, carrier: 'DHL', shelf: 'C1', note: 'Heavy, use the trolley.', arrived: ago(27), takenBy: null, takenAt: null },
  { id: 103, residentId: 3, carrier: 'UPS', shelf: 'B4', note: '', arrived: ago(5), takenBy: null, takenAt: null },
  { id: 104, residentId: 3, carrier: 'DPD', shelf: 'B4', note: 'Second of two boxes.', arrived: ago(30), takenBy: null, takenAt: null },
  { id: 105, residentId: 4, carrier: 'Evri', shelf: 'A1', note: '', arrived: ago(50), takenBy: 'Tomasz Zielinski', takenAt: ago(44) },
];

let next = 200;
const carriers = ['Royal Mail', 'DHL', 'UPS', 'DPD', 'Evri', 'Other'];
const pause = (ms) => new Promise((done) => setTimeout(done, ms));
const shown = (p) => {
  const who = residents.find((r) => r.id === p.residentId);
  return { ...p, resident: who.name, flat: who.flat };
};
const text = (value, limit) => (typeof value === 'string' ? value.trim().slice(0, limit) : '');

class Refusal extends Error {
  constructor(status, code, message) {
    super(message);
    this.status = status;
    this.code = code;
  }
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
  const { pathname } = new URL(req.url, 'http://localhost');
  const [, kind, id, action] = pathname.split('/');
  const route = `${req.method} ${kind}${id ? '/:id' : ''}${action ? `/${action}` : ''}`;

  if (route === 'GET parcels') return [200, [...parcels].sort((a, b) => b.arrived.localeCompare(a.arrived)).map(shown)];
  if (route === 'GET residents') return [200, residents];

  if (route === 'GET residents/:id') {
    const who = residents.find((r) => r.id === Number(id));
    if (who) return [200, who];
  }

  if (route === 'POST parcels') {
    const body = await read(req);
    await pause(300);
    const who = residents.find((r) => r.id === body.residentId);
    if (!who) throw new Refusal(422, 'resident', 'Choose who the parcel is for.');
    if (!carriers.includes(body.carrier)) throw new Refusal(422, 'carrier', 'Choose a carrier from the list.');
    const shelf = text(body.shelf, 12);
    if (!shelf) throw new Refusal(422, 'shelf', 'Say which shelf the parcel is on.');
    const parcel = { id: next++, residentId: who.id, carrier: body.carrier, shelf, note: text(body.note, 400), arrived: new Date().toISOString(), takenBy: null, takenAt: null };
    parcels.push(parcel);
    return [201, shown(parcel)];
  }

  if (route === 'POST parcels/:id/handover') {
    const parcel = parcels.find((p) => p.id === Number(id));
    const body = await read(req);
    await pause(200);
    if (parcel) {
      if (parcel.takenAt) throw new Refusal(409, 'gone', 'This parcel was already handed over.');
      const who = residents.find((r) => r.id === parcel.residentId);
      if (body.sawId !== true && text(body.code, 8) !== who.code) {
        throw new Refusal(422, 'code', 'That code does not match the one the resident was given. Check it and try again.');
      }
      const takenBy = text(body.takenBy, 80);
      if (!takenBy) throw new Refusal(422, 'taken_by', 'Write down who took the parcel.');
      parcel.takenBy = takenBy;
      parcel.takenAt = new Date().toISOString();
      return [200, shown(parcel)];
    }
  }

  if (route === 'POST residents/:id/messages') {
    const who = residents.find((r) => r.id === Number(id));
    const body = await read(req);
    await pause(200);
    if (who) {
      const words = text(body.text, 500);
      if (!words) throw new Refusal(422, 'text', 'Write something to send.');
      const message = { id: next++, text: words, at: new Date().toISOString() };
      who.messages.push(message);
      return [201, message];
    }
  }

  throw new Refusal(404, 'missing', 'That is no longer on the desk list.');
}

const server = createServer(async (req, res) => {
  let status = 500;
  let body = { error: { code: 'server', message: 'The desk server had a problem.' } };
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
  res.writeHead(status, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' });
  res.end(JSON.stringify(body));
});

server.listen(Number(process.env.PORT ?? 4310), '127.0.0.1', () => {
  console.log(`Parcel desk server on http://127.0.0.1:${server.address().port}`);
});
