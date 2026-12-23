// Signs in to one of the applications as a browser would, and then in the ways it must
// not allow. It runs inside the environment, beside the application, and prints what
// happened as JSON. Whether each answer is right is the Go test's to say.
const app = 'http://127.0.0.1:3000';

class Browser {
  jar = new Map();
  async go(address, init = {}) {
    const mine = address.startsWith(app);
    const res = await fetch(address, {
      ...init, redirect: 'manual',
      headers: { ...init.headers, ...(mine ? { cookie: [...this.jar].map(([k, v]) => `${k}=${v}`).join('; ') } : {}) },
    });
    if (mine) {
      for (const c of res.headers.getSetCookie()) {
        const [, name, value] = /^([^=]+)=([^;]*)/.exec(c);
        if (value === '' || /max-age=0/i.test(c)) this.jar.delete(name); else this.jar.set(name, value);
      }
    }
    const to = res.headers.get('location');
    return { status: res.status, text: await res.text(), to: to && new URL(to, address).href };
  }

  /** start presses the application's button and stops at the provider's address. */
  async start() {
    let at = await this.go(`${app}/start`);
    if (at.to?.startsWith(app)) {
      const form = await this.go(at.to);
      const csrfToken = /name="csrfToken" value="([^"]+)"/.exec(form.text)[1];
      at = await this.go(`${app}/auth/signin/google`, { method: 'POST', body: new URLSearchParams({ csrfToken }) });
    }
    return new URL(at.to);
  }

  /** choose signs a persona in at the provider, and returns where that leads. */
  async choose(authorize, person) {
    const page = await this.go(authorize.href);
    const value = (name) => new RegExp(`${name}="([^"]+)"`).exec(page.text)[1];
    const at = await this.go(value('action'), {
      method: 'POST', body: new URLSearchParams({ request: /name="request" value="([^"]+)"/.exec(page.text)[1], person }),
    });
    return new URL(at.to);
  }

  /** finish opens the address people come back to, and says who the application then
   *  thinks this is. */
  async finish(callback) {
    const at = await this.go(callback.href);
    const home = await this.go(`${app}/`);
    return {
      as: /Signed in as (\S+?)</.exec(home.text)?.[1] ?? '', role: /role is (\w+)/.exec(home.text)?.[1] ?? '',
      said: /refused: ([^<]+)/.exec(at.text)?.[1] ?? at.to ?? '',
    };
  }
}

/** tokenFor is a genuine answer of the provider's to the app with this name. */
async function tokenFor(client, like, change = (t) => t) {
  const b = new Browser();
  const ask = new URL(like);
  ask.searchParams.set('client_id', client);
  ask.searchParams.delete('code_challenge');
  ask.searchParams.delete('code_challenge_method');
  const code = (await b.choose(ask, 'owner')).searchParams.get('code');
  const res = await fetch('https://oauth2.googleapis.com/token', { method: 'POST', body: new URLSearchParams({
    grant_type: 'authorization_code', code, client_id: client, client_secret: 'any secret', redirect_uri: ask.searchParams.get('redirect_uri'),
  }) });
  const body = await res.json();
  if (!body.id_token) throw new Error(JSON.stringify(body));
  await fetch(`${app}/swap`, { method: 'POST', body: JSON.stringify({ ...body, id_token: change(body.id_token) }) });
}

const cases = {
  async owner(b) { return b.choose(await b.start(), 'owner'); },
  async member(b) { return b.choose(await b.start(), 'member'); },
  async 'wrong state'(b) {
    const back = await b.choose(await b.start(), 'owner');
    back.searchParams.set('state', 'not-the-one-that-was-sent');
    return back;
  },
  async 'used code'(b) {
    const first = new Browser();
    const used = await first.choose(await first.start(), 'owner');
    if (!(await first.finish(used)).as) throw new Error('the first use has to work');
    const back = await b.choose(await b.start(), 'owner');
    back.searchParams.set('code', used.searchParams.get('code'));
    return back;
  },
  async 'wrong audience'(b) {
    const ask = await b.start();
    const back = await b.choose(ask, 'owner');
    await tokenFor('another-shop', ask);
    return back;
  },
  // The same exchange with the right audience, so that the one above is refused for its
  // audience and not for having been exchanged.
  async 'right audience'(b) {
    const ask = await b.start();
    const back = await b.choose(ask, 'owner');
    await tokenFor('the-shop', ask);
    return back;
  },
  async 'broken signature'(b) {
    const ask = await b.start();
    const back = await b.choose(ask, 'owner');
    await tokenFor('the-shop', ask, (t) => t.slice(0, -12) + [...t.slice(-12)].reverse().join(''));
    return back;
  },
};

const out = {};
for (const [name, run] of Object.entries(cases)) {
  const b = new Browser();
  try { out[name] = await b.finish(await run(b)); } catch (err) { out[name] = { error: `${err.message} ${err.cause ?? ''}` }; }
}
console.log(JSON.stringify(out));
