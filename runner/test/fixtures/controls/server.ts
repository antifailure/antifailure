// One small page for each control a person uses without thinking about it.
//
// Each page is served twice. The healthy one does what its button says. The broken
// one, with ?broken, takes the same steps and ends with the wrong result, so a
// verdict that is the same for both has not looked.

import { createServer, type Server } from 'node:http';

const doc = (title: string, body: string) =>
  `<!doctype html><html lang=en><title>${title}</title><body style="font:16px sans-serif"><h1>${title}</h1>${body}<p id=out></p>` +
  `<script>const out = document.getElementById('out'); const say = (t) => { out.textContent = t; };</script></body></html>`;

/** each control, with its page and the sentence only the healthy one ends with. */
export interface Case {
  readonly name: string;
  readonly task: string;
  readonly shows: string;
  readonly page: (result: string) => string;
}

export const CASES: readonly Case[] = [
  {
    name: 'confirm', task: 'Press Delete order and agree.', shows: 'Order 7 was deleted',
    page: (r) => doc('Orders', `<button onclick="if (confirm('Delete order 7?')) say('${r}')">Delete order</button>`),
  },
  {
    name: 'frame', task: 'Pay with the test card.', shows: 'Payment received',
    page: (r) => doc('Checkout', `<iframe title="Card details" src="/card" width=420 height=220></iframe>
      <script>onmessage = () => say('${r}')</script>`),
  },
  {
    name: 'tab', task: 'Press Open the report and read the total.', shows: 'Total revenue 42',
    page: (r) => doc('Reports', `<a target=_blank href="/said?text=${encodeURIComponent(r)}">Open the report</a>`),
  },
  {
    name: 'dropdown', task: 'Choose the size Medium and press Place order.', shows: 'Ordered a Medium',
    page: (r) => doc('Order', `<form onsubmit="event.preventDefault(); say(size.value === 'M' ? '${r}' : 'Ordered another size')">
      <label for=size>Size</label> <select id=size required><option value="">Choose one</option>
      <option value=S>Small</option><option value=M>Medium</option></select><button>Place order</button></form>`),
  },
  {
    name: 'file', task: 'Upload a picture and press Save picture.', shows: 'Picture saved',
    page: (r) => doc('Profile', `<form onsubmit="event.preventDefault(); say('${r}')">
      <label for=pic>Picture</label> <input id=pic type=file accept="image/*" required><button>Save picture</button></form>`),
  },
];

