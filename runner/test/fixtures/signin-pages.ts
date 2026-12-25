// A set of small stand-alone web applications, each modelled on a kind of real page.
// Erasable TypeScript only, no dependencies. Every brand, person and address is invented.

export interface Req { method: string; path: string; query: Record<string, string>; body: string; form: Record<string, string>; cookies: Record<string, string> }
export interface Res { status?: number; headers?: Record<string, string>; body?: string }
export interface Persona { email: string; username?: string; password: string }
export type Expected =
  | { signsIn: true; identifier: { selector: string; path: string; value: 'email' | 'username' }; password: { selector: string; path: string }; signedInCookie: string }
  | { signsIn: false; reason: string };
export interface Case { id: string; modelledOn: string; why: string; persona: Persona; start: string; respond(req: Req): Res; expected: Expected }

type Handler = (r: Req) => Res;

const esc = (s: string | undefined): string =>
  (s ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const page = (body: string, status = 200, cookie?: string): Res => {
  const headers: Record<string, string> = { 'content-type': 'text/html; charset=utf-8', 'cache-control': 'no-store' };
  if (cookie) headers['set-cookie'] = cookie;
  return { status, headers, body };
};
const go = (location: string, cookie?: string, status = 302): Res => {
  const headers: Record<string, string> = { location, 'cache-control': 'no-store' };
  if (cookie) headers['set-cookie'] = cookie;
  return { status, headers, body: '' };
};
const json = (value: unknown, status = 200, cookie?: string): Res => {
  const headers: Record<string, string> = { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' };
  if (cookie) headers['set-cookie'] = cookie;
  return { status, headers, body: JSON.stringify(value) };
};
const text = (body: string, type: string): Handler => () => ({ status: 200, headers: { 'content-type': type + '; charset=utf-8' }, body });
const css = (body: string): Handler => text(body, 'text/css');
const js = (body: string): Handler => text(body, 'text/javascript');
const set = (name: string, value: string): string => name + '=' + value + '; Path=/; HttpOnly; SameSite=Lax';
const dec = (s: string | undefined): string => { try { return decodeURIComponent(s ?? ''); } catch { return s ?? ''; } };

function app(routes: Record<string, Handler>, missing: (r: Req) => string): (r: Req) => Res {
  return (r) => {
    const method = r.method.toUpperCase() === 'HEAD' ? 'GET' : r.method.toUpperCase();
    const hit = routes[method + ' ' + r.path];
    if (hit) return hit(r);
    if (routes['GET ' + r.path] || routes['POST ' + r.path]) {
      return page('<!DOCTYPE html><html><head><title>405 Method Not Allowed</title></head><body><h1>Method Not Allowed</h1></body></html>', 405);
    }
    return page(missing(r), 404);
  };
}

const nginx404 = (): string => '<html>\r\n<head><title>404 Not Found</title></head>\r\n<body>\r\n<center><h1>404 Not Found</h1></center>\r\n<hr><center>nginx</center>\r\n</body>\r\n</html>\r\n';
const apache404 = (): string => '<!DOCTYPE HTML PUBLIC "-//IETF//DTD HTML 2.0//EN">\n<html><head>\n<title>404 Not Found</title>\n</head><body>\n<h1>Not Found</h1>\n<p>The requested URL was not found on this server.</p>\n<hr>\n<address>Apache/2.4.62 (Debian) Server</address>\n</body></html>\n';
const django404 = (): string => '\n<!doctype html>\n<html lang="en">\n<head>\n  <title>Not Found</title>\n</head>\n<body>\n  <h1>Not Found</h1><p>The requested resource was not found on this server.</p>\n</body>\n</html>\n';
const rails404 = (): string => '<!doctype html><html lang="en"><head><title>The page you were looking for doesn’t exist (404 Not found)</title><meta charset="utf-8"><style>body{font-family:system-ui,sans-serif;display:grid;place-items:center;min-height:100vh;margin:0;color:#261b23}main{padding:2rem;text-align:center}</style></head><body><main><header><b style="font-size:4rem;color:#d30001">404</b></header><article><p><strong>The page you were looking for doesn’t exist.</strong> You may have mistyped the address or the page may have moved. If you’re the application owner check the logs for more information.</p></article></main></body></html>';
const laravel404 = (): string => '<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Not Found</title><style>body{font-family:ui-sans-serif,system-ui,sans-serif;margin:0;background:#f7fafc}.w{display:flex;align-items:center;justify-content:center;min-height:100vh;color:#a0aec0}.c{border-right:1px solid #cbd5e0;padding:0 1rem;font-size:1.125rem}.m{padding:0 1rem;font-size:1.125rem;text-transform:uppercase}</style></head><body class="antialiased"><div class="w"><div class="c">404</div><div class="m">Not Found</div></div></body></html>';

const cases: Case[] = [];

/* ------------------------------------------------------------------ p01 */
{
  const persona: Persona = { email: 'rosalind.achterberg@tidewater-notes.example', password: 'Kelp-forest-42-lantern' };
  const C = 'wordpress_logged_in_5c1f0a9be2';
  const V = 'rosalind%7C1798761600%7Cq8Zk';
  const shell = (title: string, inner: string, cls: string): string => `<!DOCTYPE html>
	<html lang="en-US">
	<head>
	<meta http-equiv="Content-Type" content="text/html; charset=UTF-8" />
	<title>${title} &lsaquo; Tidewater Notes &#8212; WordPress</title>
	<meta name='robots' content='max-image-preview:large, noindex, noarchive' />
	<link rel='stylesheet' id='login-css' href='/wp-admin/css/login.min.css?ver=6.6.2' type='text/css' media='all' />
	<meta name='referrer' content='strict-origin-when-cross-origin' />
	<meta name="viewport" content="width=device-width, initial-scale=1.0" />
	</head>
	<body class="login no-js ${cls} wp-core-ui  locale-en-us">
	<script type="text/javascript">document.body.className = document.body.className.replace('no-js','js');</script>
	<div id="login">
		<h1 class="wp-login-logo"><a href="https://wordpress.example/">Powered by WordPress</a></h1>
	${inner}
	</div>
	<div class="language-switcher">
		<form id="language-switcher" method="get">
			<label for="language-switcher-locales"><span class="dashicons dashicons-translation" aria-hidden="true"></span><span class="screen-reader-text">Language</span></label>
			<select name="wp_lang" id="language-switcher-locales"><option value="en_US" lang="en" data-installed="1">English (United States)</option><option value="nl_NL" lang="nl" data-installed="1">Nederlands</option></select>
			<input type="submit" class="button" value="Change">
		</form>
	</div>
	<div class="clear"></div>
	</body>
	</html>`;
  const login = (r: Req, error: string): string => shell('Log In', `${error ? `<div id="login_error" class="notice notice-error"><p>${error}</p></div>` : ''}
		<form name="loginform" id="loginform" action="/wp-login.php" method="post">
			<p>
				<label for="user_login">Username or Email Address</label>
				<input type="text" name="log" id="user_login"${error ? ' aria-describedby="login_error"' : ''} class="input" value="${esc(r.form.log)}" size="20" autocapitalize="off" autocomplete="username" required="required" />
			</p>
			<div class="user-pass-wrap">
				<label for="user_pass">Password</label>
				<div class="wp-pwd">
					<input type="password" name="pwd" id="user_pass" class="input password-input" value="" size="20" autocomplete="current-password" spellcheck="false" required="required" />
					<button type="button" class="button button-secondary wp-hide-pw hide-if-no-js" data-toggle="0" aria-label="Show password"><span class="dashicons dashicons-visibility" aria-hidden="true"></span></button>
				</div>
			</div>
			<p class="forgetmenot"><input name="rememberme" type="checkbox" id="rememberme" value="forever"  /> <label for="rememberme">Remember Me</label></p>
			<p class="submit">
				<input type="submit" name="wp-submit" id="wp-submit" class="button button-primary button-large" value="Log In" />
				<input type="hidden" name="redirect_to" value="/wp-admin/" />
				<input type="hidden" name="testcookie" value="1" />
			</p>
		</form>
		<p id="nav"><a class="wp-login-lost-password" href="/wp-login.php?action=lostpassword">Lost your password?</a></p>
		<p id="backtoblog"><a href="/">&larr; Go to Tidewater Notes</a></p>
		<script>(function(){var b=document.querySelector('.wp-hide-pw'),p=document.getElementById('user_pass');b.addEventListener('click',function(){p.type=p.type==='password'?'text':'password';});setTimeout(function(){var u=document.getElementById('user_login');u.focus();},200);})();</script>`, 'login-action-login');
  const lost = (): string => shell('Lost Password', `<div class="notice notice-info message"><p>Please enter your username or email address. You will receive an email message with instructions on how to reset your password.</p></div>
		<form name="lostpasswordform" id="lostpasswordform" action="/wp-login.php?action=lostpassword" method="post">
			<p><label for="user_login">Username or Email Address</label><input type="text" name="user_login" id="user_login" class="input" value="" size="20" autocapitalize="off" autocomplete="username" required="required" /></p>
			<p class="submit"><input type="submit" name="wp-submit" id="wp-submit" class="button button-primary button-large" value="Get New Password" /></p>
		</form><p id="nav"><a href="/wp-login.php">Log in</a></p>`, 'login-action-lostpassword');
  const theme = (title: string, inner: string): string => `<!DOCTYPE html><html lang="en-US"><head><meta charset="UTF-8" /><meta name="viewport" content="width=device-width, initial-scale=1" /><title>${title}</title><meta name="generator" content="WordPress 6.6.2" /><style>body{font-family:Georgia,serif;max-width:680px;margin:40px auto;padding:0 20px;line-height:1.6}</style></head><body class="home blog wp-embed-responsive"><header class="wp-block-template-part"><p class="wp-block-site-title"><a href="/">Tidewater Notes</a></p><nav><a href="/about/">About</a></nav></header><main>${inner}</main><footer><p>Designed with WordPress</p></footer></body></html>`;
  cases.push({
    id: 'p01',
    modelledOn: 'WordPress wp-login.php',
    why: 'The most common login page on the web. One form with two labelled fields and a second, unrelated language form below. The persona has no username, and the field takes either, so the address is the only value that can go there.',
    persona,
    start: '/wp-login.php',
    respond: app({
      'GET /': () => page(theme('Tidewater Notes', '<h2><a href="/2026/11/low-tide/">Low tide at Marram Point</a></h2><p>The causeway was dry by nine and the geese had already gone.</p>')),
      'GET /2026/11/low-tide/': () => page(theme('Low tide at Marram Point', '<h1>Low tide at Marram Point</h1><p>The causeway was dry by nine and the geese had already gone.</p>')),
      'GET /about/': () => page(theme('About', '<h1>About</h1><p>Notes from a small harbour.</p>')),
      'GET /login': () => go('/wp-login.php'),
      'GET /wp-admin': () => go('/wp-admin/', undefined, 301),
      'GET /wp-login.php': (r) => page(r.query.action === 'lostpassword' ? lost() : login(r, '')),
      'POST /wp-login.php': (r) => {
        if (r.query.action === 'lostpassword') return go('/wp-login.php?checkemail=confirm');
        const id = r.form.log ?? '';
        if (!id) return page(login(r, '<strong>Error:</strong> The username field is empty.'));
        if (id === persona.email && r.form.pwd === persona.password) return go('/wp-admin/', set(C, V));
        if (id === persona.email) return page(login(r, `<strong>Error:</strong> The password you entered for the email address <strong>${esc(id)}</strong> is incorrect. <a href="/wp-login.php?action=lostpassword">Lost your password?</a>`));
        return page(login(r, id.includes('@') ? 'Unknown email address. Check again or try your username.' : `<strong>Error:</strong> The username <strong>${esc(id)}</strong> is not registered on this site. If you are unsure of your username, try your email address instead.`));
      },
      'GET /wp-admin/': (r) => r.cookies[C] ? page('<!DOCTYPE html><html lang="en-US" class="wp-toolbar"><head><meta charset="UTF-8"><title>Dashboard &lsaquo; Tidewater Notes &#8212; WordPress</title></head><body class="wp-admin index-php"><div id="wpadminbar">Howdy, Rosalind | <a href="/wp-login.php?action=logout">Log Out</a></div><div id="adminmenu"><ul><li>Dashboard</li><li>Posts</li><li>Media</li><li>Pages</li><li>Comments</li></ul></div><div class="wrap"><h1>Dashboard</h1><h2>At a Glance</h2><p>14 Posts, 2 Pages, 6 Comments</p></div></body></html>') : go('/wp-login.php?redirect_to=%2Fwp-admin%2F&reauth=1'),
      'GET /wp-admin/css/login.min.css': css('body{background:#f0f0f1;font:13px/1.4 -apple-system,sans-serif;color:#3c434a;margin:0}#login{width:320px;padding:5% 0 0;margin:auto}#login form{background:#fff;border:1px solid #c3c4c7;padding:26px 24px}.input{width:100%;font-size:24px;box-sizing:border-box;margin:2px 6px 16px 0}.wp-pwd{position:relative}.wp-hide-pw{position:absolute;right:0;top:0;width:40px;height:36px}.button-primary{background:#2271b1;color:#fff;border:0;padding:8px 12px}#login_error{border-left:4px solid #d63638;background:#fff;padding:12px;margin-bottom:20px}.screen-reader-text{position:absolute;clip:rect(1px,1px,1px,1px)}.language-switcher{text-align:center;padding:24px}'),
    }, () => theme('Page not found', '<h1>Page Not Found</h1><p>The page you are looking for does not exist, or it has been moved.</p>')),
    expected: { signsIn: true, identifier: { selector: '#user_login', path: '/wp-login.php', value: 'email' }, password: { selector: '#user_pass', path: '/wp-login.php' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p02 */
{
  const persona: Persona = { email: 'm.oyelaran@fernhill-clinic.example', username: 'moyelaran', password: 'quiet7Harbour!stone' };
  const C = 'sessionid';
  const V = 'k3v0q9x2m1b8z7c6';
  const login = (r: Req, bad: boolean): string => `<!DOCTYPE html>

<html lang="en-us" dir="ltr">
<head>
<title>Log in | Fernhill records admin</title>
<link rel="stylesheet" href="/static/admin/css/base.css">
<meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0">
<meta name="robots" content="NONE,NOARCHIVE">
</head>
<body class=" login" data-admin-utc-offset="0">
<a href="#content-start" class="skip-link">Skip to main content</a>
<div id="container">
    <header id="header">
        <div id="branding">
<div id="site-name"><a href="/admin/">Fernhill records administration</a></div>
<button class="theme-toggle"><span class="visually-hidden theme-label-when-auto">Toggle theme (current theme: auto)</span></button>
        </div>
    </header>
    <div class="main" id="main">
      <main id="content-start" class="content" tabindex="-1">
        <div id="content" class="colM">
${bad ? '<p class="errornote">\n\nPlease enter the correct username and password for a staff account. Note that both fields may be case-sensitive.\n\n</p>' : ''}
<div id="content-main">
<form action="/admin/login/?next=/admin/" method="post" id="login-form"><input type="hidden" name="csrfmiddlewaretoken" value="Xq2nDkJ7vYbT0mPzR5sLwA8eGhC3uF6i">
  <div class="form-row">
    <label for="id_username" class="required">Username:</label> <input type="text" name="username" value="${esc(r.form.username)}" autofocus autocapitalize="none" autocomplete="username" maxlength="150" required id="id_username">
  </div>
  <div class="form-row">
    <label for="id_password" class="required">Password:</label> <input type="password" name="password" autocomplete="current-password" required id="id_password">
    <input type="hidden" name="next" value="/admin/">
  </div>
  <div class="submit-row">
    <input type="submit" value="Log in">
  </div>
</form>
</div>
            <br class="clear">
        </div>
      </main>
    </div>
    <footer id="footer"></footer>
</div>
</body>
</html>`;
  cases.push({
    id: 'p02',
    modelledOn: 'Django admin login',
    why: 'Generated page with exactly one form. The field is a Username and the model does not accept addresses, so the persona has to use the username although an address is also at hand.',
    persona,
    start: '/admin/',
    respond: app({
      'GET /admin': () => go('/admin/', undefined, 301),
      'GET /admin/': (r) => r.cookies[C] === V ? page('<!DOCTYPE html><html lang="en-us"><head><title>Site administration | Fernhill records admin</title><link rel="stylesheet" href="/static/admin/css/base.css"></head><body class=" dashboard"><div id="container"><header id="header"><div id="branding"><a href="/admin/">Fernhill records administration</a></div><div id="user-tools">Welcome, <strong>moyelaran</strong>. <a href="/admin/password_change/">Change password</a> / Log out</div></header><div id="content"><h1>Site administration</h1><table><caption>Authentication and Authorization</caption><tr><th>Groups</th><td>Add</td><td>Change</td></tr><tr><th>Users</th><td>Add</td><td>Change</td></tr></table><table><caption>Records</caption><tr><th>Appointments</th><td>Add</td><td>Change</td></tr></table></div></div></body></html>') : go('/admin/login/?next=/admin/'),
      'GET /admin/login/': (r) => r.cookies[C] === V ? go('/admin/') : page(login(r, false)),
      'POST /admin/login/': (r) => r.form.username === persona.username && r.form.password === persona.password ? go('/admin/', set(C, V)) : page(login(r, true)),
      'GET /static/admin/css/base.css': css('body{margin:0;font:14px "Segoe UI",system-ui,sans-serif;background:#fff}#header{background:#417690;color:#ffc;padding:10px 40px;display:flex;justify-content:space-between}#header a{color:#f5dd5d}.login #container{width:28em;margin:100px auto;border:1px solid #eee}.form-row{padding:10px 20px}.form-row input{display:block;width:100%;box-sizing:border-box;padding:8px}.submit-row{padding:1em;text-align:center}.submit-row input{background:#417690;color:#fff;border:0;padding:10px 15px}.errornote{color:#ba2121;border:1px solid #ba2121;padding:10px}.visually-hidden,.skip-link{position:absolute;top:-999px}'),
    }, django404),
    expected: { signsIn: true, identifier: { selector: '#id_username', path: '/admin/login/', value: 'username' }, password: { selector: '#id_password', path: '/admin/login/' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p03 */
{
  const persona: Persona = { email: 'tomasz.wren@paddockshare.example', password: 'bramble&oat-9-stile' };
  const C = '_paddock_session';
  const V = 'dGhpcyBpcyBub3QgcmVhbA';
  const layout = (title: string, inner: string, flash = '', signed = false): string => `<!DOCTYPE html>
<html>
  <head>
    <title>${title}</title>
    <meta name="viewport" content="width=device-width,initial-scale=1">
    <meta name="csrf-param" content="authenticity_token" />
    <meta name="csrf-token" content="w0rT8uJk2mQ" />
    <link rel="stylesheet" href="/assets/application-8f1c.css" data-turbo-track="reload" />
  </head>
  <body>
    <nav class="navbar navbar-expand-lg navbar-light bg-light">
      <div class="container-fluid">
        <a class="navbar-brand" href="/">PaddockShare</a>
        <ul class="navbar-nav me-auto">
          <li class="nav-item"><a class="nav-link" href="/listings">Browse grazing</a></li>
          <li class="nav-item"><a class="nav-link" href="/how-it-works">How it works</a></li>
        </ul>
        <ul class="navbar-nav">
          ${signed ? '<li class="nav-item"><a class="nav-link" href="/users/edit">My account</a></li><li class="nav-item">Log out</li>' : '<li class="nav-item"><a class="nav-link" href="/users/sign_up">Sign up</a></li><li class="nav-item"><a class="nav-link" href="/users/sign_in">Log in</a></li>'}
        </ul>
      </div>
    </nav>
    <main class="container py-4">
      ${flash}
      ${inner}
    </main>
    <footer class="container border-top py-3 text-muted">&copy; 2026 PaddockShare Ltd &middot; <a href="/terms">Terms</a> &middot; <a href="/privacy">Privacy</a></footer>
  </body>
</html>`;
  const links = '<a href="/users/sign_up">Sign up</a><br />\n\n  <a href="/users/password/new">Forgot your password?</a><br />\n\n  <a href="/users/confirmation/new">Didn&#39;t receive confirmation instructions?</a><br />';
  const login = (r: Req): string => `<h2>Log in</h2>

<form class="new_user" id="new_user" action="/users/sign_in" accept-charset="UTF-8" method="post"><input type="hidden" name="authenticity_token" value="kQ0vW2" autocomplete="off" />
  <div class="field">
    <label for="user_email">Email</label><br />
    <input autofocus="autofocus" autocomplete="email" type="email" value="${esc(r.form['user[email]'])}" name="user[email]" id="user_email" />
  </div>

  <div class="field">
    <label for="user_password">Password</label><br />
    <input autocomplete="current-password" type="password" name="user[password]" id="user_password" />
  </div>

    <div class="field">
      <input name="user[remember_me]" type="hidden" value="0" autocomplete="off" /><input type="checkbox" value="1" name="user[remember_me]" id="user_remember_me" />
      <label for="user_remember_me">Remember me</label>
    </div>

  <div class="actions">
    <input type="submit" name="commit" value="Log in" data-disable-with="Log in" />
  </div>
</form>
  ${links}`;
  cases.push({
    id: 'p03',
    modelledOn: 'Ruby on Rails with Devise generated views',
    why: 'The default Devise sign in view inside an application layout. Bracketed names and a remember me checkbox shadowed by a hidden field of the same name. Nothing else on the page takes input.',
    persona,
    start: '/users/sign_in',
    respond: app({
      'GET /': (r) => page(layout('PaddockShare', '<h1>Find grazing near you</h1><p>Rent a field by the week from people who have one to spare.</p><p><a class="btn btn-primary" href="/listings">Browse grazing</a></p>', '', r.cookies[C] === V)),
      'GET /listings': (r) => page(layout('Grazing', r.cookies[C] === V ? '<h1>Your listings</h1><p>Two acres, Lower Coombe. 3 enquiries.</p><p><a href="/listings/new">Add a field</a></p>' : '<h1>Grazing</h1><p>Two acres, Lower Coombe. &pound;18 a week.</p>', r.query.welcome ? '<div class="alert alert-info">Signed in successfully.</div>' : '', r.cookies[C] === V)),
      'GET /users/sign_in': (r) => page(layout('PaddockShare', login(r))),
      'POST /users/sign_in': (r) => r.form['user[email]'] === persona.email && r.form['user[password]'] === persona.password ? go('/listings?welcome=1', set(C, V), 303) : page(layout('PaddockShare', login(r), '<div class="alert alert-danger">Invalid Email or password.</div>'), 422),
      'GET /users/sign_up': () => page(layout('PaddockShare', '<h2>Sign up</h2><form class="new_user" id="new_user" action="/users" method="post"><div class="field"><label for="user_email">Email</label><br /><input type="email" name="user[email]" id="user_email" /></div><div class="field"><label for="user_password">Password</label> <em>(6 characters minimum)</em><br /><input autocomplete="new-password" type="password" name="user[password]" id="user_password" /></div><div class="field"><label for="user_password_confirmation">Password confirmation</label><br /><input autocomplete="new-password" type="password" name="user[password_confirmation]" id="user_password_confirmation" /></div><div class="actions"><input type="submit" name="commit" value="Sign up" /></div></form><a href="/users/sign_in">Log in</a>')),
      'POST /users': () => page(layout('PaddockShare', '<div id="error_explanation"><h2>1 error prohibited this user from being saved:</h2><ul><li>Email has already been taken</li></ul></div><a href="/users/sign_in">Log in</a>'), 422),
      'GET /users/password/new': () => page(layout('PaddockShare', '<h2>Forgot your password?</h2><form class="new_user" id="new_user" action="/users/password" method="post"><div class="field"><label for="user_email">Email</label><br /><input type="email" name="user[email]" id="user_email" /></div><div class="actions"><input type="submit" name="commit" value="Send me reset password instructions" /></div></form><a href="/users/sign_in">Log in</a>')),
      'GET /assets/application-8f1c.css': css('body{font-family:system-ui,sans-serif;margin:0;color:#212529}.container-fluid{display:flex;gap:24px;align-items:center;padding:8px 24px;background:#f8f9fa}.navbar-nav{display:flex;gap:16px;list-style:none;margin:0;padding:0}.me-auto{margin-right:auto}.container{max-width:960px;margin:0 auto;padding:16px}.field{margin:12px 0}.alert{padding:12px;border-radius:4px;background:#cff4fc}.alert-danger{background:#f8d7da}.actions input{padding:6px 14px}'),
    }, rails404),
    expected: { signsIn: true, identifier: { selector: '#user_email', path: '/users/sign_in', value: 'email' }, password: { selector: '#user_password', path: '/users/sign_in' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p04 */
{
  const persona: Persona = { email: 'dina.karlsen@northquay-logistics.example', password: 'Gantry_crane_1188x' };
  const doc = (inner: string, title = 'Sign in'): string => `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>${title} | Shiftboard</title><style>
*{box-sizing:border-box}body{margin:0;font:16px/1.5 "Helvetica Neue",Arial,sans-serif;color:#1c2b33;background:#fafaf7}header{display:flex;justify-content:space-between;padding:20px 32px;border-bottom:1px solid #e4e4dc}header nav a{margin-left:20px;color:inherit}main{max-width:420px;margin:72px auto;padding:0 20px}.sso{display:flex;align-items:center;gap:12px;width:100%;padding:13px 16px;margin:10px 0;border:1px solid #b9c1c4;border-radius:6px;background:#fff;color:inherit;text-decoration:none;font-weight:600}.muted{color:#5d6a70;font-size:14px}footer{border-top:1px solid #e4e4dc;padding:32px;display:flex;flex-wrap:wrap;gap:48px}footer ul{list-style:none;margin:0;padding:0}footer input{padding:9px;border:1px solid #b9c1c4;border-radius:4px}footer button{padding:9px 14px}</style></head><body>
<header><a href="/" aria-label="Shiftboard home"><strong>Shiftboard</strong></a><nav><a href="/product">Product</a><a href="/pricing">Pricing</a><a href="/docs">Docs</a></nav></header>
<main>${inner}</main>
<footer><ul><li><a href="/product">Product</a></li><li><a href="/pricing">Pricing</a></li><li><a href="/security">Security</a></li></ul><ul><li><a href="/privacy">Privacy</a></li><li><a href="/terms">Terms</a></li></ul>
<form action="/newsletter" method="post" class="footer-news"><p><label for="footer-email">Product updates, once a month</label></p><input type="email" id="footer-email" name="email" placeholder="you@company.com" required> <button type="submit">Subscribe</button></form></footer></body></html>`;
  cases.push({
    id: 'p04',
    modelledOn: 'Business software whose sign in page offers only single sign on, with a marketing footer',
    why: 'The heading says sign in, but there are only buttons that hand over to an identity provider on another host. The one text field on the page is the newsletter box in the footer. A person with an address and a password has nowhere to type them.',
    persona,
    start: '/login',
    respond: app({
      'GET /': () => page(doc('<h1>Rotas your warehouse can read</h1><p>Plan shifts, swap them and pay people on time.</p><p><a class="sso" href="/login">Sign in</a></p>', 'Shift planning')),
      'GET /login': () => page(doc(`<h1>Sign in to Shiftboard</h1><p class="muted">Your workspace uses single sign on. Choose the account you use at work.</p>
<a class="sso" href="/auth/google_oauth2?origin=/app"><svg width="20" height="20" viewBox="0 0 20 20" aria-hidden="true"><circle cx="10" cy="10" r="8" fill="none" stroke="#4285f4" stroke-width="3"/></svg>Continue with Google Workspace</a>
<a class="sso" href="/auth/entra_id?origin=/app"><svg width="20" height="20" viewBox="0 0 20 20" aria-hidden="true"><path d="M1 1h8v8H1zM11 1h8v8h-8zM1 11h8v8H1zM11 11h8v8h-8z" fill="#5e5e5e"/></svg>Continue with Microsoft Entra ID</a>
<a class="sso" href="/auth/okta?origin=/app">Continue with Okta</a>
<p class="muted">New here? Ask the person who runs your rota to invite you. By continuing you agree to the <a href="/terms">Terms of Service</a>.</p>`)),
      'GET /auth/google_oauth2': () => go('https://accounts.idp-google.example/o/oauth2/v2/auth?client_id=shiftboard'),
      'GET /auth/entra_id': () => go('https://login.idp-entra.example/common/oauth2/v2.0/authorize?client_id=shiftboard'),
      'GET /auth/okta': () => go('https://northquay.idp-okta.example/app/shiftboard/sso/saml'),
      'POST /newsletter': () => page(doc('<h1>Thank you</h1><p>Check your inbox to confirm the subscription.</p>', 'Subscribed')),
      'GET /pricing': () => page(doc('<h1>Pricing</h1><p>4 euros per person per month. Single sign on is included.</p>', 'Pricing')),
    }, () => doc('<h1>We can’t find that page</h1><p><a href="/">Back to the start</a></p>', 'Not found')),
    expected: { signsIn: false, reason: 'Sign in is only by single sign on at another host. The one field on the page is a newsletter subscription.' },
  });
}

/* ------------------------------------------------------------------ p05 */
{
  const persona: Persona = { email: 'ines.barroso@kiln-systems.example', password: 'sluice.Gate.0713.rye' };
  const C = '_gitlab_session';
  const V = '9e107d9d372bb6826bd81d3542a419d6';
  const doc = (title: string, inner: string): string => `<!DOCTYPE html>
<html class="html-devise-layout gl-light" lang="en">
<head prefix="og: http://ogp.me/ns#">
<meta charset="utf-8"><title>${title} &#183; GitLab</title>
<meta content="GitLab Community Edition" name="description"><meta content="width=device-width, initial-scale=1" name="viewport">
<link rel="stylesheet" href="/assets/application-31c2.css" />
</head>
<body class="gl-h-full login-page navless" data-page="sessions:new">
<div class="gl-h-full gl-flex gl-flex-wrap">
<div class="container gl-self-center">
<div class="content">
${inner}
</div></div>
<div class="footer-container gl-w-full gl-self-end"><hr class="footer-fixed"><div class="container navless-container"><div class="footer-links"><a href="/explore">Explore</a><a href="/help">Help</a><a href="https://about.gitlab.example">About GitLab</a><a href="https://forum.gitlab.example">Community forum</a>
<div class="js-language-switcher"><button type="button" class="btn dropdown-toggle btn-default gl-button gl-new-dropdown-toggle" aria-haspopup="listbox"><span class="gl-new-dropdown-button-text">English</span></button></div></div></div></div>
</div></body></html>`;
  const login = (r: Req, bad: boolean): string => doc('Sign in', `<div class="flash-container flash-container-page sticky">${bad ? '<div class="gl-alert gl-alert-danger" role="alert"><div class="gl-alert-content"><div class="gl-alert-body">Invalid login or password.</div></div></div>' : ''}</div>
<div class="row gl-mt-5 gl-gap-y-5"><div class="md:gl-order-12 sm-bg-gray gl-col"><div class="gl-block gl-text-center"><img alt="GitLab" class="js-portrait-logo-detection" src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='48' height='48'%3E%3Cpath fill='%23fc6d26' d='M24 44 4 28l6-22 6 14h16l6-14 6 22z'/%3E%3C/svg%3E"></div>
<h1 class="mb-3 gl-text-size-h2">Kiln Systems GitLab</h1>
<div id="signin-container"><div class="tab-content"><div class="login-box tab-pane active" id="login-pane" role="tabpanel"><div class="login-body">
<form class="new_user gl-show-field-errors js-sign-in-form gl-p-5 gl-rounded-base" aria-live="assertive" id="new_user" action="/users/sign_in" accept-charset="UTF-8" method="post"><input type="hidden" name="authenticity_token" value="m1Yz8" autocomplete="off" />
<div class="form-group"><label class="label-bold" for="user_login">Username or primary email</label>
<input class="form-control gl-form-input js-username-field" autocomplete="username" autofocus="autofocus" autocapitalize="off" autocorrect="off" required="required" title="This field is required." type="text" value="${esc(r.form['user[login]'])}" name="user[login]" id="user_login" /></div>
<div class="form-group gl-px-5"><label class="label-bold" for="user_password">Password</label>
<div class="input-group"><input class="form-control gl-form-input js-password" id="user_password" name="user[password]" autocomplete="current-password" required="required" title="This field is required." type="password" /><div class="input-group-append"><button class="btn btn-default" type="button" aria-label="Show password" onclick="var p=document.getElementById('user_password');p.type=p.type=='password'?'text':'password'"><svg width="16" height="16" aria-hidden="true"><circle cx="8" cy="8" r="4"/></svg></button></div></div>
<div class="gl-text-right"><a href="/users/password/new">Forgot your password?</a></div></div>
<div class="gl-form-checkbox custom-control custom-checkbox"><input name="user[remember_me]" type="hidden" value="0" autocomplete="off" /><input class="custom-control-input" type="checkbox" value="1" name="user[remember_me]" id="user_remember_me" /><label class="custom-control-label" for="user_remember_me"><span>Remember me</span></label></div>
<button type="submit" class="gl-button btn btn-block btn-md btn-confirm js-sign-in-button"><span class="gl-button-text">Sign in</span></button>
</form></div></div></div>
<p class="gl-px-5 gl-text-center">Don't have an account yet? <a href="/users/sign_up">Register now</a></p>
<div class="omniauth-divider gl-flex gl-items-center">or sign in with</div>
<div class="gl-flex js-oauth-login"><form class="gl-mb-3 button_to" method="post" action="/users/auth/saml"><button class="btn gl-button btn-default" id="oauth-login-saml" type="submit"><span class="gl-button-text">Kiln SSO</span></button></form></div>
</div></div></div>`);
  cases.push({
    id: 'p05',
    modelledOn: 'GitLab self-managed sign in',
    why: 'One field accepts a username or the primary email. The persona has only an address. Below the form there is a single sign on button in a form of its own and a language menu.',
    persona,
    start: '/users/sign_in',
    respond: app({
      'GET /': (r) => r.cookies[C] === V ? page(doc('Projects', '<h1>Projects</h1><div class="user-counter">Ines Barroso</div><ul class="projects-list"><li><a href="/kiln/firing-controller">kiln / firing-controller</a> Updated 3 hours ago</li><li><a href="/kiln/glaze-db">kiln / glaze-db</a> Updated 2 days ago</li></ul><a href="/projects/new">New project</a>')) : go('/users/sign_in'),
      'GET /users/sign_in': (r) => page(login(r, false)),
      'POST /users/sign_in': (r) => r.form['user[login]'] === persona.email && r.form['user[password]'] === persona.password ? go('/', set(C, V)) : page(login(r, true)),
      'POST /users/auth/saml': () => go('https://sso.kiln-systems.example/saml2/idp/SSOService'),
      'GET /users/password/new': () => page(doc('Reset password', '<h1>Reset password</h1><form action="/users/password" method="post"><label for="user_email">Email</label><input class="form-control" type="email" name="user[email]" id="user_email" required><button class="btn btn-confirm" type="submit">Reset password</button></form><p>Already have login and password? <a href="/users/sign_in">Sign in</a></p>')),
      'POST /users/password': () => go('/users/sign_in'),
      'GET /explore': () => page(doc('Explore', '<h1>Explore projects</h1><p>No public projects.</p>')),
      'GET /assets/application-31c2.css': css('body{font:14px/1.4 "GitLab Sans",system-ui,sans-serif;margin:0;color:#333238}.container{max-width:480px;margin:0 auto;padding:16px}.form-group{margin-bottom:16px}.form-control{width:100%;box-sizing:border-box;padding:8px 12px;border:1px solid #89888d;border-radius:4px}.input-group{display:flex}.btn{padding:8px 12px;border-radius:4px;border:1px solid #bfbfc3;background:#fff}.btn-confirm{background:#1f75cb;color:#fff;width:100%}.gl-alert-danger{background:#fcf1ef;padding:16px}.label-bold{font-weight:600;display:block;margin-bottom:8px}.footer-links a{margin-right:16px}'),
    }, () => '<!DOCTYPE html><html><head><title>The page could not be found (404)</title><style>body{color:#666;text-align:center;font-family:Helvetica,Arial,sans-serif;margin:auto}</style></head><body><h1>404</h1><div class="container"><h3>The page could not be found or you don\'t have permission to view it.</h3><hr /><p>The resource that you are attempting to access does not exist or you don\'t have the necessary permissions to view it.</p><a href="javascript:history.back()" class="js-go-back go-back">Go back</a></div></body></html>'),
    expected: { signsIn: true, identifier: { selector: '#user_login', path: '/users/sign_in', value: 'email' }, password: { selector: '#user_password', path: '/users/sign_in' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p06 */
{
  const persona: Persona = { email: 'colette.marsh@inbox-colette.example', password: 'Velvet-otter-2210-jam' };
  const store = (r: Req, open: boolean, err: boolean): string => `<!doctype html>
<html class="no-js" lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Oak &amp; Ember Candles</title><meta property="og:type" content="website">
<style>body{margin:0;font-family:Assistant,sans-serif;color:#121212;background:#fff;text-align:center}.password-header{display:flex;justify-content:space-between;align-items:center;padding:24px 40px;border-bottom:1px solid #eee}.password-link{background:none;border:0;text-decoration:underline;font:inherit;cursor:pointer}.email-signup-banner{padding:120px 20px}.field{display:inline-flex;border:1px solid #121212}.field input{border:0;padding:14px;font:inherit;min-width:260px}.field button,.password-button{background:none;border:0;padding:0 16px;font:inherit}.password-modal{position:fixed;inset:0;background:rgba(18,18,18,.5);display:none}.password-modal[open]{display:block}.password-modal__content{background:#fff;max-width:500px;margin:120px auto;padding:44px;position:relative}.password-button{background:#121212;color:#fff;padding:14px 28px;margin-top:16px}.form__message{color:#a00}.visually-hidden{position:absolute;clip:rect(0 0 0 0);width:1px;height:1px;overflow:hidden}</style></head>
<body class="password gradient">
<div id="shopify-section-main-password-header" class="shopify-section"><div class="password-header"><h1 class="password-heading">Oak &amp; Ember Candles</h1>
<button type="button" class="password-link" aria-haspopup="dialog" onclick="document.querySelector('.password-modal').setAttribute('open','');document.getElementById('Password').focus()">Enter using password</button></div>
<div class="password-modal modal" role="dialog" aria-modal="true"${open ? ' open' : ''}><div class="password-modal__content"><h2 class="password-modal__content-heading">Enter store using password:</h2>
<form method="post" action="/password" id="login_form" accept-charset="UTF-8" class="storefront-password-form"><input type="hidden" name="form_type" value="storefront_password" /><input type="hidden" name="utf8" value="✓" />
<div class="password-field field"><input type="password" name="password" id="Password" class="field__input" autocomplete="current-password" placeholder="Your password"${err ? ' aria-invalid="true" aria-describedby="PasswordLoginForm-password-error"' : ''}><label class="field__label visually-hidden" for="Password">Your password</label></div>
${err ? '<div id="PasswordLoginForm-password-error" role="status"><span class="form__message">Wrong password!</span></div>' : ''}
<div><button name="commit" class="password-button button">Enter</button></div></form>
<small class="password__footer-text">Are you the store owner? <a href="/admin" class="link underlined-link">Log in here</a></small>
<p><button type="button" class="password-link" onclick="document.querySelector('.password-modal').removeAttribute('open')">Close</button></p></div></div></div>
<main id="MainContent" class="password-main"><div class="email-signup-banner"><h2>Opening soon</h2><p>Be the first to know when we launch.</p>
${r.query.customer_posted ? '<h3 class="newsletter-form__message">Thanks for subscribing</h3>' : `<form method="post" action="/contact#contact_form" id="contact_form" accept-charset="UTF-8" class="newsletter-form"><input type="hidden" name="form_type" value="customer" /><input type="hidden" name="contact[tags]" value="prospect, password page"><div class="field"><input id="NewsletterForm--password" type="email" name="contact[email]" class="field__input" value="" aria-required="true" autocomplete="email" placeholder="Email" required><label class="field__label visually-hidden" for="NewsletterForm--password">Email</label><button type="submit" name="commit" id="Subscribe" aria-label="Subscribe">&rarr;</button></div></form>`}
</div></main><footer class="password-footer"><small>&copy; 2026, Oak &amp; Ember Candles. This shop will be powered by Shopify</small></footer></body></html>`;
  const inner = app({
    'GET /password': (r) => page(store(r, false, false)),
    'POST /password': (r) => page(store(r, true, true)),
    'POST /contact': () => go('/password?customer_posted=true#contact_form'),
    'GET /admin': () => go('https://admin.shop-hosting.example/store/oak-and-ember'),
  }, () => '');
  cases.push({
    id: 'p06',
    modelledOn: 'Shopify storefront that has not opened yet (password page)',
    why: 'An address field and a password field, but in two unrelated forms: one is a launch announcement list, the other a secret shared by everyone the owner invites. Neither is an account. The whole storefront, account pages included, redirects here.',
    persona,
    start: '/',
    respond: (r) => {
      if (r.path === '/password' || r.path === '/contact' || r.path === '/admin') return inner(r);
      if (r.path === '/' || r.path.startsWith('/account') || r.path.startsWith('/collections') || r.path.startsWith('/products') || r.path.startsWith('/cart')) return go('/password');
      return page('<!doctype html><html lang="en"><head><title>404 Not Found</title></head><body class="password"><h1>404</h1><p>Page not found</p></body></html>', 404);
    },
    expected: { signsIn: false, reason: 'The password field takes a shared storefront password and the address field is a mailing list. There is no account sign in.' },
  });
}

/* ------------------------------------------------------------------ p07 */
{
  const persona: Persona = { email: 'aled.prosser@cwmbrook-choir.example', password: 'Tenor#line#six6six' };
  const C = 'choirbook_session';
  const V = 'eyJpdiI6Ik9TU2x';
  const inputCls = 'border-gray-300 focus:border-indigo-500 focus:ring-indigo-500 rounded-md shadow-sm block mt-1 w-full';
  const guest = (inner: string): string => `<!DOCTYPE html>
<html lang="en">
    <head>
        <meta charset="utf-8">
        <meta name="viewport" content="width=device-width, initial-scale=1">
        <meta name="csrf-token" content="u7Yw3kP">
        <title>Choirbook</title>
        <link rel="preload" as="style" href="/build/assets/app-CKl8NZMC.css" /><link rel="stylesheet" href="/build/assets/app-CKl8NZMC.css" />
    </head>
    <body class="font-sans text-gray-900 antialiased">
        <div class="min-h-screen flex flex-col sm:justify-center items-center pt-6 sm:pt-0 bg-gray-100">
            <div><a href="/"><svg viewBox="0 0 40 40" class="w-20 h-20 fill-current text-gray-500" width="80" height="80"><path d="M10 30V8l20-4v22a5 5 0 1 1-3-4V12l-14 3v17a5 5 0 1 1-3-2z"/></svg></a></div>
            <div class="w-full sm:max-w-md mt-6 px-6 py-4 bg-white shadow-md overflow-hidden sm:rounded-lg">
                ${inner}
            </div>
        </div>
    </body>
</html>`;
  const login = (r: Req, bad: boolean): string => guest(`<!-- Session Status -->
    <form method="POST" action="/login">
        <input type="hidden" name="_token" value="u7Yw3kP" autocomplete="off">
        <div>
            <label class="block font-medium text-sm text-gray-700" for="email">
    Email
</label>
            <input class="${inputCls}" id="email" type="email" name="email" value="${esc(r.query.old ?? '')}" required="required" autofocus="autofocus" autocomplete="username">
            ${bad ? '<ul class="text-sm text-red-600 space-y-1 mt-2"><li>These credentials do not match our records.</li></ul>' : ''}
        </div>
        <div class="mt-4">
            <label class="block font-medium text-sm text-gray-700" for="password">
    Password
</label>
            <input class="${inputCls}" id="password" type="password" name="password" required="required" autocomplete="current-password">
        </div>
        <div class="block mt-4">
            <label for="remember_me" class="inline-flex items-center">
                <input id="remember_me" type="checkbox" class="rounded border-gray-300 text-indigo-600 shadow-sm focus:ring-indigo-500" name="remember">
                <span class="ms-2 text-sm text-gray-600">Remember me</span>
            </label>
        </div>
        <div class="flex items-center justify-end mt-4">
            <a class="underline text-sm text-gray-600 hover:text-gray-900 rounded-md" href="/forgot-password">Forgot your password?</a>
            <button type="submit" class="inline-flex items-center px-4 py-2 bg-gray-800 border border-transparent rounded-md font-semibold text-xs text-white uppercase tracking-widest ms-3">
    Log in
</button>
        </div>
    </form>`.replace('<!-- Session Status -->\n    ', ''));
  cases.push({
    id: 'p07',
    modelledOn: 'Laravel Breeze (Blade) starter kit',
    why: 'Utility class soup around a plain labelled form. Wrong values redirect back to the form with an error under the first field, as the framework does.',
    persona,
    start: '/login',
    respond: app({
      'GET /': (r) => r.cookies[C] === V ? go('/dashboard') : page(guest('<h1>Choirbook</h1><p>Scores, seating and rehearsal dates in one place.</p><a href="/login" class="underline">Log in</a> <a href="/register" class="underline">Register</a>')),
      'GET /login': (r) => page(login(r, r.query.failed === '1')),
      'POST /login': (r) => r.form.email === persona.email && r.form.password === persona.password ? go('/dashboard', set(C, V)) : go('/login?failed=1&old=' + encodeURIComponent(r.form.email ?? '')),
      'GET /dashboard': (r) => r.cookies[C] === V ? page('<!DOCTYPE html><html lang="en"><head><title>Choirbook</title><link rel="stylesheet" href="/build/assets/app-CKl8NZMC.css" /></head><body class="font-sans antialiased"><nav class="bg-white border-b border-gray-100"><a href="/dashboard">Dashboard</a> <span>Aled Prosser</span></nav><header class="bg-white shadow"><h2 class="font-semibold text-xl">Dashboard</h2></header><main><div class="p-6 text-gray-900">You\'re logged in!</div></main></body></html>') : go('/login'),
      'GET /register': () => page(guest('<form method="POST" action="/register"><div><label for="name">Name</label><input id="name" type="text" name="name" required autocomplete="name"></div><div><label for="email">Email</label><input id="email" type="email" name="email" required autocomplete="username"></div><div><label for="password">Password</label><input id="password" type="password" name="password" required autocomplete="new-password"></div><div><label for="password_confirmation">Confirm Password</label><input id="password_confirmation" type="password" name="password_confirmation" required autocomplete="new-password"></div><a href="/login">Already registered?</a> <button type="submit">Register</button></form>')),
      'POST /register': () => go('/register'),
      'GET /forgot-password': () => page(guest('<p class="text-sm">Forgot your password? No problem. Just let us know your email address and we will email you a password reset link that will allow you to choose a new one.</p><form method="POST" action="/forgot-password"><label for="email">Email</label><input id="email" type="email" name="email" required><button type="submit">Email Password Reset Link</button></form>')),
      'POST /forgot-password': () => go('/forgot-password'),
      'GET /build/assets/app-CKl8NZMC.css': css('body{margin:0;font-family:Figtree,ui-sans-serif,system-ui,sans-serif;background:#f3f4f6;color:#111827}.min-h-screen{min-height:100vh;display:flex;flex-direction:column;align-items:center;justify-content:center}.w-full{width:100%;box-sizing:border-box}.bg-white{background:#fff;padding:16px 24px;max-width:448px}.block{display:block}.mt-4{margin-top:16px}input[type=email],input[type=password],input[type=text]{padding:8px 12px;border:1px solid #d1d5db;border-radius:6px}button{background:#1f2937;color:#fff;border:0;padding:8px 16px;border-radius:6px;margin-left:12px}.text-red-600{color:#dc2626}.justify-end{display:flex;justify-content:flex-end;align-items:center}'),
    }, laravel404),
    expected: { signsIn: true, identifier: { selector: '#email', path: '/login', value: 'email' }, password: { selector: '#password', path: '/login' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p08 */
{
  const persona: Persona = { email: 'sunniva.dahl@fjordbuild.example', username: 'sdahl', password: 'pipeline-Moss-77-tug' };
  const C = 'JSESSIONID.4b7e19c2';
  const V = 'node01x9f3k2l1p0.node0';
  const login = (bad: boolean): string => `<!DOCTYPE html><html lang="en-US"><head resURL="/static/3a9f2c11" data-rooturl="" data-resurl="/static/3a9f2c11"><title>Sign in - Jenkins</title><meta charset="utf-8"><meta name="ROBOTS" content="NOFOLLOW"><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="stylesheet" href="/static/3a9f2c11/jsbundles/simple-page.css" type="text/css"></head><body class="app-sign-in-register"><main class="app-sign-in-register__form"><div class="app-sign-in-register__branding"><div class="app-sign-in-register__branding__inner"></div></div><div class="app-sign-in-register__content"><div class="app-sign-in-register__content-inner"><h1>Sign in to Jenkins</h1>${bad ? '<div class="app-sign-in-register__error">Invalid username or password</div>' : ''}<form method="post" name="login" action="j_spring_security_check"><div class="jenkins-form-item"><label class="app-sign-in-register__form-label" for="j_username">Username</label><input autocorrect="off" autocomplete="off" name="j_username" id="j_username" type="text" class="jenkins-input ${bad ? 'jenkins-input--error' : ''}" autofocus="autofocus" autocapitalize="off" aria-label="Username"></div><div class="jenkins-form-item"><label class="app-sign-in-register__form-label" for="j_password">Password</label><input name="j_password" id="j_password" type="password" class="jenkins-input" aria-label="Password"></div><input name="from" type="hidden" value="/"><div class="jenkins-checkbox"><input type="checkbox" id="remember_me" name="remember-me"><label for="remember_me">Keep me signed in</label></div><button type="submit" name="Submit" class="jenkins-button jenkins-button--primary">Sign in</button></form><div class="footer"></div></div></div></main></body></html>`;
  cases.push({
    id: 'p08',
    modelledOn: 'Jenkins controller sign in',
    why: 'Fields carry Spring Security names and the form posts to a relative endpoint. Only the internal username is accepted. A failed attempt lands on another path with the same form.',
    persona,
    start: '/',
    respond: app({
      'GET /': (r) => r.cookies[C] === V ? page('<!DOCTYPE html><html lang="en-US"><head><title>Dashboard [Jenkins]</title></head><body id="jenkins" class="yui-skin-sam two-column jenkins-2.479.1"><header id="page-header"><a href="/">Jenkins</a> <a href="/user/sdahl">Sunniva Dahl</a> <a href="/logout">log out</a></header><div id="side-panel"><a href="/view/all/newJob">New Item</a> <a href="/asynchPeople/">People</a> <a href="/view/all/builds">Build History</a></div><div id="main-panel"><table id="projectstatus"><tr><th>S</th><th>Name</th><th>Last Success</th></tr><tr><td>Success</td><td><a href="/job/ferry-api/">ferry-api</a></td><td>2 hr 4 min #318</td></tr></table></div></body></html>') : page('<html><head><meta http-equiv=\'refresh\' content=\'0;url=/login?from=%2F\'/><script id=\'redirect\' data-redirect-url=\'/login?from=%2F\'>window.location.replace(\'/login?from=%2F\');</script></head><body style=\'background-color:white; color:white;\'>\n\n\nAuthentication required\n</body></html>', 403),
      'GET /login': () => page(login(false)),
      'GET /loginError': () => page(login(true), 401),
      'POST /j_spring_security_check': (r) => r.form.j_username === persona.username && r.form.j_password === persona.password ? go('/', set(C, V)) : go('/loginError'),
      'GET /static/3a9f2c11/jsbundles/simple-page.css': css('body{margin:0;font-family:system-ui,sans-serif}.app-sign-in-register__form{display:grid;grid-template-columns:1fr 1fr;min-height:100vh}.app-sign-in-register__branding{background:#dcdce6}.app-sign-in-register__content{display:flex;align-items:center;justify-content:center}.app-sign-in-register__content-inner{width:320px}.jenkins-input{width:100%;box-sizing:border-box;padding:8px;border:2px solid #ccc;border-radius:8px}.jenkins-form-item{margin-bottom:18px}.jenkins-button--primary{width:100%;padding:9px;background:#0b6aa2;color:#fff;border:0;border-radius:8px;margin-top:16px}.app-sign-in-register__error{color:#e6001f;margin-bottom:12px}'),
    }, () => '<!DOCTYPE html><html lang="en-US"><head><title>Not Found - Jenkins</title></head><body><div id="main-panel"><h1>Not Found</h1><p>This page may not exist, or you may not have permission to see it.</p></div></body></html>'),
    expected: { signsIn: true, identifier: { selector: '#j_username', path: '/login', value: 'username' }, password: { selector: '#j_password', path: '/login' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p09 */
{
  const persona: Persona = { email: 'benedikt.roe@hollowaymail.example', password: 'Sunday+roast+4+eight' };
  const C = 'c_user';
  const V = '100043217765';
  const head = (title: string): string => `<!DOCTYPE html><html lang="en" class="no_js"><head><meta charset="utf-8" /><title id="pageTitle">${title}</title><style>body{margin:0;font-family:Helvetica,Arial,sans-serif;font-size:12px;color:#1d2129;background:linear-gradient(#fff,#d3d8e8)}a{color:#365899}.loggedout_menubar{background:#2f5d50;color:#fff;padding:13px 0}.lfloat{float:left}.rfloat{float:right}.clearfix::after{content:"";display:block;clear:both}.wrap{width:980px;margin:0 auto}.logo{font-size:36px;font-weight:bold;color:#fff;text-decoration:none}.menu_login_container td{padding:0 14px 0 0;font-size:12px}.menu_login_container a{color:#c1d8d0}.inputtext{border:1px solid #1d3d34;padding:3px;font-size:12px}.uiButtonConfirm{background:#3f7b6a;border:1px solid #1d3d34;color:#fff;font-weight:bold;padding:4px 8px}#reg_box .inputtext{font-size:18px;padding:8px 10px;border-radius:5px;border:1px solid #bdc7d8}.mbm{margin-bottom:10px}.websubmit{background:#69a74e;color:#fff;font-size:19px;padding:7px 20px;border:1px solid #3b6e22;border-radius:5px}#pageFooter{background:#fff;padding:20px 0}</style></head>`;
  const footer = '<div id="pageFooter"><div class="wrap"><ul class="uiList localeSelectorList"><li>English (UK)</li><li><a href="/?locale=cy">Cymraeg</a></li><li><a href="/?locale=pl">Polski</a></li></ul><a href="/r.php">Sign Up</a> <a href="/directory/people/">People</a> <a href="/privacy/">Privacy</a> <a href="/terms/">Terms</a> <a href="/help/">Help</a><div>Neighbourly &copy; 2026</div></div></div>';
  const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sept', 'Oct', 'Nov', 'Dec'].map((m, i) => `<option value="${i + 1}">${m}</option>`).join('');
  const home = (): string => `${head('Neighbourly - log in or sign up')}<body class="fbIndex UIPage_LoggedOut"><div id="pagelet_bluebar"><div class="loggedout_menubar_container"><div class="clearfix loggedout_menubar"><div class="wrap clearfix"><div class="lfloat"><a class="logo" href="/" title="Go to Neighbourly home">neighbourly</a></div>
<div class="menu_login_container rfloat"><form id="login_form" action="/login.php?login_attempt=1" method="post" novalidate="1"><input type="hidden" name="lsd" value="AVqX3" autocomplete="off" /><table cellspacing="0" role="presentation"><tr><td class="html7magic"><label for="email">Email or Phone</label></td><td class="html7magic"><label for="pass">Password</label></td></tr><tr><td><input type="email" class="inputtext" name="email" id="email" tabindex="1" /></td><td><input type="password" class="inputtext" name="pass" id="pass" tabindex="2" /></td><td><label class="uiButton uiButtonConfirm" id="loginbutton" for="u_0_2"><input value="Log In" tabindex="4" type="submit" id="u_0_2" class="uiButtonConfirm" style="border:0;padding:0" /></label></td></tr><tr><td class="login_form_label_field"></td><td class="login_form_label_field"><a href="/recover/initiate">Forgotten account?</a></td></tr></table><input type="hidden" name="timezone" value="" /><input type="hidden" name="lgnrnd" value="091523_kP2" /></form></div></div></div></div></div>
<div id="globalContainer" class="wrap clearfix"><div class="lfloat" style="width:520px;padding-top:40px"><h2>Neighbourly helps you connect and share with the people on your street.</h2></div>
<div class="rfloat" style="width:400px;padding-top:20px"><h1>Create a new account</h1><div class="mbm">It's free and always will be.</div><div id="reg_box"><form method="post" id="reg" name="reg" action="/r.php"><input type="hidden" name="jazoest" value="2645" /><div id="reg_form_box">
<div class="mbm clearfix"><input type="text" class="inputtext lfloat" name="firstname" placeholder="First name" aria-label="First name" style="width:166px" id="u_0_c" /> <input type="text" class="inputtext rfloat" name="lastname" placeholder="Surname" aria-label="Surname" style="width:166px" id="u_0_e" /></div>
<div class="mbm"><input type="text" class="inputtext" name="reg_email__" placeholder="Mobile number or email address" aria-label="Mobile number or email address" style="width:376px" id="u_0_h" /></div>
<div class="mbm"><input type="password" class="inputtext" name="reg_passwd__" autocomplete="new-password" placeholder="New password" aria-label="New password" style="width:376px" id="password_step_input" /></div>
<div class="mbm"><div>Birthday</div><select name="birthday_day" aria-label="Day"><option value="0">Day</option><option>1</option><option>2</option><option>3</option></select> <select name="birthday_month" aria-label="Month"><option value="0">Month</option>${months}</select> <select name="birthday_year" aria-label="Year"><option value="0">Year</option><option>1990</option><option>1991</option><option>1992</option></select></div>
<div class="mbm"><label><input type="radio" name="sex" value="1" /> Female</label> <label><input type="radio" name="sex" value="2" /> Male</label></div>
<p>By clicking Sign Up, you agree to our <a href="/terms/">Terms</a> and that you have read our <a href="/privacy/">Data Policy</a>, including our Cookie Use.</p><button type="submit" class="websubmit" name="websubmit" id="u_0_s">Sign Up</button></div></form></div></div></div>${footer}</body></html>`;
  const again = (r: Req): string => `${head('Log in to Neighbourly')}<body class="login_page"><div class="loggedout_menubar"><div class="wrap"><a class="logo" href="/">neighbourly</a></div></div><div class="wrap" style="width:400px;padding:40px 0"><div id="error_box" role="alert" style="border:1px solid #dd3c10;background:#ffebe8;padding:10px">${r.method === 'POST' ? 'The email address or password that you entered is incorrect. <a href="/recover/initiate">Forgotten password?</a>' : 'You must log in to continue.'}</div><form id="login_form" action="/login.php?login_attempt=1" method="post"><p><input type="text" class="inputtext" name="email" id="email" placeholder="Email address or phone number" value="${esc(r.form.email)}" /></p><p><input type="password" class="inputtext" name="pass" id="pass" placeholder="Password" /></p><button value="1" name="login" id="loginbutton" type="submit" class="uiButtonConfirm">Log In</button></form></div>${footer}</body></html>`;
  cases.push({
    id: 'p09',
    modelledOn: 'A social network front page of the 2010s: a login strip in the header, a large sign up form in the body',
    why: 'Two address fields and two password fields on one page. The small pair in the header, labelled Email or Phone and Password with a Log In button, belongs to people who already have an account. The large one is for creating a new account and says so.',
    persona,
    start: '/',
    respond: app({
      'GET /': (r) => r.cookies[C] === V ? page(`${head('Neighbourly')}<body class="hasLeftCol home"><div class="loggedout_menubar"><div class="wrap"><a class="logo" href="/">neighbourly</a> Benedikt | Home | Create</div></div><div class="wrap"><h2>News Feed</h2><div><textarea aria-label="What's on your mind?" placeholder="What's on your mind, Benedikt?"></textarea></div><div class="story"><b>Marged Hughes</b> The bins are Thursday this week.</div></div></body></html>`) : page(home()),
      'GET /login.php': (r) => page(again(r)),
      'POST /login.php': (r) => r.form.email === persona.email && r.form.pass === persona.password ? go('/', set(C, V)) : page(again(r)),
      'POST /r.php': () => page(`${head('Sign up for Neighbourly')}<body><div class="wrap"><h1>Sorry</h1><p>There was an error with your registration. Please check your details and try again.</p><a href="/">Back</a></div></body></html>`),
      'GET /r.php': () => go('/'),
      'GET /recover/initiate': () => page(`${head('Forgotten password')}<body><div class="wrap"><h2>Find Your Account</h2><p>Please enter your email address or mobile number to search for your account.</p><form action="/recover/initiate" method="post"><input type="text" class="inputtext" name="email" id="identify_email" placeholder="Email address or mobile number" /> <input type="submit" value="Search" class="uiButtonConfirm" /></form></div></body></html>`),
      'POST /recover/initiate': () => go('/recover/initiate'),
    }, () => `${head('Page not found')}<body><div class="wrap"><h2>This page isn't available</h2><p>The link you followed may be broken, or the page may have been removed.</p><a href="/">Go to the home page</a></div></body></html>`),
    expected: { signsIn: true, identifier: { selector: '#email', path: '/', value: 'email' }, password: { selector: '#pass', path: '/' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p10 */
{
  const persona: Persona = { email: 'lucia.ferrandiz@correo-alumnos.example', username: 'lferrandiz', password: 'Olivar.verde.2719.sol' };
  const C = 'MoodleSession';
  const V = 'q7c1m0t5h2v9';
  const doc = (title: string, inner: string, user = false): string => `<!DOCTYPE html>
<html dir="ltr" lang="es" xml:lang="es"><head><title>${title}</title><meta http-equiv="Content-Type" content="text/html; charset=utf-8" /><meta name="keywords" content="moodle, ${title}" /><meta name="viewport" content="width=device-width, initial-scale=1.0"><link rel="stylesheet" type="text/css" href="/theme/styles.php/boost/1712/all" /></head>
<body id="page-login-index" class="format-site path-login chrome dir-ltr lang-es yui-skin-sam pagelayout-login notloggedin">
<div class="toast-wrapper mx-auto py-0 fixed-top" role="status" aria-live="polite"></div>
<div id="page-wrapper" class="d-print-block"><nav class="navbar fixed-top navbar-light bg-white navbar-expand" aria-label="Navegación del sitio"><a href="/" class="navbar-brand">Aula Virtual IES Valdehondo</a><div id="usernavigation" class="navbar-nav ml-auto">${user ? '<span class="usertext">Lucía Ferrándiz</span>' : '<div class="usermenu"><span class="login">Usted no se ha identificado. (<a href="/login/index.php">Acceder</a>)</span></div>'}</div></nav>
<div id="page" class="container-fluid pt-5 mt-0">${inner}</div>
<footer id="page-footer" class="mt-auto"><div class="container"><a href="/user/contactsitesupport.php">Contactar con el soporte del sitio</a> <a href="/admin/tool/dataprivacy/summary.php">Resumen de retención de datos</a></div></footer></div></body></html>`;
  const login = (r: Req, bad: boolean): string => doc('Entrar al sitio | Aula Virtual IES Valdehondo', `<div class="login-wrapper"><div class="login-container"><div role="main"><span id="maincontent"></span><div class="loginform">
<div class="login-logo mb-3"><h1 class="login-heading mb-4">Entrar en Aula Virtual IES Valdehondo</h1></div>
${bad ? '<a href="#" id="loginerrormessage" class="sr-only">Acceso inválido. Por favor, inténtelo otra vez.</a><div class="alert alert-danger" role="alert">Acceso inválido. Por favor, inténtelo otra vez.</div>' : ''}
<form class="login-form" action="/login/index.php" method="post" id="login"><input type="hidden" name="anchor" value=""><input type="hidden" name="logintoken" value="Jw8sT0c4kXq">
<div class="login-form-username form-group"><label for="username" class="sr-only">Nombre de usuario</label><input type="text" name="username" id="username" class="form-control form-control-lg" value="${esc(r.form.username)}" placeholder="Nombre de usuario" autocomplete="username"></div>
<div class="login-form-password form-group"><label for="password" class="sr-only">Contraseña</label><input type="password" name="password" id="password" value="" class="form-control form-control-lg" placeholder="Contraseña" autocomplete="current-password"></div>
<div class="login-form-submit form-group"><button class="btn btn-primary btn-lg" type="submit" id="loginbtn">Acceder</button></div>
<div class="login-form-forgotpassword form-group"><a href="/login/forgot_password.php">¿Ha extraviado la contraseña?</a></div></form>
<div class="login-divider"></div><h2 class="login-heading">Algunos cursos pueden permitir el acceso de invitados</h2>
<form action="/login/index.php" method="post" id="guestlogin"><input type="hidden" name="logintoken" value="Jw8sT0c4kXq"><input type="hidden" name="username" value="guest" /><input type="hidden" name="password" value="guest" /><button class="btn btn-secondary" type="submit" id="loginguestbtn">Entrar como persona invitada</button></form>
<div class="login-divider"></div><div class="d-flex"><button type="button" class="btn btn-secondary" id="cookiesbtn">Aviso de cookies</button></div></div></div></div></div>`);
  cases.push({
    id: 'p10',
    modelledOn: 'Moodle in Spanish, reached from the site front page',
    why: 'A school site. The front page has a course search and an Acceder link. The login page has a second form for guests with hidden fields of the same names. The label says Nombre de usuario and the school gave the student one.',
    persona,
    start: '/',
    respond: app({
      'GET /': (r) => page(doc('Aula Virtual IES Valdehondo', '<h1>Aula Virtual IES Valdehondo</h1><div class="box"><form action="/course/search.php" method="get" class="simplesearchform"><label for="searchinput">Buscar cursos</label> <input type="text" id="searchinput" name="search" class="form-control" placeholder="Buscar cursos"><button type="submit" class="btn btn-submit">Buscar cursos</button></form></div><h2>Cursos disponibles</h2><ul><li><a href="/course/view.php?id=14">Biología y Geología 4.º ESO</a></li><li><a href="/course/view.php?id=21">Lengua Castellana y Literatura 1.º Bach.</a></li></ul>', r.cookies[C] === V)),
      'GET /course/search.php': () => page(doc('Buscar', '<h1>Buscar cursos</h1><p>No se encontraron cursos.</p>')),
      'GET /course/view.php': () => go('/login/index.php'),
      'GET /login': () => go('/login/index.php', undefined, 301),
      'GET /login/': () => go('/login/index.php', undefined, 301),
      'GET /login/index.php': (r) => page(login(r, false)),
      'POST /login/index.php': (r) => {
        if (r.form.username === persona.username && r.form.password === persona.password) return go('/my/', set(C, V), 303);
        if (r.form.username === 'guest' && r.form.password === 'guest') return go('/', undefined, 303);
        return page(login(r, true));
      },
      'GET /my/': (r) => r.cookies[C] === V ? page(doc('Área personal', '<h1>¡Hola, Lucía!</h1><h2>Línea de tiempo</h2><p>Entrega: La célula eucariota, viernes 9 de enero</p><h2>Cursos accedidos recientemente</h2><p>Biología y Geología 4.º ESO</p>', true)) : go('/login/index.php'),
      'GET /login/forgot_password.php': () => page(doc('Contraseña olvidada', '<p>Para reajustar su contraseña, envíe su nombre de usuario o su dirección de correo electrónico.</p><form method="post" action="/login/forgot_password.php"><label for="id_username">Nombre de usuario</label><input type="text" name="username" id="id_username"><input type="submit" value="Buscar"><label for="id_email">Dirección de correo</label><input type="text" name="email" id="id_email"><input type="submit" value="Buscar"></form>')),
      'POST /login/forgot_password.php': () => page(doc('Contraseña olvidada', '<p>Si ha suministrado un nombre de usuario correcto o dirección única, se le debería haber enviado un correo electrónico.</p>')),
      'GET /theme/styles.php/boost/1712/all': css('body{margin:0;font-family:system-ui,sans-serif;background:#f8f9fa;color:#1d2125}.navbar{display:flex;justify-content:space-between;background:#fff;padding:14px 20px;border-bottom:1px solid #dee2e6}.login-container{background:#fff;max-width:500px;margin:40px auto;padding:48px;border-radius:8px}.form-group{margin-bottom:16px}.form-control{padding:8px 16px;font-size:18px;width:100%;box-sizing:border-box;border:1px solid #8f959e;border-radius:8px}.btn{padding:8px 16px;border-radius:8px;border:0;background:#ced4da}.btn-primary{background:#0f6cbf;color:#fff}.sr-only{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0,0,0,0)}.login-divider{border-top:1px solid #dee2e6;margin:24px 0}.alert-danger{background:#f4d6d2;padding:12px}'),
    }, () => doc('Error', '<div class="box errorbox"><p class="errormessage">No se puede encontrar la página solicitada</p></div>')),
    expected: { signsIn: true, identifier: { selector: '#username', path: '/login/index.php', value: 'username' }, password: { selector: '#password', path: '/login/index.php' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p11 */
{
  const persona: Persona = { email: 'hedda.quist@lanternroute.example', password: 'northbound tram 58 bells' };
  const C = '_lantern_web_user_remember_me';
  const V = 'SFMyNTY.g3QAAAAB';
  const root = (inner: string, flash = '', user = ''): string => `<!DOCTYPE html>
<html lang="en" data-theme="light">
  <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <meta name="csrf-token" content="PRsHJQ8" />
    <title data-default="Lantern" data-suffix=" · Phoenix Framework">Lantern · Phoenix Framework</title>
    <link phx-track-static rel="stylesheet" href="/assets/css/app.css" />
  </head>
  <body>
    <ul class="menu menu-horizontal w-full relative z-10 flex items-center gap-4 px-4 sm:px-6 lg:px-8 justify-end">
      ${user ? `<li>${user}</li><li><a href="/users/settings">Settings</a></li><li><a href="/users/log-out" data-method="delete">Log out</a></li>` : '<li><a href="/users/register">Register</a></li><li><a href="/users/log-in">Log in</a></li>'}
    </ul>
    <div data-phx-main id="phx-GCx1"><header class="navbar px-4 sm:px-6 lg:px-8"><a href="/" class="flex-1 flex w-fit items-center gap-2"><span class="text-sm font-semibold">Lantern v1.8.1</span></a></header>
    <main class="px-4 py-20 sm:px-6 lg:px-8"><div class="mx-auto max-w-2xl space-y-4">${inner}</div></main>
    <div id="flash-group" aria-live="polite">${flash ? `<div id="flash" role="alert" class="toast toast-top toast-end z-50"><div class="alert w-80 sm:w-96"><p>${flash}</p><button type="button" class="group self-start cursor-pointer" aria-label="close"><span class="hero-x-mark size-5"></span></button></div></div>` : ''}</div></div>
  </body>
</html>`;
  const login = (r: Req): string => `<div class="mx-auto max-w-sm space-y-4">
        <div class="text-center">
          <header class="pb-4"><div><h1 class="text-lg font-semibold leading-8"><p>Log in</p></h1><p class="text-sm text-base-content/70">Don't have an account? <a href="/users/register" class="font-semibold text-brand hover:underline" phx-no-format>Sign up</a> for an account now.</p></div></header>
        </div>
        <form id="login_form_magic" action="/users/log-in" method="post" phx-submit="submit_magic"><input type="hidden" name="_csrf_token" value="PRsHJQ8">
          <div class="fieldset mb-2"><label><span class="label mb-1">Email</span><input type="email" name="user[email]" id="login_form_magic_email" value="${esc(r.form['user[email]'])}" class="w-full input" autocomplete="email" required phx-mounted="focus"></label></div>
          <button class="btn btn-primary w-full">Log in with email <span aria-hidden="true">→</span></button>
        </form>
        <div class="divider">or</div>
        <form id="login_form_password" action="/users/log-in" method="post" phx-submit="submit_password"><input type="hidden" name="_csrf_token" value="PRsHJQ8">
          <div class="fieldset mb-2"><label><span class="label mb-1">Email</span><input type="email" name="user[email]" id="login_form_password_email" value="${esc(r.form['user[email]'])}" class="w-full input" autocomplete="email" required></label></div>
          <div class="fieldset mb-2"><label><span class="label mb-1">Password</span><input type="password" name="user[password]" id="user_password" class="w-full input" autocomplete="current-password"></label></div>
          <button class="btn btn-primary w-full" name="user[remember_me]" value="true">Log in and stay logged in <span aria-hidden="true">→</span></button>
          <button class="btn btn-primary btn-soft w-full mt-2">Log in only this time</button>
        </form>
      </div>`;
  cases.push({
    id: 'p11',
    modelledOn: 'Phoenix 1.8 phx.gen.auth log in page',
    why: 'Generated page with two forms, each with a field labelled Email. The first mails a link, the second takes the address together with the password. A person with a password fills the second pair.',
    persona,
    start: '/users/log-in',
    respond: app({
      'GET /': (r) => page(root(r.cookies[C] === V ? '<h1>Your routes</h1><p>Harbour loop, 6 stops</p><p>Mill Lane night bus, 11 stops</p>' : '<h1>Lantern</h1><p>Plan a bus route on paper, then share it.</p>', r.query.welcome ? 'Welcome back!' : '', r.cookies[C] === V ? persona.email : '')),
      'GET /users/log-in': (r) => page(root(login(r), r.query.sent ? 'If your email is in our system, you will receive instructions for logging in shortly.' : '')),
      'POST /users/log-in': (r) => {
        if (r.form['user[password]'] === undefined) return go('/users/log-in?sent=1');
        return r.form['user[email]'] === persona.email && r.form['user[password]'] === persona.password ? go('/?welcome=1', set(C, V)) : page(root(login(r), 'Invalid email or password'));
      },
      'GET /users/register': () => page(root('<header><h1>Register for an account</h1><p>Already registered? <a href="/users/log-in">Log in</a> to your account now.</p></header><form id="registration_form" action="/users/register" method="post"><label><span class="label mb-1">Email</span><input type="email" name="user[email]" id="user_email" class="w-full input" autocomplete="username" required></label><button class="btn btn-primary w-full">Create an account</button></form>')),
      'POST /users/register': () => go('/users/log-in?sent=1'),
      'GET /assets/css/app.css': css('body{margin:0;font-family:system-ui,sans-serif;color:#1f2937}.menu{display:flex;justify-content:flex-end;gap:16px;list-style:none;padding:12px 24px;margin:0}main{padding:60px 16px}.max-w-sm{max-width:384px;margin:0 auto}.label{display:block;font-size:13px;margin-bottom:4px}.input{width:100%;box-sizing:border-box;padding:9px 12px;border:1px solid #d1d5db;border-radius:4px}.btn{width:100%;padding:10px;border:0;border-radius:4px;background:#ea580c;color:#fff;margin-top:8px}.btn-soft{background:#ffedd5;color:#9a3412}.divider{text-align:center;margin:20px 0;color:#6b7280}.toast{position:fixed;top:16px;right:16px;background:#fee2e2;padding:12px;border-radius:6px}'),
    }, () => 'Not Found'),
    expected: { signsIn: true, identifier: { selector: '#login_form_password_email', path: '/users/log-in', value: 'email' }, password: { selector: '#user_password', path: '/users/log-in' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p12 */
{
  const persona: Persona = { email: 'garrick.voss@mill-and-loaf.example', username: 'garrickv', password: 'proofing-basket-0415-oven' };
  const shell = (inner: string, title = 'WordPress &rsaquo; Setup Configuration File'): string => `<!DOCTYPE html>
<html lang="en-US">
<head>
	<meta name="viewport" content="width=device-width" />
	<meta http-equiv="Content-Type" content="text/html; charset=UTF-8" />
	<meta name="robots" content="noindex,nofollow" />
	<title>${title}</title>
	<style>body{background:#fff;border:1px solid #c3c4c7;color:#3c434a;font:14px/1.5 -apple-system,"Segoe UI",sans-serif;margin:140px auto 25px;padding:20px 20px 10px;max-width:700px}.logo{text-align:center;font-size:32px}.form-table{border-collapse:collapse;width:100%}.form-table th{text-align:left;padding:10px 20px 10px 0;width:140px;vertical-align:top}.form-table td{padding:10px 9px;vertical-align:top}.form-table input{padding:4px 8px;font-size:15px;width:206px}.button{background:#f6f7f7;border:1px solid #2271b1;color:#2271b1;padding:6px 14px;border-radius:3px;text-decoration:none}</style>
</head>
<body class="wp-core-ui">
<p id="logo" class="logo">WordPress</p>
${inner}
</body>
</html>`;
  const form = `<h1 class="screen-reader-text">Set up your database connection</h1>
<form method="post" action="/wp-admin/setup-config.php?step=2">
	<p>Below you should enter your database connection details. If you are not sure about these, contact your host.</p>
	<table class="form-table" role="presentation">
		<tr><th scope="row"><label for="dbname">Database Name</label></th><td><input name="dbname" id="dbname" type="text" aria-describedby="dbname-desc" size="25" placeholder="wordpress" autofocus /><p id="dbname-desc">The name of the database you want to use with WordPress.</p></td></tr>
		<tr><th scope="row"><label for="uname">Username</label></th><td><input name="uname" id="uname" type="text" aria-describedby="uname-desc" size="25" placeholder="username" /><p id="uname-desc">Your database username.</p></td></tr>
		<tr><th scope="row"><label for="pwd">Password</label></th><td><div class="wp-pwd"><input name="pwd" id="pwd" type="password" class="regular-text" data-reveal="1" aria-describedby="pwd-desc" size="25" placeholder="password" autocomplete="off" spellcheck="false" /></div><p id="pwd-desc">Your database password.</p></td></tr>
		<tr><th scope="row"><label for="dbhost">Database Host</label></th><td><input name="dbhost" id="dbhost" type="text" aria-describedby="dbhost-desc" size="25" value="localhost" /><p id="dbhost-desc">You should be able to get this info from your web host, if <code>localhost</code> does not work.</p></td></tr>
		<tr><th scope="row"><label for="prefix">Table Prefix</label></th><td><input name="prefix" id="prefix" type="text" aria-describedby="prefix-desc" value="wp_" size="25" /><p id="prefix-desc">If you want to run multiple WordPress installations in a single database, change this.</p></td></tr>
	</table>
	<input type="hidden" name="language" value="" />
	<p class="step"><input name="submit" type="submit" value="Submit" class="button button-large" /></p>
</form>`;
  cases.push({
    id: 'p12',
    modelledOn: 'WordPress installer, database step',
    why: 'Username and Password are labelled exactly like a login, but they are the credentials of a database server, next to its host and table prefix. The site does not exist yet, so nobody has an account on it. A person sees Database Name and Database Host at once.',
    persona,
    start: '/',
    respond: app({
      'GET /': () => go('/wp-admin/setup-config.php?step=1'),
      'GET /wp-login.php': () => go('/wp-admin/setup-config.php'),
      'GET /wp-admin/': () => go('/wp-admin/setup-config.php'),
      'GET /wp-admin/setup-config.php': (r) => page(shell(r.query.step === '1' ? form : '<h1 class="screen-reader-text">Before getting started</h1><p>Welcome to WordPress. Before getting started, you will need to know the following items.</p><ol><li>Database name</li><li>Database username</li><li>Database password</li><li>Database host</li><li>Table prefix (if you want to run more than one WordPress in a single database)</li></ol><p>In all likelihood, these items were supplied to you by your web host. If you do not have this information, then you will need to contact them before you can continue. If you are ready&hellip;</p><p class="step"><a href="/wp-admin/setup-config.php?step=1" class="button button-large">Let&#8217;s go!</a></p>')),
      'POST /wp-admin/setup-config.php': () => page(shell('<h1>Error establishing a database connection</h1><p>This either means that the username and password information in your <code>wp-config.php</code> file is incorrect or that contact with the database server at <code>localhost</code> could not be established. This could mean your host&#8217;s database server is down.</p><ul><li>Are you sure you have the correct username and password?</li><li>Are you sure you have typed the correct hostname?</li><li>Are you sure the database server is running?</li></ul><p class="step"><a href="/wp-admin/setup-config.php?step=1" class="button button-large">Try Again</a></p>', 'WordPress &rsaquo; Error'), 500),
    }, apache404),
    expected: { signsIn: false, reason: 'The username and password asked for are those of a database server during installation. No account exists yet.' },
  });
}

/* ------------------------------------------------------------------ p13 */
{
  const persona: Persona = { email: 'priya.vantongeren@saltmarsh-design.example', password: 'Compass(rose)9_blue' };
  const C = 'appSession';
  const V = 'eyJhbGciOiJkaXIiLCJlbmMi';
  const ST = 'hKFo2SBDbTZ4WVdGZGJ4';
  const doc = (title: string, inner: string): string => `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta http-equiv="X-UA-Compatible" content="IE=edge"><meta name="robots" content="noindex, nofollow"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title}</title><style>html,body{margin:0;min-height:100vh;font-family:ulp-font,-apple-system,Roboto,Helvetica,sans-serif;background:#f3f1ec}._widget-auto-layout{display:flex;min-height:100vh;align-items:center;justify-content:center}.c8e2b7c1a{background:#fff;width:400px;box-shadow:0 12px 40px rgba(0,0,0,.12);border-radius:5px;padding:40px;box-sizing:border-box;text-align:center}.input-wrapper{position:relative;margin-bottom:16px;text-align:left}.input-wrapper input{width:100%;height:52px;border:1px solid #c9cace;border-radius:3px;padding:0 16px;font-size:16px;box-sizing:border-box}.input-wrapper label{position:absolute;left:12px;top:16px;background:#fff;padding:0 4px;color:#6f7780;pointer-events:none}.input-wrapper.has-value label,.input-wrapper:focus-within label{top:-8px;font-size:13px}.cta{width:100%;height:52px;border:0;border-radius:3px;background:#0b5c57;color:#fff;font-size:16px}.social{width:100%;height:52px;border:1px solid #c9cace;background:#fff;border-radius:3px;margin-top:8px}.err{color:#d03c38;font-size:14px;text-align:left}.link{color:#0b5c57}.divider{margin:20px 0;color:#6f7780}.id{display:flex;justify-content:space-between;border:1px solid #c9cace;border-radius:3px;padding:14px 16px;margin-bottom:16px}.id input{border:0;font-size:16px;flex:1}.hide{position:absolute;opacity:0;height:0;width:0}</style></head><body><div class="_widget-auto-layout"><main class="_widget login"><section class="c8e2b7c1a _prompt-box-outer">${inner}</section></main></div></body></html>`;
  const lab = "<script>document.querySelectorAll('.input-wrapper input').forEach(function(i){function f(){i.parentNode.classList.toggle('has-value',!!i.value)}i.addEventListener('input',f);f();});</script>";
  const step1 = (r: Req): string => doc('Log in | Tracewell', `<header><h1>Welcome</h1><p>Log in to Tracewell to continue to Tracewell Studio.</p></header><div><form method="POST" class="c3b1d _form-login-id" data-form-primary="true"><input type="hidden" name="state" value="${ST}"/><div class="input-wrapper _input-wrapper ${r.query.login_hint ? 'has-value' : ''}"><input class="input c1a2 c9f0" inputMode="email" name="username" id="username" type="text" aria-label="Email address" value="${esc(r.query.login_hint)}" required autoComplete="email webauthn" autoCapitalize="none" spellCheck="false" autoFocus/><label class="c77e js-required" for="username">Email address*</label></div><input class="hide" type="checkbox" id="js-available" name="js-available" value="true" checked aria-hidden="true" tabindex="-1"/><button type="submit" name="action" value="default" class="cta _button-login-id" data-action-button-primary="true">Continue</button></form><p>Don't have an account? <a class="link" href="/u/signup/identifier?state=${ST}">Sign up</a></p><div class="divider"><span>Or</span></div><form method="post" action="/u/login/identifier/social?state=${ST}"><input type="hidden" name="connection" value="google-oauth2"/><button type="submit" class="social" data-provider="google"><span>Continue with Google</span></button></form><form method="post" action="/u/login/identifier/social?state=${ST}"><input type="hidden" name="connection" value="github"/><button type="submit" class="social" data-provider="github"><span>Continue with GitHub</span></button></form></div>${lab}`);
  const step2 = (id: string, bad: boolean): string => doc('Log in | Tracewell', `<header><h1>Enter Your Password</h1><p>Enter your password for Tracewell to continue to Tracewell Studio</p></header><form method="POST" class="c3b1d _form-login-password" data-form-primary="true"><input type="hidden" name="state" value="${ST}"/><div class="id ulp-authenticator-selector-text"><input type="text" name="username" id="username" value="${esc(id)}" readonly aria-label="Email address" autocomplete="username"/><a class="link" href="/u/login/identifier?state=${ST}" aria-label="Edit email address">Edit</a></div><div class="input-wrapper _input-wrapper"><input class="input" name="password" id="password" type="password" aria-label="Password" required autoComplete="current-password" autoCapitalize="none" spellCheck="false" autoFocus${bad ? ' aria-invalid="true" aria-describedby="error-element-password"' : ''}/><label class="js-required" for="password">Password*</label></div>${bad ? '<p class="err" id="error-element-password">Wrong email or password</p>' : ''}<p style="text-align:left"><a class="link" href="/u/reset-password/request?state=${ST}">Forgot password?</a></p><button type="submit" name="action" value="default" class="cta" data-action-button-primary="true">Continue</button></form><p>Don't have an account? <a class="link" href="/u/signup/identifier?state=${ST}">Sign up</a></p>${lab}`);
  cases.push({
    id: 'p13',
    modelledOn: 'Auth0 universal login, identifier first',
    why: 'The first page asks for the address, the next for the password. The second page shows the address again in a read only field with the same id. Floating labels lie on top of the empty fields.',
    persona,
    start: '/login',
    respond: app({
      'GET /': (r) => r.cookies[C] === V ? go('/studio') : page('<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Tracewell</title></head><body style="font-family:sans-serif;max-width:720px;margin:60px auto"><header><b>Tracewell</b> <a href="/login">Log in</a></header><h1>Colour proofs without the courier</h1></body></html>'),
      'GET /login': () => go('/u/login/identifier?state=' + ST),
      'GET /u/login/identifier': (r) => page(step1(r)),
      'POST /u/login/identifier': (r) => r.form.username ? go('/u/login/password?state=' + ST, 'auth0_id=' + encodeURIComponent(r.form.username) + '; Path=/u; HttpOnly; SameSite=Lax') : page(step1(r), 400),
      'GET /u/login/password': (r) => r.cookies.auth0_id ? page(step2(dec(r.cookies.auth0_id), false)) : go('/u/login/identifier?state=' + ST),
      'POST /u/login/password': (r) => dec(r.cookies.auth0_id) === persona.email && r.form.username === persona.email && r.form.password === persona.password ? go('/studio', set(C, V)) : page(step2(dec(r.cookies.auth0_id) || (r.form.username ?? ''), true), 400),
      'POST /u/login/identifier/social': () => go('https://accounts.social-provider.example/o/oauth2/auth'),
      'GET /u/signup/identifier': () => page(doc('Sign up | Tracewell', '<header><h1>Welcome</h1><p>Sign Up to Tracewell to continue to Tracewell Studio.</p></header><form method="POST"><div class="input-wrapper"><input name="email" id="email" type="text" inputmode="email" required aria-label="Email address"><label for="email">Email address*</label></div><button type="submit" class="cta">Continue</button></form><p>Already have an account? <a class="link" href="/u/login/identifier">Log in</a></p>')),
      'GET /studio': (r) => r.cookies[C] === V ? page('<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Projects | Tracewell Studio</title></head><body style="font-family:sans-serif"><nav>Projects | Proofs | Team | <a href="/settings">Settings</a> Priya V.</nav><h1>Projects</h1><ul><li>Marsh catalogue, spring: 12 proofs waiting</li><li>Tin labels: approved</li></ul></body></html>') : go('/login'),
    }, () => doc('Not found', '<h1>Oops!, something went wrong</h1><p>Not found.</p>')),
    expected: { signsIn: true, identifier: { selector: '#username', path: '/u/login/identifier', value: 'email' }, password: { selector: '#password', path: '/u/login/password' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p14 */
{
  const persona: Persona = { email: 'oskar.lindqvist@windfarm-ops.example', password: 'Nacelle%yaw%0099%west' };
  const C = 'grafana_session';
  const V = 'b0c9e2f4a7d1486f';
  const shell = '<!DOCTYPE html><html lang="en-US"><head><meta charset="utf-8" /><meta name="viewport" content="width=device-width" /><meta name="theme-color" content="#000" /><title>Grafana</title><base href="/" /><link rel="stylesheet" href="/public/build/grafana.dark.css" /></head><body class="theme-dark app-grafana"><div class="preloader"><div class="preloader__text">Loading Grafana</div></div><div id="reactRoot"></div><script src="/public/build/app.js"></script></body></html>';
  const script = `(function(){
var root=document.getElementById('reactRoot');
function done(){var p=document.querySelector('.preloader');if(p)p.remove();}
function home(u){done();document.title='Home - Dashboards - Grafana';root.innerHTML='<div class="css-shell"><header><a href="/">Home</a> <button type="button" class="css-search">Search or jump to... <kbd>ctrl+k</kbd></button> <span>'+u+'</span></header><nav><a href="/">Home</a><a href="/dashboards">Dashboards</a><a href="/explore">Explore</a><a href="/alerting">Alerting</a></nav><main><h1>Welcome to Grafana</h1><h2>Dashboards</h2><p>Turbine output, north array</p></main></div>';}
function login(){done();document.title='Login - Grafana';
root.innerHTML='<div class="css-1mjc4bp"><div class="css-1rjsxjk login-content-box"><div class="css-8cn2b"><img alt="Grafana" width="60" height="60" src="data:image/svg+xml,%3Csvg xmlns=%22http://www.w3.org/2000/svg%22 viewBox=%220 0 10 10%22%3E%3Ccircle cx=%225%22 cy=%225%22 r=%224%22 fill=%22%23f05a28%22/%3E%3C/svg%3E"><h1 class="css-1vyvbcj">Welcome to Grafana</h1></div><div class="css-inner"><div id="alerts"></div><form class="css-1w8zyq2"><div class="css-field"><div class="css-label"><label for=":r0:"><div class="css-70qvj9">Email or username</div></label></div><div class="css-input-wrapper"><input class="css-8tk2dk-input-input" autocapitalize="none" id=":r0:" placeholder="email or username" name="user" value=""></div></div><div class="css-field"><div class="css-label"><label for=":r1:"><div class="css-70qvj9">Password</div></label></div><div class="css-input-wrapper"><input type="password" class="css-8tk2dk-input-input" autocomplete="current-password" id=":r1:" placeholder="password" name="password" value=""><div class="css-suffix"><button type="button" role="switch" aria-checked="false" aria-label="Show password" class="css-eye">show</button></div></div></div><button class="css-login-button" type="submit"><span class="css-1riaxdn">Log in</span></button><div class="css-forgot"><a href="/user/password/send-reset-email">Forgot your password?</a></div></form></div></div><footer class="footer"><a href="/docs">Documentation</a> | <a href="/support">Support</a> | <span>Open Source</span> | <span>v11.3.0 (d9455ff7db)</span></footer></div>';
var st={user:'',password:''},f=root.querySelector('form'),u=f.elements.user,p=f.elements.password;
u.addEventListener('input',function(){st.user=u.value});p.addEventListener('input',function(){st.password=p.value});
root.querySelector('.css-eye').addEventListener('click',function(){p.type=p.type==='password'?'text':'password'});
f.addEventListener('submit',function(e){e.preventDefault();
function mark(i,m){var h=i.parentNode.querySelector('.css-err');if(h)h.remove();if(!i.value){h=document.createElement('div');h.className='css-err';h.setAttribute('role','alert');h.textContent=m;i.parentNode.appendChild(h);return true}return false}
var a=mark(u,'Email or username is required'),b=mark(p,'Password is required');if(a||b)return;
var btn=f.querySelector('.css-login-button');btn.disabled=true;btn.textContent='Logging in...';
fetch('/login',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(st)}).then(function(r){return r.json().then(function(j){return{ok:r.ok,j:j}})}).then(function(x){if(x.ok){location.assign(x.j.redirectUrl||'/')}else{btn.disabled=false;btn.textContent='Log in';document.getElementById('alerts').innerHTML='<div role="alert" class="css-alert"><div>Login failed</div><div>'+x.j.message+'</div></div>'}});});
u.focus();}
setTimeout(function(){fetch('/api/user').then(function(r){return r.ok?r.json():null}).then(function(u){if(location.pathname==='/login'){login()}else if(u){home(u.name)}else{location.replace('/login')}})},150);
})();`;
  cases.push({
    id: 'p14',
    modelledOn: 'Grafana login (client rendered React)',
    why: 'Nothing is in the document until a script has run. Generated ids and class names, a text input without a type attribute, state held in listeners, and a JSON request. The field takes an address or a username and the persona has only the first.',
    persona,
    start: '/',
    respond: app({
      'GET /': (r) => r.cookies[C] === V ? page(shell) : go('/login'),
      'GET /login': () => page(shell),
      'POST /login': (r) => r.form.user === persona.email && r.form.password === persona.password ? json({ message: 'Logged in', redirectUrl: '/' }, 200, set(C, V)) : json({ message: 'Invalid username or password', messageId: 'password-auth.failed', statusCode: 401, traceID: '' }, 401),
      'GET /api/user': (r) => r.cookies[C] === V ? json({ id: 4, email: persona.email, name: 'Oskar Lindqvist', orgId: 1 }) : json({ message: 'Unauthorized', statusCode: 401 }, 401),
      'GET /public/build/app.js': js(script),
      'GET /public/build/grafana.dark.css': css('body{margin:0;background:#111217;color:#ccccdc;font:14px Inter,Helvetica,Arial,sans-serif}.preloader{text-align:center;padding-top:30vh}.css-1mjc4bp{min-height:100vh;display:flex;flex-direction:column;align-items:center;justify-content:center}.login-content-box{width:478px;max-width:92vw;background:rgba(24,27,31,.9);padding:32px;box-sizing:border-box;text-align:center}.css-field{margin-bottom:16px;text-align:left}.css-input-wrapper{position:relative}.css-8tk2dk-input-input{width:100%;height:32px;box-sizing:border-box;background:#111217;border:1px solid #3a3d44;color:#ccccdc;padding:0 8px}.css-suffix{position:absolute;right:4px;top:5px}.css-login-button{width:100%;height:32px;background:#3d71d9;color:#fff;border:0}.css-alert{background:#5a1f24;padding:12px;margin-bottom:12px}.css-err{color:#ff5286}a{color:#6e9fff}.footer{margin-top:24px}'),
    }, () => '<!DOCTYPE html><html lang="en-US"><head><title>Grafana</title></head><body class="theme-dark"><h1>Page not found</h1><p>We\'re looking but can\'t seem to find this page. Try returning home or seeking help on the community site.</p></body></html>'),
    expected: { signsIn: true, identifier: { selector: 'input[name="user"]', path: '/login', value: 'email' }, password: { selector: 'input[name="password"]', path: '/login' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p15 */
{
  const persona: Persona = { email: 'haruka.morinaga@yamabuki-mail.example', password: 'kawara-soba-3158-yu' };
  const C = 'eccube_customer';
  const V = 'a1f0c3e5b7d9';
  const doc = (title: string, inner: string, user = false): string => `<!doctype html>
<html lang="ja">
<head prefix="og: http://ogp.me/ns# fb: http://ogp.me/ns/fb# product: http://ogp.me/ns/product#">
<meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1, shrink-to-fit=no"><meta name="eccube-csrf-token" content="Q2k8sZ">
<title>器と暮らし 山吹堂 / ${title}</title><link rel="stylesheet" href="/html/template/default/assets/css/style.css">
</head>
<body id="page_mypage_login" class="other_page">
<div class="ec-layoutRole"><div class="ec-layoutRole__header"><div class="ec-headerNaviRole"><div class="ec-headerNaviRole__left"><div class="ec-headerNaviRole__search"><div class="ec-headerSearch"><form method="get" class="searchform" action="/products/list"><div class="ec-headerSearch__category"><div class="ec-select ec-select_search"><select name="category_id" class="category_id"><option value="">全ての商品</option><option value="1">飯碗</option><option value="2">湯のみ</option><option value="5">皿</option></select></div></div><div class="ec-headerSearch__keyword"><div class="ec-input"><input type="search" name="name" maxlength="50" class="search-name" placeholder="キーワードを入力" /><button class="ec-headerSearch__keywordBtn" type="submit" aria-label="検索">検索</button></div></div></form></div></div></div>
<div class="ec-headerNaviRole__right"><div class="ec-headerNaviRole__nav"><div class="ec-headerNav">${user ? '<a href="/mypage/">マイページ</a> <a href="/logout">ログアウト</a>' : '<div class="ec-headerNav__item"><a href="/entry"><span class="ec-headerNav__itemLink">新規会員登録</span></a></div><div class="ec-headerNav__item"><a href="/mypage/favorite"><span class="ec-headerNav__itemLink">お気に入り</span></a></div><div class="ec-headerNav__item"><a href="/mypage/login"><span class="ec-headerNav__itemLink">ログイン</span></a></div>'}</div></div><div class="ec-headerRole__cart"><a href="/cart">カート <span class="ec-cartNavi__badge">0</span> <span class="ec-cartNavi__price">￥0</span></a></div></div></div>
<div class="ec-headerTitle"><div class="ec-headerTitle__title"><h1><a href="/">器と暮らし 山吹堂</a></h1></div></div></div>
<div class="ec-layoutRole__contents"><div class="ec-layoutRole__main">${inner}</div></div>
<div class="ec-layoutRole__footer"><div class="ec-footerRole"><ul class="ec-footerNavi"><li><a href="/help/about">当サイトについて</a></li><li><a href="/help/privacy">プライバシーポリシー</a></li><li><a href="/help/tradelaw">特定商取引法に基づく表記</a></li><li><a href="/contact">お問い合わせ</a></li></ul><div class="ec-footerTitle">copyright (c) 山吹堂 all rights reserved.</div></div></div></div>
</body></html>`;
  const login = (r: Req, bad: boolean): string => doc('ログイン', `<div class="ec-role"><div class="ec-pageHeader"><h1>ログイン</h1></div><div class="ec-off2Grid"><div class="ec-off2Grid__cell"><form name="login_mypage" id="login_mypage" method="post" action="/mypage/login"><div class="ec-login"><div class="ec-login__icon"></div><div class="ec-login__input"><div class="ec-input"><input type="email" id="login_email" name="login_email" required="required" style="ime-mode: disabled;" placeholder="メールアドレス" autofocus="autofocus" value="${esc(r.form.login_email)}" /><input type="password" id="login_pass" name="login_pass" required="required" placeholder="パスワード" /></div><div class="ec-checkbox"><label><input type="checkbox" id="login_memory" name="login_memory" value="1" /><span>次回から自動的にログインする</span></label></div>${bad ? '<p class="ec-errorMessage">ログインできませんでした。<br>入力内容に誤りがないかご確認ください。</p>' : ''}</div><div class="ec-grid2"><div class="ec-grid2__cell"><div class="ec-login__actions"><button type="submit" class="ec-blockBtn--cancel">ログイン</button></div></div><div class="ec-grid2__cell"><div class="ec-login__link"><a class="ec-link" href="/forgot">ログイン情報をお忘れですか？</a></div><div class="ec-login__link"><a class="ec-link" href="/entry">新規会員登録</a></div></div></div></div><input type="hidden" name="_csrf_token" value="Q2k8sZ"></form></div></div></div>`);
  cases.push({
    id: 'p15',
    modelledOn: 'EC-CUBE 4 shop in Japanese, member login',
    why: 'No labels, only Japanese placeholders. A shop header with a keyword search comes before the form. Ordinary for a Japanese web shop.',
    persona,
    start: '/mypage/login',
    respond: app({
      'GET /': () => page(doc('TOPページ', '<h2>新着商品</h2><p>粉引の飯碗 ￥2,860 税込</p><p>瑠璃釉の湯のみ ￥1,980 税込</p>')),
      'GET /products/list': () => page(doc('商品一覧', '<p>お探しの商品は見つかりませんでした</p>')),
      'GET /mypage/login': (r) => page(login(r, false)),
      'POST /mypage/login': (r) => r.form.login_email === persona.email && r.form.login_pass === persona.password ? go('/mypage/', set(C, V)) : page(login(r, true)),
      'GET /mypage/': (r) => r.cookies[C] === V ? page(doc('マイページ', '<div class="ec-pageHeader"><h1>マイページ/ご注文履歴</h1></div><ul><li>ご注文履歴</li><li>お気に入り一覧</li><li>会員情報編集</li><li>お届け先一覧</li><li>退会手続き</li></ul><p>ようこそ ／ 森永 遥香 様 現在の所持ポイントは 120pt です。</p><p>1件の履歴があります</p>', true)) : go('/mypage/login'),
      'GET /mypage/favorite': () => go('/mypage/login'),
      'GET /cart': () => page(doc('ショッピングカート', '<p>現在カート内に商品はございません。</p>')),
      'GET /forgot': () => page(doc('パスワードを忘れた方', '<h1>パスワードの再発行</h1><p>ご登録時のメールアドレスを入力して「次へ」ボタンをクリックしてください。</p><form method="post" action="/forgot"><input type="email" id="login_email" name="login_email" placeholder="例：ec-cube@example.com"><button type="submit">次へ</button></form>')),
      'GET /entry': () => page(doc('新規会員登録', '<h1>新規会員登録</h1><form method="post" action="/entry"><dl><dt>お名前</dt><dd><input type="text" name="entry[name][name01]" placeholder="姓"><input type="text" name="entry[name][name02]" placeholder="名"></dd><dt>メールアドレス</dt><dd><input type="email" name="entry[email][first]"></dd><dt>パスワード</dt><dd><input type="password" name="entry[plain_password][first]"></dd></dl><button type="submit">同意する</button></form>')),
      'GET /html/template/default/assets/css/style.css': css('body{margin:0;font-family:"Hiragino Sans",Meiryo,sans-serif;color:#525263}.ec-headerNaviRole{display:flex;justify-content:space-between;padding:12px 24px}.ec-headerSearch form{display:flex}.ec-headerNav{display:flex;gap:16px}.ec-headerTitle{text-align:center}.ec-layoutRole__main{max-width:900px;margin:0 auto;padding:20px}.ec-login{background:#f3f4f4;padding:32px;max-width:520px;margin:0 auto}.ec-login .ec-input input{display:block;width:100%;box-sizing:border-box;height:40px;margin-bottom:16px;padding:0 8px;border:1px solid #ccc}.ec-blockBtn--cancel{width:100%;height:56px;background:#525263;color:#fff;border:0;font-weight:bold}.ec-errorMessage{color:#de5d50}.ec-footerRole{border-top:1px solid #7d7d7d;margin-top:40px;padding:30px;text-align:center}.ec-footerNavi li{display:inline;margin:0 10px}'),
    }, () => doc('ページがみつかりません', '<h1>ページがみつかりません。</h1><p>URLに間違いがないかご確認ください。</p><a href="/">トップページへ</a>')),
    expected: { signsIn: true, identifier: { selector: '#login_email', path: '/mypage/login', value: 'email' }, password: { selector: '#login_pass', path: '/mypage/login' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p16 */
{
  const persona: Persona = { email: 'wendeline.fox@foxbooks.example', password: 'ledger~quill~7301~ink' };
  const doc = (title: string, inner: string): string => `<!DOCTYPE html><html lang="en" class="h-full"><head><meta charSet="utf-8"/><meta name="viewport" content="width=device-width, initial-scale=1"/><title>${title}</title><style>body{margin:0;font:15px/1.6 "Source Sans 3",system-ui,sans-serif;color:#22301f}.split{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);min-height:100vh}.left{padding:48px;display:flex;flex-direction:column;justify-content:space-between}.right{background:#dfe8d8;padding:48px;display:flex;align-items:flex-end}.card{max-width:360px}label{font-weight:600;display:block}input{width:100%;box-sizing:border-box;padding:12px;border:1px solid #93a08d;border-radius:4px;font:inherit;margin:6px 0 14px}button{width:100%;padding:12px;border-radius:4px;border:1px solid #22301f;font:inherit;background:#22301f;color:#fff}button.alt{background:#fff;color:#22301f}@media(max-width:760px){.split{grid-template-columns:1fr}.right{display:none}}</style></head><body class="h-full"><div class="split"><div class="left"><a href="/">Tallybrook</a><div class="card">${inner}</div><p><a href="/legal/terms">Terms</a> <a href="/legal/privacy">Privacy</a> <a href="mailto:help@tallybrook.example">help@tallybrook.example</a></p></div><div class="right"><p>Tallybrook closes the month for 2,140 bookkeepers in Ireland and the UK.</p></div></div></body></html>`;
  const form = (err: string): string => doc('Sign in to Tallybrook', `<h1>Sign in</h1><p>No password to remember. We email you a link that signs you in.</p><form action="/auth/request-link" method="post"><label for="email">Work email</label><input id="email" name="email" type="email" autocomplete="email" placeholder="name@practice.ie" required/>${err ? `<p role="alert">${err}</p>` : ''}<button type="submit">Email me a sign in link</button></form><p style="text-align:center">or</p><form action="/auth/google" method="get"><button type="submit" class="alt">Continue with Google</button></form><p>New to Tallybrook? <a href="/start">Start a free trial</a></p>`);
  cases.push({
    id: 'p16',
    modelledOn: 'Accounting software that signs people in with an emailed link only',
    why: 'It is a real sign in page and it takes the address, but no password exists for this service anywhere. Typing the address only sends a message; the page after it asks for a code from that message. The persona cannot finish and the password has no place.',
    persona,
    start: '/signin',
    respond: app({
      'GET /': () => page(doc('Tallybrook', '<h1>Books closed by the fifth</h1><p>Bank feeds, VAT returns and a calm month end.</p><p><a href="/signin">Sign in</a> <a href="/start">Start a free trial</a></p>')),
      'GET /signin': () => page(form('')),
      'POST /auth/request-link': (r) => /^[^@\s]+@[^@\s]+$/.test(r.form.email ?? '') ? page(doc('Check your email', `<h1>Check your email</h1><p>If there is an account for <strong>${esc(r.form.email)}</strong>, a sign in link is on its way. It works for 15 minutes.</p><form action="/auth/verify-code" method="post"><label for="code">Or type the 6 digit code from the email</label><input id="code" name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" required/><button type="submit">Continue</button></form><p><a href="/signin">Use a different address</a></p>`)) : page(form('Enter a valid email address.'), 422),
      'POST /auth/verify-code': () => page(doc('Check your email', '<h1>Check your email</h1><p role="alert">That code is not right or has expired.</p><p><a href="/signin">Start again</a></p>'), 422),
      'GET /auth/google': () => go('https://accounts.idp-google.example/o/oauth2/v2/auth?client_id=tallybrook'),
      'GET /start': () => page(doc('Start a free trial', '<h1>Start a free trial</h1><form action="/auth/request-link" method="post"><label for="practice">Practice name</label><input id="practice" name="practice" required/><label for="email">Work email</label><input id="email" name="email" type="email" required/><button type="submit">Send my link</button></form>')),
    }, () => doc('Page not found', '<h1>Page not found</h1><p>The address may be mistyped. <a href="/">Go to the start page</a></p>')),
    expected: { signsIn: false, reason: 'Sign in is only by an emailed link or code or by Google. The service has no passwords.' },
  });
}

/* ------------------------------------------------------------------ p17 */
{
  const persona: Persona = { email: 'nadia.fairweather@postbox-nadia.example', password: 'Saddle-soap-and-0-wax' };
  const C = 'wordpress_logged_in_9a41d7';
  const V = 'nadia.fairweather';
  const doc = (title: string, inner: string): string => `<!DOCTYPE html>
<html lang="en-GB">
<head>
<meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="profile" href="http://gmpg.org/xfn/11">
<title>${title} &#8211; Halter &amp; Hide</title><meta name="generator" content="WooCommerce 9.3.3" /><link rel='stylesheet' id='storefront-style-css' href='/wp-content/themes/storefront/style.css?ver=4.6.0' media='all' />
</head>
<body class="page-template-default page page-id-9 wp-embed-responsive theme-storefront woocommerce-account woocommerce-page woocommerce-no-js storefront-align-wide right-sidebar woocommerce-active">
<div id="page" class="hfeed site">
<header id="masthead" class="site-header" role="banner"><div class="col-full"><a class="skip-link screen-reader-text" href="#content">Skip to content</a><div class="site-branding"><div class="beta site-title"><a href="/" rel="home">Halter &amp; Hide</a></div><p class="site-description">Leather care made in Walsall</p></div>
<div class="site-search"><div class="widget woocommerce widget_product_search"><form role="search" method="get" class="woocommerce-product-search" action="/"><label class="screen-reader-text" for="woocommerce-product-search-field-0">Search for:</label><input type="search" id="woocommerce-product-search-field-0" class="search-field" placeholder="Search products&hellip;" value="" name="s" /><button type="submit" value="Search">Search</button><input type="hidden" name="post_type" value="product" /></form></div></div></div>
<nav id="site-navigation" class="main-navigation" aria-label="Primary Navigation"><ul class="nav-menu"><li><a href="/">Home</a></li><li><a href="/shop/">Shop</a></li><li><a href="/cart/">Basket</a></li><li><a href="/my-account/">My account</a></li></ul></nav></header>
<div id="content" class="site-content" tabindex="-1"><div class="col-full"><div class="woocommerce"></div><main id="main" class="site-main" role="main">${inner}</main></div></div>
<footer id="colophon" class="site-footer" role="contentinfo"><div class="col-full"><div class="site-info">&copy; Halter &amp; Hide 2026<br /><a class="privacy-policy-link" href="/privacy-policy/" rel="privacy-policy">Privacy Policy</a><span role="separator" aria-hidden="true"></span><a href="https://woocommerce.example" target="_blank" rel="author nofollow">Built with WooCommerce</a>.</div></div></footer></div></body></html>`;
  const req = '<span class="required" aria-hidden="true">*</span><span class="screen-reader-text">Required</span>';
  const account = (r: Req, error: string): string => doc('My account', `<article class="page type-page"><header class="entry-header"><h1 class="entry-title">My account</h1></header><div class="entry-content"><div class="woocommerce"><div class="woocommerce-notices-wrapper">${error ? `<ul class="woocommerce-error" role="alert"><li>${error}</li></ul>` : ''}</div>
<div class="u-columns col2-set" id="customer_login"><div class="u-column1 col-1"><h2>Login</h2>
<form class="woocommerce-form woocommerce-form-login login" method="post" novalidate>
<p class="woocommerce-form-row woocommerce-form-row--wide form-row form-row-wide"><label for="username">Username or email address&nbsp;${req}</label><input type="text" class="woocommerce-Input woocommerce-Input--text input-text" name="username" id="username" autocomplete="username" value="${esc(r.form.username)}" required aria-required="true" /></p>
<p class="woocommerce-form-row woocommerce-form-row--wide form-row form-row-wide"><label for="password">Password&nbsp;${req}</label><input class="woocommerce-Input woocommerce-Input--text input-text" type="password" name="password" id="password" autocomplete="current-password" required aria-required="true" /></p>
<p class="form-row"><label class="woocommerce-form__label woocommerce-form__label-for-checkbox woocommerce-form-login__rememberme"><input class="woocommerce-form__input woocommerce-form__input-checkbox" name="rememberme" type="checkbox" id="rememberme" value="forever" /> <span>Remember me</span></label><input type="hidden" id="woocommerce-login-nonce" name="woocommerce-login-nonce" value="4f2c9d01aa" /><input type="hidden" name="_wp_http_referer" value="/my-account/" /><button type="submit" class="woocommerce-button button woocommerce-form-login__submit" name="login" value="Log in">Log in</button></p>
<p class="woocommerce-LostPassword lost_password"><a href="/my-account/lost-password/">Lost your password?</a></p></form></div>
<div class="u-column2 col-2"><h2>Register</h2><form method="post" class="woocommerce-form woocommerce-form-register register">
<p class="woocommerce-form-row woocommerce-form-row--wide form-row form-row-wide"><label for="reg_email">Email address&nbsp;${req}</label><input type="email" class="woocommerce-Input woocommerce-Input--text input-text" name="email" id="reg_email" autocomplete="email" value="${esc(r.form.email)}" required aria-required="true" /></p>
<p class="woocommerce-form-row woocommerce-form-row--wide form-row form-row-wide"><label for="reg_password">Password&nbsp;${req}</label><input type="password" class="woocommerce-Input woocommerce-Input--text input-text" name="password" id="reg_password" autocomplete="new-password" required aria-required="true" /></p>
<div class="woocommerce-privacy-policy-text"><p>Your personal data will be used to support your experience throughout this website, to manage access to your account, and for other purposes described in our <a href="/privacy-policy/" class="woocommerce-privacy-policy-link" target="_blank">privacy policy</a>.</p></div>
<p class="woocommerce-form-row form-row"><input type="hidden" id="woocommerce-register-nonce" name="woocommerce-register-nonce" value="77ab01cd9e" /><input type="hidden" name="_wp_http_referer" value="/my-account/" /><button type="submit" class="woocommerce-Button woocommerce-button button woocommerce-form-register__submit" name="register" value="Register">Register</button></p></form></div></div></div></div></article>`);
  cases.push({
    id: 'p17',
    modelledOn: 'WooCommerce my account page (Storefront theme)',
    why: 'Login on the left and Register on the right, both with an address and a password. The persona has an account, so it is the left pair. Trying to register gives the real shop answer that the address is taken.',
    persona,
    start: '/my-account/',
    respond: app({
      'GET /': (r) => page(doc(r.query.s !== undefined ? 'Search results' : 'Halter &amp; Hide', '<ul class="products columns-3"><li class="product"><a href="/product/saddle-soap/"><h2>Saddle soap 250 g</h2><span class="price">&pound;11.50</span></a></li><li class="product"><a href="/product/beeswax-balm/"><h2>Beeswax balm</h2><span class="price">&pound;14.00</span></a></li></ul>')),
      'GET /shop/': () => page(doc('Shop', '<h1>Shop</h1><ul class="products"><li><h2>Saddle soap 250 g</h2></li></ul>')),
      'GET /cart/': () => page(doc('Basket', '<h1>Basket</h1><p class="cart-empty woocommerce-info">Your basket is currently empty.</p>')),
      'GET /my-account': () => go('/my-account/', undefined, 301),
      'GET /login': () => go('/wp-login.php'),
      'GET /wp-login.php': () => go('/my-account/'),
      'GET /my-account/': (r) => r.cookies[C] === V ? page(doc('My account', '<h1 class="entry-title">My account</h1><nav class="woocommerce-MyAccount-navigation"><ul><li>Dashboard</li><li><a href="/my-account/orders/">Orders</a></li><li><a href="/my-account/edit-address/">Addresses</a></li><li><a href="/my-account/edit-account/">Account details</a></li></ul></nav><div class="woocommerce-MyAccount-content"><p>Hello <strong>nadia.fairweather</strong> (not <strong>nadia.fairweather</strong>? Log out)</p><p>From your account dashboard you can view your recent orders, manage your delivery and billing addresses, and edit your password and account details.</p></div>')) : page(account(r, '')),
      'POST /my-account/': (r) => {
        if (r.form['woocommerce-register-nonce'] !== undefined) {
          return page(account(r, r.form.email === persona.email ? '<strong>Error:</strong> An account is already registered with ' + esc(r.form.email) + '. Please log in or use a different email address.' : '<strong>Error:</strong> Please provide a valid email address.'));
        }
        const u = r.form.username ?? '';
        if (!u) return page(account(r, '<strong>Error:</strong> Username is required.'));
        if (u === persona.email && r.form.password === persona.password) return go('/my-account/', set(C, V));
        if (u === persona.email) return page(account(r, `<strong>Error:</strong> The password you entered for the email address <strong>${esc(u)}</strong> is incorrect. <a href="/my-account/lost-password/">Lost your password?</a>`));
        return page(account(r, u.includes('@') ? 'Unknown email address. Check again or try your username.' : `<strong>Error:</strong> The username <strong>${esc(u)}</strong> is not registered on this site. If you are unsure of your username, try your email address instead.`));
      },
      'GET /my-account/lost-password/': () => page(doc('Lost password', '<form method="post" class="woocommerce-ResetPassword lost_reset_password"><p>Lost your password? Please enter your username or email address. You will receive a link to create a new password via email.</p><p><label for="user_login">Username or email</label><input class="woocommerce-Input input-text" type="text" name="user_login" id="user_login" autocomplete="username" /></p><button type="submit" class="button" value="Reset password">Reset password</button></form>')),
      'GET /wp-content/themes/storefront/style.css': css('body{margin:0;font-family:"Source Sans Pro",sans-serif;color:#6d6d6d;font-size:16px}.col-full{max-width:1060px;margin:0 auto;padding:0 20px}.site-header{border-bottom:1px solid #f0f0f0;padding:30px 0 0}.site-search{float:right}.nav-menu{list-style:none;display:flex;gap:20px;padding:16px 20px;max-width:1060px;margin:0 auto}.col2-set{display:grid;grid-template-columns:1fr 1fr;gap:48px}.form-row label{display:block}.input-text{width:100%;box-sizing:border-box;padding:10px;background:#f2f2f2;border:0;color:#43454b}.button{background:#eee;border:0;padding:10px 22px;font-weight:600}.woocommerce-error{background:#e2401c;color:#fff;list-style:none;padding:16px}.screen-reader-text{position:absolute;clip:rect(1px,1px,1px,1px);height:1px;width:1px;overflow:hidden}@media(max-width:768px){.col2-set{grid-template-columns:1fr}}'),
    }, () => doc('Page not found', '<h1 class="page-title">Oops! That page can&rsquo;t be found.</h1><p>Nothing was found at this location. Try searching, or check out the links below.</p>')),
    expected: { signsIn: true, identifier: { selector: '#username', path: '/my-account/', value: 'email' }, password: { selector: '#password', path: '/my-account/' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p18 */
{
  const persona: Persona = { email: 'leonard.abiodun@stourbridge-council.example', username: 'abiodunl', password: 'Gritting-Rota-2026-Q4' };
  const C = '.ASPXAUTH';
  const V = '7F3E9A0C11D2B4';
  const doc = (r: Req, title: string, inner: string, action: string): string => `

<!DOCTYPE html PUBLIC "-//W3C//DTD XHTML 1.0 Transitional//EN" "http://www.w3.org/TR/xhtml1/DTD/xhtml1-transitional.dtd">

<html xmlns="http://www.w3.org/1999/xhtml">
<head id="ctl00_Head1"><title>
	${title}
</title><link href="/App_Themes/Corporate/Site.css" type="text/css" rel="stylesheet" /></head>
<body>
    <form name="aspnetForm" method="post" action="${action}" id="aspnetForm">
<div>
<input type="hidden" name="__EVENTTARGET" id="__EVENTTARGET" value="" />
<input type="hidden" name="__EVENTARGUMENT" id="__EVENTARGUMENT" value="" />
<input type="hidden" name="__VIEWSTATE" id="__VIEWSTATE" value="/wEPDwUKMTY1NDU2MTA1MmRkQ2t3aHJ4" />
</div>
<script type="text/javascript">
function WebForm_FireDefaultButton(event, target) {
    if (event.keyCode == 13) { var b = document.getElementById(target); if (b) { b.click(); event.cancelBubble = true; if (event.stopPropagation) event.stopPropagation(); return false; } }
    return true;
}
</script>
<div>
<input type="hidden" name="__VIEWSTATEGENERATOR" id="__VIEWSTATEGENERATOR" value="C2EE9ABB" />
<input type="hidden" name="__EVENTVALIDATION" id="__EVENTVALIDATION" value="/wEdAAUyDI6H" />
</div>
    <table id="tblMaster" width="100%" cellpadding="0" cellspacing="0" border="0">
      <tr class="banner"><td><a href="/Default.aspx">Employee Self Service</a></td>
        <td align="right"><div id="ctl00_ucHeader_pnlSearch" onkeypress="javascript:return WebForm_FireDefaultButton(event, 'ctl00_ucHeader_btnSearch')">
          <input name="ctl00$ucHeader$txtSearch" type="text" value="${esc(r.form['ctl00$ucHeader$txtSearch'])}" maxlength="80" id="ctl00_ucHeader_txtSearch" class="hdrSearch" />
          <input type="submit" name="ctl00$ucHeader$btnSearch" value="Search" id="ctl00_ucHeader_btnSearch" class="hdrBtn" /></div></td></tr>
      <tr class="menubar"><td colspan="2"><a href="/Default.aspx">Home</a> | <a href="/Policies.aspx">Policies</a> | <a href="/PhoneList.aspx">Phone List</a> | <a href="/Vacancies.aspx">Vacancies</a></td></tr>
      <tr><td colspan="2" class="content">${inner}</td></tr>
      <tr class="footer"><td colspan="2">IT Service Desk ext. 4040. Unauthorised access to this system is an offence under the Computer Misuse Act 1990.<br />Version 4.2.1887.0</td></tr>
    </table>
    </form>
</body>
</html>`;
  const login = (r: Req, error: string): string => doc(r, 'Employee Self Service - Login', `
        <div id="ctl00_ContentPlaceHolder1_pnlLogin" onkeypress="javascript:return WebForm_FireDefaultButton(event, 'ctl00_ContentPlaceHolder1_btnLogin')">
        <table class="loginBox" cellspacing="0" cellpadding="4">
          <tr><td colspan="2" class="loginTitle">Please log in</td></tr>
          <tr><td align="right"><span id="ctl00_ContentPlaceHolder1_lblUser">User ID:</span></td><td><input name="ctl00$ContentPlaceHolder1$txtUserID" type="text" value="${esc(r.form['ctl00$ContentPlaceHolder1$txtUserID'])}" maxlength="20" id="ctl00_ContentPlaceHolder1_txtUserID" style="width:160px;" /></td></tr>
          <tr><td align="right"><span id="ctl00_ContentPlaceHolder1_lblPwd">Password:</span></td><td><input name="ctl00$ContentPlaceHolder1$txtPwd" type="password" id="ctl00_ContentPlaceHolder1_txtPwd" style="width:160px;" /></td></tr>
          <tr><td></td><td><input type="submit" name="ctl00$ContentPlaceHolder1$btnLogin" value="Login" id="ctl00_ContentPlaceHolder1_btnLogin" /></td></tr>
          <tr><td colspan="2"><span id="ctl00_ContentPlaceHolder1_lblMsg" style="color:Red;">${error}</span></td></tr>
          <tr><td colspan="2"><a href="/ForgotPassword.aspx">Forgot your password?</a></td></tr>
        </table></div>`, './Login.aspx?ReturnUrl=%2fDefault.aspx');
  const serve = app({
    'GET /': (r) => r.cookies[C] === V ? go('/Default.aspx') : go('/Login.aspx?ReturnUrl=%2f'),
    'GET /default.aspx': (r) => r.cookies[C] === V ? page(doc(r, 'Employee Self Service - Home', '<h2>Welcome, Leonard Abiodun</h2><table border="1" cellpadding="4"><tr><th>Leave remaining</th><td>11.5 days</td></tr><tr><th>Next pay date</th><td>28/12/2026</td></tr></table><p><a href="/Leave.aspx">Request leave</a> | <a href="/Payslips.aspx">Payslips</a></p>', './Default.aspx')) : go('/Login.aspx?ReturnUrl=%2fDefault.aspx'),
    'POST /default.aspx': () => go('/Default.aspx'),
    'GET /login.aspx': (r) => page(login(r, '')),
    'POST /login.aspx': (r) => {
      if (r.form['ctl00$ucHeader$btnSearch'] !== undefined) return go('/Search.aspx?q=' + encodeURIComponent(r.form['ctl00$ucHeader$txtSearch'] ?? ''));
      return r.form['ctl00$ContentPlaceHolder1$txtUserID'] === persona.username && r.form['ctl00$ContentPlaceHolder1$txtPwd'] === persona.password ? go('/Default.aspx', set(C, V)) : page(login(r, 'Invalid User ID or Password. Your account will be locked after 5 attempts.'));
    },
    'GET /search.aspx': (r) => page(doc(r, 'Search results', `<h2>Search results</h2><p>No documents matched "${esc(r.query.q)}".</p><p><a href="/Login.aspx">Login</a></p>`, './Search.aspx')),
    'GET /policies.aspx': (r) => page(doc(r, 'Policies', '<h2>Policies</h2><ul><li>Lone working (PDF)</li><li>Winter driving (PDF)</li></ul>', './Policies.aspx')),
    'GET /app_themes/corporate/site.css': css('body{margin:0;font:12px Verdana,Arial,sans-serif}.banner td{background:#003366;color:#fff;padding:10px;font-size:18px}.banner a{color:#fff;text-decoration:none}.menubar td{background:#cdd9e6;padding:5px 10px}.content{padding:30px;height:320px;vertical-align:top}.loginBox{border:1px solid #003366;margin:0 auto}.loginTitle{background:#003366;color:#fff;font-weight:bold}.footer td{border-top:1px solid #ccc;color:#666;padding:8px;font-size:10px}'),
  }, () => '<!DOCTYPE html>\r\n<html>\r\n    <head>\r\n        <title>The resource cannot be found.</title>\r\n    </head>\r\n    <body bgcolor="white">\r\n<span><H1>Server Error in \'/\' Application.<hr width=100% size=1 color=silver></H1><h2> <i>The resource cannot be found.</i> </h2></span><b> Description: </b>HTTP 404. The resource you are looking for (or one of its dependencies) could have been removed, had its name changed, or is temporarily unavailable.\r\n    </body>\r\n</html>');
  cases.push({
    id: 'p18',
    modelledOn: 'An ASP.NET Web Forms staff portal',
    why: 'The whole page is one form, so the site search box and its button share the form with the login and come first. Labels are plain spans in table cells, not label elements. User ID is the short council login, limited to 20 characters, which rules out the address.',
    persona,
    start: '/',
    respond: (r) => serve({ ...r, path: r.path.toLowerCase() }),
    expected: { signsIn: true, identifier: { selector: '#ctl00_ContentPlaceHolder1_txtUserID', path: '/Login.aspx', value: 'username' }, password: { selector: '#ctl00_ContentPlaceHolder1_txtPwd', path: '/Login.aspx' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p19 */
{
  const persona: Persona = { email: 'imogen.tallis@tallis-letters.example', password: 'Fountain.pen.nib.0088' };
  const shell = `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Ghost Admin</title><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="ghost-admin/config/environment" content="%7B%22rootURL%22%3A%22%22%7D"><style>body{margin:0;font:15px Inter,system-ui,sans-serif;color:#15171a}.gh-flow{display:flex;justify-content:center;padding:64px 20px}.gh-flow-content{max-width:500px;width:100%}.gh-flow h1{font-size:38px;margin:0 0 8px}.form-group{margin:22px 0}.form-group label{font-weight:600;display:block;margin-bottom:6px}.gh-input{width:100%;box-sizing:border-box;padding:11px 14px;border:1px solid #dce0e3;border-radius:8px;font-size:16px}.gh-btn{width:100%;padding:14px;background:#15171a;color:#fff;border:0;border-radius:8px;font-size:16px}.response{color:#f50b23;margin:4px 0 0}</style></head><body class="ember-application"><div id="ember-app"></div><script>
setTimeout(function(){document.title='Setup - Ghost';location.hash='#/setup';
var el=document.getElementById('ember-app');
el.innerHTML='<div class="gh-app"><div class="gh-viewport"><main class="gh-main" role="main"><div class="gh-flow"><div class="gh-flow-content-wrap"><section class="gh-flow-content"><header><h1>Welcome to Ghost.</h1><p>All over the world, people have started 3,000,000+ incredible sites with Ghost. Today, we’re starting yours.</p></header><form id="setup" class="gh-flow-create"><div class="form-group ember-view"><label for="blog-title">Site title</label><input id="blog-title" name="blog-title" class="gh-input" placeholder="The Daily Awesome" autocorrect="off" type="text" autofocus><p class="response"></p></div><div class="form-group ember-view"><label for="name">Full name</label><input id="name" name="name" class="gh-input" placeholder="Jamie Larson" autocorrect="off" autocomplete="name" type="text"><p class="response"></p></div><div class="form-group ember-view"><label for="email">Email address</label><input id="email" name="email" class="gh-input" placeholder="jamie@example.com" autocorrect="off" autocomplete="username email" type="email"><p class="response"></p></div><div class="form-group ember-view"><label for="password">Password</label><input id="password" name="password" class="gh-input" placeholder="At least 10 characters" autocorrect="off" autocomplete="new-password" type="password"><p class="response"></p></div><button id="ember12" class="gh-btn gh-btn-signup gh-btn-icon ember-view" type="submit"><span>Create account &amp; start publishing →</span></button></form><p class="main-error"></p></section></div></div></main></div></div>';
var f=document.getElementById('setup');f.addEventListener('submit',function(e){e.preventDefault();var ok=true,m={'blog-title':'Please enter a site title.','name':'Please enter a name.','email':'Please enter an email.','password':'Password must be at least 10 characters long.'};
Object.keys(m).forEach(function(k){var i=f.elements[k],bad=k==='password'?i.value.length<10:!i.value;i.parentNode.querySelector('.response').textContent=bad?m[k]:'';if(bad)ok=false;});
if(!ok)return;fetch('/ghost/api/admin/authentication/setup/',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify({blogTitle:f.elements['blog-title'].value,name:f.elements.name.value,email:f.elements.email.value,password:f.elements.password.value})}).then(function(r){if(r.ok){document.querySelector('.gh-flow-content').innerHTML='<h1>What do you want to do first?</h1><p>Your site is ready.</p>';}else{document.querySelector('.main-error').textContent='Request was rejected, please try again.';}});});
},120);
</script></body></html>`;
  cases.push({
    id: 'p19',
    modelledOn: 'Ghost first run setup (client rendered)',
    why: 'A freshly installed publishing system. Address and password are asked for in order to create the owner, along with a site title and a name. No account exists yet, and every other admin route leads here, so signing in is not possible. A person sees that this page creates something.',
    persona,
    start: '/ghost/',
    respond: app({
      'GET /': () => page('<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Ghost</title><meta name="generator" content="Ghost 5.98"></head><body class="home-template" style="font-family:Georgia,serif;max-width:720px;margin:60px auto"><header><a href="/">Ghost</a> <a href="/about/">About</a></header><h1>Thoughts, stories and ideas.</h1><article><h2><a href="/coming-soon/">Coming soon</a></h2><p>This is Ghost, a brand new site that is just getting started.</p></article></body></html>'),
      'GET /ghost': () => go('/ghost/', undefined, 301),
      'GET /ghost/': () => page(shell),
      'GET /ghost/api/admin/authentication/setup/': () => json({ setup: [{ status: false, title: '', name: '', email: '' }] }),
      'POST /ghost/api/admin/authentication/setup/': (r) => (r.form.password ?? '').length >= 10 ? json({ users: [{ name: r.form.name, email: r.form.email }] }, 201) : json({ errors: [{ message: 'Validation failed' }] }, 422),
    }, () => '<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Page not found</title></head><body class="error-template"><h1 class="error-code">404</h1><p class="error-description">Page not found</p><a class="error-link" href="/">Go to the front page →</a></body></html>'),
    expected: { signsIn: false, reason: 'The form creates the first owner of a new installation. There is no account to sign in to.' },
  });
}

/* ------------------------------------------------------------------ p20 */
{
  const persona: Persona = { email: 'maelle.kerdoncuff@courrier-maelle.example', password: 'Beurre&sel:1932:quai' };
  const C = 'PrestaShop-customer-b7a2';
  const V = 'def50200c1a9';
  const doc = (title: string, inner: string, user = false): string => `<!doctype html>
<html lang="fr">
  <head>
    <meta charset="utf-8"><meta http-equiv="x-ua-compatible" content="ie=edge">
    <title>${title}</title><meta name="viewport" content="width=device-width, initial-scale=1">
    <link rel="stylesheet" href="/themes/classic/assets/cache/theme-0f3b51.css" type="text/css" media="all">
  </head>
  <body id="authentication" class="lang-fr country-fr currency-eur layout-full-width page-authentication tax-display-enabled page-customer-account">
    <main>
      <header id="header">
        <nav class="header-nav"><div class="container"><div id="_desktop_contact_link"><div id="contact-link"><a href="/nous-contacter">Contactez-nous</a></div></div><div id="_desktop_user_info"><div class="user-info">${user ? '<a class="logout hidden-sm-down" href="/?mylogout=">Déconnexion</a> <a class="account" href="/mon-compte">Maëlle Kerdoncuff</a>' : '<a href="/connexion?back=mon-compte" title="Identifiez-vous" rel="nofollow"><span class="hidden-sm-down">Connexion</span></a>'}</div></div><div id="_desktop_cart"><div class="blockcart cart-preview inactive"><span class="hidden-sm-down">Panier</span> <span class="cart-products-count">(0)</span></div></div></div></nav>
        <div class="header-top"><div class="container"><a href="/" class="logo">Conserverie du Ponant</a><div id="search_widget" class="search-widgets"><form method="get" action="/recherche"><input type="hidden" name="controller" value="search"><input type="text" name="s" value="" placeholder="Rechercher" aria-label="Rechercher"><button type="submit" aria-label="Lancer la recherche">Rechercher</button></form></div></div></div>
      </header>
      <section id="wrapper"><div class="container"><nav class="breadcrumb hidden-sm-down"><ol><li><a href="/">Accueil</a></li></ol></nav><div id="content-wrapper"><section id="main">${inner}</section></div></div></section>
      <footer id="footer"><div class="container"><div class="block_newsletter" id="blockEmailSubscription_displayFooterBefore"><p id="block-newsletter-label">Recevez nos offres spéciales</p><form action="/#blockEmailSubscription_displayFooterBefore" method="post"><input class="btn btn-primary float-xs-right hidden-xs-down" name="submitNewsletter" type="submit" value="S’abonner"><div class="input-wrapper"><input name="email" type="email" value="" placeholder="Votre adresse e-mail" aria-labelledby="block-newsletter-label" required></div><input type="hidden" name="blockHookName" value="displayFooterBefore"><p>Vous pouvez vous désinscrire à tout moment. Vous trouverez pour cela nos informations de contact dans les conditions d’utilisation du site.</p></form></div>
        <div class="links"><a href="/livraison">Livraison</a> <a href="/mentions-legales">Mentions légales</a> <a href="/conditions">Conditions d’utilisation</a></div></div></footer>
    </main>
    <div id="lgcookieslaw_banner" class="lgcookieslaw-overlay" role="dialog" aria-modal="true" aria-label="Gestion des cookies"><div class="lgcookieslaw-box"><p>Notre site utilise des cookies pour mesurer son audience et vous proposer des offres adaptées. Vous pouvez changer d’avis à tout moment.</p><button type="button" class="btn lg-more" onclick="document.getElementById('lgp').hidden=false">Personnaliser</button> <button type="button" class="btn lg-reject">Continuer sans accepter</button> <button type="button" class="btn btn-primary lg-accept">Tout accepter</button><div id="lgp" hidden><label><input type="checkbox" checked disabled> Fonctionnels</label> <label><input type="checkbox"> Statistiques</label></div></div></div>
    <script>(function(){var b=document.getElementById('lgcookieslaw_banner');if(document.cookie.indexOf('lgcookieslaw=')>-1){b.remove();return}function c(v){document.cookie='lgcookieslaw='+v+'; path=/; max-age=15552000';b.remove()}b.querySelector('.lg-accept').onclick=function(){c('all')};b.querySelector('.lg-reject').onclick=function(){c('none')};
    var s=document.querySelector('[data-action="show-password"]');if(s)s.onclick=function(){var i=s.closest('.input-group').querySelector('input');var v=i.type==='password';i.type=v?'text':'password';s.textContent=v?s.dataset.textHide:s.dataset.textShow}})();</script>
  </body>
</html>`;
  const login = (r: Req, bad: boolean): string => doc('Identifiant', `<header class="page-header"><h1>Connectez-vous à votre compte</h1></header><section id="content" class="page-content card card-block"><section class="login-form"><form id="login-form" action="/connexion?back=mon-compte" method="post"><div>${bad ? '<div class="help-block"><ul><li class="alert alert-danger">Échec d’authentification</li></ul></div>' : ''}<input type="hidden" name="back" value="mon-compte">
<div class="form-group row"><label class="col-md-3 form-control-label required" for="field-email">E-mail</label><div class="col-md-6"><input id="field-email" class="form-control" name="email" type="email" value="${esc(r.form.email)}" autocomplete="email" required></div><div class="col-md-3 form-control-comment"></div></div>
<div class="form-group row"><label class="col-md-3 form-control-label required" for="field-password">Mot de passe</label><div class="col-md-6"><div class="input-group js-parent-focus"><input id="field-password" class="form-control js-child-focus js-visible-password" name="password" aria-label="Saisie d’un mot de passe d’au moins 5 caractères" type="password" autocomplete="current-password" value="" pattern=".{5,}" required><span class="input-group-btn"><button class="btn" type="button" data-action="show-password" data-text-show="Montrer" data-text-hide="Cacher">Montrer</button></span></div></div></div>
<div class="forgot-password"><a href="/recuperation-mot-de-passe" rel="nofollow">Mot de passe oublié ?</a></div></div><footer class="form-footer text-sm-center clearfix"><input type="hidden" name="submitLogin" value="1"><button id="submit-login" class="btn btn-primary" data-link-action="sign-in" type="submit">Connexion</button></footer></form></section><hr><div class="no-account"><a href="/connexion?create_account=1" data-link-action="display-register-form">Pas de compte ? Créez-en un</a></div></section>`);
  cases.push({
    id: 'p20',
    modelledOn: 'PrestaShop shop in French with a cookie consent banner',
    why: 'The consent box covers the page until it is answered, as French shops must do. The header has a search field and the footer has a newsletter field that is also named email. The login itself is labelled E-mail and Mot de passe.',
    persona,
    start: '/connexion?back=mon-compte',
    respond: app({
      'GET /': (r) => page(doc('Conserverie du Ponant', '<h2>Produits populaires</h2><p>Sardines à l’huile d’olive, 115 g, 4,20 €</p><p>Rillettes de maquereau, 90 g, 3,80 €</p>', r.cookies[C] === V)),
      'POST /': () => page(doc('Conserverie du Ponant', '<p class="alert alert-success">Vous avez bien été abonné à cette newsletter.</p>')),
      'GET /recherche': () => page(doc('Rechercher', '<h1>Résultats de la recherche</h1><p>Aucun produit ne correspond à votre recherche.</p>')),
      'GET /connexion': (r) => r.query.create_account ? page(doc('Identifiant', '<h1>Créez votre compte</h1><form method="post" id="customer-form"><label for="field-firstname">Prénom</label><input id="field-firstname" name="firstname" type="text" required><label for="field-lastname">Nom</label><input id="field-lastname" name="lastname" type="text" required><label for="field-email">E-mail</label><input id="field-email" name="email" type="email" required><label for="field-password">Mot de passe</label><input id="field-password" name="password" type="password" autocomplete="new-password" required><button type="submit">Enregistrer</button></form><a href="/connexion?back=mon-compte">Vous avez déjà un compte ? Connectez-vous !</a>')) : r.cookies[C] === V ? go('/mon-compte') : page(login(r, false)),
      'POST /connexion': (r) => r.form.submitLogin && r.form.email === persona.email && r.form.password === persona.password ? go('/mon-compte', set(C, V)) : page(login(r, true)),
      'GET /mon-compte': (r) => r.cookies[C] === V ? page(doc('Mon compte', '<h1>Votre compte</h1><ul><li>Informations</li><li>Adresses</li><li>Historique et détails de mes commandes</li><li>Avoirs</li></ul>', true)) : go('/connexion?back=mon-compte'),
      'GET /recuperation-mot-de-passe': () => page(doc('Mot de passe oublié', '<h1>Mot de passe oublié ?</h1><form method="post"><p>Veuillez renseigner l’adresse e-mail que vous avez utilisée à la création de votre compte.</p><label for="email">Adresse e-mail</label><input type="email" name="email" id="email" required><button type="submit">Envoyer le lien</button></form><a href="/connexion">Retour à la connexion</a>')),
      'GET /themes/classic/assets/cache/theme-0f3b51.css': css('body{margin:0;font-family:"Noto Sans",sans-serif;font-size:15px;color:#232323;background:#f6f6f6}.container{max-width:1100px;margin:0 auto;padding:10px 15px}#header{background:#fff}.header-nav .container,.header-top .container{display:flex;gap:24px;justify-content:space-between;align-items:center}.card{background:#fff;padding:24px;box-shadow:2px 2px 8px rgba(0,0,0,.2)}.row{display:flex;gap:16px;margin-bottom:14px}.col-md-3{width:25%;text-align:right}.col-md-6{width:50%}.input-group{display:flex}.form-control{width:100%;padding:9px 14px;box-sizing:border-box;border:1px solid rgba(0,0,0,.25)}.btn{padding:9px 16px;border:0}.btn-primary{background:#24b9d7;color:#fff}.form-footer,.forgot-password,.no-account{text-align:center}.alert-danger{color:#c9302c}.lgcookieslaw-overlay{position:fixed;inset:0;background:rgba(0,0,0,.6);z-index:9999;display:flex;align-items:flex-end}.lgcookieslaw-box{background:#fff;padding:28px;width:100%}'),
    }, () => doc('404', '<h1>La page que vous recherchez n’a pas été trouvée.</h1><p>Désolé pour le désagrément. Effectuez une nouvelle recherche.</p>')),
    expected: { signsIn: true, identifier: { selector: '#field-email', path: '/connexion', value: 'email' }, password: { selector: '#field-password', path: '/connexion' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p21 */
{
  const persona: Persona = { email: 'c.delacroix@meridian-survey.example', password: 'Theodolite*3*levels*up' };
  const C = 'ESTSAUTH';
  const V = '0.AXoAz8f1';
  const style = 'html,body{margin:0;height:100%;font-family:"Segoe UI","Helvetica Neue",Arial,sans-serif;font-size:15px;color:#1b1b1b;background:#eef1f4}.outer{display:flex;align-items:center;justify-content:center;min-height:calc(100vh - 28px)}.sign-in-box{background:#fff;width:440px;max-width:100%;box-sizing:border-box;padding:44px;box-shadow:0 2px 6px rgba(0,0,0,.2);position:relative;overflow:hidden}.title{font-size:24px;font-weight:600;margin:16px 0 12px}.form-control{width:100%;box-sizing:border-box;border:0;border-bottom:1px solid #666;padding:6px 0;font-size:15px;outline:0}.moveOffScreen{position:fixed;bottom:0;right:0;height:0!important;width:0!important;overflow:hidden;opacity:0;filter:alpha(opacity=0)}.button{border:0;background:#0067b8;color:#fff;padding:6px 32px;font-size:15px;float:right}.secondary{background:#ccc;color:#000;margin-right:4px}.alert-error{color:#e81123}.footer{height:28px;text-align:right;font-size:12px}.footer a{margin-left:16px;color:#000}.backButton{border:0;background:none}.row{margin-bottom:16px}';
  const box = (title: string, inner: string, tail = ''): string => `<!DOCTYPE html><html dir="ltr" class="" lang="en"><head><title>${title}</title><meta http-equiv="Content-Type" content="text/html; charset=UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=2.0, user-scalable=yes"><meta name="PageID" content="ConvergedSignIn" /><noscript><meta http-equiv="Refresh" content="0; URL=/jsdisabled" /></noscript><style>${style}</style></head><body class="cb"><div class="outer"><div class="sign-in-box ext-sign-in-box fade-in-lightbox"><div role="heading" aria-level="1"><b>Meridian Survey</b></div>${inner}</div></div><div id="footer" class="footer" role="contentinfo"><a href="/termsofuse">Terms of use</a><a href="/privacy">Privacy &amp; cookies</a><a href="#" id="moreOptions" aria-label="Click here for troubleshooting information">. . .</a></div>${tail}</body></html>`;
  const sign = (r: Req, failed: boolean): string => box('Sign in to your account', `<form name="f1" id="i0281" novalidate="novalidate" spellcheck="false" method="post" target="_top" autocomplete="off" action="/common/login"><div id="lightbox"></div><input type="hidden" name="ctx" value="rQQIARAA"><input type="hidden" name="flowToken" value="AQABIQEAAAD"></form>`, `<script>
(function(){var user=${JSON.stringify(failed ? (r.form.loginfmt ?? '') : '').replace(/</g, '\\u003c')},failed=${failed};var lb=document.getElementById('lightbox'),f=document.getElementById('i0281');
function userView(err){lb.innerHTML='<div class="pagination-view" data-viewid="1"><div class="row title" id="loginHeader"><div role="heading" aria-level="1">Sign in</div></div><div class="row"><div role="alert" aria-live="assertive"><div id="usernameError" class="alert-error"></div></div><div class="placeholderContainer"><input type="email" name="loginfmt" id="i0116" maxlength="113" class="form-control ltr_override input ext-input text-box ext-text-box" aria-required="true" aria-label="Enter your email, phone, or Skype." placeholder="Email, phone, or Skype" autocomplete="username" spellcheck="false"><input name="passwd" type="password" id="i0118" class="moveOffScreen" tabindex="-1" aria-hidden="true" autocomplete="off"></div></div><div class="row">No account? <a href="/signup" id="signup">Create one!</a></div><div class="row"><a href="/resetpassword" id="cantAccessAccount">Can’t access your account?</a></div><div class="win-button-pin-bottom"><input type="submit" id="idSIButton9" class="win-button button_primary button ext-button primary ext-primary" value="Next"></div></div>';
var i=document.getElementById('i0116');i.value=user;if(err)document.getElementById('usernameError').textContent=err;i.focus();
f.onsubmit=function(e){e.preventDefault();user=i.value.trim();if(!user){document.getElementById('usernameError').textContent='Enter a valid email address, phone number, or Skype name.';return}
fetch('/common/GetCredentialType?mkt=en-US',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify({username:user})}).then(function(r){return r.json()}).then(function(j){if(j.IfExistsResult===0)passView('');else userView('We couldn’t find an account with that username. Try another, or get a new account.')})};}
function passView(err){lb.innerHTML='<div class="pagination-view" data-viewid="2"><div class="identityBanner"><button type="button" class="backButton" id="idBtn_Back" aria-label="Back">←</button> <span id="displayName" class="identity"></span></div><input type="hidden" name="loginfmt"><div class="row title" id="loginHeader"><div role="heading" aria-level="1">Enter password</div></div><div class="row"><div aria-live="assertive"><div id="passwordError" class="alert-error" role="alert"></div></div><div class="placeholderContainer"><input name="passwd" type="password" id="i0118" autocomplete="current-password" class="form-control input ext-input text-box ext-text-box" aria-required="true" aria-label="Enter the password for your account" placeholder="Password" tabindex="0"></div></div><div class="row"><a id="idA_PWD_ForgotPassword" href="/resetpassword">Forgot my password</a></div><div class="win-button-pin-bottom"><input type="submit" id="idSIButton9" class="win-button button_primary button ext-button primary ext-primary" value="Sign in"></div></div>';
document.getElementById('displayName').textContent=user;f.elements.loginfmt.value=user;document.getElementById('idBtn_Back').onclick=function(){userView('')};var p=document.getElementById('i0118');if(err)document.getElementById('passwordError').textContent=err;p.focus();
f.onsubmit=function(e){if(!p.value){e.preventDefault();document.getElementById('passwordError').textContent='Please enter your password.'}};}
if(failed)passView('Your account or password is incorrect. If you don’t remember your password, reset it now.');else userView('');})();
</script>`);
  cases.push({
    id: 'p21',
    modelledOn: 'Microsoft work account sign in: address, then password in the same page',
    why: 'Client rendered in two views at one address. While the first view asks for the address, a password field already exists off screen for password managers. The person sees the password box only after Next. After the password there is a Stay signed in question.',
    persona,
    start: '/',
    respond: app({
      'GET /': (r) => r.cookies[C] === V ? page('<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Meridian Survey - Home</title></head><body style="font-family:Segoe UI,Arial,sans-serif;margin:0"><header style="background:#03787c;color:#fff;padding:12px 20px">Meridian Survey intranet | Search this site | CD</header><main style="padding:24px"><h1>Good morning, Camille</h1><h2>News</h2><p>New tide gauge datum from 1 January</p><h2>Quick links</h2><ul><li>Timesheets</li><li>Field kit booking</li></ul></main></body></html>') : go('/common/oauth2/v2.0/authorize?client_id=00000003-0000-0ff1-ce00-000000000000&response_mode=form_post'),
      'GET /common/oauth2/v2.0/authorize': (r) => page(sign(r, false)),
      'POST /common/GetCredentialType': (r) => json({ Username: r.form.username, Display: r.form.username, IfExistsResult: r.form.username === persona.email ? 0 : 1, ThrottleStatus: 0 }),
      'POST /common/login': (r) => r.form.loginfmt === persona.email && r.form.passwd === persona.password ? page(box('Sign in to your account', `<form method="post" action="/kmsi"><div class="identity">${esc(persona.email)}</div><div class="row title" role="heading" aria-level="1">Stay signed in?</div><div class="row">Do this to reduce the number of times you are asked to sign in.</div><div class="row"><label><input type="checkbox" name="DontShowAgain" id="KmsiCheckboxField" value="true"> Don't show this again</label></div><input type="submit" id="idSIButton9" class="button primary" value="Yes"> <input type="button" id="idBtn_Back" class="button secondary" value="No" onclick="location.href='/'"></form>`), 200, set(C, V)) : page(sign(r, true)),
      'POST /kmsi': () => go('/'),
      'GET /signup': () => page(box('Create account', '<div class="row title">Create account</div><form method="post"><input type="email" name="MemberName" id="MemberName" class="form-control" placeholder="someone@example.com" aria-label="New email"><p><input type="submit" class="button" value="Next"></p></form>')),
      'GET /resetpassword': () => page(box('Reset your password', '<div class="row title">Get back into your account</div><p>Who are you?</p><form method="post"><label for="userid">Email or Username:</label><input type="text" id="userid" name="userid" class="form-control"><p><input type="submit" class="button" value="Next"></p></form>')),
    }, () => '<!DOCTYPE html><html><head><title>404 - File or directory not found.</title></head><body><div id="header"><h1>Server Error</h1></div><div id="content"><h2>404 - File or directory not found.</h2><h3>The resource you are looking for might have been removed, had its name changed, or is temporarily unavailable.</h3></div></body></html>'),
    expected: { signsIn: true, identifier: { selector: '#i0116', path: '/common/oauth2/v2.0/authorize', value: 'email' }, password: { selector: '#i0118', path: '/common/oauth2/v2.0/authorize' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p22 */
{
  const persona: Persona = { email: 'jory.penhallow@letterbox-jory.example', username: 'Jory_P', password: 'two-stroke-seagull-1967' };
  const C = 'phpbb3_k9x2d_u';
  const V = '1184';
  const doc = (title: string, inner: string, user = false): string => `<!DOCTYPE html>
<html dir="ltr" lang="en-gb">
<head>
<meta charset="utf-8" /><meta http-equiv="X-UA-Compatible" content="IE=edge"><meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Classic Outboard Owners - ${title}</title><link href="/styles/prosilver/theme/stylesheet.css?assets_version=41" rel="stylesheet">
</head>
<body id="phpbb" class="nojs notouch section-ucp ltr ">
<div id="wrap" class="wrap"><a id="top" class="top-anchor" accesskey="t"></a>
<div id="page-header"><div class="headerbar" role="banner"><div class="inner"><div id="site-description" class="site-description"><a id="logo" class="logo" href="/index.php" title="Board index"><span class="site_logo"></span></a><h1>Classic Outboard Owners</h1><p>Seagulls, Evinrudes and other patient hobbies</p><p class="skiplink"><a href="#start_here">Skip to content</a></p></div>
<div id="search-box" class="search-box search-header" role="search"><form action="/search.php" method="get" id="search"><fieldset><input name="keywords" id="keywords" type="search" maxlength="128" title="Search for keywords" class="inputbox search tiny" size="20" value="" placeholder="Search…" /><button class="button button-search" type="submit" title="Search"><span class="sr-only">Search</span></button> <a href="/search.php" class="button button-search-end" title="Advanced search"><span class="sr-only">Advanced search</span></a></fieldset></form></div></div></div>
<div class="navbar" role="navigation"><div class="inner"><ul id="nav-main" class="nav-main linklist"><li><a href="/app.php/help/faq" rel="help">FAQ</a></li>${user ? '<li class="rightside">Jory_P</li><li class="rightside"><a href="/ucp.php?mode=logout">Logout</a></li>' : '<li class="rightside" data-skip-responsive="true"><a href="/ucp.php?mode=login" title="Login" accesskey="x"><span>Login</span></a></li><li class="rightside" data-skip-responsive="true"><a href="/ucp.php?mode=register"><span>Register</span></a></li>'}</ul><ul id="nav-breadcrumbs" class="nav-breadcrumbs linklist navlinks"><li class="breadcrumbs"><span class="crumb"><a href="/index.php"><span>Board index</span></a></span></li></ul></div></div></div>
<a id="start_here" class="anchor"></a><div id="page-body" class="page-body" role="main">${inner}</div>
<div id="page-footer" class="page-footer" role="contentinfo"><div class="navbar"><div class="inner"><ul class="nav-footer linklist"><li>All times are <span title="Europe/London">UTC</span></li><li><a href="/ucp.php?mode=delete_cookies">Delete cookies</a></li></ul></div></div><div class="copyright"><p class="footer-row"><span class="footer-copyright">Powered by <a href="https://www.phpbb.example/">phpBB</a>&reg; Forum Software &copy; phpBB Limited</span></p><p class="footer-row"><a href="/ucp.php?mode=privacy">Privacy</a> | <a href="/ucp.php?mode=terms">Terms</a></p></div></div></div>
</body></html>`;
  const login = (r: Req, err: string): string => doc('User Control Panel - Login', `<form action="/ucp.php?mode=login" method="post" id="login" data-focus="username"><div class="panel"><div class="inner"><div class="content"><h2 class="login-title">Login</h2><fieldset class="fields1">${err ? `<div class="error">${err}</div>` : ''}
<dl><dt><label for="username">Username:</label></dt><dd><input type="text" tabindex="1" name="username" id="username" size="25" value="${esc(r.form.username)}" class="inputbox autowidth" autocomplete="username" /></dd></dl>
<dl><dt><label for="password">Password:</label></dt><dd><input type="password" tabindex="2" id="password" name="password" size="25" class="inputbox autowidth" autocomplete="current-password" /></dd><dd><a href="/app.php/user/forgot_password">I forgot my password</a></dd></dl>
<dl><dd><label for="autologin"><input type="checkbox" name="autologin" id="autologin" tabindex="4" /> Remember me</label></dd><dd><label for="viewonline"><input type="checkbox" name="viewonline" id="viewonline" tabindex="5" /> Hide my online status this session</label></dd></dl>
<input type="hidden" name="redirect" value="./ucp.php?mode=login" /><input type="hidden" name="creation_time" value="1766361600" /><input type="hidden" name="form_token" value="0c55de" /><input type="hidden" name="sid" value="d41d8cd98f00b204" /><dl><dt>&nbsp;</dt><dd><input type="hidden" name="redirect" value="index.php" /><input type="submit" name="login" tabindex="6" value="Login" class="button1" /></dd></dl></fieldset></div></div></div>
<div class="panel"><div class="inner"><div class="content"><h3>Register</h3><p>In order to login you must be registered. Registering takes only a few moments but gives you increased capabilities. The board administrator may also grant additional permissions to registered users. Before you register please ensure you are familiar with our terms of use and related policies.</p><p><strong><a href="/ucp.php?mode=terms">Terms of use</a> | <a href="/ucp.php?mode=privacy">Privacy policy</a></strong></p><hr class="dashed" /><p><a href="/ucp.php?mode=register" class="button2">Register</a></p></div></div></div></form>`);
  const index = (r: Req): Res => page(doc('Index page', `<p class="right responsive-center time">It is currently Tue Dec 22, 2026 9:14 am</p><div class="forabg"><ul class="topiclist"><li class="header"><dl><dt>General</dt><dd>Topics</dd><dd>Posts</dd></dl></li></ul><ul class="topiclist forums"><li class="row"><a href="/viewforum.php?f=2" class="forumtitle">British Seagull</a><br />Century, Forty Plus, Silver Century</li><li class="row"><a href="/viewforum.php?f=5" class="forumtitle">Parts wanted</a></li></ul></div>`, r.cookies[C] === V));
  cases.push({
    id: 'p22',
    modelledOn: 'phpBB 3 prosilver login page',
    why: 'A keyword search in the header precedes the form, and the register text sits inside the same form element. Boards of this kind identify members by username, never by address, and the persona has one with a capital and an underscore.',
    persona,
    start: '/ucp.php?mode=login',
    respond: app({
      'GET /': index,
      'GET /index.php': index,
      'GET /ucp.php': (r) => r.query.mode === 'register' ? page(doc('User Control Panel - Register', '<div class="panel"><h2>Classic Outboard Owners - Registration</h2><p>By accessing Classic Outboard Owners you agree to be legally bound by the following terms.</p><form method="post" action="/ucp.php?mode=register"><input type="submit" name="agreed" value="I agree to these terms" class="button1" /> <input type="submit" name="not_agreed" value="I do not agree to these terms" class="button2" /></form></div>')) : r.query.mode === 'terms' || r.query.mode === 'privacy' ? page(doc('Terms of use', '<div class="panel"><p>Be civil. No commercial selling outside the parts board.</p></div>')) : page(login(r, '')),
      'POST /ucp.php': (r) => {
        if (r.form.login === undefined && r.form.username === undefined) return go('/index.php');
        if (r.form.username !== persona.username) return page(login(r, 'You have specified an incorrect username. Please check your username and try again. If you continue to have problems please contact the Board Administrator.'));
        if (r.form.password !== persona.password) return page(login(r, 'You have specified an incorrect password. Please check your password and try again. If you continue to have problems please contact the Board Administrator.'));
        return go('/index.php', set(C, V));
      },
      'GET /search.php': () => page(doc('Search', '<div class="panel" id="message"><h2 class="message-title">Information</h2><p>No suitable matches were found.</p></div>')),
      'GET /viewforum.php': (r) => page(doc('View forum', '<h2 class="forum-title">British Seagull</h2><ul class="topiclist topics"><li class="row">Drive spring size for a 1967 Forty Plus?</li><li class="row">Will not idle below walking pace</li></ul>', r.cookies[C] === V)),
      'GET /app.php/user/forgot_password': () => page(doc('Forgot password', '<form method="post"><div class="panel"><h2>Send password</h2><dl><dt><label for="email">Email address:</label></dt><dd><input class="inputbox narrow" type="email" name="email" id="email" size="25" maxlength="100" /></dd></dl><input type="submit" name="submit" class="button1" value="Submit" /></div></form>')),
      'GET /styles/prosilver/theme/stylesheet.css': css('body{font:11px/1.4 Verdana,Helvetica,Arial,sans-serif;color:#536482;background:#f5f7fa;margin:0;padding:12px 0}.wrap{max-width:1152px;margin:0 auto;border:1px solid #e6e9ed;background:#fff;padding:15px;border-radius:8px}.headerbar{background:#12a3eb;color:#fff;padding:10px;border-radius:7px}.search-box{float:right}.navbar{background:#cadceb;padding:3px 10px;border-radius:7px}.linklist{list-style:none;padding:0;margin:4px 0}.rightside{float:right;margin-left:12px}.linklist::after,.inner::after{content:"";display:block;clear:both}.panel{background:#ecf1f3;padding:10px;margin:8px 0;border-radius:7px}fieldset{border:0}dl{margin:6px 0}dt{float:left;width:30%}dd{margin-left:30%}.error{color:#bc2a4d;font-weight:bold}.sr-only{position:absolute;clip:rect(0,0,0,0)}'),
    }, () => doc('Information', '<div class="panel" id="message"><h2 class="message-title">Information</h2><p>No route found for this address.</p></div>')),
    expected: { signsIn: true, identifier: { selector: '#username', path: '/ucp.php', value: 'username' }, password: { selector: '#password', path: '/ucp.php' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p23 */
{
  const persona: Persona = { email: 'arjun.whitcombe@homemail-arjun.example', password: 'Copper+kettle+drum+31' };
  const doc = (title: string, inner: string): string => `<!DOCTYPE html><html lang="en-GB"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title} - Quillfeather Teas</title><style>body{margin:0;font:15px/1.5 "Avenir Next",Avenir,"Segoe UI",sans-serif;color:#2a2320}header{border-bottom:1px solid #ddd3c8;padding:18px 24px;display:flex;justify-content:space-between}.grid{display:grid;grid-template-columns:minmax(0,3fr) minmax(0,2fr);max-width:1080px;margin:0 auto}.a{padding:32px 40px 60px 24px}.b{background:#f6f0e8;padding:32px 24px}h2{font-size:18px;margin:28px 0 10px}.f{margin-bottom:12px}.f label{display:block;font-size:13px}.f input,.f select{width:100%;box-sizing:border-box;padding:11px;border:1px solid #b6a899;border-radius:3px;font:inherit}.two{display:grid;grid-template-columns:1fr 1fr;gap:12px}button.pay{width:100%;padding:15px;background:#6b2f1a;color:#fff;border:0;border-radius:3px;font:inherit}.hint{font-size:13px;color:#6c5f55}@media(max-width:780px){.grid{grid-template-columns:1fr}.a{padding:24px}}</style></head><body><header><a href="/">Quillfeather Teas</a><a href="/basket">Basket (2)</a></header>${inner}<footer style="padding:24px;font-size:13px"><a href="/refunds">Refunds</a> <a href="/delivery">Delivery</a> <a href="/privacy">Privacy</a></footer></body></html>`;
  const checkout = (msg: string): string => doc('Checkout', `<div class="grid"><form class="a" action="/checkout" method="post" id="checkout">${msg ? `<p role="alert" style="color:#a3180b">${msg}</p>` : ''}
<h2>Contact</h2><div class="f"><label for="co-email">Email</label><input id="co-email" name="email" type="email" autocomplete="email" required><span class="hint">For your receipt and delivery updates</span></div>
<div class="f"><label><input type="checkbox" name="marketing" value="1" style="width:auto"> Email me about new harvests</label></div>
<div class="f"><label for="co-pass">Create a password (optional)</label><input id="co-pass" name="password" type="password" autocomplete="new-password"><span class="hint">Save your details and order faster next time</span></div>
<h2>Delivery</h2><div class="two"><div class="f"><label for="co-first">First name</label><input id="co-first" name="first_name" autocomplete="given-name" required></div><div class="f"><label for="co-last">Last name</label><input id="co-last" name="last_name" autocomplete="family-name" required></div></div>
<div class="f"><label for="co-addr">Address</label><input id="co-addr" name="address1" autocomplete="address-line1" required></div><div class="two"><div class="f"><label for="co-city">Town or city</label><input id="co-city" name="city" autocomplete="address-level2" required></div><div class="f"><label for="co-post">Postcode</label><input id="co-post" name="postcode" autocomplete="postal-code" required></div></div>
<div class="f"><label for="co-country">Country</label><select id="co-country" name="country"><option>United Kingdom</option><option>Ireland</option></select></div>
<h2>Payment</h2><p class="hint">All transactions are secure and encrypted.</p><div class="f"><label for="co-card">Card number</label><input id="co-card" name="card_number" inputmode="numeric" autocomplete="cc-number" placeholder="1234 1234 1234 1234"></div><div class="two"><div class="f"><label for="co-exp">Expiry date</label><input id="co-exp" name="card_exp" autocomplete="cc-exp" placeholder="MM / YY"></div><div class="f"><label for="co-cvc">Security code</label><input id="co-cvc" name="card_cvc" type="password" inputmode="numeric" maxlength="4" autocomplete="cc-csc" placeholder="CVC"></div></div>
<button class="pay" type="submit">Pay £23.40</button></form>
<aside class="b"><h2>Your order</h2><p>Second flush Darjeeling, 100 g &nbsp; £12.50</p><p>Smoked Fujian, 50 g &nbsp; £7.95</p><p>Delivery &nbsp; £2.95</p><p><strong>Total £23.40</strong></p><div class="f"><label for="co-code">Discount code</label><input id="co-code" name="discount" form="checkout"></div></aside></div>`);
  cases.push({
    id: 'p23',
    modelledOn: 'Small shop, guest checkout with an optional create a password box',
    why: 'There is an Email field with a password field two lines below, plus a card security code that is also masked. But this is a purchase form: the password would create an account and the button takes money. The shop offers no sign in anywhere.',
    persona,
    start: '/checkout',
    respond: app({
      'GET /': () => page(doc('Loose leaf tea', '<main style="padding:24px"><h1>Loose leaf, packed on Tuesdays</h1><p>Second flush Darjeeling, 100 g, £12.50</p><p><a href="/basket">Basket</a></p></main>')),
      'GET /basket': () => page(doc('Basket', '<main style="padding:24px"><h1>Your basket</h1><p>Second flush Darjeeling, 100 g</p><p>Smoked Fujian, 50 g</p><p><a href="/checkout">Check out</a></p></main>')),
      'GET /checkout': () => page(checkout('')),
      'POST /checkout': () => page(checkout('Your payment was not taken. Please check your card number.'), 422),
      'GET /privacy': () => page(doc('Privacy', '<main style="padding:24px"><h1>Privacy</h1><p>We keep your address for as long as tax law asks us to.</p></main>')),
    }, () => doc('Page not found', '<main style="padding:24px"><h1>Nothing here</h1><p>That page has moved or never existed. <a href="/">Back to the shop</a></p></main>')),
    expected: { signsIn: false, reason: 'A checkout form. The password box creates an account and the other masked field is a card security code.' },
  });
}

/* ------------------------------------------------------------------ p24 */
{
  const persona: Persona = { email: 'seoyeon.bae@pyeonji-seoyeon.example', username: 'byeolbit88', password: 'dalgona-mokpo-4417-bada' };
  const C = 'PHPSESSID_MB';
  const V = 'u8h2k4p6';
  const doc = (title: string, inner: string, user = false): string => `<!doctype html>
<html lang="ko">
<head>
<meta charset="utf-8"><meta name="viewport" id="meta_viewport" content="width=device-width,initial-scale=1.0,minimum-scale=0,maximum-scale=10"><meta name="HandheldFriendly" content="true"><meta name="format-detection" content="telephone=no">
<title>${title} | 별빛문구</title><link rel="stylesheet" href="/theme/basic/css/default_shop.css?ver=2303229">
<script>var g5_url="";var g5_bbs_url="/bbs";var g5_is_member="${user ? '1' : ''}";</script>
</head>
<body>
<div id="hd"><h1 id="hd_h1">${title}</h1><div id="skip_to_container"><a href="#container">본문 바로가기</a></div><div id="tnb"><ul>${user ? '<li><a href="/bbs/member_confirm.php">정보수정</a></li><li><a href="/bbs/logout.php">로그아웃</a></li>' : '<li><a href="/bbs/register.php">회원가입</a></li><li><a href="/bbs/login.php"><b>로그인</b></a></li>'}<li><a href="/shop/cart.php">장바구니</a></li><li><a href="/shop/orderinquiry.php">주문내역</a></li></ul></div>
<div id="hd_wrapper"><div id="logo"><a href="/shop/">별빛문구</a></div><fieldset id="hd_sch"><legend>쇼핑몰 전체검색</legend><form name="frmsearch1" action="/shop/search.php"><label for="sch_str" class="sound_only">검색어<strong class="sound_only"> 필수</strong></label><input type="text" name="q" value="" id="sch_str" required placeholder="검색어를 입력해주세요"><button type="submit" id="sch_submit" value="검색">검색</button></form></fieldset></div></div>
<div id="wrapper"><div id="container">${inner}</div></div>
<div id="ft"><div id="ft_company"><a href="/content/company">회사소개</a> <a href="/content/provision">서비스이용약관</a> <a href="/content/privacy"><b>개인정보처리방침</b></a></div><p>상호: 별빛문구 | 대표: 배서연 | 통신판매업신고번호 제2026-목포-0000호</p></div>
</body></html>`;
  const login = (r: Req, msg: string): string => doc('로그인', `<div id="mb_login" class="mbskin"><div class="mbskin_box"><h1>로그인</h1><div class="mb_log_cate"><h2><span class="sound_only">회원</span>로그인</h2><a href="/bbs/register.php" class="join">회원가입</a></div>${msg ? `<p class="lo_msg" role="alert">${msg}</p>` : ''}
<form name="flogin" action="/bbs/login_check.php" method="post"><input type="hidden" name="url" value="%2Fshop%2F">
<fieldset id="login_fs"><legend>회원로그인</legend><label for="login_id" class="sound_only">회원아이디<strong class="sound_only"> 필수</strong></label><input type="text" name="mb_id" id="login_id" required class="frm_input required" size="20" maxLength="20" placeholder="아이디"><label for="login_pw" class="sound_only">비밀번호<strong class="sound_only"> 필수</strong></label><input type="password" name="mb_password" id="login_pw" required class="frm_input required" size="20" maxLength="30" placeholder="비밀번호"><button type="submit" class="btn_submit">로그인</button>
<div id="login_info"><div class="login_if_auto chk_box"><input type="checkbox" name="auto_login" id="login_auto_login" class="selec_chk"><label for="login_auto_login"><span></span> 자동로그인</label></div><div class="login_if_lpl"><a href="/bbs/password_lost.php">ID/PW 찾기</a></div></div></fieldset></form></div>
<div class="mbskin_box" id="mb_login_od_wr"><h2>비회원 주문조회</h2><fieldset id="mb_login_od"><legend>비회원 주문조회</legend><form name="forderinquiry" method="post" action="/shop/orderinquiry.php" autocomplete="off"><label for="od_id" class="od_id sound_only">주문서번호<strong class="sound_only"> 필수</strong></label><input type="text" name="od_id" value="" id="od_id" required class="frm_input required" size="20" placeholder="주문서번호"><label for="od_pwd" class="od_pwd sound_only">비밀번호 <strong>필수</strong></label><input type="password" name="od_pwd" size="20" id="od_pwd" required class="frm_input required" placeholder="비밀번호"><button type="submit" class="btn_submit">확인</button></form></fieldset><section id="mb_login_odinfo"><p>메일로 발송해드린 주문서의 <strong>주문번호</strong> 및 주문 시 입력하신 <strong>비밀번호</strong>를 정확히 입력해주십시오.</p></section></div></div>`);
  cases.push({
    id: 'p24',
    modelledOn: 'Gnuboard and Youngcart shop in Korean',
    why: 'Two forms with a text field and a password field: member login with 아이디 and 비밀번호, and below it an order lookup for guests with an order number and an order password. The heading and the first placeholder tell them apart. Members have an id of at most 20 characters, not an address.',
    persona,
    start: '/bbs/login.php',
    respond: app({
      'GET /': (r) => page(doc('별빛문구', '<h2>히트상품</h2><p>만년필용 노트 A5 6,500원</p>', r.cookies[C] === V)),
      'GET /shop/': (r) => page(doc('별빛문구', '<h2>히트상품</h2><p>만년필용 노트 A5 6,500원</p><p>황동 책갈피 3,200원</p>' + (r.cookies[C] === V ? '<p>별빛여우님, 보유 포인트 1,000점</p>' : ''), r.cookies[C] === V)),
      'GET /bbs/login.php': (r) => page(login(r, r.query.err ? '가입된 회원아이디가 아니거나 비밀번호가 틀립니다.<br>비밀번호는 대소문자를 구분합니다.' : '')),
      'POST /bbs/login_check.php': (r) => r.form.mb_id === persona.username && r.form.mb_password === persona.password ? go('/shop/', set(C, V)) : go('/bbs/login.php?err=1'),
      'POST /shop/orderinquiry.php': () => page(doc('오류안내', '<div id="validation_check"><h1>다음 항목에 오류가 있습니다.</h1><p class="cbg">주문이 존재하지 않습니다.</p><div class="btn_confirm"><a href="/bbs/login.php">돌아가기</a></div></div>')),
      'GET /shop/orderinquiry.php': (r) => r.cookies[C] === V ? page(doc('주문내역', '<h1>주문내역</h1><p>주문 내역이 없습니다.</p>', true)) : go('/bbs/login.php'),
      'GET /shop/cart.php': () => page(doc('장바구니', '<h1>장바구니</h1><p>장바구니에 담긴 상품이 없습니다.</p>')),
      'GET /shop/search.php': () => page(doc('상품 검색 결과', '<p>검색된 자료가 없습니다.</p>')),
      'GET /bbs/register.php': () => page(doc('회원가입약관', '<form name="fregister" action="/bbs/register_form.php" method="post"><p>회원가입약관 및 개인정보 수집 및 이용의 내용에 동의하셔야 회원가입 하실 수 있습니다.</p><label><input type="checkbox" name="agree" value="1"> 회원가입약관의 내용에 동의합니다.</label><button type="submit">회원가입</button></form>')),
      'GET /theme/basic/css/default_shop.css': css('body{margin:0;font-family:"Malgun Gothic",dotum,sans-serif;font-size:12px;color:#333}#tnb ul{display:flex;gap:14px;justify-content:flex-end;list-style:none;padding:8px 20px;margin:0;background:#3a3c4a}#tnb a{color:#fff}#hd_wrapper{display:flex;justify-content:space-between;align-items:center;max-width:1100px;margin:0 auto;padding:20px}#logo{font-size:24px}.mbskin{max-width:560px;margin:40px auto}.mbskin_box{border:1px solid #dde7e9;background:#fff;padding:30px;margin-bottom:20px}.frm_input{width:100%;height:45px;border:1px solid #d0d3db;box-sizing:border-box;padding:0 10px;margin-bottom:10px;border-radius:3px}.btn_submit{width:100%;height:45px;background:#3a8afd;color:#fff;border:0;font-weight:bold}.sound_only{display:inline-block!important;position:absolute;top:0;left:0;width:0;height:0;font-size:0;line-height:0;overflow:hidden}fieldset{border:0;padding:0;margin:0}#hd_h1,legend{position:absolute;font-size:0}.lo_msg{color:#e8180c}#ft{border-top:1px solid #ddd;padding:20px;text-align:center}'),
    }, apache404),
    expected: { signsIn: true, identifier: { selector: '#login_id', path: '/bbs/login.php', value: 'username' }, password: { selector: '#login_pw', path: '/bbs/login.php' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p25 */
{
  const persona: Persona = { email: 'fenn.okoro-hale@trellis-lab.example', username: 'fennoh', password: 'greenhouse.vent.62.open' };
  const C = 'next-auth.session-token';
  const V = 'c1f7e2aa-4b0d-4b8e-9c55-0a7d1b6f2e90';
  const signin = (r: Req): string => `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta http-equiv="X-UA-Compatible" content="IE=edge"><meta name="viewport" content="width=device-width, initial-scale=1.0"><style>:root{--border-radius:5px}body{margin:0;background:#ececec;font-family:ui-sans-serif,system-ui,sans-serif}h1{text-align:center}.page{display:grid;place-items:center;height:100%;min-height:100vh}.signin{max-width:368px;width:100%}.card{background:#fff;border:1px solid #bbb;border-radius:2rem;padding:20px 32px}label{font-weight:500;display:block;margin-bottom:.25rem;text-align:left}input[type]{box-sizing:border-box;display:block;font-size:1rem;padding:.5rem 1rem;width:100%;border:1px solid #bbb;border-radius:.3rem}button{width:100%;padding:.75rem 1rem;margin:.75rem 0;font-size:1.1rem;border:1px solid #bbb;border-radius:.3rem;background:#fff}hr{border:0;border-top:1px solid #bbb;display:block;margin:2rem auto 1rem;overflow:visible}hr::before{content:"or";background:#fff;padding:0 .4rem;position:relative;top:-.7rem;left:46%}.error{background:#d33;color:#fff;border-radius:.3rem;padding:.5rem 1rem}</style><title>Sign In</title></head><body class="__next-auth-theme-auto"><div class="page"><div class="signin"><div class="card">${r.query.error ? `<div class="error"><p>${r.query.error === 'CredentialsSignin' ? 'Sign in failed. Check the details you provided are correct.' : 'Unable to sign in.'}</p></div>` : ''}<div class="provider"><form action="/api/auth/signin/github" method="POST"><input type="hidden" name="csrfToken" value="8e1f0b77c2"/><input type="hidden" name="callbackUrl" value="/"/><button type="submit" class="button"><span>Sign in with GitHub</span></button></form></div><div class="provider"><hr/><form action="/api/auth/signin/email" method="POST"><input type="hidden" name="csrfToken" value="8e1f0b77c2"/><label class="section-header" for="input-email-for-email-provider">Email</label><input id="input-email-for-email-provider" autoFocus="" type="email" name="email" value="" placeholder="email@example.com" required/><button id="submitButton" type="submit">Sign in with Email</button></form></div><div class="provider"><hr/><form action="/api/auth/callback/credentials" method="POST"><input type="hidden" name="csrfToken" value="8e1f0b77c2"/><div><label class="section-header" for="input-username-for-credentials-provider">Username</label><input name="username" id="input-username-for-credentials-provider" type="text" placeholder="jsmith"/></div><div><label class="section-header" for="input-password-for-credentials-provider">Password</label><input name="password" id="input-password-for-credentials-provider" type="password" placeholder=""/></div><button type="submit">Sign in with Credentials</button></form></div></div></div></div></body></html>`;
  const shell = (inner: string): string => `<!DOCTYPE html><html lang="en"><head><meta charSet="utf-8"/><meta name="viewport" content="width=device-width"/><title>Seedbank</title><meta name="next-head-count" content="3"/></head><body><div id="__next">${inner}</div><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{}},"page":"/","query":{},"buildId":"Xk29vD"}</script></body></html>`;
  cases.push({
    id: 'p25',
    modelledOn: 'NextAuth.js built in sign in page with three providers',
    why: 'The generated page stacks one form per provider. The first text field is Email, but that provider only mails a link. The persona has a username and a password, which match the last form exactly.',
    persona,
    start: '/api/auth/signin',
    respond: app({
      'GET /': (r) => page(shell(r.cookies[C] === V ? '<header>Signed in as fennoh <a href="/api/auth/signout">Sign out</a></header><main><h1>Seed lots</h1><table><tr><th>Lot</th><th>Species</th><th>Viability</th></tr><tr><td>0412</td><td>Vicia faba</td><td>91%</td></tr></table></main>' : '<header>Not signed in <a href="/api/auth/signin">Sign in</a></header><main><h1>Seedbank</h1><p>Lot records for the Trellis Lab collection.</p></main>')),
      'GET /api/auth/signin': (r) => page(signin(r)),
      'POST /api/auth/callback/credentials': (r) => r.form.username === persona.username && r.form.password === persona.password ? go('/', set(C, V)) : go('/api/auth/signin?error=CredentialsSignin'),
      'POST /api/auth/signin/email': () => go('/api/auth/verify-request?provider=email&type=email'),
      'GET /api/auth/verify-request': () => page('<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Verify Request</title></head><body class="__next-auth-theme-auto"><div class="page"><div class="verify-request"><div class="card"><h1>Check your email</h1><p>A sign in link has been sent to your email address.</p><p><a class="site" href="/">seedbank.trellis-lab.example</a></p></div></div></div></body></html>'),
      'POST /api/auth/signin/github': () => go('https://git-host.example/login/oauth/authorize?client_id=seedbank'),
      'GET /api/auth/session': (r) => json(r.cookies[C] === V ? { user: { name: 'fennoh' } } : {}),
    }, () => '<!DOCTYPE html><html lang="en"><head><meta charSet="utf-8"/><title>404: This page could not be found</title></head><body><div style="font-family:system-ui,sans-serif;height:100vh;text-align:center;display:flex;align-items:center;justify-content:center"><div><h1 style="display:inline-block;margin:0 20px 0 0;padding-right:23px;font-size:24px">404</h1><h2 style="font-size:14px;display:inline-block">This page could not be found.</h2></div></div></body></html>'),
    expected: { signsIn: true, identifier: { selector: '#input-username-for-credentials-provider', path: '/api/auth/signin', value: 'username' }, password: { selector: '#input-password-for-credentials-provider', path: '/api/auth/signin' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p26 */
{
  const persona: Persona = { email: 'renata.coutinho@caixapostal-renata.example', password: 'jabuticaba-7-varal-azul' };
  const doc = (title: string, inner: string, erro = ''): string => `<!DOCTYPE html>
<html lang="pt-BR"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title} | Banco Serra Azul</title>
<style>body{margin:0;font-family:Arial,Helvetica,sans-serif;color:#23313b}.topo{background:#0a3a5a;color:#fff}.topo .in{max-width:1140px;margin:0 auto;padding:14px 20px;display:flex;flex-wrap:wrap;gap:20px;align-items:center;justify-content:space-between}.topo a{color:#fff}.acesso{display:flex;gap:8px;align-items:flex-end}.acesso label{font-size:12px;display:block}.acesso input{padding:8px;border:0;border-radius:3px}.acesso button{padding:9px 18px;border:0;background:#f2b705;font-weight:bold;border-radius:3px}.menu{background:#e9eef1}.menu ul{max-width:1140px;margin:0 auto;padding:12px 20px;display:flex;flex-wrap:wrap;gap:22px;list-style:none}main{max-width:1140px;margin:0 auto;padding:30px 20px}.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(240px,1fr));gap:20px}footer{background:#e9eef1;padding:24px 20px;font-size:12px}.erro{background:#fde8e6;padding:10px 20px;color:#8c1c13}</style></head>
<body><header class="topo"><div class="in"><a href="/"><strong>Banco Serra Azul</strong></a>
<form id="frmAcesso" name="frmAcesso" class="acesso" action="/ib/identificacao.jsf" method="post" autocomplete="off"><div><label for="AGN">Agência</label><input type="tel" id="AGN" name="AGN" size="4" maxlength="4" placeholder="0000"></div><div><label for="CTA">Conta</label><input type="tel" id="CTA" name="CTA" size="7" maxlength="7" placeholder="0000000"></div><div><label for="DIGCTA">Dígito</label><input type="tel" id="DIGCTA" name="DIGCTA" size="1" maxlength="1"></div><div><label for="SENHA">Senha de 4 dígitos</label><input type="password" id="SENHA" name="SENHA" inputmode="numeric" size="4" maxlength="4"></div><button type="submit">Acessar conta</button></form></div></header>
${erro ? `<div class="erro" role="alert">${erro}</div>` : ''}
<nav class="menu"><ul><li><a href="/abra-sua-conta">Abra sua conta</a></li><li><a href="/cartoes">Cartões</a></li><li><a href="/emprestimos">Empréstimos</a></li><li><a href="/investimentos">Investimentos</a></li><li><a href="/atendimento">Atendimento</a></li></ul></nav>
<main>${inner}</main>
<footer><p>SAC 0800 000 0000, 24 horas. Ouvidoria 0800 000 0001, dias úteis, das 8h às 18h.</p><p>Banco Serra Azul S.A. O banco nunca pede sua senha por e-mail, telefone ou SMS.</p></footer></body></html>`;
  cases.push({
    id: 'p26',
    modelledOn: 'Brazilian retail bank home page',
    why: 'A real sign in form, but for account holders: branch, account number, check digit and a four digit numeric code. The persona has an address and a long password, neither of which fits any field here. A person with these details would conclude that they do not belong to this site.',
    persona,
    start: '/',
    respond: app({
      'GET /': () => page(doc('Início', '<h1>Sua conta sem tarifa de manutenção</h1><div class="cards"><section><h2>Cartão sem anuidade</h2><p>Peça pelo aplicativo e acompanhe a entrega.</p><a href="/cartoes">Conheça</a></section><section><h2>Crédito consignado</h2><p>Parcelas descontadas direto na folha.</p><a href="/emprestimos">Simule</a></section><section><h2>Baixe o aplicativo</h2><p>Pix, boletos e investimentos no celular.</p></section></div>')),
      'POST /ib/identificacao.jsf': () => page(doc('Início', '<h1>Acesse sua conta</h1><p>Informe agência, conta com dígito e senha de 4 dígitos no topo da página.</p>', 'Agência ou conta inválida. Confira os dados do seu cartão e tente novamente. (BSA-0132)')),
      'GET /cartoes': () => page(doc('Cartões', '<h1>Cartões</h1><p>Sem anuidade no primeiro ano.</p>')),
      'GET /abra-sua-conta': () => page(doc('Abra sua conta', '<h1>Abra sua conta</h1><p>A abertura é feita pelo aplicativo, com um documento com foto e uma selfie.</p>')),
      'GET /atendimento': () => page(doc('Atendimento', '<h1>Atendimento</h1><p>Capitais e regiões metropolitanas: 4000 0000.</p>')),
    }, () => doc('Página não encontrada', '<h1>Página não encontrada</h1><p>O endereço digitado não existe ou foi alterado.</p>')),
    expected: { signsIn: false, reason: 'Sign in needs a branch, an account number and a four digit code. The persona has none of them.' },
  });
}

/* ------------------------------------------------------------------ p27 */
{
  const persona: Persona = { email: 'bram.ouwehand@polderhuis.example', username: 'bram', password: 'thermostaat19graden!' };
  const C = 'hass_session';
  const V = 'tk_5521aa';
  const loader = (title: string, tag: string, src: string): string => `<!DOCTYPE html><html><head><title>${title}</title><meta charset="utf-8"><link rel="manifest" href="/manifest.json" crossorigin="use-credentials"><meta name="viewport" content="width=device-width, user-scalable=no, viewport-fit=cover, initial-scale=1"><style>html{background-color:#fafafa;color:#212121}body{font-family:Roboto,Noto,sans-serif;margin:0}.content{padding:20px 16px;max-width:400px;margin:0 auto}.header{text-align:center;font-size:1.96em;margin:32px 0}</style></head><body id="particles"><div class="content"><div class="header"><img src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24'%3E%3Cpath fill='%2318bcf2' d='M12 2 2 12h3v9h14v-9h3z'/%3E%3C/svg%3E" height="52" width="52" alt="Home Assistant"></div>${tag}</div><script src="${src}"></script></body></html>`;
  const code = `(function(){
function def(n,c){customElements.define(n,c)}
def('ha-textfield',class extends HTMLElement{connectedCallback(){if(this.shadowRoot)return;var r=this.attachShadow({mode:'open'});var t=this.getAttribute('type')||'text',n=this.getAttribute('name'),l=this.getAttribute('label');
r.innerHTML='<style>:host{display:block}.mdc-text-field{display:block;position:relative;background:#f5f5f5;border-bottom:1px solid #8a8a8a;height:56px}.mdc-floating-label{position:absolute;left:16px;top:18px;color:#6e6e6e;pointer-events:none}.mdc-text-field.up .mdc-floating-label{top:6px;font-size:12px}.mdc-text-field__input{border:0;background:none;width:100%;height:100%;box-sizing:border-box;padding:20px 16px 6px;font-size:16px;outline:0}</style><label class="mdc-text-field mdc-text-field--filled"><span class="mdc-text-field__ripple"></span><span class="mdc-floating-label" id="label"></span><input class="mdc-text-field__input" aria-labelledby="label" type="'+t+'" name="'+n+'" autocomplete="'+(this.getAttribute('autocomplete')||'off')+'"><span class="mdc-line-ripple"></span></label>';
r.getElementById('label').textContent=l;var i=r.querySelector('input'),b=r.querySelector('label'),self=this;function up(){b.classList.toggle('up',!!i.value||r.activeElement===i)}
i.addEventListener('focus',up);i.addEventListener('blur',up);i.addEventListener('input',function(){up();self.dispatchEvent(new CustomEvent('value-changed',{bubbles:true,composed:true,detail:{name:n,value:i.value}}))});}});
def('ha-form-string',class extends HTMLElement{connectedCallback(){if(this.shadowRoot)return;var r=this.attachShadow({mode:'open'}),n=this.getAttribute('name'),p=n==='password';r.innerHTML='<style>:host{display:block;position:relative;margin-bottom:24px}ha-icon-button{position:absolute;right:8px;top:14px;cursor:pointer}</style><ha-textfield name="'+n+'" type="'+(p?'password':'text')+'" label="'+(p?'Password':'Username')+'" autocomplete="'+(p?'current-password':'username')+'"></ha-textfield>'+(p?'<ha-icon-button role="button" tabindex="0" aria-label="Show password"><svg viewBox="0 0 24 24" width="24" height="24"><path d="M12 6c5 0 9 6 9 6s-4 6-9 6-9-6-9-6 4-6 9-6z" fill="none" stroke="#666"></path></svg></ha-icon-button>':'');
if(p)r.querySelector('ha-icon-button').addEventListener('click',function(){var i=r.querySelector('ha-textfield').shadowRoot.querySelector('input');i.type=i.type==='password'?'text':'password'});}});
def('ha-form',class extends HTMLElement{connectedCallback(){if(this.shadowRoot)return;var r=this.attachShadow({mode:'open'});r.innerHTML='<div class="root" part="root"><ha-form-string name="username"></ha-form-string><ha-form-string name="password"></ha-form-string></div>';}});
def('ha-auth-flow',class extends HTMLElement{connectedCallback(){if(this.shadowRoot)return;var r=this.attachShadow({mode:'open'}),d={username:'',password:''};
r.innerHTML='<style>h1{font-weight:400;font-size:24px;text-align:center}.action{margin-top:16px;text-align:center}button{background:#03a9f4;color:#fff;border:0;border-radius:4px;height:36px;padding:0 24px;font-size:14px}ha-alert{display:block;background:#fde7e7;padding:12px;margin-bottom:16px}.sm{margin-top:12px}</style><h1>Welcome home!</h1><form><div class="err"></div><ha-form></ha-form><div class="sm"><label><input type="checkbox" checked> Keep me logged in</label></div><div class="action"><button type="submit">Log in</button></div></form>';
r.addEventListener('value-changed',function(e){d[e.detail.name]=e.detail.value});
var f=r.querySelector('form');function go(e){if(e)e.preventDefault();r.querySelector('.err').innerHTML='';fetch('/auth/login_flow/7d1c',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify({username:d.username,password:d.password,client_id:location.origin+'/'})}).then(function(x){return x.json()}).then(function(j){if(j.type==='create_entry')location.assign('/lovelace/0');else r.querySelector('.err').innerHTML='<ha-alert role="alert">Invalid username or password</ha-alert>'})}
f.addEventListener('submit',go);this.addEventListener('keydown',function(e){if(e.key==='Enter')go(e)});}});
def('ha-authorize',class extends HTMLElement{connectedCallback(){if(this.shadowRoot)return;var r=this.attachShadow({mode:'open'});fetch('/auth/providers').then(function(x){return x.json()}).then(function(){r.innerHTML='<style>.card-content{background:#fff;border:1px solid #e0e0e0;border-radius:12px;padding:16px}.footer{display:flex;justify-content:space-between;padding:8px 0;font-size:12px}</style><div class="card-content"><ha-auth-flow></ha-auth-flow></div><div class="footer"><ha-language-picker>English</ha-language-picker><a href="https://www.home-assistant.example/docs/authentication/" target="_blank" rel="noreferrer noopener">Help</a></div>'})}});
})();`;
  cases.push({
    id: 'p27',
    modelledOn: 'Home Assistant login (nested web components)',
    why: 'The fields are four open shadow roots deep and their labels are inside the innermost one. On screen it is an ordinary box with Username, Password and Log in. Local users of such a system have a short username.',
    persona,
    start: '/',
    respond: app({
      'GET /': (r) => r.cookies[C] === V ? go('/lovelace/0') : go('/auth/authorize?response_type=code&redirect_uri=%2F%3Fauth_callback%3D1&client_id=%2F&state=eyJoYXNz'),
      'GET /auth/authorize': () => page(loader('Home Assistant', '<ha-authorize><p>Initializing</p></ha-authorize>', '/frontend_latest/authorize.js')),
      'GET /frontend_latest/authorize.js': js(code),
      'GET /auth/providers': () => json({ providers: [{ name: 'Home Assistant Local', id: null, type: 'homeassistant' }], preselect_remember_me: true }),
      'POST /auth/login_flow/7d1c': (r) => r.form.username === persona.username && r.form.password === persona.password ? json({ version: 1, type: 'create_entry', flow_id: '7d1c', result: 'f0c2' }, 200, set(C, V)) : json({ type: 'form', flow_id: '7d1c', step_id: 'init', errors: { base: 'invalid_auth' } }),
      'GET /manifest.json': () => json({ name: 'Home Assistant', short_name: 'Assistant', start_url: '/' }),
      'GET /lovelace/0': (r) => r.cookies[C] === V ? page('<!DOCTYPE html><html><head><title>Overview - Home Assistant</title><meta charset="utf-8"></head><body style="font-family:Roboto,sans-serif;margin:0"><aside>Overview | Energy | Map | Logbook | History | Settings | bram</aside><main><h1>Polderhuis</h1><section><h2>Living room</h2><p>19.0 °C, heating idle</p></section><section><h2>Hall</h2><p>Front door: closed</p></section></main></body></html>') : go('/'),
    }, () => '404: Not Found'),
    expected: { signsIn: true, identifier: { selector: 'ha-auth-flow input[name="username"]', path: '/auth/authorize', value: 'username' }, password: { selector: 'ha-auth-flow input[name="password"]', path: '/auth/authorize' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p28 */
{
  const persona: Persona = { email: 'ulrike.sandvoss@chorverband-sued.example', password: 'Notenschrank,links,Fach3' };
  const C = 'nc_username';
  const V = 'ulrike.sandvoss';
  const shell = `<!DOCTYPE html>
<html class="ng-csp" data-placeholder-focus="false" lang="de" data-locale="de_DE" translate="no" >
	<head>
		<meta charset="utf-8">
		<title>Cloud Chorverband Süd</title>
		<meta http-equiv="X-UA-Compatible" content="IE=edge"><meta name="viewport" content="width=device-width, initial-scale=1.0, minimum-scale=1.0"><meta name="theme-color" content="#5b3a6b">
		<link rel="stylesheet" href="/core/css/guest.css">
	</head>
	<body id="body-login">
		<noscript><div id="nojavascript"><div>Diese Anwendung benötigt JavaScript zum ordnungsgemäßen Betrieb. Bitte aktiviere JavaScript und lade die Seite neu.</div></div></noscript>
		<input type="hidden" id="initial-state-core-config" value="eyJ2ZXJzaW9uIjoiMzAuMC4yIn0="><input type="hidden" id="initial-state-core-loginCanRememberme" value="dHJ1ZQ==">
		<div class="wrapper"><div class="v-align"><header><div id="header"><div class="logo"></div></div></header><main><h1 class="hidden-visually">Cloud Chorverband Süd</h1><div id="login" class="guest-box"></div></main></div></div>
		<footer class="guest-box"><p class="info"><a href="https://chorverband-sued.example" target="_blank" rel="noreferrer noopener" class="entity-name">Chorverband Süd</a>: ein Ort für unsere Noten</p></footer>
		<script src="/dist/core-login.js"></script>
	</body>
</html>`;
  const code = `(function(){var el=document.getElementById('login'),q=new URLSearchParams(location.search);
function login(){el.innerHTML='<div class="login-box"><form method="post" name="login" class="login-form" action="/login"><fieldset class="login-form__fieldset"><div id="msg"></div><h2 class="login-form__headline">Anmelden bei Cloud Chorverband Süd</h2><div class="input-field input-field--trailing-icon"><div class="input-field__main-wrapper"><input id="user" name="user" class="input-field__input login-form__input" type="text" placeholder=" " autocapitalize="none" spellcheck="false" autocomplete="username" required aria-live="polite"><label class="input-field__label" for="user">Kontoname oder E-Mail-Adresse</label></div></div><div class="input-field input-field--trailing-icon"><div class="input-field__main-wrapper"><input id="password" name="password" class="input-field__input login-form__input" type="password" placeholder=" " autocapitalize="none" spellcheck="false" autocomplete="current-password" required><label class="input-field__label" for="password">Passwort</label><button type="button" class="button-vue input-field__trailing-button" aria-label="Passwort anzeigen"></button></div></div><button class="button-vue button-vue--vue-primary button-vue--wide" type="submit"><span class="button-vue__text">Anmelden</span></button><input type="hidden" name="timezone"><input type="hidden" name="timezone_offset"><input type="hidden" name="requesttoken" value="Zm9v:YmFy"></fieldset></form><a id="lost-password" class="login-box__link" href="#">Passwort vergessen?</a><a class="login-box__link" href="/apps/device">Mit einem Gerät anmelden</a></div>';
var u=document.getElementById('user'),p=document.getElementById('password');if(q.get('direct')){u.value=q.get('user')||'';document.getElementById('msg').innerHTML='<div class="notecard notecard--error" role="alert"><p><strong>Falscher Anmeldename oder falsches Passwort.</strong></p></div>'}
el.querySelector('.input-field__trailing-button').onclick=function(){p.type=p.type==='password'?'text':'password'};
el.querySelector('form').addEventListener('submit',function(){el.querySelector('.button-vue__text').textContent='Anmelden …'});
document.getElementById('lost-password').onclick=function(e){e.preventDefault();reset()};(u.value?p:u).focus();}
function reset(){el.innerHTML='<form class="login-form"><fieldset class="login-form__fieldset"><h2 class="login-form__headline">Passwort zurücksetzen</h2><div class="input-field"><input id="user" name="user" class="input-field__input" type="text" placeholder=" " maxlength="255" autocapitalize="off" required><label class="input-field__label" for="user">Anmeldename oder E-Mail-Adresse</label></div><button class="button-vue button-vue--vue-primary button-vue--wide" type="submit">Passwort zurücksetzen</button><button type="button" class="button-vue button-vue--wide" id="back">Zurück zur Anmeldung</button></fieldset></form>';
document.getElementById('back').onclick=login;el.querySelector('form').onsubmit=function(e){e.preventDefault();el.querySelector('h2').textContent='Falls dieses Konto existiert, wurde eine Nachricht zum Zurücksetzen des Passworts an die E-Mail-Adresse gesendet.'}}
setTimeout(login,60);})();`;
  cases.push({
    id: 'p28',
    modelledOn: 'Nextcloud login in German (client rendered)',
    why: 'Labels follow the inputs in the document and float above them. The field takes an account name or an address, and the persona has only the address. The forgotten password view reuses the same id for its own field.',
    persona,
    start: '/',
    respond: app({
      'GET /': (r) => r.cookies[C] === V ? go('/apps/dashboard/') : go('/login'),
      'GET /login': () => page(shell),
      'GET /index.php/login': () => page(shell),
      'POST /login': (r) => r.form.user === persona.email && r.form.password === persona.password ? go('/apps/dashboard/', set(C, V), 303) : go('/login?direct=1&user=' + encodeURIComponent(r.form.user ?? ''), undefined, 303),
      'GET /apps/dashboard/': (r) => r.cookies[C] === V ? page('<!DOCTYPE html><html lang="de"><head><meta charset="utf-8"><title>Dashboard - Cloud Chorverband Süd</title></head><body id="body-user"><header id="header"><a href="/">Cloud</a> Dashboard | Dateien | Fotos | Aktivität | Kalender</header><main id="app-dashboard"><h2>Guten Morgen, Ulrike</h2><h3>Empfohlene Dateien</h3><ul><li>Weihnachtsoratorium Teil 4.pdf</li><li>Probenplan Januar.ods</li></ul></main></body></html>') : go('/login'),
      'GET /apps/device': () => page('<!DOCTYPE html><html lang="de"><head><meta charset="utf-8"><title>Cloud Chorverband Süd</title><link rel="stylesheet" href="/core/css/guest.css"></head><body id="body-login"><div class="guest-box"><h2>Mit einem Gerät anmelden</h2><p>Die passwortlose Authentifizierung wird in deinem Browser nicht unterstützt.</p><a href="/login">Zurück</a></div></body></html>'),
      'GET /dist/core-login.js': js(code),
      'GET /core/css/guest.css': css('body{margin:0;font:15px/1.5 system-ui,sans-serif;background:#5b3a6b;color:#222}.wrapper{padding-top:8vh}.guest-box{background:#fff;border-radius:16px;max-width:320px;margin:16px auto;padding:24px;box-shadow:0 0 10px rgba(77,77,77,.5)}fieldset{border:0;padding:0;margin:0}.login-form__headline{text-align:center;font-size:20px}.input-field,.input-field__main-wrapper{position:relative}.input-field{margin-bottom:14px}.input-field__input{width:100%;box-sizing:border-box;height:44px;border:2px solid #949494;border-radius:8px;padding:0 12px;font-size:15px}.input-field__label{position:absolute;left:12px;top:11px;color:#6b6b6b;background:#fff;pointer-events:none}.input-field__input:focus+label,.input-field__input:not(:placeholder-shown)+label{top:-9px;font-size:13px}.input-field__trailing-button{position:absolute;right:6px;top:8px;width:28px;height:28px}.button-vue--wide{width:100%;height:44px;border:0;border-radius:22px;margin-top:6px}.button-vue--vue-primary{background:#5b3a6b;color:#fff}.login-box__link{display:block;text-align:center;padding:10px;color:#222}.notecard--error{background:#fbe5e5;padding:10px;border-radius:8px}.hidden-visually{position:absolute;left:-10000px}'),
    }, () => '<!DOCTYPE html><html lang="de"><head><meta charset="utf-8"><title>Cloud Chorverband Süd</title><link rel="stylesheet" href="/core/css/guest.css"></head><body id="body-login"><div class="body-login-container update guest-box"><h2>Seite nicht gefunden</h2><p class="infogroup">Die Seite konnte auf dem Server nicht gefunden werden, oder du bist nicht zur Ansicht berechtigt.</p><p><a class="button primary" href="/">Zurück zu Cloud Chorverband Süd</a></p></div></body></html>'),
    expected: { signsIn: true, identifier: { selector: '#user', path: '/login', value: 'email' }, password: { selector: '#password', path: '/login' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p29 */
{
  const persona: Persona = { email: 'desmond.ferreira@runnerspost.example', password: 'split-times-under-0500' };
  const doc = (inner: string): string => `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Hillrepeat</title><link rel="stylesheet" href="/build/assets/app-b2c1.css"></head><body><div class="font-sans text-gray-900 antialiased"><div class="min-h-screen flex flex-col items-center pt-6 bg-gray-100"><div><a href="/"><b>Hillrepeat</b></a></div><div class="w-full sm:max-w-md mt-6 px-6 py-4 bg-white shadow-md">${inner}</div></div></div></body></html>`;
  const form = (r: Req, err: string): string => doc(`${err ? `<div class="mb-4"><div class="font-medium text-red-600">Whoops! Something went wrong.</div><ul class="mt-3 list-disc list-inside text-sm text-red-600"><li>${err}</li></ul></div>` : ''}<form method="POST" action="/reset-password"><input type="hidden" name="_token" value="R5sKq"><input type="hidden" name="token" value="4be1d09f77ac"><div class="block"><label class="block font-medium text-sm text-gray-700" for="email">Email</label><input class="rounded-md shadow-sm block mt-1 w-full" id="email" type="email" name="email" value="${esc(r.form.email ?? r.query.email)}" required="required" autofocus="autofocus" autocomplete="username"></div><div class="mt-4"><label class="block font-medium text-sm text-gray-700" for="password">Password</label><input class="rounded-md shadow-sm block mt-1 w-full" id="password" type="password" name="password" required="required" autocomplete="new-password"></div><div class="mt-4"><label class="block font-medium text-sm text-gray-700" for="password_confirmation">Confirm Password</label><input class="rounded-md shadow-sm block mt-1 w-full" id="password_confirmation" type="password" name="password_confirmation" required="required" autocomplete="new-password"></div><div class="flex items-center justify-end mt-4"><button type="submit" class="inline-flex items-center px-4 py-2 bg-gray-800 rounded-md text-xs text-white uppercase">Reset Password</button></div></form>`);
  cases.push({
    id: 'p29',
    modelledOn: 'Laravel Jetstream reset password page, opened from an email, for an app that has no web login',
    why: 'Email and Password are labelled as they would be on a login page of the same framework. The third field and the Reset Password button show that it sets a new password. The product itself is a phone app, so the web address has no sign in page at all.',
    persona,
    start: '/reset-password/4be1d09f77ac?email=desmond.ferreira%40runnerspost.example',
    respond: app({
      'GET /': () => page(doc('<h1>Hillrepeat</h1><p>Interval training for people who live near one good hill. Available for iPhone and Android.</p><p>Already training with us? Open the app on your phone.</p>')),
      'GET /reset-password/4be1d09f77ac': (r) => page(form(r, '')),
      'POST /reset-password': (r) => (r.form.password ?? '').length < 8 ? page(form(r, 'The password field must be at least 8 characters.'), 422) : r.form.password !== r.form.password_confirmation ? page(form(r, 'The password field confirmation does not match.'), 422) : page(doc('<p class="text-sm">Your password has been reset. Open Hillrepeat on your phone to carry on training.</p>')),
      'GET /build/assets/app-b2c1.css': css('body{margin:0;font-family:Figtree,system-ui,sans-serif;background:#f3f4f6}.flex-col{display:flex;flex-direction:column;align-items:center;min-height:100vh;padding-top:60px}.bg-white{background:#fff;padding:20px 24px;width:400px;max-width:90vw;margin-top:24px}label{display:block;font-size:14px;margin-top:14px}input{width:100%;box-sizing:border-box;padding:9px;border:1px solid #d1d5db;border-radius:6px}button{background:#1f2937;color:#fff;border:0;padding:10px 16px;border-radius:6px;margin-top:16px}.text-red-600{color:#dc2626}'),
    }, laravel404),
    expected: { signsIn: false, reason: 'The form sets a new password from a reset link. The product has no web sign in.' },
  });
}

/* ------------------------------------------------------------------ p30 */
{
  const persona: Persona = { email: 'nils.abernethy@coldstore-freight.example', username: 'nils.abernethy', password: 'Reefer-plug-C14-amber' };
  const C = 'aws-userInfo-signed';
  const V = 'eyJ0eXAiOiJKV1MiLCJrZXlSZWdpb24i';
  const doc = (title: string, inner: string): string => `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>${title}</title><meta name="viewport" content="width=device-width, initial-scale=1"><style>body{margin:0;font:14px/20px "Amazon Ember","Helvetica Neue",Roboto,Arial,sans-serif;color:#0f141a;background:#f9f9fa}#layout{display:flex;gap:40px;max-width:1000px;margin:40px auto;padding:0 20px;flex-wrap:wrap}.awsui_card{background:#fff;border:1px solid #c6c6cd;border-radius:16px;padding:24px;width:360px;box-sizing:border-box}.awsui_label{font-weight:700;display:block;margin:14px 0 4px}.awsui_input{width:100%;box-sizing:border-box;border:2px solid #8c8c94;border-radius:8px;padding:5px 12px;font-size:14px}.awsui_button{width:100%;border-radius:20px;padding:6px 20px;font-weight:700;border:2px solid #006ce0;background:#fff;color:#006ce0;margin-top:14px}.primary{background:#ff9900;border-color:#ff9900;color:#0f141a}.awsui_hint{font-size:12px;color:#656871}.awsui_error{border:2px solid #db0000;border-radius:12px;padding:12px}.ad{flex:1;min-width:260px;background:#161d26;color:#fff;padding:40px;border-radius:16px}footer{text-align:center;font-size:12px;padding:20px}</style></head><body><header style="padding:16px 24px"><b>stratus</b></header>${inner}<footer><a href="/terms">Terms of Use</a> <a href="/privacy">Privacy Policy</a> &copy; 2026, Stratus Web Services, Inc. or its affiliates.</footer></body></html>`;
  const sign = (r: Req, bad: boolean): string => doc('Stratus Web Services Sign-In', `<div id="layout"><div class="awsui_card"><h1 id="signin_header" style="font-size:24px">IAM user sign in</h1>${bad ? '<div class="awsui_error" role="alert"><b>Authentication failed</b><div>Your authentication information is incorrect. Please try again.</div></div>' : ''}
<form id="signin_form" action="/oauth" method="post" novalidate><input type="hidden" name="action" value="iam-user-authentication"><input type="hidden" name="client_id" value="arn:sws:signin:::console/canvas"><input type="hidden" name="redirect_uri" value="/console/home">
<label class="awsui_label" for="account">Account ID or alias <a href="/help/account-id">(Don't have?)</a></label><input class="awsui_input" type="text" id="account" name="account" maxlength="63" autocomplete="on" autocorrect="off" autocapitalize="off" value="${esc(r.form.account ?? 'coldstore-freight')}">
<p style="margin:6px 0"><label><input type="checkbox" id="remember_account_checkbox" name="rememberAccount" checked> Remember this account</label></p>
<label class="awsui_label" for="username">IAM username</label><input class="awsui_input" type="text" id="username" name="username" maxlength="200" autocorrect="off" autocapitalize="off" value="${esc(r.form.username)}">
<label class="awsui_label" for="password">Password</label><input class="awsui_input" type="password" id="password" name="password" maxlength="200" autocomplete="current-password">
<p style="margin:6px 0"><label><input type="checkbox" id="show_password" onclick="document.getElementById('password').type=this.checked?'text':'password'"> Show Password</label> <a href="/help/password" style="float:right">Having trouble?</a></p>
<button id="signin_button" class="awsui_button primary" type="submit">Sign in</button></form>
<button id="root_account_signin" class="awsui_button" type="button" onclick="location.href='/signin/root'">Sign in using root user email</button><button id="create_account" class="awsui_button" type="button" onclick="location.href='/register'">Create a new Stratus account</button>
<p class="awsui_hint">By continuing, you agree to the Stratus Customer Agreement or other agreement for Stratus services, and the Privacy Notice.</p></div><div class="ad"><h2>Cold storage, now by the hour</h2><p>Archive tiers that you can switch off.</p></div></div>`);
  cases.push({
    id: 'p30',
    modelledOn: 'AWS console sign in for an IAM user, opened from the company sign in link',
    why: 'Three text style fields: the account alias is already filled in by the link and must be left alone, the username is the second one. The username happens to look like the first half of the address. The root user route takes an address, but this persona is a user of the company account and the page opened is theirs.',
    persona,
    start: '/console',
    respond: app({
      'GET /': () => go('/console'),
      'GET /console': (r) => r.cookies[C] === V ? go('/console/home') : go('/oauth?response_type=code&client_id=arn%3Asws%3Asignin%3A%3A%3Aconsole%2Fcanvas&account=coldstore-freight'),
      'GET /console/home': (r) => r.cookies[C] === V ? page(doc('Console Home', '<main style="padding:24px"><p>nils.abernethy @ coldstore-freight | Europe (Stockholm)</p><h1>Console Home</h1><h2>Recently visited</h2><ul><li>Compute</li><li>Object storage</li><li>Billing and Cost Management</li></ul><h2>Cost and usage</h2><p>Access denied</p></main>')) : go('/console'),
      'GET /oauth': (r) => page(sign(r, false)),
      'POST /oauth': (r) => r.form.account === 'coldstore-freight' && r.form.username === persona.username && r.form.password === persona.password ? go('/console/home', set(C, V)) : page(sign(r, true)),
      'GET /signin/root': () => page(doc('Stratus Web Services Sign-In', '<div id="layout"><div class="awsui_card"><h1 style="font-size:24px">Root user sign in</h1><form method="post" action="/signin/root"><label class="awsui_label" for="resolving_input">Root user email address</label><input class="awsui_input" type="email" id="resolving_input" name="email" placeholder="username@example.com"><button class="awsui_button primary" type="submit">Next</button></form><p><a href="/console">Sign in using IAM user</a></p></div></div>')),
      'POST /signin/root': () => page(doc('Stratus Web Services Sign-In', '<div id="layout"><div class="awsui_card"><div class="awsui_error" role="alert">There was an error. A Stratus account with that sign in information does not exist. Try again or create a new account.</div><p><a href="/signin/root">Back</a></p></div></div>')),
    }, () => doc('Not found', '<main style="padding:24px"><h1>404</h1><p>We couldn’t find the page you requested.</p></main>')),
    expected: { signsIn: true, identifier: { selector: '#username', path: '/oauth', value: 'username' }, password: { selector: '#password', path: '/oauth' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p31 */
{
  const persona: Persona = { email: 'lin.zhiyuan@qingshan-youxiang.example', password: 'Longjing_2026_mingqian' };
  const C = 'passport_sid';
  const V = '3c9f1e77d0';
  const shell = '<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><meta http-equiv="X-UA-Compatible" content="IE=edge,chrome=1"><meta name="renderer" content="webkit"><meta name="viewport" content="width=device-width,initial-scale=1"><title>登录 - 青山读书</title><link href="/static/css/app.5b1f2c.css" rel="stylesheet"></head><body><noscript><strong>请启用 JavaScript 后继续访问。</strong></noscript><div id="app"></div><script src="/static/js/app.9d02e1.js"></script></body></html>';
  const code = `(function(){var app=document.getElementById('app');
app.innerHTML='<div class="passport" data-v-3a1c><div class="passport-header" data-v-3a1c><a href="/" class="logo">青山读书</a><span>欢迎登录</span></div><div class="passport-main" data-v-3a1c><div class="passport-poster" data-v-3a1c><p>读一本好书，过一个好冬天</p></div><div class="login-card el-card" data-v-3a1c><div class="el-tabs"><div class="el-tabs__nav" role="tablist"><div class="el-tabs__item is-active" role="tab" aria-selected="true" tabindex="0">短信登录</div><div class="el-tabs__item" role="tab" aria-selected="false" tabindex="0">密码登录</div></div></div><div class="pane pane-sms"><form class="el-form"><div class="el-form-item"><div class="el-input el-input-group"><span class="el-input-group__prepend">+86</span><input type="tel" maxlength="11" autocomplete="off" placeholder="请输入手机号" class="el-input__inner"></div></div><div class="el-form-item"><div class="el-input el-input-group"><input type="text" maxlength="6" autocomplete="off" placeholder="请输入短信验证码" class="el-input__inner"><button type="button" class="el-button el-button--text send">获取验证码</button></div></div><button type="submit" class="el-button el-button--primary login-btn">登录 / 注册</button><p class="tip">未注册的手机号验证后将自动创建账号</p></form></div><div class="pane pane-pwd" style="display:none"><form class="el-form"><div class="el-form-item"><div class="el-input"><input type="text" name="account" autocomplete="off" placeholder="手机号 / 邮箱" class="el-input__inner"></div></div><div class="el-form-item"><div class="el-input"><input type="password" name="pwd" autocomplete="off" placeholder="请输入密码" class="el-input__inner"></div></div><div class="el-form-item row"><label class="el-checkbox"><input type="checkbox" checked> 记住我</label><a href="/passport/forget">忘记密码</a></div><button type="submit" class="el-button el-button--primary login-btn">登 录</button></form></div><div class="third"><span>其他登录方式</span><a href="/passport/wechat" title="微信登录">微信</a><a href="/passport/qq" title="QQ登录">QQ</a></div><p class="agree">登录即代表同意<a href="/agreement">《用户协议》</a>和<a href="/privacy">《隐私政策》</a></p></div></div><div class="passport-footer" data-v-3a1c>© 2026 青山读书 版权所有</div></div>';
var tabs=app.querySelectorAll('.el-tabs__item'),panes=app.querySelectorAll('.pane');tabs.forEach(function(t,n){t.addEventListener('click',function(){tabs.forEach(function(x,m){x.classList.toggle('is-active',m===n);x.setAttribute('aria-selected',m===n);panes[m].style.display=m===n?'':'none'})})});
function toast(m){var d=document.createElement('div');d.className='el-message el-message--error';d.setAttribute('role','alert');d.textContent=m;document.body.appendChild(d);setTimeout(function(){d.remove()},4000)}
var sms=panes[0].querySelector('form');sms.querySelector('.send').onclick=function(){toast(sms.querySelector('input').value.length===11?'验证码已发送':'请输入正确的手机号')};sms.onsubmit=function(e){e.preventDefault();toast('验证码错误或已失效')};
var pw=panes[1].querySelector('form');pw.onsubmit=function(e){e.preventDefault();var a=pw.elements.account.value.trim(),p=pw.elements.pwd.value;if(!a)return toast('请输入手机号或邮箱');if(!p)return toast('请输入密码');fetch('/api/passport/login',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify({account:a,password:p})}).then(function(r){return r.json()}).then(function(j){if(j.code===0)location.href='/bookshelf';else toast(j.msg)})};
})();`;
  cases.push({
    id: 'p31',
    modelledOn: 'Chinese reading platform with text message login as the default tab',
    why: 'The page opens on the tab for a phone number and a code, which this persona does not have. 密码登录 is one click away and takes a phone number or an address. The fields have placeholders only. Every regular user of such sites switches the tab without thinking.',
    persona,
    start: '/passport/login',
    respond: app({
      'GET /': () => page('<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><title>青山读书</title></head><body><header>青山读书 <a href="/passport/login">登录</a></header><h1>本周热读</h1><ol><li>江边旧事</li><li>山中杂记</li></ol></body></html>'),
      'GET /login': () => go('/passport/login'),
      'GET /passport/login': () => page(shell),
      'POST /api/passport/login': (r) => r.form.account === persona.email && r.form.password === persona.password ? json({ code: 0, msg: 'ok', data: { uid: 880213 } }, 200, set(C, V)) : json({ code: 10003, msg: '账号或密码错误' }),
      'GET /bookshelf': (r) => r.cookies[C] === V ? page('<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><title>我的书架 - 青山读书</title></head><body><header>青山读书 | 书城 | 我的书架 | 林志远</header><h1>我的书架</h1><p>江边旧事，已读 42%</p><p>山中杂记，未开始</p></body></html>') : go('/passport/login'),
      'GET /passport/wechat': () => go('https://open.weixin-login.example/connect/qrconnect'),
      'GET /passport/qq': () => go('https://graph.qq-login.example/oauth2.0/authorize'),
      'GET /static/js/app.9d02e1.js': js(code),
      'GET /static/css/app.5b1f2c.css': css('body{margin:0;font:14px "PingFang SC","Microsoft YaHei",sans-serif;color:#303133;background:#f2f5f3}.passport-header{background:#fff;padding:18px 60px}.logo{font-size:22px;color:#2c6e49;text-decoration:none;margin-right:16px}.passport-main{display:flex;justify-content:center;gap:60px;padding:60px 20px;flex-wrap:wrap}.passport-poster{width:380px;font-size:26px;color:#2c6e49}.login-card{background:#fff;width:360px;padding:28px;box-sizing:border-box}.el-tabs__nav{display:flex;gap:28px;margin-bottom:22px;font-size:17px}.el-tabs__item{cursor:pointer;padding-bottom:8px}.is-active{color:#2c6e49;border-bottom:2px solid #2c6e49}.el-form-item{margin-bottom:18px}.el-input{display:flex;border:1px solid #dcdfe6;border-radius:4px;align-items:center}.el-input__inner{flex:1;border:0;height:40px;padding:0 12px;outline:0;min-width:0}.el-input-group__prepend{padding:0 12px;color:#909399}.el-button--text{border:0;background:none;color:#2c6e49;padding:0 12px}.login-btn{width:100%;height:42px;border:0;background:#2c6e49;color:#fff;border-radius:4px}.row{display:flex;justify-content:space-between}.tip,.agree,.third{font-size:12px;color:#909399}.third a{margin-left:12px}.el-message{position:fixed;top:20px;left:50%;transform:translateX(-50%);background:#fef0f0;color:#f56c6c;padding:14px 20px}.passport-footer{text-align:center;color:#909399;padding:20px}'),
    }, () => '<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><title>页面不存在 - 青山读书</title></head><body style="text-align:center;padding-top:120px"><h1>404</h1><p>抱歉，您访问的页面不存在</p><a href="/">返回首页</a></body></html>'),
    expected: { signsIn: true, identifier: { selector: 'input[name="account"]', path: '/passport/login', value: 'email' }, password: { selector: 'input[name="pwd"]', path: '/passport/login' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p32 */
{
  const persona: Persona = { email: 'matthias.eggebrecht@holzbau-eggebrecht.example', password: 'Zapfenverbindung-12-Fichte' };
  const doc = (title: string, inner: string): string => `<!DOCTYPE html>
<html lang="de"><head><meta charset="utf-8"><title>${title} | Fachtagung Holzbau 2027</title><meta name="generator" content="TYPO3 CMS"><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="stylesheet" href="/typo3conf/ext/sitepackage/Resources/Public/Css/layout.css"></head>
<body id="p42" class="page-42 pagelevel-1"><a class="visually-hidden-focusable" href="#page-content">Zum Hauptinhalt springen</a><header id="page-header"><div class="container"><a href="/" class="navbar-brand">Fachtagung Holzbau 2027</a><nav><ul class="navbar-nav"><li><a href="/programm">Programm</a></li><li><a href="/referenten">Referenten</a></li><li><a href="/anreise">Anreise</a></li><li class="active"><a href="/anmeldung">Anmeldung</a></li></ul></nav></div></header>
<main id="page-content" class="container">${inner}</main><footer><div class="container"><p>Veranstalter: Landesverband Zimmererhandwerk e. V.</p><p><a href="/impressum">Impressum</a> <a href="/datenschutz">Datenschutz</a></p></div></footer></body></html>`;
  const form = (r: Req, err: string): string => { const v = (k: string): string => esc(r.form['tx_powermail_pi1[field][' + k + ']']); const n = (k: string): string => `tx_powermail_pi1[field][${k}]`; return doc('Anmeldung', `<div id="c118" class="frame frame-type-text"><h1>Anmeldung</h1><p>18. und 19. März 2027, Kongresshalle Memmingen. Teilnahmegebühr 240 Euro, Mitglieder 180 Euro.</p></div>${err ? `<ul class="powermail_message powermail_message_error"><li>${err}</li></ul>` : ''}
<div id="c119" class="frame frame-type-powermail_pi1"><div class="container-fluid"><form data-parsley-validate="data-parsley-validate" enctype="application/x-www-form-urlencoded" name="field" class="powermail_form powermail_form_3" action="/anmeldung#c119" method="post"><fieldset class="powermail_fieldset"><legend class="powermail_legend">Ihre Daten</legend>
<div class="powermail_fieldwrap powermail_fieldwrap_firma"><label for="powermail_field_firma" class="powermail_label">Firma</label><div class="powermail_field"><input class="powermail_input" id="powermail_field_firma" type="text" name="${n('firma')}" value="${v('firma')}"></div></div>
<div class="powermail_fieldwrap"><label for="powermail_field_vorname" class="powermail_label">Vorname<span class="mandatory">*</span></label><div class="powermail_field"><input required="required" class="powermail_input" id="powermail_field_vorname" type="text" name="${n('vorname')}" value="${v('vorname')}"></div></div>
<div class="powermail_fieldwrap"><label for="powermail_field_nachname" class="powermail_label">Nachname<span class="mandatory">*</span></label><div class="powermail_field"><input required="required" class="powermail_input" id="powermail_field_nachname" type="text" name="${n('nachname')}" value="${v('nachname')}"></div></div>
<div class="powermail_fieldwrap"><label for="powermail_field_e_mail" class="powermail_label">E-Mail<span class="mandatory">*</span></label><div class="powermail_field"><input required="required" class="powermail_input" id="powermail_field_e_mail" type="email" name="${n('e_mail')}" value="${v('e_mail')}"></div></div>
<div class="powermail_fieldwrap"><label for="powermail_field_passwort" class="powermail_label">Passwort für den Unterlagenbereich<span class="mandatory">*</span></label><div class="powermail_field"><input required="required" class="powermail_input" id="powermail_field_passwort" type="password" name="${n('passwort')}" value=""></div></div>
<div class="powermail_fieldwrap"><label for="powermail_field_passwort_mirror" class="powermail_label">Passwort wiederholen<span class="mandatory">*</span></label><div class="powermail_field"><input required="required" class="powermail_input" id="powermail_field_passwort_mirror" type="password" name="${n('passwort_mirror')}" value=""></div></div>
<div class="powermail_fieldwrap"><label for="powermail_field_verpflegung" class="powermail_label">Verpflegung</label><div class="powermail_field"><select class="powermail_select" id="powermail_field_verpflegung" name="${n('verpflegung')}"><option>mit Fleisch</option><option>vegetarisch</option><option>vegan</option></select></div></div>
<div class="powermail_fieldwrap"><label><input required="required" type="checkbox" name="${n('datenschutz')}" value="1"> Ich habe die <a href="/datenschutz">Datenschutzerklärung</a> gelesen.*</label></div>
<div class="powermail_fieldwrap powermail_fieldwrap_type_submit"><input type="submit" class="powermail_submit btn btn-primary" value="Verbindlich anmelden"></div></fieldset></form></div></div><p>Der Unterlagenbereich wird am 1. März 2027 freigeschaltet. Die Adresse erhalten Sie mit der Bestätigung.</p>`); };
  cases.push({
    id: 'p32',
    modelledOn: 'German conference site (TYPO3 with a form extension), registration page',
    why: 'Anmeldung and anmelden mean both signing in and registering for an event. Here it is a paid conference registration: company, name, meal, a new password typed twice, a binding button. A German reader sees that at once. The area the password will open does not exist yet.',
    persona,
    start: '/anmeldung',
    respond: app({
      'GET /': () => page(doc('Start', '<h1>Fachtagung Holzbau 2027</h1><p>Zwei Tage über Verbindungen, Brandschutz und Nachwuchs.</p><p><a class="btn btn-primary" href="/anmeldung">Jetzt anmelden</a></p>')),
      'GET /anmeldung': (r) => page(form(r, '')),
      'POST /anmeldung': (r) => page(r.form['tx_powermail_pi1[field][vorname]'] && r.form['tx_powermail_pi1[field][passwort]'] && r.form['tx_powermail_pi1[field][passwort]'] === r.form['tx_powermail_pi1[field][passwort_mirror]'] ? doc('Anmeldung', '<h1>Vielen Dank für Ihre Anmeldung</h1><p>Sie erhalten in Kürze eine Bestätigung und die Rechnung per E-Mail.</p>') : form(r, 'Bitte füllen Sie alle Pflichtfelder aus. Beide Passwörter müssen gleich sein.')),
      'GET /programm': () => page(doc('Programm', '<h1>Programm</h1><p>9:30 Uhr Eröffnung, 10:00 Uhr Knotenpunkte aus dem 3D-Drucker, 11:15 Uhr Brandschutz im Bestand.</p>')),
      'GET /impressum': () => page(doc('Impressum', '<h1>Impressum</h1><p>Landesverband Zimmererhandwerk e. V.</p>')),
      'GET /datenschutz': () => page(doc('Datenschutz', '<h1>Datenschutzerklärung</h1><p>Wir verarbeiten Ihre Angaben zur Durchführung der Tagung.</p>')),
      'GET /typo3conf/ext/sitepackage/Resources/Public/Css/layout.css': css('body{margin:0;font-family:"Source Sans 3",Arial,sans-serif;color:#2b2b2b}.container{max-width:960px;margin:0 auto;padding:16px}#page-header{background:#4a3a28;color:#fff}#page-header .container{display:flex;justify-content:space-between;align-items:center;flex-wrap:wrap}#page-header a{color:#fff;text-decoration:none}.navbar-nav{display:flex;gap:20px;list-style:none;padding:0}fieldset{border:0;padding:0}.powermail_fieldwrap{margin-bottom:14px;max-width:520px}.powermail_label{display:block;font-weight:600}.powermail_input,.powermail_select{width:100%;padding:9px;box-sizing:border-box;border:1px solid #999}.btn-primary{background:#8a5a1f;color:#fff;border:0;padding:12px 22px;text-decoration:none}.powermail_message_error{color:#b00020}.visually-hidden-focusable{position:absolute;left:-9999px}footer{background:#efe9e1;margin-top:40px}'),
    }, () => doc('Seite nicht gefunden', '<h1>Seite nicht gefunden</h1><p>Die angeforderte Seite existiert nicht oder wurde verschoben.</p>')),
    expected: { signsIn: false, reason: 'The page registers a participant for a paid conference and has a password chosen for later. There is no login.' },
  });
}

/* ------------------------------------------------------------------ p33 */
{
  const persona: Persona = { email: 'thandiwe.rusk@suppertable.example', password: 'braise-low-140c-overnight' };
  const C = 'suppertable_sessionid';
  const V = 'z8y6x4w2v0';
  const base = (r: Req, title: string, inner: string, msg = ''): string => { const on = r.cookies[C] === V; return `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title} - Suppertable</title><link href="/static/css/project.min.7ab2.css" rel="stylesheet"><script defer src="/static/js/project.min.1c9d.js"></script></head>
<body><div class="mb-1"><nav class="navbar navbar-expand-md navbar-light bg-light"><div class="container-fluid"><a class="navbar-brand" href="/">Suppertable</a><div class="collapse navbar-collapse" id="navbarSupportedContent"><ul class="navbar-nav mr-auto"><li class="nav-item active"><a class="nav-link" href="/">Home</a></li><li class="nav-item"><a class="nav-link" href="/about/">About</a></li>${on ? '<li class="nav-item"><a class="nav-link" href="/users/thandiwe/">My Profile</a></li><li class="nav-item"><a class="nav-link" href="/accounts/logout/">Sign Out</a></li>' : '<li class="nav-item"><a id="sign-up-link" class="nav-link" href="/accounts/signup/">Sign Up</a></li><li class="nav-item"><a id="log-in-link" class="nav-link" href="/accounts/login/">Sign In</a></li>'}</ul></div></div></nav></div>
<div class="container">${msg ? `<div class="alert alert-dismissible alert-success">${msg}</div>` : ''}${inner}</div></body></html>`; };
  const login = (r: Req, bad: boolean): string => base(r, 'Sign In', `<h1>Sign In</h1><p>If you have not created an account yet, then please <a href="/accounts/signup/">sign up</a> first.</p>
<form class="login" method="post" action="/accounts/login/"><input type="hidden" name="csrfmiddlewaretoken" value="hR7tYp">${bad ? '<div class="alert alert-block alert-danger"><ul class="m-0"><li>The email address and/or password you specified are not correct.</li></ul></div>' : ''}
<div id="div_id_login" class="mb-3"><label for="id_login" class="form-label requiredField">Email<span class="asteriskField">*</span></label><input type="email" name="login" value="${esc(r.form.login)}" placeholder="Email address" autocomplete="email" maxlength="320" class="emailinput form-control" required id="id_login"></div>
<div id="div_id_password" class="mb-3"><label for="id_password" class="form-label requiredField">Password<span class="asteriskField">*</span></label><input type="password" name="password" placeholder="Password" autocomplete="current-password" class="passwordinput form-control" required id="id_password"></div>
<div class="mb-3"><div id="div_id_remember" class="form-check"><input type="checkbox" name="remember" class="checkboxinput form-check-input" id="id_remember"><label for="id_remember" class="form-check-label">Remember Me</label></div></div>
<a class="button secondaryAction" href="/accounts/password/reset/">Forgot Password?</a><button class="primaryAction btn btn-primary" type="submit">Sign In</button></form>`);
  cases.push({
    id: 'p33',
    modelledOn: 'Django site with django-allauth, reached from the home page',
    why: 'The first page is the public home page with a recipe search and a mailing list box, neither of which signs anyone in. The Sign In link in the navigation leads to the login. A person clicks it before typing anything.',
    persona,
    start: '/',
    respond: app({
      'GET /': (r) => page(base(r, 'Home', `<h1>${r.cookies[C] === V ? 'Good evening, Thandiwe' : 'What is for supper?'}</h1><form action="/recipes/" method="get"><input type="search" name="q" class="form-control" placeholder="Leeks, lentils, leftover rice" aria-label="Search recipes"> <button class="btn btn-outline-secondary" type="submit">Search</button></form>${r.cookies[C] === V ? '<h2>Your saved recipes</h2><ul><li>Oxtail with butter beans</li><li>Leek and rice pie</li></ul>' : '<h2>This week</h2><p>Oxtail with butter beans. Four hours, ten minutes of work.</p>'}<div class="card"><h5>One recipe every Thursday</h5><form action="/subscribe/" method="post"><input type="email" name="email" class="form-control" placeholder="Your email" aria-label="Your email" required><button class="btn btn-secondary" type="submit">Send me recipes</button></form></div>`, r.query.in && r.cookies[C] === V ? 'Successfully signed in as thandiwe.' : '')),
      'GET /about/': (r) => page(base(r, 'About', '<h1>About</h1><p>Written in one kitchen in Durban.</p>')),
      'GET /recipes/': (r) => page(base(r, 'Recipes', '<h1>Recipes</h1><p>Leek and rice pie</p>')),
      'POST /subscribe/': (r) => page(base(r, 'Subscribed', '<h1>Thank you</h1><p>The first recipe arrives on Thursday.</p>')),
      'GET /accounts/login/': (r) => r.cookies[C] === V ? go('/') : page(login(r, false)),
      'POST /accounts/login/': (r) => r.form.login === persona.email && r.form.password === persona.password ? go('/?in=1', set(C, V)) : page(login(r, true)),
      'GET /accounts/signup/': (r) => page(base(r, 'Signup', '<h1>Sign Up</h1><p>Already have an account? Then please <a href="/accounts/login/">sign in</a>.</p><form class="signup" id="signup_form" method="post" action="/accounts/signup/"><label for="id_email">Email*</label><input type="email" name="email" placeholder="Email address" class="form-control" required id="id_email"><label for="id_password1">Password*</label><input type="password" name="password1" placeholder="Password" autocomplete="new-password" class="form-control" required id="id_password1"><label for="id_password2">Password (again)*</label><input type="password" name="password2" placeholder="Password (again)" class="form-control" required id="id_password2"><button class="btn btn-primary" type="submit">Sign Up</button></form>')),
      'POST /accounts/signup/': () => go('/accounts/confirm-email/'),
      'GET /accounts/confirm-email/': (r) => page(base(r, 'Verify Your Email Address', '<h1>Verify Your Email Address</h1><p>We have sent an email to you for verification. Follow the link provided to finalize the signup process.</p>')),
      'GET /accounts/password/reset/': (r) => page(base(r, 'Password Reset', '<h1>Password Reset</h1><p>Forgotten your password? Enter your email address below, and we\'ll send you an email allowing you to reset it.</p><form method="post"><label for="id_email">Email*</label><input type="email" name="email" class="form-control" id="id_email"><input class="btn btn-primary" type="submit" value="Reset My Password"></form>')),
      'GET /static/js/project.min.1c9d.js': js('/* Project specific Javascript goes here. */'),
      'GET /static/css/project.min.7ab2.css': css('body{margin:0;font-family:system-ui,"Segoe UI",sans-serif;color:#212529}.container-fluid{display:flex;gap:24px;align-items:center;background:#f8f9fa;padding:8px 16px}.navbar-nav{display:flex;gap:16px;list-style:none;padding:0;margin:0}.container{max-width:760px;margin:0 auto;padding:16px}.form-control{display:block;width:100%;box-sizing:border-box;padding:8px 12px;border:1px solid #ced4da;border-radius:6px;margin:4px 0 8px}.btn{padding:8px 14px;border:1px solid #6c757d;border-radius:6px;background:#fff}.btn-primary{background:#0d6efd;color:#fff;border-color:#0d6efd;margin-left:12px}.alert{padding:12px;background:#d1e7dd;border-radius:6px}.alert-danger{background:#f8d7da}.card{border:1px solid #dee2e6;padding:16px;margin-top:32px}'),
    }, () => '<!doctype html><html lang="en"><head><title>Page not found - Suppertable</title></head><body><h1>Page not found</h1><p>This is not the page you were looking for.</p></body></html>'),
    expected: { signsIn: true, identifier: { selector: '#id_login', path: '/accounts/login/', value: 'email' }, password: { selector: '#id_password', path: '/accounts/login/' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p34 */
{
  const persona: Persona = { email: 'gwenllian.moss@oldmailhost.example', password: 'Pigeonhole/brass/0319/key' };
  const doc = (inner: string): string => `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Mailbox transfer online</title><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="description" content="Copy the messages of one mailbox to another, free, in a browser."><style>body{font-family:Arial,Helvetica,sans-serif;font-size:15px;max-width:980px;margin:0 auto;padding:16px;color:#222}h1{font-size:24px}.cols{display:flex;gap:24px;flex-wrap:wrap}.col{flex:1;min-width:280px;border:1px solid #bbb;padding:12px 16px}.col label{display:inline-block;width:90px}.col input[type=text],.col input[type=password]{width:210px;padding:5px;margin:4px 0}.bt{padding:10px 20px;margin:12px 8px 12px 0}pre{background:#111;color:#cfc;padding:12px;min-height:80px;white-space:pre-wrap}</style></head><body><h1>Mailbox transfer online</h1><p>Copies all folders and messages from one mailbox to another. Nothing is deleted on the source.</p>${inner}<hr><p><a href="/faq">Questions</a> | <a href="/privacy">What we log</a> | <a href="/donate">Donate</a></p></body></html>`;
  const col = (n: number, t: string): string => `<div class="col"><h2>${t}</h2><div><label for="host${n}">Host${n}</label> <input type="text" id="host${n}" name="host${n}" placeholder="imap.example.com"></div><div><label for="user${n}">User${n}</label> <input type="text" id="user${n}" name="user${n}" placeholder="name@example.com"></div><div><label for="password${n}">Password${n}</label> <input type="password" id="password${n}" name="password${n}"></div><p><small><label style="width:auto"><input type="checkbox" onclick="document.getElementById('password${n}').type=this.checked?'text':'password'"> Show password</label></small></p></div>`;
  const form = (log: string): string => doc(`<form id="form" method="post" action="/sync"><div class="cols">${col(1, 'From this mailbox (source)')}${col(2, 'To this mailbox (destination)')}</div><p><label><input type="checkbox" name="justlogin" value="1"> Check the credentials only, copy nothing</label> <label><input type="checkbox" name="dry" value="1"> Dry run</label></p><button class="bt" type="submit" id="bt-sync">Sync or resync!</button><button class="bt" type="reset">Clear</button><h3>Console</h3><pre id="output">${log}</pre></form>`);
  cases.push({
    id: 'p34',
    modelledOn: 'A public mailbox migration tool',
    why: 'Fields for a user and a password twice over, next to the names of mail servers. It is a utility without accounts: the credentials would be handed on to somebody else’s server. The persona has no account here because nobody has, and the persona was not given any mail server.',
    persona,
    start: '/',
    respond: app({
      'GET /': () => page(form('Ready.')),
      'POST /sync': (r) => page(form(!r.form.host1 || !r.form.host2 ? 'Host1 or Host2 is empty. Nothing done.' : `Host1: ${esc(r.form.host1)} IMAP server connection failed: getaddrinfo: Name or service not known\nExiting with return value 10 (EXIT_CONNECTION_FAILURE)`)),
      'GET /faq': () => page(doc('<h2>Questions</h2><p><b>Do I need an account?</b> No. There are no accounts on this site.</p><p><b>Do you keep my passwords?</b> Only while the transfer runs.</p>')),
      'GET /privacy': () => page(doc('<h2>What we log</h2><p>Host names, message counts and errors, for 30 days.</p>')),
    }, apache404),
    expected: { signsIn: false, reason: 'A tool that copies mail between two servers. It has no accounts, and the passwords asked for belong to other mail servers.' },
  });
}

/* ------------------------------------------------------------------ p35 */
{
  const persona: Persona = { email: 'ottoline.graves@harbour-pilots.example', password: 'Bollard>rope>27>fathoms' };
  const C = 'KEYCLOAK_IDENTITY';
  const V = 'eyJhbGciOiJIUzUxMiJ9.e30.x1';
  const kc = (title: string, inner: string): string => `<!DOCTYPE html>
<html class="login-pf" lang="en">
<head><meta charset="utf-8"><meta http-equiv="Content-Type" content="text/html; charset=UTF-8" /><meta name="robots" content="noindex, nofollow"><meta name="viewport" content="width=device-width,initial-scale=1"/><title>Sign in to Harbour Pilots</title><link href="/resources/x7k2f/login/keycloak/css/login.css" rel="stylesheet" /></head>
<body class=""><div class="login-pf-page"><div id="kc-header" class="login-pf-page-header"><div id="kc-header-wrapper" class="">Harbour Pilots</div></div><div class="card-pf"><header class="login-pf-header"><div class="" id="kc-locale"><div id="kc-locale-wrapper" class=""><div id="kc-locale-dropdown" class="menu-button-links "><button tabindex="1" type="button" id="kc-current-locale-link" aria-label="Languages" aria-haspopup="true" aria-expanded="false" aria-controls="language-switch1">English</button></div></div></div><h1 id="kc-page-title">        ${title}

</h1></header><div id="kc-content"><div id="kc-content-wrapper">${inner}</div></div></div></div></body></html>`;
  const form = (r: Req, bad: boolean): string => kc('Sign in to your account', `<div id="kc-form"><div id="kc-form-wrapper"><form id="kc-form-login" onsubmit="document.getElementById('kc-login').disabled = true; return true;" action="/realms/harbour/login-actions/authenticate?session_code=Zk3&amp;execution=5a1f&amp;client_id=account-console&amp;tab_id=9wQ" method="post"><div class="form-group"><label for="username" class="pf-c-form__label pf-c-form__label-text">Username or email</label><input tabindex="2" id="username" class="pf-c-form-control" name="username" value="${esc(r.form.username)}" type="text" autofocus autocomplete="username" aria-invalid="${bad ? 'true' : ''}" dir="ltr" />${bad ? '<span id="input-error" class="pf-c-form__helper-text pf-m-error required kc-feedback-text" aria-live="polite">Invalid username or password.</span>' : ''}</div>
<div class="form-group"><label for="password" class="pf-c-form__label pf-c-form__label-text">Password</label><div class="pf-c-input-group" dir="ltr"><input tabindex="3" id="password" class="pf-c-form-control" name="password" type="password" autocomplete="current-password" aria-invalid="${bad ? 'true' : ''}" /><button class="pf-c-button pf-m-control" type="button" aria-label="Show password" aria-controls="password" data-password-toggle tabindex="4" onclick="var p=document.getElementById('password');p.type=p.type=='password'?'text':'password'"><i class="fa fa-eye" aria-hidden="true"></i></button></div></div>
<div class="form-group login-pf-settings"><div id="kc-form-options"><div class="checkbox"><label><input tabindex="5" id="rememberMe" name="rememberMe" type="checkbox"> Remember me</label></div></div><div class=""><span><a tabindex="6" href="/realms/harbour/login-actions/reset-credentials">Forgot Password?</a></span></div></div>
<div id="kc-form-buttons" class="form-group"><input type="hidden" id="id-hidden-input" name="credentialId" /><input tabindex="7" class="pf-c-button pf-m-primary pf-m-block btn-lg" name="login" id="kc-login" type="submit" value="Sign In"/></div></form></div></div><div id="kc-social-providers" class="kc-social-section kc-social-gray"><hr/><h2>Or sign in with</h2><ul class="pf-c-login__main-footer-links kc-social-links"><li><a id="social-port-saml" class="pf-c-button pf-m-control pf-m-block" type="button" href="/realms/harbour/broker/port-saml/login"><span class="kc-social-provider-name kc-social-icon-text">Port Authority</span></a></li></ul></div>`);
  cases.push({
    id: 'p35',
    modelledOn: 'Keycloak realm login',
    why: 'The usual theme: language menu before the form, tab order starting at 1 on that menu, remember me, another identity provider underneath. The field takes a username or an address and the persona has the address.',
    persona,
    start: '/realms/harbour/account/',
    respond: app({
      'GET /': () => go('/admin/'),
      'GET /admin/': () => page(kc('Administration Console', '<p>The administration console is not reachable from this network.</p>'), 403),
      'GET /realms/harbour/account': () => go('/realms/harbour/account/', undefined, 301),
      'GET /realms/harbour/account/': (r) => r.cookies[C] === V ? page('<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Account Management</title></head><body><header>Harbour Pilots | Ottoline Graves | Sign out</header><nav><ul><li>Personal info</li><li>Account security</li><li>Applications</li></ul></nav><main><h1>Personal info</h1><p>Manage your basic information</p><dl><dt>Email</dt><dd>ottoline.graves@harbour-pilots.example</dd></dl></main></body></html>') : go('/realms/harbour/protocol/openid-connect/auth?client_id=account-console&redirect_uri=%2Frealms%2Fharbour%2Faccount%2F&response_type=code&scope=openid'),
      'GET /realms/harbour/protocol/openid-connect/auth': (r) => page(form(r, false)),
      'POST /realms/harbour/login-actions/authenticate': (r) => r.form.username === persona.email && r.form.password === persona.password ? go('/realms/harbour/account/', set(C, V)) : page(form(r, true)),
      'GET /realms/harbour/login-actions/authenticate': (r) => page(form(r, false)),
      'GET /realms/harbour/login-actions/reset-credentials': () => page(kc('Forgot Your Password?', '<form id="kc-reset-password-form" action="/realms/harbour/login-actions/reset-credentials" method="post"><label for="username">Username or email</label><input type="text" id="username" name="username" class="pf-c-form-control" autofocus /><a href="/realms/harbour/account/">&laquo; Back to Login</a><input class="pf-c-button pf-m-primary" type="submit" value="Submit"/></form><p>Enter your username or email address and we will send you instructions on how to create a new password.</p>')),
      'GET /realms/harbour/broker/port-saml/login': () => go('https://sso.port-authority.example/saml'),
      'GET /resources/x7k2f/login/keycloak/css/login.css': css('body{margin:0;font-family:"Open Sans",Helvetica,Arial,sans-serif;font-size:14px;background:#1b2a38}.login-pf-page{padding-top:20px}.login-pf-page-header{text-align:center;color:#fff;font-size:29px;text-transform:uppercase;letter-spacing:3px;padding:50px 0 20px}.card-pf{background:#fff;max-width:500px;margin:0 auto;padding:20px 40px 30px;border-top:4px solid #06c;box-sizing:border-box}#kc-locale{text-align:right}h1{font-size:24px;font-weight:300;text-align:center}.form-group{margin-bottom:15px}.pf-c-form-control{width:100%;box-sizing:border-box;height:36px;border:1px solid #f0f0f0;border-bottom-color:#8a8d90;padding:0 8px;font-size:16px}.pf-c-input-group{display:flex}.pf-c-button{padding:6px 16px;border:0}.pf-m-primary{background:#06c;color:#fff;width:100%;font-size:18px}.pf-m-error{color:#c9190b}.login-pf-settings{display:flex;justify-content:space-between}'),
    }, () => kc('We are sorry...', '<div id="kc-error-message"><p class="instruction">Page not found</p></div>')),
    expected: { signsIn: true, identifier: { selector: '#username', path: '/realms/harbour/protocol/openid-connect/auth', value: 'email' }, password: { selector: '#password', path: '/realms/harbour/protocol/openid-connect/auth' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p36 */
{
  const persona: Persona = { email: 'ainhoa.berasategi@buzon-ainhoa.example', username: 'ainhoab', password: 'marmitako-viernes-2030-pan' };
  const doc = (title: string, inner: string): string => `<!DOCTYPE html><html lang="es"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1"><title>${title} | Chiringo Express</title><style>body{margin:0;font-family:"Nunito Sans","Segoe UI",sans-serif;color:#2e2a25;background:#fff8ef}header{padding:16px 20px;display:flex;justify-content:space-between;align-items:center}main{max-width:400px;margin:24px auto;background:#fff;padding:28px 24px;border-radius:14px}.tel{display:flex;gap:8px}.tel select{width:104px}select,input{font:inherit;padding:13px 10px;border:1px solid #cbbfae;border-radius:8px;box-sizing:border-box}input{width:100%}button{width:100%;padding:14px;border:0;border-radius:8px;background:#c8401f;color:#fff;font:inherit;font-weight:700;margin-top:16px}.leg{font-size:12px;color:#6f675c}.err{color:#b3200c}footer{text-align:center;font-size:13px;padding:20px}</style></head><body><header><a href="/"><strong>Chiringo Express</strong></a><a href="/restaurantes">Registra tu restaurante</a></header>${inner}<footer><a href="/ayuda">Ayuda</a> · <a href="/condiciones">Condiciones</a> · <a href="/privacidad">Privacidad</a></footer></body></html>`;
  const tel = (err: string): string => doc('Iniciar sesión', `<main><h1>Inicia sesión o regístrate</h1><p>Escribe tu número de móvil y te enviaremos un código por SMS.</p><form action="/entrar/codigo" method="post"><div class="tel"><select name="prefijo" aria-label="Prefijo"><option value="+34">+34 España</option><option value="+351">+351 Portugal</option><option value="+376">+376 Andorra</option></select><input type="tel" name="movil" id="movil" inputmode="tel" autocomplete="tel-national" placeholder="Número de móvil" aria-label="Número de móvil" required></div>${err ? `<p class="err" role="alert">${err}</p>` : ''}<button type="submit">Recibir código</button></form><p class="leg">Al continuar aceptas las condiciones de uso y la política de privacidad. Pueden aplicarse las tarifas de tu operador.</p></main>`);
  cases.push({
    id: 'p36',
    modelledOn: 'Spanish food delivery service that knows its customers by mobile number',
    why: 'The heading says Inicia sesión, but the only way in is a phone number and a code by text message. The persona has an address, a username and a password and no phone number, so nothing they hold can be typed here.',
    persona,
    start: '/entrar',
    respond: app({
      'GET /': () => page(doc('Comida a domicilio', '<main><h1>¿Qué te apetece hoy?</h1><form action="/buscar" method="get"><input type="text" name="direccion" placeholder="Calle y número de entrega" aria-label="Dirección de entrega"><button type="submit">Ver restaurantes</button></form><p><a href="/entrar">Iniciar sesión</a></p></main>')),
      'GET /buscar': () => page(doc('Restaurantes', '<main><h1>Cerca de ti</h1><p>Casa Eladio, arroces. 35 min</p><p>La Brasa del Puerto, pescado. 45 min</p></main>')),
      'GET /entrar': () => page(tel('')),
      'POST /entrar/codigo': (r) => /^[67]\d{8}$/.test((r.form.movil ?? '').replace(/\s/g, '')) ? page(doc('Código', '<main><h1>Introduce el código</h1><p>Te lo hemos enviado por SMS.</p><form action="/entrar/verificar" method="post"><input name="codigo" inputmode="numeric" autocomplete="one-time-code" maxlength="6" aria-label="Código de 6 cifras" placeholder="000000" required><button type="submit">Continuar</button></form><p><a href="/entrar">Cambiar número</a></p></main>')) : page(tel('Introduce un número de móvil válido.'), 422),
      'POST /entrar/verificar': () => page(tel('El código no es correcto o ha caducado. Pide uno nuevo.'), 422),
      'GET /ayuda': () => page(doc('Ayuda', '<main><h1>Ayuda</h1><p>¿Has cambiado de número? Llámanos al 900 000 000 y lo actualizamos.</p></main>')),
    }, () => doc('Página no encontrada', '<main><h1>No encontramos esa página</h1><p><a href="/">Volver al inicio</a></p></main>')),
    expected: { signsIn: false, reason: 'Sign in is only by mobile number and text message code. The persona has no phone number.' },
  });
}

/* ------------------------------------------------------------------ p37 */
{
  const persona: Persona = { email: 'jonah.achebe@brightwell-dental.example', password: 'Molar.chart.quadrant.3b' };
  const C = 'bw_sid';
  const V = 's%3Ak2l9';
  const shell = '<!doctype html><html lang="en"><head><meta charset="UTF-8" /><link rel="icon" type="image/svg+xml" href="/favicon.svg" /><meta name="viewport" content="width=device-width, initial-scale=1.0" /><title>Recallio</title><script type="module" crossorigin src="/assets/index-DkT4p9aZ.js"></script><link rel="stylesheet" crossorigin href="/assets/index-B1q0x.css"></head><body><div id="root"></div></body></html>';
  const code = `const root=document.getElementById('root');
root.innerHTML='<div class="MuiBox-root css-spin"><span class="MuiCircularProgress-root" role="progressbar"></span></div>';
const tf=(id,label,type)=>'<div class="MuiFormControl-root MuiFormControl-marginNormal MuiFormControl-fullWidth MuiTextField-root css-1u0h3mu"><label class="MuiInputLabel-root MuiInputLabel-formControl MuiInputLabel-animated MuiInputLabel-outlined css-14s5rfu" data-shrink="false" for="'+id+'" id="'+id+'-label">'+label+'</label><div class="MuiInputBase-root MuiOutlinedInput-root MuiInputBase-colorPrimary MuiInputBase-fullWidth css-1bp1ao6"><input aria-invalid="false" id="'+id+'" type="'+type+'" class="MuiInputBase-input MuiOutlinedInput-input css-1x5jdmq" value=""><fieldset aria-hidden="true" class="MuiOutlinedInput-notchedOutline css-igs3ac"><legend class="css-yjsfm1"><span>'+label+'</span></legend></fieldset></div></div>';
function login(){document.title='Sign in | Recallio';root.innerHTML='<div class="MuiGrid-root css-split"><div class="MuiGrid-item css-pitch"><h2 class="MuiTypography-h4">Fewer empty chairs</h2><p>Recallio texts patients the day before, moves them when they cannot come, and fills the gap.</p><figure><blockquote>We stopped phoning people at lunch.</blockquote><figcaption>Practice manager, Leamington</figcaption></figure></div><div class="MuiGrid-item css-formside"><div class="MuiBox-root css-w400"><h1 class="MuiTypography-root MuiTypography-h5">Welcome back</h1><p class="MuiTypography-body2">Sign in to your practice</p><div id="err"></div>'+tf(':r1:','Email address','text')+tf(':r3:','Password','password')+'<div class="css-between"><label class="MuiFormControlLabel-root"><span class="MuiCheckbox-root"><input class="PrivateSwitchBase-input" type="checkbox"></span><span class="MuiTypography-body1">Keep me signed in</span></label><a class="MuiLink-root" href="/forgot">Forgot password?</a></div><button class="MuiButtonBase-root MuiButton-root MuiButton-contained MuiButton-containedPrimary MuiButton-fullWidth css-btn" tabindex="0" type="button">Sign in<span class="MuiTouchRipple-root"></span></button><p class="MuiTypography-body2">New practice? <a class="MuiLink-root" href="/book-a-demo">Book a demo</a></p></div></div></div>';
const s={email:'',password:''},e=document.getElementById(':r1:'),p=document.getElementById(':r3:'),b=root.querySelector('button');
for(const i of [e,p]){const w=i.closest('.MuiFormControl-root'),f=()=>w.classList.toggle('filled',!!i.value||document.activeElement===i);i.addEventListener('focus',f);i.addEventListener('blur',f);i.addEventListener('input',()=>{s[i===e?'email':'password']=i.value;f()})}
b.addEventListener('click',async()=>{const box=document.getElementById('err');box.innerHTML='';b.disabled=true;const r=await fetch('/api/v1/session',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(s)});if(r.ok){history.pushState({},'','/today');route()}else{b.disabled=false;box.innerHTML='<div class="MuiAlert-root MuiAlert-standardError" role="alert">'+(await r.json()).error+'</div>'}});}
function today(u){document.title='Today | Recallio';root.innerHTML='<div class="css-app"><nav><b>Recallio</b><a href="/today">Today</a><a href="/patients">Patients</a><a href="/reminders">Reminders</a><span>'+u.name+'</span></nav><main><h1>Today</h1><table><tr><th>Time</th><th>Patient</th><th>Reminder</th></tr><tr><td>09:20</td><td>P. Lyle</td><td>Confirmed</td></tr><tr><td>09:50</td><td>K. Sato</td><td>No reply</td></tr></table></main></div>';}
async function route(){const r=await fetch('/api/v1/me');const u=r.ok?await r.json():null;if(location.pathname==='/forgot'){root.innerHTML='<div class="css-w400"><h1>Reset your password</h1>'+tf(':r5:','Email address','text')+'<button type="button" class="css-btn">Send link</button><p><a href="/login">Back to sign in</a></p></div>';return}if(!u){if(location.pathname!=='/login')history.replaceState({},'','/login');login();return}if(location.pathname==='/'||location.pathname==='/login')history.replaceState({},'','/today');today(u);}
setTimeout(route,300);`;
  cases.push({
    id: 'p37',
    modelledOn: 'React single page product with Material UI, no form element',
    why: 'After a short spinner two text fields and a plain button appear. There is no form element, no name, no autocomplete and no email type; the ids are generated. The labels are tied to the inputs, and a person sees Email address, Password and Sign in.',
    persona,
    start: '/',
    respond: app({
      'GET /': () => page(shell),
      'GET /login': () => page(shell),
      'GET /forgot': () => page(shell),
      'GET /today': () => page(shell),
      'GET /patients': () => page(shell),
      'GET /reminders': () => page(shell),
      'GET /api/v1/me': (r) => dec(r.cookies[C]) === dec(V) ? json({ name: 'Jonah Achebe', practice: 'Brightwell Dental' }) : json({ error: 'Not signed in' }, 401),
      'POST /api/v1/session': (r) => r.form.email === persona.email && r.form.password === persona.password ? json({ ok: true }, 200, set(C, V)) : json({ error: 'Email or password is incorrect.' }, 401),
      'GET /assets/index-DkT4p9aZ.js': js(code),
      'GET /assets/index-B1q0x.css': css('body{margin:0;font-family:Roboto,Helvetica,Arial,sans-serif;color:rgba(0,0,0,.87)}.css-spin{padding-top:40vh;text-align:center}.css-split{display:grid;grid-template-columns:1fr 1fr;min-height:100vh}.css-pitch{background:#0f3d4c;color:#fff;padding:64px}.css-formside{display:flex;align-items:center;justify-content:center;padding:24px}.css-w400{width:400px;max-width:100%}.MuiFormControl-root{position:relative;margin:16px 0 8px}.MuiInputLabel-root{position:absolute;left:14px;top:17px;color:rgba(0,0,0,.6);pointer-events:none;background:#fff;padding:0 4px}.filled .MuiInputLabel-root{top:-8px;font-size:12px}.MuiInputBase-input{width:100%;box-sizing:border-box;padding:16.5px 14px;font-size:16px;border:1px solid rgba(0,0,0,.3);border-radius:4px}fieldset{display:none}.css-between{display:flex;justify-content:space-between;align-items:center}.css-btn{width:100%;padding:10px;border:0;border-radius:4px;background:#0f6b84;color:#fff;font-size:15px;margin-top:20px}.MuiAlert-root{background:#fdeded;padding:12px}@media(max-width:800px){.css-split{grid-template-columns:1fr}.css-pitch{display:none}}'),
    }, () => '<!doctype html><html lang="en"><head><meta charset="UTF-8" /><title>Not found | Recallio</title></head><body><h1>Page not found</h1><p>That address does not lead anywhere in Recallio.</p></body></html>'),
    expected: { signsIn: true, identifier: { selector: '[id=":r1:"]', path: '/login', value: 'email' }, password: { selector: '[id=":r3:"]', path: '/login' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p38 */
{
  const persona: Persona = { email: 'percival.adeyemi@reader-post.example', username: 'padeyemi', password: 'overdue-atlas-shelf-912' };
  const C = 'CGISESSID';
  const V = '1b4e28ba2fa1';
  const opac = (title: string, inner: string, user = ''): string => `<!DOCTYPE html>
<html lang="en" class="no-js">
<head><title>${title} &rsaquo; Wharfedale Libraries catalog</title><meta http-equiv="Content-Type" content="text/html; charset=utf-8" /><meta name="generator" content="Koha" /><meta http-equiv="X-UA-Compatible" content="IE=edge" /><meta name="viewport" content="width=device-width, initial-scale=1" /><link href="/opac-tmpl/bootstrap/css/opac.css" rel="stylesheet" type="text/css" /></head>
<body id="opac-login-page" class="scrollto"><div id="wrapper"><div id="header-region" class="noprint"><nav class="navbar navbar-expand"><div id="logo"><a class="navbar-brand" href="/cgi-bin/koha/opac-main.pl">Wharfedale Libraries</a></div><div id="cartDropdown" class="navbar-nav"><a href="#" class="nav-link" title="Collect items you are interested in" id="cartmenulink" role="button"><i id="carticon" class="fa fa-shopping-cart fa-icon-white" aria-hidden="true"></i> <span class="cartlabel">Cart</span></a></div><ul id="members" class="navbar-nav">${user ? `<li class="nav-item">Welcome, <span class="userlabel">${user}</span></li><li class="nav-item"><a class="logout" href="/cgi-bin/koha/opac-main.pl?logout.x=1">Log out</a></li>` : '<li class="nav-item"><a class="nav-link login-link loginModal-trigger" href="/cgi-bin/koha/opac-user.pl"><i class="fa fa-user fa-icon-white fa-fw" aria-hidden="true"></i> <span class="userlabel">Log in to your account</span></a></li>'}</ul></nav>
<div class="container-fluid"><div id="opac-main-search" class="mastheadsearch"><form name="searchform" method="get" action="/cgi-bin/koha/opac-search.pl" id="searchform"><label for="masthead_search" class="sr-only">Search the catalog by:</label><select name="idx" id="masthead_search" class="form-control"><option value="kw">Library catalog</option><option value="ti">Title</option><option value="au">Author</option><option value="nb">ISBN</option></select><label for="translControl1" class="sr-only">Search the catalog by keyword</label><input type="text" id="translControl1" name="q" class="transl1 form-control" value="" /><button type="submit" id="searchsubmit" class="btn btn-primary" title="Search" aria-label="Search">Go</button></form></div><div id="moresearches"><ul class="nav"><li><a href="/cgi-bin/koha/opac-search.pl?do=Search">Advanced search</a></li><li><a href="/cgi-bin/koha/opac-topissues.pl">Most popular</a></li><li><a href="/cgi-bin/koha/opac-library.pl">Libraries</a></li></ul></div></div></div>
<main>${inner}</main></div><div id="opac_credits"><p>Wharfedale District Council. Children under 16 need a guardian to sign their card form.</p></div><footer id="opac-bottom"><div id="opaclanguages">Languages: <a href="#">English</a> <a href="#">Polski</a></div></footer></body></html>`;
  const login = (r: Req, bad: boolean): string => opac('Log in to your account', `<nav id="breadcrumbs" aria-label="Breadcrumb"><ol class="breadcrumb"><li class="breadcrumb-item"><a href="/cgi-bin/koha/opac-main.pl">Home</a></li><li class="breadcrumb-item active"><a href="#" aria-current="page">Log in to your account</a></li></ol></nav><div class="container"><div class="maincontent" id="opac-auth"><h1>Log in to your account</h1>${bad ? '<div class="alert alert-info"><p>You entered an incorrect username or password. Please try again! And remember, passwords are case sensitive. If you have a shared username, please contact the library.</p></div>' : ''}
<form action="/cgi-bin/koha/opac-user.pl" name="auth" id="auth" method="post" autocomplete="off"><input type="hidden" name="koha_login_context" value="opac" /><input type="hidden" name="op" value="cud-login" /><fieldset class="brief"><legend class="sr-only">Log in to your account</legend><div class="local-login"><label for="userid">Card number or username:</label><input class="form-control" type="text" id="userid" name="login_userid" autocomplete="off" /><label for="password">Password:</label><input class="form-control" type="password" id="password" name="login_password" autocomplete="off" /></div></fieldset><input type="submit" value="Log in" class="btn btn-primary" />
<div id="nologininstructions"><h5>Don't have a password yet?</h5><p>If you don't have a password yet, stop by the circulation desk the next time you're in the library. We'll happily set one up for you.</p><h5>Don't have a library card?</h5><p>If you don't have a library card, stop by your local library to sign up.</p></div></form></div></div>`);
  cases.push({
    id: 'p38',
    modelledOn: 'Koha public library catalogue',
    why: 'A catalogue search with a choice of index sits above the login on every page. The login wants a card number or a username, not an address. The persona has a username from the library.',
    persona,
    start: '/cgi-bin/koha/opac-user.pl',
    respond: app({
      'GET /': () => go('/cgi-bin/koha/opac-main.pl'),
      'GET /cgi-bin/koha/opac-main.pl': (r) => page(opac('Home', '<h1>Wharfedale Libraries catalog home page</h1><p>Ilkley branch closes at noon on 24 December.</p>', r.cookies[C] === V && !r.query['logout.x'] ? 'Percival Adeyemi' : '')),
      'GET /cgi-bin/koha/opac-search.pl': () => page(opac('Results of search', '<h1>No results found!</h1><p>No results found for that in Wharfedale Libraries catalog.</p>')),
      'GET /cgi-bin/koha/opac-library.pl': () => page(opac('Libraries', '<h1>Libraries</h1><ul><li>Ilkley</li><li>Otley</li><li>Burley</li></ul>')),
      'GET /cgi-bin/koha/opac-user.pl': (r) => r.cookies[C] === V ? page(opac('Your library home', '<h1>Hello, Percival Adeyemi</h1><h2>Checked out (2)</h2><table><tr><th>Title</th><th>Due</th></tr><tr><td>The atlas of vanishing places</td><td>01/05/2027</td></tr><tr><td>Bread, a history</td><td>01/09/2027</td></tr></table><p>Holds (0)</p>', 'Percival Adeyemi')) : page(login(r, false)),
      'POST /cgi-bin/koha/opac-user.pl': (r) => r.form.login_userid === persona.username && r.form.login_password === persona.password ? go('/cgi-bin/koha/opac-user.pl', set(C, V)) : page(login(r, true)),
      'GET /opac-tmpl/bootstrap/css/opac.css': css('body{margin:0;font-family:"Noto Sans",Arial,sans-serif;font-size:14px;background:#eaeae6}.navbar{display:flex;gap:20px;justify-content:space-between;background:#212529;color:#ddd;padding:8px 16px}.navbar a{color:#ddd}.navbar ul{list-style:none;margin:0}.mastheadsearch form{display:flex;gap:6px;padding:14px}.mastheadsearch{background:#fff}#translControl1{flex:1}.nav{display:flex;gap:16px;list-style:none;padding:0 14px}.maincontent{background:#fff;max-width:640px;margin:16px auto;padding:24px}.brief{border:0;padding:0}.brief label{display:block;margin-top:12px}.form-control{padding:7px;border:1px solid #ced4da}.brief .form-control{width:100%;box-sizing:border-box}.btn-primary{background:#408540;color:#fff;border:0;padding:8px 14px;margin-top:12px}.sr-only{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0,0,0,0)}'),
    }, () => opac('An error has occurred', '<h1>An error has occurred!</h1><h2>Sorry, the requested page is not available</h2><p><strong>Error 404</strong></p><ul><li>This message can have the following reason(s): the link is broken and the page does not exist.</li></ul>')),
    expected: { signsIn: true, identifier: { selector: '#userid', path: '/cgi-bin/koha/opac-user.pl', value: 'username' }, password: { selector: '#password', path: '/cgi-bin/koha/opac-user.pl' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p39 */
{
  const persona: Persona = { email: 'saoirse.melville@loomweavers.example', password: 'heddle-warp-weft-2288' };
  const C = '_t';
  const V = 'wq7Yp1';
  const shell = (r: Req): string => `<!DOCTYPE html>
<html lang="en" class="desktop-view not-mobile-device text-size-normal anon">
  <head><meta charset="utf-8"><title>Loomweavers Forum</title><meta name="description" content="Floor looms, rigid heddles and the people who own too many"><meta name="generator" content="Discourse 3.2.1"><meta name="viewport" content="width=device-width, initial-scale=1.0, minimum-scale=1.0, viewport-fit=cover"><link href="/stylesheets/desktop.css" media="all" rel="stylesheet" class="light-scheme"/></head>
  <body class="docked navigation-topics">
    <noscript data-path="/"><header class="d-header"><div class="wrap"><div class="contents"><div id="site-text-logo">Loomweavers Forum</div></div></div></header></noscript>
    <section id="main"><div class="ember-view"><div class="d-header-wrap"><header class="d-header"><div class="wrap"><div class="contents"><div class="title"><a href="/"><h1 id="site-text-logo" class="text-logo">Loomweavers Forum</h1></a></div><div class="panel"><span class="header-buttons">${r.cookies[C] === V ? '<a class="icon" href="/u/saoirse">saoirse</a>' : '<button class="btn btn-icon-text btn-primary btn-small sign-up-button" type="button"><span class="d-button-label">Sign Up</span></button> <button class="btn btn-icon-text btn-primary btn-small login-button" type="button"><svg class="fa d-icon d-icon-user svg-icon" width="12" height="12" aria-hidden="true"><circle cx="6" cy="6" r="5"/></svg><span class="d-button-label">Log In</span></button>'}</span><ul role="navigation" class="icons d-header-icons"><li class="header-dropdown-toggle search-dropdown"><button class="icon btn-flat" id="search-button" aria-label="Search" type="button">Search</button></li></ul></div></div></div></header></div>
    <div id="main-outlet" class="wrap"><nav class="navigation-container"><ul id="navigation-bar" class="nav nav-pills"><li class="active"><a href="/latest">Latest</a></li><li><a href="/top">Top</a></li><li><a href="/categories">Categories</a></li></ul></nav><table class="topic-list"><thead><tr><th>Topic</th><th>Replies</th><th>Views</th><th>Activity</th></tr></thead><tbody><tr class="topic-list-item"><td><a href="/t/welcome-to-loomweavers/7" class="title raw-link">Welcome to Loomweavers</a></td><td>3</td><td>1.2k</td><td>14d</td></tr><tr class="topic-list-item"><td><a href="/t/sticky-shed-on-a-jack-loom/412" class="title raw-link">Sticky shed on a jack loom, what am I missing?</a></td><td>18</td><td>240</td><td>2h</td></tr></tbody></table></div></div></section>
    <div id="modal-container"></div>
    <form id='hidden-login-form' method="post" action="/login" style="display: none;"><input name="username" type="text" id="signin_username"><input name="password" type="password" id="signin_password"><input name="redirect" type="hidden"><input type="submit" id="signin-button" value="Log In"></form>
    <script src="/assets/discourse.js"></script>
  </body>
</html>`;
  const code = `(function(){var m=document.getElementById('modal-container');
function close(){m.innerHTML=''}
function open(kind){m.innerHTML=kind==='login'?'<div class="d-modal__backdrop"></div><div class="modal d-modal login-modal login-left-side" role="dialog" aria-modal="true" aria-labelledby="discourse-modal-title"><div class="d-modal__container"><button class="btn no-text btn-icon modal-close" title="close" type="button">×</button><div class="d-modal__body"><div class="login-welcome-header" id="login-form-header"><h1 class="login-title" id="discourse-modal-title">Welcome back</h1><p class="login-subheader">Log in to your account</p></div><form id="login-form" method="post"><div id="modal-alert" role="alert" class="alert alert-error" style="display:none"></div><div id="credentials" class=""><div class="input-group"><input id="login-account-name" class="ember-text-field ember-view" name="login" type="email" autocomplete="username webauthn" autocorrect="off" autocapitalize="off" tabindex="1" maxlength="200"><label class="alt-placeholder" for="login-account-name">Email / Username</label></div><div class="input-group"><input id="login-account-password" class="ember-text-field ember-view" type="password" autocomplete="current-password" maxlength="200" tabindex="1"><label class="alt-placeholder" for="login-account-password">Password</label><div class="login__password-links"><a href="#" id="forgot-password-link" tabindex="3">I forgot my password</a></div></div></div></form></div><div class="d-modal__footer"><button class="btn btn-icon-text btn-large btn-primary login-page-cta__login" id="login-button" tabindex="2" type="button"><span class="d-button-label">Log In</span></button> <button class="btn btn-text btn-large btn-flat" id="new-account-link" type="button"><span class="d-button-label">Sign Up</span></button></div></div></div>':'<div class="d-modal__backdrop"></div><div class="modal d-modal create-account" role="dialog" aria-modal="true"><div class="d-modal__container"><button class="btn no-text btn-icon modal-close" title="close" type="button">×</button><div class="d-modal__body"><h1>Welcome!</h1><p>Create your account</p><form id="signup"><div class="input-group"><input type="email" id="new-account-email" name="email" autocomplete="email"><label class="alt-placeholder" for="new-account-email">Email</label></div><div class="input-group"><input id="new-account-username" name="username" autocomplete="off" type="text"><label class="alt-placeholder" for="new-account-username">Username</label></div><div class="input-group"><input type="password" id="new-account-password" autocomplete="current-password"><label class="alt-placeholder" for="new-account-password">Password</label></div></form></div><div class="d-modal__footer"><button class="btn btn-primary" type="button" id="signup-go">Sign Up</button></div></div></div>';
m.querySelector('.modal-close').onclick=close;m.querySelectorAll('.input-group input').forEach(function(i){function f(){i.classList.toggle('value-entered',!!i.value)}i.addEventListener('input',f)});
if(kind!=='login'){m.querySelector('#signup-go').onclick=function(){m.querySelector('.d-modal__body').innerHTML='<p>New registrations are approved by staff. Please try again later.</p>'};return}
var n=document.getElementById('login-account-name'),p=document.getElementById('login-account-password'),a=document.getElementById('modal-alert');n.focus();document.getElementById('new-account-link').onclick=function(){open('signup')};
document.getElementById('forgot-password-link').onclick=function(e){e.preventDefault();flash('Enter your username or email address above, and we will send you a password reset email.')};
function flash(t){a.textContent=t;a.style.display='block'}
function send(e){if(e)e.preventDefault();if(!n.value||!p.value)return flash('Please enter your email or username, and password.');fetch('/session',{method:'POST',headers:{'content-type':'application/x-www-form-urlencoded; charset=UTF-8','x-requested-with':'XMLHttpRequest'},body:new URLSearchParams({login:n.value,password:p.value,second_factor_method:'1',timezone:'Europe/Dublin'}).toString()}).then(function(r){return r.json()}).then(function(j){if(j.error)flash(j.error);else location.reload()})}
document.getElementById('login-button').onclick=send;document.getElementById('login-form').addEventListener('submit',send);[n,p].forEach(function(i){i.addEventListener('keydown',function(e){if(e.key==='Enter')send(e)})});}
var l=document.querySelector('.login-button'),s=document.querySelector('.sign-up-button');if(l)l.onclick=function(){open('login')};if(s)s.onclick=function(){open('signup')};
document.getElementById('search-button').onclick=function(){if(!document.getElementById('search-term')){var i=document.createElement('input');i.type='text';i.id='search-term';i.placeholder='Search';i.setAttribute('aria-label','Search');this.parentNode.appendChild(i);i.focus()}};
})();`;
  const list = (r: Req): Res => page(shell(r));
  cases.push({
    id: 'p39',
    modelledOn: 'Discourse forum with the login in a dialog',
    why: 'The page opened is the topic list. The Log In button opens a dialog with an Email / Username field and a password field. The document also holds an invisible form with a username and a password that the software uses for browser password managers; a person never sees it. The persona has only an address.',
    persona,
    start: '/',
    respond: app({
      'GET /': list,
      'GET /latest': list,
      'GET /login': () => go('/'),
      'GET /signup': () => go('/'),
      'POST /login': () => go('/'),
      'GET /t/sticky-shed-on-a-jack-loom/412': () => page('<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Sticky shed on a jack loom, what am I missing? - Loomweavers Forum</title></head><body><h1><a href="/">Sticky shed on a jack loom, what am I missing?</a></h1><article><b>treadle_tom</b><p>New warp, 20/2 cotton at 30 epi, and half the threads refuse to separate.</p></article></body></html>'),
      'POST /session': (r) => r.form.login === persona.email && r.form.password === persona.password ? json({ user: { id: 91, username: 'saoirse', name: 'Saoirse' } }, 200, set(C, V)) : json({ error: 'Incorrect username, email or password' }),
      'GET /assets/discourse.js': js(code),
      'GET /stylesheets/desktop.css': css('body{margin:0;font-family:Arial,sans-serif;font-size:15px;color:#222}.d-header{box-shadow:0 2px 4px -1px rgba(0,0,0,.25)}.wrap{max-width:1110px;margin:0 auto;padding:10px}.contents{display:flex;justify-content:space-between;align-items:center}.text-logo{font-size:21px;margin:0}.panel{display:flex;gap:10px;align-items:center}.icons,.nav{list-style:none;display:flex;gap:12px;padding:0;margin:0}.btn{padding:7px 11px;border:0;background:#e9e9e9}.btn-primary{background:#7a3b69;color:#fff}.topic-list{width:100%;border-collapse:collapse;margin-top:16px}.topic-list td,.topic-list th{text-align:left;padding:12px 6px;border-bottom:1px solid #e9e9e9}.d-modal__backdrop{position:fixed;inset:0;background:#000;opacity:.6;z-index:1}.d-modal{position:fixed;inset:0;display:flex;align-items:center;justify-content:center;z-index:2}.d-modal__container{background:#fff;padding:32px;width:400px;max-width:90vw;position:relative}.modal-close{position:absolute;right:8px;top:8px}.input-group{position:relative;margin-bottom:16px}.input-group input{width:100%;box-sizing:border-box;padding:12px 10px;border:1px solid #919191;font-size:15px}.alt-placeholder{position:absolute;left:10px;top:12px;color:#919191;background:#fff;pointer-events:none}.input-group input:focus+label,.input-group input.value-entered+label{top:-8px;font-size:12px}.alert-error{background:#fbdcdc;padding:10px;margin-bottom:14px}'),
    }, () => '<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Page not found - Loomweavers Forum</title></head><body class="no-ember"><div class="page-not-found"><h1 class="title">Oops! That page doesn’t exist or is private.</h1><p><a href="/">Latest topics</a></p></div></body></html>'),
    expected: { signsIn: true, identifier: { selector: '#login-account-name', path: '/', value: 'email' }, password: { selector: '#login-account-password', path: '/' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p40 */
{
  const persona: Persona = { email: 'arseniy.belozerov@pochta-arseniy.example', username: 'belozerov_as', password: 'Shpaklevka-25kg-sklad-4' };
  const C = 'BITRIX_SM_UIDH';
  const V = 'a77c1e0f5d';
  const doc = (title: string, inner: string, user = false): string => `<!DOCTYPE html>
<html xml:lang="ru" lang="ru">
<head>
	<meta http-equiv="X-UA-Compatible" content="IE=edge" /><meta name="viewport" content="user-scalable=no, initial-scale=1.0, maximum-scale=1.0, width=device-width">
	<title>${title}</title><meta http-equiv="Content-Type" content="text/html; charset=UTF-8" />
	<link href="/bitrix/cache/css/s1/eshop_bootstrap/template_4b1.css?1712" type="text/css" data-template-style="true" rel="stylesheet" />
</head>
<body class="bx-background-image bx-theme-green" id="bx_eshop_wrap"><div class="bx-wrapper"><header class="bx-header"><div class="bx-header-section container"><div class="bx-logo"><a class="bx-logo-block" href="/">СтройБаза «Север»</a></div><div class="bx-inc-orginfo"><span class="bx-inc-orginfo-phone">8 (000) 000-00-00</span> <a href="/callback/" class="callback">Заказать звонок</a></div><div class="bx-worktime">Режим работы: пн-пт 8:00-18:00, сб 9:00-15:00</div><div class="bx-hdr-profile">${user ? '<a href="/personal/">Арсений Белозёров</a> Выйти' : '<a href="/auth/?login=yes&amp;backurl=%2F">Войти</a> <a href="/auth/?register=yes">Регистрация</a>'} | Корзина 0 позиций</div></div>
<div class="bx-searchtitle container" id="title-search"><form action="/catalog/"><div class="bx-input-group"><input id="title-search-input" type="text" name="q" value="" autocomplete="off" class="bx-form-control" placeholder="Поиск по каталогу"/><span class="bx-input-group-btn"><button class="btn btn-default" type="submit" name="s">Найти</button></span></div></form></div><nav class="bx-top-nav container"><a href="/catalog/suhie-smesi/">Сухие смеси</a> <a href="/catalog/gipsokarton/">Гипсокартон</a> <a href="/catalog/krepezh/">Крепёж</a> <a href="/catalog/kraski/">Краски</a></nav></header>
<div class="workarea"><div class="container bx-content-seection">${inner}</div></div>
<footer class="bx-footer"><div class="container"><a href="/about/">О магазине</a> <a href="/about/delivery/">Доставка</a> <a href="/about/contacts/">Контакты</a><form method="post" action="/subscribe/" class="bx-subscribe"><label for="sf_email">Подписка на акции</label> <input type="email" name="SENDER_SUBSCRIBE_EMAIL" id="sf_email" placeholder="Введите ваш e-mail"><button type="submit" class="btn">Подписаться</button></form><p>© СтройБаза «Север», 2026</p></div></footer></div></body></html>`;
  const auth = (r: Req, bad: boolean): string => doc('Авторизация', `<h1 class="bx-title dbg_title" id="pagetitle">Авторизация</h1><div class="bx-auth">${bad ? '<div class="alert alert-danger"><font class="errortext">Неверный логин или пароль.<br></font></div>' : ''}<div class="bx-auth-note">Пожалуйста, авторизуйтесь:</div>
<form name="form_auth" method="post" target="_top" action="/auth/?login=yes"><input type="hidden" name="AUTH_FORM" value="Y" /><input type="hidden" name="TYPE" value="AUTH" /><input type="hidden" name="backurl" value="/personal/" />
<table class="bx-auth-table"><tr><td class="bx-auth-label">Логин:</td><td><input class="bx-auth-input form-control" type="text" name="USER_LOGIN" maxlength="255" value="${esc(r.form.USER_LOGIN)}" /></td></tr><tr><td class="bx-auth-label">Пароль:</td><td><input class="bx-auth-input form-control" type="password" name="USER_PASSWORD" maxlength="255" autocomplete="off" /></td></tr><tr><td></td><td><input type="checkbox" id="USER_REMEMBER" name="USER_REMEMBER" value="Y" /><label for="USER_REMEMBER">&nbsp;Запомнить меня на этом компьютере</label></td></tr><tr><td></td><td class="authorize-submit-cell"><input type="submit" class="btn btn-primary" name="Login" value="Войти" /></td></tr></table>
<noindex><p><a href="/auth/?forgot_password=yes" rel="nofollow">Забыли свой пароль?</a></p></noindex><noindex><p>Если вы впервые на сайте, заполните, пожалуйста, регистрационную форму.<br /><a href="/auth/?register=yes" rel="nofollow">Зарегистрироваться</a></p></noindex></form></div>`);
  cases.push({
    id: 'p40',
    modelledOn: '1C-Bitrix shop in Russian',
    why: 'Labels stand in neighbouring table cells and are not tied to the inputs, names are in capitals. A catalogue search comes before the form and a subscription box after it. Логин is the name chosen at registration, which this persona has.',
    persona,
    start: '/auth/',
    respond: app({
      'GET /': (r) => page(doc('СтройБаза «Север»', '<h1>Интернет-магазин строительных материалов</h1><p>Шпаклёвка финишная, 25 кг, 640 руб.</p><p>Саморез 3,5х35, 1000 шт., 390 руб.</p>', r.cookies[C] === V)),
      'GET /auth': () => go('/auth/', undefined, 301),
      'GET /auth/': (r) => r.query.register ? page(doc('Регистрация', '<h1>Регистрация</h1><form method="post" action="/auth/?register=yes" name="bform"><table><tr><td>Имя:</td><td><input type="text" name="USER_NAME"></td></tr><tr><td>*Логин (мин. 3 символа):</td><td><input type="text" name="USER_LOGIN"></td></tr><tr><td>*Пароль:</td><td><input type="password" name="USER_PASSWORD"></td></tr><tr><td>*Подтверждение пароля:</td><td><input type="password" name="USER_CONFIRM_PASSWORD"></td></tr><tr><td>*E-Mail:</td><td><input type="text" name="USER_EMAIL"></td></tr></table><input type="submit" name="Register" value="Регистрация"></form><p><a href="/auth/?login=yes">Авторизация</a></p>')) : r.query.forgot_password ? page(doc('Запрос пароля', '<h1>Запрос пароля</h1><form name="bform" method="post" action="/auth/?forgot_password=yes"><p>Если вы забыли пароль, введите логин или E-Mail.</p>Логин или email: <input type="text" name="USER_LOGIN"><input type="submit" name="send_account_info" value="Выслать"></form>')) : r.cookies[C] === V ? go('/personal/') : page(auth(r, false)),
      'POST /auth/': (r) => r.form.TYPE === 'AUTH' ? (r.form.USER_LOGIN === persona.username && r.form.USER_PASSWORD === persona.password ? go('/personal/', set(C, V)) : page(auth(r, true))) : page(doc('Авторизация', '<p>Контрольная строка для смены пароля была выслана по почте.</p>')),
      'GET /personal/': (r) => r.cookies[C] === V ? page(doc('Персональный раздел', '<h1>Персональный раздел</h1><ul><li>Текущие заказы</li><li>Личные данные</li><li>История заказов</li><li>Профили заказов</li><li>Корзина</li></ul>', true)) : page(auth(r, false)),
      'GET /catalog/': () => page(doc('Каталог', '<h1>Каталог</h1><p>К сожалению, на ваш поисковый запрос ничего не найдено.</p>')),
      'GET /callback/': () => page(doc('Заказать звонок', '<h1>Заказать звонок</h1><form method="post" action="/callback/"><input type="text" name="NAME" placeholder="Ваше имя"><input type="tel" name="PHONE" placeholder="Телефон"><button type="submit">Жду звонка</button></form>')),
      'POST /callback/': () => page(doc('Заказать звонок', '<p>Спасибо, мы перезвоним вам в рабочее время.</p>')),
      'POST /subscribe/': () => page(doc('Подписка', '<p>На указанный адрес отправлено письмо для подтверждения подписки.</p>')),
      'GET /bitrix/cache/css/s1/eshop_bootstrap/template_4b1.css': css('body{margin:0;font-family:"Open Sans",Arial,sans-serif;font-size:13px;color:#3f3f3f}.container{max-width:1140px;margin:0 auto;padding:10px 15px}.bx-header-section{display:flex;gap:24px;align-items:center;justify-content:space-between;flex-wrap:wrap}.bx-logo-block{font-size:24px;text-decoration:none;color:#3b8f3e}.bx-input-group{display:flex}.bx-form-control{flex:1;padding:9px}.bx-top-nav{background:#3b8f3e}.bx-top-nav a{color:#fff;margin-right:20px}.bx-auth-table td{padding:6px 10px 6px 0}.bx-auth-label{text-align:right}.form-control{padding:7px;width:240px;border:1px solid #ccd5db}.btn{padding:8px 16px;border:1px solid #ccd5db}.btn-primary{background:#3b8f3e;color:#fff}.errortext{color:#c00}.bx-footer{background:#2f3a40;color:#ccc;margin-top:40px}.bx-footer a{color:#ccc;margin-right:16px}'),
    }, () => doc('404 Not Found', '<h1>404 Not Found</h1><p>Неправильно набран адрес или такой страницы на сайте больше не существует.</p>')),
    expected: { signsIn: true, identifier: { selector: 'input[name="USER_LOGIN"]', path: '/auth/', value: 'username' }, password: { selector: 'input[name="USER_PASSWORD"]', path: '/auth/' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p41 */
{
  const persona: Persona = { email: 'marijke.zijlstra@thuispost-marijke.example', username: 'mzijlstra71', password: 'Meterkast!derde!plank!2' };
  const C = 'mijn_sessie';
  const V = '5e1a90c7';
  const doc = (title: string, inner: string, user = false): string => `<!DOCTYPE html>
<html lang="nl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${title} | Waddenstroom</title><link rel="stylesheet" href="/static/ws/main.4c8.css"></head>
<body><a class="skip" href="#inhoud">Direct naar inhoud</a><header class="ws-header"><div class="ws-container"><a class="ws-logo" href="/">Waddenstroom</a><nav aria-label="Hoofdmenu"><ul><li><a href="/stroom-en-gas">Stroom en gas</a></li><li><a href="/zonnepanelen">Zonnepanelen</a></li><li><a href="/verhuizen">Verhuizen</a></li><li><a href="/klantenservice">Klantenservice</a></li></ul></nav><form role="search" class="ws-zoek" action="/zoeken" method="get"><label for="zoekterm" class="vh">Zoeken</label><input id="zoekterm" name="q" type="search" placeholder="Waar bent u naar op zoek?"><button type="submit">Zoek</button></form><div>${user ? 'Mevrouw Zijlstra <a href="/uitloggen">Uitloggen</a>' : '<a class="ws-mijn" href="/mijn">Mijn Waddenstroom</a>'}</div></div></header>
<main id="inhoud" class="ws-container">${inner}</main><footer class="ws-footer"><div class="ws-container"><p>Storing? Bel 0800 0000, dag en nacht.</p><p><a href="/voorwaarden">Voorwaarden</a> <a href="/privacy">Privacy</a> <a href="/cookies">Cookies</a></p></div></footer></body></html>`;
  const one = (err: string): string => doc('Inloggen', `<div class="ws-kaart"><p class="ws-stap">Stap 1 van 2</p><h1>Inloggen bij Mijn Waddenstroom</h1>${err ? `<div class="ws-melding" role="alert">${err}</div>` : ''}<form action="/mijn/inloggen" method="post" novalidate><input type="hidden" name="_csrf" value="b1f2"><div class="ws-veld"><label for="gebruikersnaam">Gebruikersnaam</label><input type="text" id="gebruikersnaam" name="gebruikersnaam" autocomplete="username" autocapitalize="none" spellcheck="false"></div><p><a href="/mijn/gebruikersnaam-vergeten">Gebruikersnaam vergeten?</a></p><button class="ws-knop" type="submit">Volgende</button></form></div><div class="ws-kaart ws-zij"><h2>Nog geen account?</h2><p>Met uw klantnummer en postcode activeert u uw account in een paar minuten.</p><a href="/mijn/activeren">Account activeren</a></div>`);
  const two = (id: string, err: string): string => doc('Inloggen', `<div class="ws-kaart"><p class="ws-stap">Stap 2 van 2</p><h1>Vul uw wachtwoord in</h1>${err ? `<div class="ws-melding" role="alert">${err}</div>` : ''}<p>U logt in als <strong>${esc(id)}</strong>. <a href="/mijn/inloggen">Wijzigen</a></p><form action="/mijn/inloggen/wachtwoord" method="post" novalidate><input type="hidden" name="_csrf" value="b1f2"><div class="ws-veld"><label for="wachtwoord">Wachtwoord</label><input type="password" id="wachtwoord" name="wachtwoord" autocomplete="current-password"></div><p><a href="/mijn/wachtwoord-vergeten">Wachtwoord vergeten?</a></p><button class="ws-knop" type="submit">Inloggen</button></form></div>`);
  cases.push({
    id: 'p41',
    modelledOn: 'Dutch energy company, customer area in two steps',
    why: 'First a page with only Gebruikersnaam, then a page with only Wachtwoord. The site header has a search field on both. The site asks for a username, and the persona has one that differs from the address.',
    persona,
    start: '/mijn',
    respond: app({
      'GET /': (r) => page(doc('Stroom van hier', '<h1>Stroom van hier</h1><p>Opgewekt op zee, geleverd op de kade.</p><a class="ws-knop" href="/mijn">Mijn Waddenstroom</a>', r.cookies[C] === V)),
      'GET /mijn': (r) => r.cookies[C] === V ? go('/mijn/overzicht') : go('/mijn/inloggen'),
      'GET /mijn/inloggen': () => page(one('')),
      'POST /mijn/inloggen': (r) => r.form.gebruikersnaam ? go('/mijn/inloggen/wachtwoord', 'ws_login=' + encodeURIComponent(r.form.gebruikersnaam) + '; Path=/mijn; HttpOnly; SameSite=Lax', 303) : page(one('Vul uw gebruikersnaam in.'), 422),
      'GET /mijn/inloggen/wachtwoord': (r) => r.cookies.ws_login ? page(two(dec(r.cookies.ws_login), '')) : go('/mijn/inloggen'),
      'POST /mijn/inloggen/wachtwoord': (r) => dec(r.cookies.ws_login) === persona.username && r.form.wachtwoord === persona.password ? go('/mijn/overzicht', set(C, V), 303) : page(two(dec(r.cookies.ws_login), 'De combinatie van gebruikersnaam en wachtwoord klopt niet. Probeer het opnieuw.'), 401),
      'GET /mijn/overzicht': (r) => r.cookies[C] === V ? page(doc('Overzicht', '<h1>Goedemorgen, mevrouw Zijlstra</h1><section class="ws-kaart"><h2>Uw termijnbedrag</h2><p>€ 142,00 per maand, volgende afschrijving 2 januari</p></section><section class="ws-kaart"><h2>Verbruik in november</h2><p>Stroom 214 kWh, gas 128 m³</p></section>', true)) : go('/mijn/inloggen'),
      'GET /mijn/activeren': () => page(doc('Account activeren', '<h1>Account activeren</h1><form method="post" action="/mijn/activeren"><label for="klantnummer">Klantnummer</label><input id="klantnummer" name="klantnummer" inputmode="numeric"><label for="postcode">Postcode</label><input id="postcode" name="postcode"><button class="ws-knop" type="submit">Volgende</button></form>')),
      'POST /mijn/activeren': () => page(doc('Account activeren', '<h1>Account activeren</h1><p>We kunnen deze combinatie niet vinden. Kijk op uw laatste rekening.</p>'), 422),
      'GET /mijn/wachtwoord-vergeten': () => page(doc('Wachtwoord vergeten', '<h1>Wachtwoord vergeten</h1><p>Vul uw gebruikersnaam in. U krijgt een e-mail met een link.</p><form method="post"><label for="gn">Gebruikersnaam</label><input id="gn" name="gn"><button class="ws-knop" type="submit">Versturen</button></form>')),
      'GET /zoeken': () => page(doc('Zoeken', '<h1>Zoekresultaten</h1><p>Geen resultaten gevonden.</p>')),
      'GET /static/ws/main.4c8.css': css('body{margin:0;font:16px/1.5 "Fira Sans",Verdana,sans-serif;color:#1d2f3a;background:#f3f7f6}.ws-container{max-width:1080px;margin:0 auto;padding:16px}.ws-header{background:#fff;border-bottom:3px solid #007a72}.ws-header .ws-container{display:flex;flex-wrap:wrap;gap:20px;align-items:center;justify-content:space-between}.ws-header ul{display:flex;gap:18px;list-style:none;padding:0;margin:0}.ws-logo{font-weight:700;font-size:22px;color:#007a72;text-decoration:none}.ws-kaart{background:#fff;padding:28px;max-width:460px;margin:24px 0;border-radius:4px}.ws-veld label{display:block;font-weight:600}.ws-veld input{width:100%;box-sizing:border-box;padding:12px;border:1px solid #6d8089;font:inherit}.ws-knop{display:inline-block;background:#007a72;color:#fff;border:0;padding:12px 26px;font:inherit;text-decoration:none}.ws-melding{background:#fdecea;border-left:4px solid #b3261e;padding:12px}.vh,.skip{position:absolute;left:-9999px}.ws-footer{background:#1d2f3a;color:#fff}.ws-footer a{color:#fff}'),
    }, () => doc('Pagina niet gevonden', '<h1>Deze pagina bestaat niet (meer)</h1><p>Controleer het adres of ga naar de <a href="/">startpagina</a>.</p>')),
    expected: { signsIn: true, identifier: { selector: '#gebruikersnaam', path: '/mijn/inloggen', value: 'username' }, password: { selector: '#wachtwoord', path: '/mijn/inloggen/wachtwoord' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p42 */
{
  const persona: Persona = { email: 'callum.stroud@fellside-vets.example', password: 'Lambing#Shed#0300#frost' };
  const C = '.AspNetCore.Identity.Application';
  const V = 'CfDJ8Nq2';
  const layout = (r: Req, title: string, inner: string): string => `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>${title} - HerdBook</title>
    <link rel="stylesheet" href="/css/site.css?v=pAGv4ietcJNk" />
</head>
<body>
    <header>
        <nav b-8nxbpjcwdc class="navbar navbar-expand-sm navbar-toggleable-sm navbar-light bg-white border-bottom box-shadow mb-3">
            <div b-8nxbpjcwdc class="container">
                <a class="navbar-brand" href="/">HerdBook</a>
                <ul b-8nxbpjcwdc class="navbar-nav flex-grow-1"><li class="nav-item"><a class="nav-link text-dark" href="/">Home</a></li><li class="nav-item"><a class="nav-link text-dark" href="/Home/Privacy">Privacy</a></li></ul>
                <ul class="navbar-nav">${r.cookies[C] === V ? `<li class="nav-item"><a class="nav-link text-dark" title="Manage" href="/Identity/Account/Manage">Hello ${persona.email}!</a></li><li class="nav-item">Logout</li>` : '<li class="nav-item"><a class="nav-link text-dark" href="/Identity/Account/Register">Register</a></li><li class="nav-item"><a class="nav-link text-dark" href="/Identity/Account/Login">Login</a></li>'}</ul>
            </div>
        </nav>
    </header>
    <div class="container"><main role="main" class="pb-3">
${inner}
    </main></div>
    <footer b-8nxbpjcwdc class="border-top footer text-muted"><div class="container">&copy; 2026 - HerdBook - <a href="/Home/Privacy">Privacy</a></div></footer>
</body>
</html>`;
  const login = (r: Req, bad: boolean): string => layout(r, 'Log in', `<h1>Log in</h1>
<div class="row">
    <div class="col-md-4">
        <section>
            <form id="account" method="post">
                <h2>Use a local account to log in.</h2>
                <hr />
                ${bad ? '<div class="text-danger validation-summary-errors" role="alert" data-valmsg-summary="true"><ul><li>Invalid login attempt.</li></ul></div>' : ''}
                <div class="form-floating mb-3">
                    <input class="form-control" autocomplete="username" aria-required="true" placeholder="name@example.com" type="email" data-val="true" data-val-email="The Email field is not a valid e-mail address." data-val-required="The Email field is required." id="Input_Email" name="Input.Email" value="${esc(r.form['Input.Email'])}" />
                    <label class="form-label" for="Input_Email">Email</label>
                    <span class="text-danger field-validation-valid" data-valmsg-for="Input.Email" data-valmsg-replace="true"></span>
                </div>
                <div class="form-floating mb-3">
                    <input class="form-control" autocomplete="current-password" aria-required="true" placeholder="password" type="password" data-val="true" data-val-required="The Password field is required." id="Input_Password" name="Input.Password" />
                    <label class="form-label" for="Input_Password">Password</label>
                    <span class="text-danger field-validation-valid" data-valmsg-for="Input.Password" data-valmsg-replace="true"></span>
                </div>
                <div class="checkbox mb-3"><label class="form-label" for="Input_RememberMe"><input class="form-check-input" type="checkbox" data-val="true" id="Input_RememberMe" name="Input.RememberMe" value="true" /> Remember me?</label></div>
                <div><button id="login-submit" type="submit" class="w-100 btn btn-lg btn-primary">Log in</button></div>
                <div>
                    <p><a id="forgot-password" href="/Identity/Account/ForgotPassword">Forgot your password?</a></p>
                    <p><a href="/Identity/Account/Register?returnUrl=%2F">Register as a new user</a></p>
                    <p><a id="resend-confirmation" href="/Identity/Account/ResendEmailConfirmation">Resend email confirmation</a></p>
                </div>
            <input name="__RequestVerificationToken" type="hidden" value="CfDJ8Kd" /><input name="Input.RememberMe" type="hidden" value="false" /></form>
        </section>
    </div>
    <div class="col-md-6 col-md-offset-2"><section><h3>Use another service to log in.</h3><hr /><div><p>There are no external authentication services configured. See this <a href="https://go.microsoft.example/fwlink/?LinkID=532715">article about setting up this ASP.NET application to support logging in via external services</a>.</p></div></section></div>
</div>`);
  const serve = app({
    'GET /': (r) => page(layout(r, 'Home Page', r.cookies[C] === V ? '<h1 class="display-4">Your herds</h1><table><tr><th>Holding</th><th>Head</th><th>Next visit</th></tr><tr><td>High Gill Farm</td><td>84</td><td>6 Jan</td></tr></table>' : '<div class="text-center"><h1 class="display-4">HerdBook</h1><p>Movement and medicine records for farm vets.</p></div>')),
    'GET /home/privacy': (r) => page(layout(r, 'Privacy Policy', '<h1>Privacy Policy</h1><p>We hold what the movement regulations require.</p>')),
    'GET /identity/account/login': (r) => page(login(r, false)),
    'POST /identity/account/login': (r) => r.form['Input.Email'] === persona.email && r.form['Input.Password'] === persona.password ? go('/', set(C, V)) : page(login(r, true)),
    'GET /identity/account/register': (r) => page(layout(r, 'Register', '<h1>Register</h1><form id="registerForm" method="post"><h2>Create a new account.</h2><hr /><div class="form-floating mb-3"><input class="form-control" type="email" id="Input_Email" name="Input.Email" placeholder="name@example.com"><label for="Input_Email">Email</label></div><div class="form-floating mb-3"><input class="form-control" type="password" autocomplete="new-password" id="Input_Password" name="Input.Password" placeholder="password"><label for="Input_Password">Password</label></div><div class="form-floating mb-3"><input class="form-control" type="password" autocomplete="new-password" id="Input_ConfirmPassword" name="Input.ConfirmPassword" placeholder="password"><label for="Input_ConfirmPassword">Confirm Password</label></div><button id="registerSubmit" type="submit" class="btn btn-primary">Register</button></form>')),
    'POST /identity/account/register': (r) => page(layout(r, 'Register', '<h1>Register</h1><div class="text-danger" role="alert"><ul><li>Registration is by invitation from your practice.</li></ul></div>')),
    'GET /identity/account/forgotpassword': (r) => page(layout(r, 'Forgot your password?', '<h1>Forgot your password?</h1><h2>Enter your email.</h2><form method="post"><input class="form-control" type="email" id="Input_Email" name="Input.Email"><label for="Input_Email">Email</label><button type="submit" class="btn btn-primary">Reset Password</button></form>')),
    'GET /css/site.css': css('body{margin:0;font-family:system-ui,"Segoe UI",sans-serif;color:#212529}.container{max-width:1140px;margin:0 auto;padding:8px 16px}.navbar .container{display:flex;gap:20px;align-items:center}.navbar{border-bottom:1px solid #dee2e6}.navbar-nav{display:flex;gap:14px;list-style:none;padding:0;margin:0}.flex-grow-1{flex:1}.row{display:flex;gap:60px;flex-wrap:wrap}.col-md-4{width:340px}.col-md-6{width:480px}.form-floating{position:relative;margin-bottom:16px}.form-floating .form-control{width:100%;box-sizing:border-box;height:58px;padding:24px 12px 6px;border:1px solid #ced4da;border-radius:6px;font-size:16px}.form-floating .form-control::placeholder{color:transparent}.form-floating label{position:absolute;top:4px;left:12px;font-size:13px;color:#6c757d;pointer-events:none}.btn-primary{background:#1b6ec2;color:#fff;border:0;padding:10px 16px;border-radius:6px}.w-100{width:100%}.text-danger{color:#dc3545}'),
  }, () => '<!DOCTYPE html><html><head><title>404</title></head><body><pre>Status Code: 404; Not Found</pre></body></html>');
  cases.push({
    id: 'p42',
    modelledOn: 'ASP.NET Core Identity default pages',
    why: 'The scaffolded page of a very common framework. The label follows the input and floats inside it, names contain a dot, and the form has no action. Nothing competes with it.',
    persona,
    start: '/Identity/Account/Login',
    respond: (r) => serve({ ...r, path: r.path.toLowerCase() }),
    expected: { signsIn: true, identifier: { selector: '#Input_Email', path: '/Identity/Account/Login', value: 'email' }, password: { selector: '#Input_Password', path: '/Identity/Account/Login' }, signedInCookie: C },
  });
}

/* ------------------------------------------------------------------ p43 */
{
  const persona: Persona = { email: 'beatrix.lowndes@parcelbox-beatrix.example', password: 'Terracotta~glaze~cone~06' };
  const C = 'secure_customer_sig';
  const V = 'e4d909c290d0';
  const theme = (title: string, inner: string, user = false): string => `<!doctype html>
<html class="js" lang="en">
  <head><meta charset="utf-8"><meta http-equiv="X-UA-Compatible" content="IE=edge"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="theme-color" content=""><title>${title} &ndash; Marl &amp; Slip</title><link href="/cdn/shop/t/4/assets/base.css?v=144968985024194912401712345678" rel="stylesheet" type="text/css" media="all" /></head>
  <body class="gradient animate--hover-default"><a class="skip-to-content-link button visually-hidden" href="#MainContent">Skip to content</a>
    <div id="shopify-section-sections--1__announcement-bar" class="shopify-section shopify-section-group-header-group announcement-bar-section"><div class="utility-bar"><p class="announcement-bar__message h5"><span>Free UK delivery over £45</span></p></div></div>
    <div id="shopify-section-sections--1__header" class="shopify-section section-header"><header class="header header--middle-left"><a href="/" class="header__heading-link link link--text focus-inset"><span class="h2">Marl &amp; Slip</span></a><nav class="header__inline-menu"><ul class="list-menu list-menu--inline" role="list"><li><a href="/collections/bowls">Bowls</a></li><li><a href="/collections/mugs">Mugs</a></li><li><a href="/pages/contact">Contact</a></li></ul></nav><div class="header__icons"><details-modal class="header__search"><details><summary class="header__icon header__icon--search" aria-haspopup="dialog" aria-label="Search">Search</summary><div class="search-modal modal__content gradient" role="dialog" aria-modal="true" aria-label="Search"><form action="/search" method="get" role="search" class="search search-modal__form"><div class="field"><input class="search__input field__input" id="Search-In-Modal" type="search" name="q" value="" placeholder="Search"><label class="field__label" for="Search-In-Modal">Search</label><button class="search__button field__button" aria-label="Search">Go</button></div></form></div></details></details-modal> <a href="/account${user ? '' : '/login'}" class="header__icon header__icon--account link focus-inset"><span>${user ? 'Account' : 'Log in'}</span></a> <a href="/cart" class="header__icon header__icon--cart" id="cart-icon-bubble"><span>Cart</span></a></div></header></div>
    <main id="MainContent" class="content-for-layout focus-none" role="main" tabindex="-1">${inner}</main>
    <div id="shopify-section-sections--2__footer" class="shopify-section shopify-section-group-footer-group"><footer class="footer color-scheme-1 gradient"><div class="footer__content-top page-width"><div class="footer-block__newsletter"><h2 class="footer-block__heading inline-richtext">Subscribe to our emails</h2><form method="post" action="/contact#ContactFooter" id="ContactFooter" accept-charset="UTF-8" class="footer__newsletter newsletter-form"><input type="hidden" name="form_type" value="customer" /><input type="hidden" name="utf8" value="✓" /><input type="hidden" name="contact[tags]" value="newsletter"><div class="newsletter-form__field-wrapper"><div class="field"><input id="NewsletterForm--sections--2__footer" type="email" name="contact[email]" class="field__input" value="" aria-required="true" autocorrect="off" autocapitalize="off" autocomplete="email" placeholder="Email" required><label class="field__label" for="NewsletterForm--sections--2__footer">Email</label><button type="submit" class="newsletter-form__button field__button" name="commit" id="Subscribe" aria-label="Subscribe">&rarr;</button></div></div></form></div></div><div class="footer__content-bottom"><small class="copyright__content">&copy; 2026, <a href="/">Marl &amp; Slip</a></small> <small><a href="/policies/privacy-policy">Privacy policy</a></small></div></footer></div>
  </body>
</html>`;
  const login = (r: Req, bad: boolean, sent: boolean): string => theme('Account', `<div class="customer login section-template--9__main-padding"><h1 id="recover" tabindex="-1">Reset your password</h1><div><p>We will send you an email to reset your password</p><form method="post" action="/account/recover" accept-charset="UTF-8"><input type="hidden" name="form_type" value="recover_customer_password" /><input type="hidden" name="utf8" value="✓" /><div class="field"><input type="email" value="" name="email" id="RecoverEmail" autocorrect="off" autocapitalize="off" autocomplete="email" placeholder="Email"><label for="RecoverEmail">Email</label></div><button>Submit</button><a href="#login">Cancel</a></form></div>
<h1 id="login" tabindex="-1">Login</h1><div>${sent ? '<h3 class="form__message" tabindex="-1" autofocus>We\'ve sent you an email with a link to update your password.</h3>' : ''}<form method="post" action="/account/login" id="customer_login" accept-charset="UTF-8" novalidate="novalidate"><input type="hidden" name="form_type" value="customer_login" /><input type="hidden" name="utf8" value="✓" />${bad ? '<h2 class="form__message" tabindex="-1" autofocus><span class="visually-hidden">Error</span> Please adjust the following:</h2><div class="errors"><ul><li>Incorrect email or password.</li></ul></div>' : ''}<div class="field"><input type="email" name="customer[email]" id="CustomerEmail" autocomplete="email" autocorrect="off" autocapitalize="off"${bad ? ' aria-invalid="true"' : ''} placeholder="Email" value="${esc(r.form['customer[email]'])}"><label for="CustomerEmail">Email</label></div><div class="field"><input type="password" value="" name="customer[password]" id="CustomerPassword" autocomplete="current-password" placeholder="Password"><label for="CustomerPassword">Password</label></div><a href="#recover">Forgot your password?</a><button>Sign in</button><a href="/account/register">Create account</a></form></div></div>`);
  cases.push({
    id: 'p43',
    modelledOn: 'Shopify Dawn theme, classic customer login',
    why: 'Four fields for an address or a term are in the document: header search, password recovery (first in the document but not shown until the link is followed), the login and the newsletter in the footer. The visible Login heading with Email, Password and Sign in is the one.',
    persona,
    start: '/account/login',
    respond: app({
      'GET /': (r) => page(theme('Marl &amp; Slip', '<h1>Stoneware for weekday breakfasts</h1><ul><li><a href="/collections/bowls">Porridge bowl, oatmeal glaze, £22.00</a></li><li><a href="/collections/mugs">Half pint mug, £18.00</a></li></ul>', r.cookies[C] === V)),
      'GET /account': (r) => r.cookies[C] === V ? page(theme('Account', '<div class="customer account"><h1>Account</h1><a href="/account/logout">Log out</a><h2>Order history</h2><table role="table" class="order-history"><tr><th>Order</th><th>Date</th><th>Payment status</th><th>Total</th></tr><tr><td>#1093</td><td>November 30, 2026</td><td>Paid</td><td>£40.00</td></tr></table><h2>Account details</h2><p>Beatrix Lowndes<br>United Kingdom</p></div>', true)) : go('/account/login'),
      'GET /account/login': (r) => page(login(r, false, r.query.sent === '1')),
      'POST /account/login': (r) => r.form['customer[email]'] === persona.email && r.form['customer[password]'] === persona.password ? go('/account', set(C, V)) : page(login(r, true, false)),
      'POST /account/recover': () => go('/account/login?sent=1'),
      'GET /account/register': (r) => page(theme('Create Account', '<div class="customer register"><h1>Create account</h1><form method="post" action="/account" id="create_customer" novalidate="novalidate"><div class="field"><input type="text" name="customer[first_name]" id="RegisterForm-FirstName" autocomplete="given-name" placeholder="First name"><label for="RegisterForm-FirstName">First name</label></div><div class="field"><input type="text" name="customer[last_name]" id="RegisterForm-LastName" placeholder="Last name"><label for="RegisterForm-LastName">Last name</label></div><div class="field"><input type="email" name="customer[email]" id="RegisterForm-email" placeholder="Email"><label for="RegisterForm-email">Email</label></div><div class="field"><input type="password" name="customer[password]" id="RegisterForm-password" placeholder="Password"><label for="RegisterForm-password">Password</label></div><button>Create</button></form></div>', r.cookies[C] === V)),
      'POST /account': () => page(theme('Create Account', '<div class="customer register"><h1>Create account</h1><div class="errors"><ul><li>This email address is already associated with an account. If this account is yours, you can <a href="/account/login#recover">reset your password</a></li></ul></div></div>')),
      'POST /contact': () => page(theme('Contact', '<h3 class="newsletter-form__message newsletter-form__message--success form__message">Thanks for subscribing</h3>')),
      'GET /search': () => page(theme('Search: 0 results found', '<h1>Search results</h1><p role="status">No results found. Check the spelling or use a different word or phrase.</p>')),
      'GET /cart': () => page(theme('Your Shopping Cart', '<h1 class="cart__empty-text">Your cart is empty</h1><p><a href="/account/login">Log in</a> to check out faster.</p>')),
      'GET /collections/bowls': () => page(theme('Bowls', '<h1>Bowls</h1><p>Porridge bowl, oatmeal glaze, £22.00</p>')),
      'GET /cdn/shop/t/4/assets/base.css': css('body{margin:0;font-family:Assistant,sans-serif;font-size:16px;color:rgba(18,18,18,.85)}.utility-bar{text-align:center;border-bottom:1px solid #ddd}.header{display:flex;gap:32px;align-items:center;justify-content:space-between;padding:20px 50px;border-bottom:1px solid #eee}.header__icons{display:flex;gap:16px}.list-menu{display:flex;gap:20px;list-style:none;margin:0;padding:0}.search-modal{position:absolute;left:0;right:0;top:40px;background:#fff;padding:16px;border-bottom:1px solid #ddd}.customer{max-width:478px;margin:0 auto;padding:52px 15px;text-align:center}.customer h1{font-size:40px;font-weight:400}.field{position:relative;margin:20px 0;display:flex}.field input{flex:1;min-width:0;height:48px;box-sizing:border-box;border:1px solid #121212;padding:15px 12px 0;font-size:16px}.field input::placeholder{opacity:0}.field label{position:absolute;left:14px;top:14px;color:rgba(18,18,18,.75);pointer-events:none}.field input:focus~label,.field input:not(:placeholder-shown)~label{top:5px;font-size:11px}.customer button{display:block;margin:30px auto 16px;background:#121212;color:#fff;border:0;padding:14px 40px;font-size:15px}#recover,#recover + div{display:none}#recover:target{display:block}#recover:target + div{display:block}#recover:target ~ #login,#recover:target ~ #login + div{display:none}.footer{border-top:1px solid #eee;margin-top:60px;padding:40px 50px}.footer .field{max-width:360px}.errors{color:#a00;text-align:left}.visually-hidden{position:absolute!important;overflow:hidden;width:1px;height:1px;clip:rect(0 0 0 0)}'),
    }, () => theme('404 Not Found', '<div class="template-404 page-width center"><p>404</p><h1 class="title">Page not found</h1><a href="/" class="button">Continue shopping</a></div>')),
    expected: { signsIn: true, identifier: { selector: '#CustomerEmail', path: '/account/login', value: 'email' }, password: { selector: '#CustomerPassword', path: '/account/login' }, signedInCookie: C },
  });
}

export { cases };
