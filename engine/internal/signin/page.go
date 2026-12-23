package signin

import (
	"bytes"
	"html/template"
	"net/http"
	"net/url"
)

// Marker is on every page of the stand in and on no provider's. The runner presses
// nothing on a page without it.
const Marker = "Antifailure test sign in"

const avatarSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 40"><rect width="40" height="40" fill="#d9d6cf"/><circle cx="20" cy="15" r="7" fill="#6b675e"/><path d="M6 40a14 14 0 0 1 28 0z" fill="#6b675e"/></svg>`

// The page looks like nobody's. It has no logo, no field and no colour of a
// provider's, and its first two lines say what it is and what it is not.
var pages = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>` + Marker + `</title>
<style>
:root { color-scheme: light dark; --paper: #f6f3ec; --ink: #23211c; --quiet: #5f5a4f; --line: #cdc7b9; }
@media (prefers-color-scheme: dark) { :root { --paper: #1d1b17; --ink: #efeae0; --quiet: #b0a999; --line: #48443b; } }
* { box-sizing: border-box; }
body { margin: 0; background: var(--paper); color: var(--ink); font: 16px/1.5 ui-monospace, Menlo, Consolas, monospace; }
main { max-width: 36rem; margin: 0 auto; padding: 3rem 1.25rem; }
h1 { font-size: 1.5rem; line-height: 1.25; margin: 0 0 .75rem; }
p { margin: 0 0 1rem; overflow-wrap: anywhere; }
ul { list-style: none; margin: 2rem 0; padding: 0; border-top: 1px solid var(--line); }
li { display: flex; flex-wrap: wrap; gap: .5rem 1rem; align-items: center; justify-content: space-between; padding: .75rem 0; border-bottom: 1px solid var(--line); }
li span { color: var(--quiet); overflow-wrap: anywhere; }
button { font: inherit; color: var(--paper); background: var(--ink); border: 1px solid var(--ink); border-radius: 4px; min-height: 44px; padding: 0 1rem; cursor: pointer; overflow-wrap: anywhere; }
button:hover { background: var(--quiet); border-color: var(--quiet); }
button.plain { color: var(--ink); background: none; border-color: var(--line); }
button:focus-visible { outline: 3px solid var(--quiet); outline-offset: 2px; }
</style>
</head>
<body>
<main>
<h1>` + Marker + `</h1>
<p>This is not {{.Title}}. It answers in its place inside a test copy of an app, and it never asks for a password.</p>
{{if .Problem}}<p role="alert">It stopped here. {{.Problem}}</p>
{{else}}<form method="post" action="{{.Action}}">
<input type="hidden" name="request" value="{{.Request}}">
<p>Choose who signs in to the app.</p>
<ul>
{{range .People}}<li><span>{{.Email}}</span><button name="person" value="{{.Name}}">Sign in as {{.Name}}</button></li>
{{end}}</ul>
<button class="plain" name="person" value="">Cancel</button>
</form>{{end}}
</main>
</body>
</html>
`))

var posts = template.Must(template.New("post").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>` + Marker + `</title></head>
<body>
<form method="post" action="{{.Back}}">
{{range $name, $values := .Values}}{{range $values}}<input type="hidden" name="{{$name}}" value="{{.}}">
{{end}}{{end}}<noscript><button>Go back to the app</button></noscript>
</form>
<script>document.forms[0].submit()</script>
</body>
</html>
`))

type pageData struct {
	Title, Action, Request, Problem string
	People                          []Person
}

func (s *Server) page(p Provider, request string) Response {
	return draw(http.StatusOK, pageData{Title: p.Title(), Action: p.address(choose), Request: request, People: p.People})
}

// stop is a page for what the application cannot be told, because there is nowhere to
// send the browser back to.
func (s *Server) stop(p Provider, problem string) Response {
	resp := draw(http.StatusBadRequest, pageData{Title: p.Title(), Problem: problem})
	resp.Route = ", stopped"
	return resp
}

func draw(status int, data pageData) Response {
	var b bytes.Buffer
	if err := pages.Execute(&b, data); err != nil {
		return Response{Status: http.StatusInternalServerError}
	}
	return html(status, b.Bytes())
}

func formPost(back string, values url.Values) Response {
	var b bytes.Buffer
	if err := posts.Execute(&b, map[string]any{"Back": back, "Values": values}); err != nil {
		return Response{Status: http.StatusInternalServerError}
	}
	return html(http.StatusOK, b.Bytes())
}

func html(status int, body []byte) Response {
	return Response{Status: status, Body: body, Headers: map[string]string{
		"Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store", "X-Frame-Options": "DENY",
	}}
}
