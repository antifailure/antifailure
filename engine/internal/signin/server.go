package signin

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const (
	// codeLife is how long somebody has to choose, and then how long a code lasts.
	codeLife = 10 * time.Minute
	// tokenLife is what the real providers give an access token.
	tokenLife = time.Hour
	// keep bounds each kind of thing the sidecar remembers. A page that asks in a loop
	// loses its oldest requests and not the sidecar's memory.
	keep = 2000
)

// Request is one request to a provider's address.
type Request struct {
	Host, Method, Path string
	Query              url.Values
	Header             http.Header
	Body               []byte
}

// Response is the answer, and Route says what it was for the decision log. It never
// holds a code, a token or a name.
type Response struct {
	Status  int
	Headers map[string]string
	Body    []byte
	Route   string
}

// Server is the stand in. Its keys, codes and tokens live in this process's memory
// and nowhere else, so they end with the environment.
type Server struct {
	config Config
	now    func() time.Time

	mu      sync.Mutex
	key     *rsa.PrivateKey
	keyID   string
	asked   *shelf[asked]
	codes   *shelf[*code]
	access  *shelf[grant]
	refresh *shelf[grant]
}

// asked is what an application sent somebody to the provider with.
type asked struct {
	provider                           int
	client, back, state, nonce, scope  string
	challenge, challengeMethod, method string
	offline                            bool
}

// code is one authorization code. It is remembered after its use, so that a second
// use is refused as one and takes back what the first was given.
type code struct {
	asked
	person Person
	used   bool
	issued []string
}

// grant is what a token stands for.
type grant struct {
	provider             int
	client, scope, nonce string
	person               Person
}

// New returns a stand in for the providers in a config.
func New(config Config) *Server {
	s := &Server{config: config, now: time.Now}
	s.asked, s.codes = newShelf[asked](), newShelf[*code]()
	s.access, s.refresh = newShelf[grant](), newShelf[grant]()
	return s
}

// endpoint is what an address of a provider is for.
type endpoint struct{ host, path, what string }

const (
	discovery = "discovery"
	authorize = "authorize"
	choose    = "choose"
	token     = "token"
	revoke    = "revoke"
	jwks      = "keys"
	certs     = "certificates"
	userinfo  = "userinfo"
	oldInfo   = "userinfo, older form"
	user      = "user"
	emails    = "emails"
	avatar    = "avatar"
)

// endpoints are the provider's own addresses, read from its discovery document and
// its documentation, with the older ones that libraries still use.
func (p Provider) endpoints() []endpoint {
	switch p.Kind {
	case schema.LoginGoogle:
		return []endpoint{
			{"accounts.google.com", "/.well-known/openid-configuration", discovery},
			{"accounts.google.com", "/o/oauth2/v2/auth", authorize},
			{"accounts.google.com", "/o/oauth2/auth", authorize},
			{"accounts.google.com", "/antifailure/sign-in", choose},
			{"accounts.google.com", "/o/oauth2/token", token},
			{"oauth2.googleapis.com", "/token", token},
			{"www.googleapis.com", "/oauth2/v4/token", token},
			{"www.googleapis.com", "/oauth2/v3/token", token},
			{"oauth2.googleapis.com", "/revoke", revoke},
			{"accounts.google.com", "/o/oauth2/revoke", revoke},
			{"www.googleapis.com", "/oauth2/v3/certs", jwks},
			{"www.googleapis.com", "/oauth2/v1/certs", certs},
			{"openidconnect.googleapis.com", "/v1/userinfo", userinfo},
			{"www.googleapis.com", "/oauth2/v3/userinfo", userinfo},
			{"www.googleapis.com", "/oauth2/v2/userinfo", oldInfo},
			{"www.googleapis.com", "/oauth2/v1/userinfo", oldInfo},
		}
	case schema.LoginGitHub:
		return []endpoint{
			{"github.com", "/login/oauth/authorize", authorize},
			{"github.com", "/login/antifailure", choose},
			{"github.com", "/login/antifailure/avatar.svg", avatar},
			{"github.com", "/login/oauth/access_token", token},
			{"api.github.com", "/user", user},
			{"api.github.com", "/user/emails", emails},
		}
	case schema.LoginOIDC:
		if CheckIssuer(p.Issuer) != nil {
			return nil
		}
		u, _ := url.Parse(p.Issuer)
		host, base := strings.ToLower(u.Hostname()), strings.TrimSuffix(u.Path, "/")
		return []endpoint{
			{host, base + "/.well-known/openid-configuration", discovery},
			{host, base + "/authorize", authorize},
			{host, base + "/antifailure/sign-in", choose},
			{host, base + "/oauth/token", token},
			{host, base + "/oauth/revoke", revoke},
			{host, base + "/.well-known/jwks.json", jwks},
			{host, base + "/userinfo", userinfo},
		}
	}
	return nil
}