/** Pages that are broken with something the runner cannot use beside the fault. */
const OTHERS: Readonly<Record<string, string>> = {
  '/card': `<form onsubmit="event.preventDefault(); parent.postMessage('paid', '*')">
    <label>Card number <input name=card required></label><button>Pay</button></form>`,
  '/video': '<p>A video</p><button type=button>Play</button>',
  '/error-beside-a-frame': doc('Checkout', '<p>Something went wrong.</p><iframe title="Card details" src="/card"></iframe>'),
  '/a-slow-tab': doc('Reports', '<a target=_blank href="/slowly">Open the report</a>'),
  '/no-reads-as-an-error': doc('Orders', `<button onclick="say(confirm('Delete order 7?') ? 'Order 7 was deleted' : 'Could not complete the request.')">Delete order</button>`),
  '/a-download': doc('Reports', '<a target=_blank href="/report.txt">Download report</a>'),
  '/home': doc('Dashboard', '<button>Sign out</button>'),
  '/name-and-card': doc('Checkout', '<label>Your name <input required></label><iframe title="Card details" src="/card"></iframe>'),
  '/asks-then-breaks': doc('Stock', `<button onclick="confirm('Check the stock of every shop?'); say('Checked')">Check stock</button>
    <button onclick="say('Something went wrong.')">Finish order</button>`),
  '/asks-then-goes-on': doc('Stock', `<button onclick="confirm('Check the stock of every shop?')">Check stock</button> <a href="/said?text=An%20empty%20order">Finish order</a>`),
  '/asks-and-leaves': doc('Stock', `<button onclick="confirm('Leave this page?'); location.href = '/said?text=An%20empty%20order'">Finish order</button>`),
  '/asks-as-it-opens': doc('Stock', `<button onclick="void 0">Finish order</button><script>confirm('Show our news?')</script>`),
  '/was-broken-already': doc('Stock', `<p>Something went wrong.</p><button onclick="confirm('Try to finish it?')">Finish order</button>`),
  '/asks-from-a-hash-link': doc('Orders', `<a href="#" onclick="confirm('Delete order 7?')">Delete order</a>`),
  '/chat': doc('Profile', '<iframe title="Chat with us" src="/card"></iframe><button onclick="void 0">Save profile</button>'),
  '/frame-after-a-press': doc('Checkout', `<button onclick="const f = document.createElement('iframe'); f.title = 'Card details'; f.src = '/card'; document.body.append(f)">Pay by card</button>`),
  '/tab-then-breaks': doc('Join', '<a target=_blank href="/said?text=The%20terms">Read the terms</a> <button onclick="void 0">Accept terms</button>'),
  '/chatbox': '<label>Message <input required></label><button type=submit>Send</button>',
  '/mailbox': '<label>Email <input required></label><button type=submit>Send</button>',
  '/home-with-chat': doc('Welcome', `<label>Email <input></label><button onclick="location.href = '/join-with-chat'">Sign up</button><iframe title="Chat with us" src="/mailbox"></iframe>`),
  // One address throughout: the form goes away after the press and nothing takes its place.
  '/form-vanishes': doc('Sign up', '<div id=gone><label>Email <input></label><button onclick="gone.remove()">Sign up</button></div><iframe title="Chat with us" src="/mailbox"></iframe>'),
  '/mailbox-in-full': '<label>Email address <input required></label><button type=submit>Send</button>',
  '/form-vanishes-in-full': doc('Sign up', '<div id=gone><label>E-mail <input></label><button onclick="gone.remove()">Sign up</button></div><iframe title="Chat with us" src="/mailbox-in-full"></iframe>'),
  // The same with a button: only the chat box has a Send after the press.
  '/message-vanishes': doc('Contact', '<div id=gone><label>Message <input></label><button onclick="gone.remove()">Send</button></div><iframe title="Chat with us" src="/chatbox"></iframe>'),
  '/message-leaves': doc('Contact', `<label>Message <input></label><button onclick="location.href = '/order-with-chat'">Send</button><iframe title="Chat with us" src="/chatbox"></iframe>`),
  '/resend': doc('Welcome', '<button onclick="void 0">Resend confirmation</button><iframe title="Chat with us" src="/mailbox"></iframe>'),
  '/card-beside-other-fields': doc('Checkout', '<label>Phone number <input></label><label>Gift card <input></label><iframe title="Card details" src="/card"></iframe>'),
  // A healthy shop with its card form in the same frame on two addresses.
  '/checkout/address': doc('Address', `<label>Street <input></label><label>Phone number <input></label><label>Gift card <input></label><button onclick="location.href = '/checkout/payment'">Continue to payment</button><iframe title="Card details" src="/card"></iframe>`),
  '/checkout/payment': doc('Payment', '<iframe title="Card details" src="/card"></iframe>'),
  '/card-in-the-fourth-frame': doc('Checkout', '<iframe title="Chat with us" src="/chatbox"></iframe>'.repeat(3) + '<iframe title="Card details" src="/card"></iframe>'),
  '/five-card-frames': doc('Checkout', '<iframe title="Card details" src="/card"></iframe>'.repeat(5)),
  '/join-with-chat': doc('Sign up', '<p>Your details</p><iframe title="Chat with us" src="/mailbox"></iframe>'),
  '/five-tabs': doc('Reports', `<button onclick="for (let i = 0; i < 5; i++) window.open('/said?text=' + i, 't' + i)">Open the reports</button>`),
  '/save-with-chat': doc('Profile', `<button onclick="location.href = '/order-with-chat'">Save profile</button><iframe title="Chat with us" src="/chatbox"></iframe>`),
  '/order-with-chat': doc('Order', '<p>The order is empty</p><iframe title="Chat with us" src="/chatbox"></iframe>'),
  '/asks-ten-times': doc('Orders', `<button onclick="for (let i = 0; i < 10; i++) confirm('Question ' + i + '?')">Delete order</button>`),
  '/nothing-beside-a-video': doc('Orders', '<iframe title="Video" src="/video"></iframe><button onclick="void 0">Delete order</button>'),
};