func (p Provider) address(what string) string {
	for _, e := range p.endpoints() {
		if e.what == what {
			return "https://" + e.host + e.path
		}
	}
	return ""
}

func (p Provider) issuer() string {
	if p.Kind == schema.LoginGoogle {
		return "https://accounts.google.com"
	}
	return p.Issuer
}

// Answer answers a request to a provider, and says whether it is one of the stand
// in's. A request it does not own is left to the other packs: an application may ask
// GitHub for its user with a token of its own.
func (s *Server) Answer(r Request) (Response, bool) {
	host := strings.ToLower(strings.TrimSuffix(r.Host, "."))
	path := r.Path
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	for i, p := range s.config.Providers {
		for _, e := range p.endpoints() {
			if e.host != host || e.path != path {
				continue
			}
			resp, ok := s.serve(i, p, e.what, r)
			if ok {
				resp.Route = string(p.Kind) + " " + e.what + resp.Route
				p.allowPages(e.what, &resp)
			}
			return resp, ok
		}
	}
	// The pages of a provider the stand in has no answer for. Said here, because the
	// general advice for a missing fixture is wrong for one.
	for _, p := range s.config.Providers {
		for _, a := range p.addresses() {
			if a.host == host && a.host != "api.github.com" && (a.path == "/" || path == a.path || strings.HasPrefix(path, a.path+"/")) {
				resp := s.stop(p, "It has no page at this address. It answers the redirect sign in and nothing else, so a button that "+
					p.Title()+"'s own script draws does not work here.")
				resp.Status, resp.Route = http.StatusNotFound, string(p.Kind)+" no such page"
				return resp, true
			}
		}
	}
	return Response{}, false
}

func (s *Server) serve(i int, p Provider, what string, r Request) (Response, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodOptions {
		return Response{Status: http.StatusNoContent, Headers: map[string]string{
			"Access-Control-Allow-Methods": "GET, POST", "Access-Control-Allow-Headers": "Authorization, Content-Type",
		}}, true
	}
	posts, either := what == choose || what == token || what == revoke, what == authorize || what == userinfo
	if !either && posts != (r.Method == http.MethodPost) {
		return Response{Status: http.StatusMethodNotAllowed, Route: ", wrong method", Headers: map[string]string{"Content-Type": "text/plain; charset=utf-8"},
			Body: []byte("Antifailure's test sign in does not answer " + r.Method + " here.\n")}, true
	}
	switch what {
	case discovery:
		return s.discovery(p), true
	case authorize:
		return s.authorize(i, p, r), true
	case choose:
		return s.choose(i, p, r), true
	case token:
		return s.token(i, p, r), true
	case revoke:
		s.access.drop(params(r).Get("token"))
		s.refresh.drop(params(r).Get("token"))
		return Response{Status: http.StatusOK}, true
	case jwks:
		return s.jwks(), true
	case certs:
		return s.certs(), true
	case userinfo, oldInfo:
		return s.userinfo(i, p, what, r), true
	case user, emails:
		return s.githubUser(i, p, what, r)
	case avatar:
		return Response{Status: http.StatusOK, Headers: map[string]string{"Content-Type": "image/svg+xml"}, Body: []byte(avatarSVG)}, true
	}
	return Response{}, false
}

// allowPages lets a page read an answer where the real provider does. GitHub's token
// address does not, and an application that asks it from a page is broken there too.
func (p Provider) allowPages(what string, resp *Response) {
	switch {
	case what == authorize || what == choose || (what == token && p.Kind != schema.LoginOIDC):
		return
	}
	if resp.Headers == nil {
		resp.Headers = map[string]string{}
	}
	resp.Headers["Access-Control-Allow-Origin"] = "*"
}

func (s *Server) discovery(p Provider) Response {
	return answer(http.StatusOK, map[string]any{
		"issuer":                                p.issuer(),
		"authorization_endpoint":                p.address(authorize),
		"token_endpoint":                        p.tokenAddress(),
		"userinfo_endpoint":                     p.address(userinfo),
		"revocation_endpoint":                   p.address(revoke),
		"jwks_uri":                              p.address(jwks),
		"response_types_supported":              []string{"code"},
		"response_modes_supported":              []string{"query", "form_post"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"scopes_supported":                      []string{"openid", "email", "profile", "offline_access"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic", "none"},
		"claims_supported":                      []string{"aud", "email", "email_verified", "exp", "iat", "iss", "name", "nonce", "sub"},
		"code_challenge_methods_supported":      []string{"plain", "S256"},
	})
}

// authorize is where the application sends the browser. What it cannot come back
// from is said on a page, and everything else is told to the application, as the
// providers do.
func (s *Server) authorize(i int, p Provider, r Request) Response {
	q := params(r)
	if q.Get("client_id") == "" {
		return s.stop(p, "The app sent no client_id. Give it any value for its "+p.Title()+" client id: this environment needs no real one.")
	}
	if q.Get("redirect_uri") == "" {
		return s.stop(p, "The app did not say where to come back to. "+p.Title()+" would use the address in the app's registration, which this cannot know. Send redirect_uri.")
	}
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || (back.Scheme != "http" && back.Scheme != "https") || !s.here(back.Hostname()) || back.Fragment != "" {
		return s.stop(p, "The app asked to come back to "+clip(q.Get("redirect_uri"))+", which is not this environment. Build the address from AF_PUBLIC_URL, which every web service here is given.")
	}
	a := asked{
		provider: i, client: q.Get("client_id"), back: q.Get("redirect_uri"),
		state: q.Get("state"), nonce: q.Get("nonce"), scope: strings.ReplaceAll(q.Get("scope"), ",", " "),
		challenge: q.Get("code_challenge"), challengeMethod: q.Get("code_challenge_method"), method: q.Get("response_mode"),
		offline: q.Get("access_type") == "offline",
	}
	refuse := func(why, detail string) Response {
		return a.send(url.Values{"error": {why}, "error_description": {detail}}, ", refused: "+why)
	}
	switch {
	case a.method != "" && a.method != "query" && a.method != "form_post":
		a.method = ""
		return refuse("invalid_request", "The test sign in answers response_mode query and form_post.")
	case p.Kind != schema.LoginGitHub && q.Get("response_type") != "code":
		return refuse("unsupported_response_type", "The test sign in answers response_type code only.")
	case p.Kind != schema.LoginGitHub && a.scope == "":
		return refuse("invalid_request", "The app asked for no scope.")
	case a.challenge != "" && a.challengeMethod != "" && a.challengeMethod != "plain" && a.challengeMethod != "S256":
		return refuse("invalid_request", "The code_challenge_method is not one there is.")
	case q.Get("prompt") == "none":
		return refuse("login_required", "Nobody is signed in to the provider yet.")
	}
	return s.page(p, s.asked.add("", a, s.now().Add(codeLife), s.now()))
}

// here reports whether a host is the environment's: this machine, or on a cluster a
// name under its domain. Sending a code anywhere else would open that place in the
// test's browser.
func (s *Server) here(host string) bool {
	host = strings.ToLower(host)
	for _, domain := range s.config.Domains {
		if domain != "" && strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// choose is the button somebody pressed on the page.
func (s *Server) choose(i int, p Provider, r Request) Response {
	q := params(r)
	a, ok := s.asked.get(q.Get("request"), s.now())
	if !ok || a.provider != i {
		return s.stop(p, "This page is too old. Start again from the app.")
	}
	if q.Get("person") == "" {
		return a.send(url.Values{"error": {"access_denied"}, "error_description": {"The user denied the request."}}, ", cancelled")
	}
	for _, person := range p.People {
		if person.Name == q.Get("person") {
			c := s.codes.add("", &code{asked: a, person: person}, s.now().Add(codeLife), s.now())
			return a.send(url.Values{"code": {c}}, ", signed in")
		}
	}
	return s.stop(p, "No persona here has that name.")
}

// send takes the browser back to the application. The state goes back exactly as it
// came, and one that never came is not invented: whether the application compares it
// is the application's to get right, and nothing here may hide that it does not.
func (a asked) send(with url.Values, route string) Response {
	if a.state != "" {
		with.Set("state", a.state)
	}
	if a.method == "form_post" {
		resp := formPost(a.back, with)
		resp.Route = route
		return resp
	}
	back, _ := url.Parse(a.back)
	if back.RawQuery != "" {
		back.RawQuery += "&"
	}
	back.RawQuery += with.Encode()
	return Response{Status: http.StatusSeeOther, Route: route, Headers: map[string]string{
		"Location": back.String(), "Cache-Control": "no-store", "Content-Type": "text/plain; charset=utf-8",
	}}
}

// token changes a code for tokens.
func (s *Server) token(i int, p Provider, r Request) Response {
	q := params(r)
	client, secret := q.Get("client_id"), q.Get("client_secret")
	if id, pass, ok := basic(r.Header); ok {
		client, secret = id, pass
	}
	refuse := func(why, detail string) Response {
		status := http.StatusBadRequest
		if why == "invalid_client" {
			status = http.StatusUnauthorized
		}
		if p.Kind == schema.LoginGitHub {
			// GitHub answers 200 and names its own reasons.
			status = http.StatusOK
			why = map[string]string{"invalid_client": "incorrect_client_credentials", "invalid_grant": "bad_verification_code"}[why]
		}
		resp := s.tokens(p, r, status, map[string]any{"error": why, "error_description": detail})
		resp.Route = ", refused: " + detail
		return resp
	}
	if client == "" {
		return refuse("invalid_client", "The app sent no client id.")
	}
	// Only its presence. The stand in is given no secret to compare it with, and asking
	// a customer for one would put a real one here.
	if secret == "" && (p.Kind != schema.LoginOIDC || (q.Get("code_verifier") == "" && q.Get("grant_type") != "refresh_token")) {
		return refuse("invalid_client", "The app sent no client secret.")
	}
	switch grantType := q.Get("grant_type"); {
	case grantType == "refresh_token" && p.Kind != schema.LoginGitHub:
		g, ok := s.refresh.get(q.Get("refresh_token"), s.now())
		if !ok || g.provider != i || g.client != client {
			return refuse("invalid_grant", "The refresh token is not one this app was given.")
		}
		g.nonce = ""
		return s.grant(p, r, g, "", nil)
	case grantType == "authorization_code", grantType == "" && p.Kind == schema.LoginGitHub:
	default:
		return s.tokens(p, r, http.StatusBadRequest, map[string]any{
			"error": "unsupported_grant_type", "error_description": "The test sign in changes a code or a refresh token, and nothing else.",
		})
	}

	c, ok := s.codes.get(q.Get("code"), s.now())
	switch {
	case !ok || c.provider != i:
		return refuse("invalid_grant", "The code is unknown or too old.")
	case c.used:
		for _, t := range c.issued {
			s.access.drop(t)
			s.refresh.drop(t)
		}
		return refuse("invalid_grant", "The code was used before.")
	case c.client != client:
		return refuse("invalid_grant", "The code was given to another app.")
	case q.Get("redirect_uri") != c.back && (p.Kind != schema.LoginGitHub || q.Get("redirect_uri") != ""):
		return refuse("invalid_grant", "The redirect_uri is not the one the code was sent to.")
	case !proves(c.challenge, c.challengeMethod, q.Get("code_verifier")):
		return refuse("invalid_grant", "The code_verifier does not match the code_challenge.")
	}
	c.used = true
	g := grant{provider: i, client: c.client, scope: c.scope, nonce: c.nonce, person: c.person}
	again := ""
	if c.offline || slices.Contains(strings.Fields(c.scope), "offline_access") {
		again = s.refresh.add("", g, s.now().Add(30*24*time.Hour), s.now())
	}
	return s.grant(p, r, g, again, c)
}

// proves checks a code verifier. One that was never announced is refused as well,
// because it means that the challenge was lost on the way.
func proves(challenge, method, verifier string) bool {
	if challenge == "" {
		return verifier == ""
	}
	if method == "S256" {
		sum := sha256.Sum256([]byte(verifier))
		verifier = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	return subtle.ConstantTimeCompare([]byte(challenge), []byte(verifier)) == 1
}

func (s *Server) grant(p Provider, r Request, g grant, again string, c *code) Response {
	now := s.now()
	access := s.access.add("af_", g, now.Add(tokenLife), now)
	if c != nil {
		c.issued = append(c.issued, access)
		if again != "" {
			c.issued = append(c.issued, again)
		}
	}
	if p.Kind == schema.LoginGitHub {
		return s.tokens(p, r, http.StatusOK, map[string]any{
			"access_token": access, "token_type": "bearer", "scope": strings.Join(strings.Fields(g.scope), ","),
		})
	}
	out := map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(tokenLife.Seconds()), "scope": g.scope,
	}
	if again != "" {
		out["refresh_token"] = again
	}
	if slices.Contains(strings.Fields(g.scope), "openid") {
		claims := claimsFor(p, g)
		half := sha256.Sum256([]byte(access))
		claims["iss"], claims["aud"], claims["azp"] = p.issuer(), g.client, g.client
		claims["iat"], claims["exp"] = now.Unix(), now.Add(tokenLife).Unix()
		claims["at_hash"] = base64.RawURLEncoding.EncodeToString(half[:16])
		if g.nonce != "" {
			claims["nonce"] = g.nonce
		}
		signed, err := s.sign(claims)
		if err != nil {
			return answer(http.StatusInternalServerError, map[string]any{"error": "server_error"})
		}
		out["id_token"] = signed
	}
	return s.tokens(p, r, http.StatusOK, out)
}

// tokens writes a token answer. GitHub writes a form unless it is asked for JSON.
func (s *Server) tokens(p Provider, r Request, status int, body map[string]any) Response {
	if p.Kind == schema.LoginGitHub && !strings.Contains(r.Header.Get("Accept"), "json") {
		form := url.Values{}
		for k, v := range body {
			form.Set(k, v.(string))
		}
		return Response{Status: status, Body: []byte(form.Encode()), Headers: map[string]string{
			"Content-Type": "application/x-www-form-urlencoded; charset=utf-8", "Cache-Control": "no-store",
		}}
	}
	resp := answer(status, body)
	resp.Headers["Cache-Control"] = "no-store"
	return resp
}

// claimsFor says who somebody is, as far as the app asked.
func claimsFor(p Provider, g grant) map[string]any {
	out := map[string]any{"sub": Subject(p.Kind, g.person.Email)}
	scopes := strings.Fields(g.scope)
	if slices.Contains(scopes, "email") || strings.Contains(g.scope, "userinfo.email") {
		out["email"], out["email_verified"] = g.person.Email, true
	}
	if slices.Contains(scopes, "profile") || strings.Contains(g.scope, "userinfo.profile") {
		out["name"], out["given_name"] = g.person.Name, g.person.Name
		if p.Kind == schema.LoginOIDC {
			out["preferred_username"] = g.person.Email
		}
	}
	return out
}

func (s *Server) bearer(i int, r Request) (grant, bool) {
	sent := r.Query.Get("access_token")
	if kind, value, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && (strings.EqualFold(kind, "bearer") || strings.EqualFold(kind, "token")) {
		sent = strings.TrimSpace(value)
	}
	g, ok := s.access.get(sent, s.now())
	return g, ok && g.provider == i
}

func (s *Server) userinfo(i int, p Provider, what string, r Request) Response {
	g, ok := s.bearer(i, r)
	if !ok {
		resp := answer(http.StatusUnauthorized, map[string]any{"error": "invalid_token", "error_description": "The access token is unknown or too old."})
		resp.Headers["WWW-Authenticate"], resp.Route = `Bearer error="invalid_token"`, ", refused"
		return resp
	}
	claims := claimsFor(p, g)
	if what == oldInfo {
		claims["id"] = claims["sub"]
		delete(claims, "sub")
		if v, ok := claims["email_verified"]; ok {
			claims["verified_email"] = v
			delete(claims, "email_verified")
		}
	}
	return answer(http.StatusOK, claims)
}

func (s *Server) githubUser(i int, p Provider, what string, r Request) (Response, bool) {
	g, ok := s.bearer(i, r)
	if !ok || r.Method != http.MethodGet {
		return Response{}, false
	}
	if what == emails {
		if scopes := strings.Fields(g.scope); !slices.Contains(scopes, "user:email") && !slices.Contains(scopes, "user") {
			return answer(http.StatusNotFound, map[string]any{"message": "Not Found", "documentation_url": "https://docs.github.com/rest", "status": "404"}), true
		}
		return answer(http.StatusOK, []map[string]any{{"email": g.person.Email, "primary": true, "verified": true, "visibility": "public"}}), true
	}
	id, _ := strconv.ParseInt(Subject(p.Kind, g.person.Email), 10, 64)
	login := githubLogin(g.person.Name)
	return answer(http.StatusOK, map[string]any{
		"login": login, "id": id, "node_id": "U_" + base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(id, 10))),
		"avatar_url": p.address(avatar), "gravatar_id": "", "url": "https://api.github.com/users/" + login,
		"html_url": "https://github.com/" + login, "type": "User", "user_view_type": "private", "site_admin": false,
		"name": g.person.Name, "company": nil, "blog": "", "location": nil, "email": g.person.Email, "hireable": nil,
		"bio": nil, "twitter_username": nil, "public_repos": 0, "public_gists": 0, "followers": 0, "following": 0,
		"created_at": "2020-01-01T00:00:00Z", "updated_at": "2020-01-01T00:00:00Z",
	}), true
}

// githubLogin is a persona's name in the characters GitHub allows.
func githubLogin(name string) string {
	return strings.Trim(strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, name), "-")
}

// signingKey makes the key the first time one is needed. It is never written.
func (s *Server) signingKey() (*rsa.PrivateKey, error) {
	if s.key == nil {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(key.N.Bytes())
		s.key, s.keyID = key, hex.EncodeToString(sum[:20])
	}
	return s.key, nil
}

func (s *Server) sign(claims map[string]any) (string, error) {
	key, err := s.signingKey()
	if err != nil {
		return "", err
	}
	head, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": s.keyID, "typ": "JWT"})
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	text := base64.RawURLEncoding.EncodeToString(head) + "." + base64.RawURLEncoding.EncodeToString(body)
	sum := sha256.Sum256([]byte(text))
	mark, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return text + "." + base64.RawURLEncoding.EncodeToString(mark), nil
}

func (s *Server) jwks() Response {
	key, err := s.signingKey()
	if err != nil {
		return answer(http.StatusInternalServerError, map[string]any{"error": "server_error"})
	}
	return answer(http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": s.keyID,
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}})
}