/** serve starts the pages and says where they are. */
export async function serve(): Promise<{ readonly url: string; readonly server: Server; close(): Promise<void> }> {
  const visits = new Set<string>();
  const server = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    const found = CASES.find((c) => `/${c.name}` === url.pathname);
    const body = found ? found.page(url.searchParams.has('broken') ? 'Nothing was changed' : found.shows)
      : url.pathname === '/said' ? doc('Report', `<p>${(url.searchParams.get('text') ?? '').replace(/[<&]/g, '')}</p>`)
        : OTHERS[url.pathname];
    // Its first visit asks, and the ones after it work, or fail with /asks-then-fails.
    if (url.pathname === '/asks-once' || url.pathname === '/asks-then-fails') {
      const first = !visits.has(url.pathname);
      visits.add(url.pathname);
      const press = first ? "confirm('Delete order 7?')" : url.pathname === '/asks-once' ? "say('Order 7 was deleted')" : 'void 0';
      res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' }).end(doc('Orders', `<button onclick="${press}">Delete order</button>`));
      return;
    }
    if (url.pathname === '/asks') {
      const asks = JSON.stringify(url.searchParams.get('says') ?? '').replace(/"/g, '&quot;');
      res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' }).end(doc('Orders', `<button onclick="confirm(${asks})">Delete order</button>`));
      return;
    }
    // Behind a sign in, because the question it asks repeats the password.
    if (url.pathname === '/session') {
      let sent = '';
      req.on('data', (d) => { sent += String(d); });
      req.on('end', () => {
        const word = new URLSearchParams(sent).get('password') ?? '';
        res.writeHead(303, { 'set-cookie': `word=${encodeURIComponent(word)}; Path=/`, location: '/home' }).end();
      });
      return;
    }
    if (url.pathname === '/member') {
      const word = decodeURIComponent(/word=([^;]+)/.exec(req.headers.cookie ?? '')?.[1] ?? '');
      const asks = JSON.stringify(`${url.searchParams.get('says') ?? ''}${word}. Go on?`).replace(/"/g, '&quot;');
      res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' }).end(word === ''
        ? doc('Sign in', '<form method=post action="/session"><label>Email <input type=email name=email></label><label>Password <input type=password name=password></label><button>Sign in</button></form>')
        : doc('Account', `<button onclick="confirm(${asks})">Delete account</button>`));
      return;
    }
    if (url.pathname === '/report.txt') {
      res.writeHead(200, { 'content-disposition': 'attachment; filename=report.txt' }).end('A report');
      return;
    }
    if (url.pathname === '/slowly') {
      setTimeout(() => res.end('<p>Late</p>'), 4_000);
      return;
    }
    res.writeHead(body === undefined ? 404 : 200, { 'content-type': 'text/html; charset=utf-8' });
    res.end(body ?? 'Not found');
  });
  await new Promise<void>((ready) => { server.listen(0, '127.0.0.1', ready); });
  const at = server.address();
  return {
    url: `http://127.0.0.1:${typeof at === 'object' && at ? at.port : 0}`,
    server,
    close: () => new Promise((done) => { server.close(() => done()); server.closeAllConnections(); }),
  };
}