// certs is the same key as a certificate, which is how Google's own libraries for
// servers read it.
func (s *Server) certs() Response {
	key, err := s.signingKey()
	if err != nil {
		return answer(http.StatusInternalServerError, map[string]any{"error": "server_error"})
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Antifailure test sign in"},
		NotBefore: s.now().Add(-time.Hour), NotAfter: s.now().Add(30 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return answer(http.StatusInternalServerError, map[string]any{"error": "server_error"})
	}
	return answer(http.StatusOK, map[string]string{s.keyID: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))})
}

func answer(status int, body any) Response {
	raw, _ := json.Marshal(body)
	return Response{Status: status, Body: raw, Headers: map[string]string{"Content-Type": "application/json; charset=utf-8"}}
}

// params are a request's values: its query, and a form or JSON body over it.
func params(r Request) url.Values {
	out := url.Values{}
	for k, v := range r.Query {
		out[k] = v
	}
	if r.Method != http.MethodPost {
		return out
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind == "application/json" {
		var body map[string]any
		if json.Unmarshal(r.Body, &body) == nil {
			for k, v := range body {
				if text, ok := v.(string); ok {
					out.Set(k, text)
				}
			}
		}
		return out
	}
	form, _ := url.ParseQuery(string(r.Body))
	for k, v := range form {
		out[k] = v
	}
	return out
}

// basic reads a client's name and secret from the header, where both are escaped.
func basic(h http.Header) (string, string, bool) {
	id, secret, ok := (&http.Request{Header: h}).BasicAuth()
	if !ok {
		return "", "", false
	}
	if v, err := url.QueryUnescape(id); err == nil {
		id = v
	}
	if v, err := url.QueryUnescape(secret); err == nil {
		secret = v
	}
	return id, secret, true
}

func clip(text string) string {
	if runes := []rune(text); len(runes) > 200 {
		return string(runes[:200]) + "..."
	}
	return text
}

// shelf holds things by an unguessable name until they are too old, and at most keep
// of them.
type shelf[T any] struct {
	held  map[string]held[T]
	order []string
}

type held[T any] struct {
	value T
	until time.Time
}

func newShelf[T any]() *shelf[T] { return &shelf[T]{held: map[string]held[T]{}} }

func (s *shelf[T]) add(prefix string, value T, until, now time.Time) string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // It never fails: the runtime stops the process instead.
	name := prefix + base64.RawURLEncoding.EncodeToString(raw)
	for len(s.order) > 0 && (len(s.order) >= keep || !s.held[s.order[0]].until.After(now)) {
		delete(s.held, s.order[0])
		s.order = s.order[1:]
	}
	s.held[name] = held[T]{value, until}
	s.order = append(s.order, name)
	return name
}

func (s *shelf[T]) get(name string, now time.Time) (T, bool) {
	h, ok := s.held[name]
	if !ok || !h.until.After(now) {
		var none T
		return none, false
	}
	return h.value, true
}

// drop leaves the name in the order, where add removes it in its turn.
func (s *shelf[T]) drop(name string) { delete(s.held, name) }

// tokenAddress is the one Google's discovery document names. The others are older.
func (p Provider) tokenAddress() string {
	if p.Kind == schema.LoginGoogle {
		return "https://oauth2.googleapis.com/token"
	}
	return p.address(token)
}
