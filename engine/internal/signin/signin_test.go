package signin

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const back = "http://127.0.0.1:4100/callback"

func stand(t *testing.T) *Server {
	t.Helper()
	m := &schema.Manifest{Auth: &schema.Auth{URL: "https://login.example.test/acme"}}
	for _, kind := range []schema.LoginStrategy{schema.LoginGoogle, schema.LoginGitHub, schema.LoginOIDC} {
		m.Personas = append(m.Personas,
			schema.Persona{Name: "owner", Email: "owner@example.test", Login: kind},
			schema.Persona{Name: "member", Email: "member@example.test", Login: kind})
	}
	m.Personas = append(m.Personas, schema.Persona{Name: "typed", Email: "typed@example.test", Login: schema.LoginPassword})
	return New(*For(m))
}

func ask(t *testing.T, s *Server, method, address string, form url.Values, header ...string) Response {
	t.Helper()
	u, err := url.Parse(address)
	require.NoError(t, err)
	r := Request{Host: u.Hostname(), Method: method, Path: u.Path, Query: u.Query(), Header: http.Header{}}
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Body = []byte(form.Encode())
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	resp, ok := s.Answer(r)
	require.True(t, ok, "%s %s is not answered", method, address)
	return resp
}

func object(t *testing.T, resp Response) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(resp.Body, &out), "%s", resp.Body)
	return out
}

var requestField = regexp.MustCompile(`name="request" value="([^"]+)"`)

// walk goes from the application's redirect to the address the browser comes back on.
func walk(t *testing.T, s *Server, authorizeAt string, q url.Values, person string) *url.URL {
	t.Helper()
	page := ask(t, s, "GET", authorizeAt+"?"+q.Encode(), nil)
	require.Equal(t, 200, page.Status, "%s", page.Body)
	require.Contains(t, string(page.Body), Marker)
	found := requestField.FindSubmatch(page.Body)
	require.NotNil(t, found)
	action := regexp.MustCompile(`action="([^"]+)"`).FindSubmatch(page.Body)
	resp := ask(t, s, "POST", string(action[1]), url.Values{"request": {string(found[1])}, "person": {person}})
	require.Equal(t, 303, resp.Status, "%s", resp.Body)
	to, err := url.Parse(resp.Headers["Location"])
	require.NoError(t, err)
	return to
}

func googleAsk() url.Values {
	return url.Values{"client_id": {"app-one"}, "redirect_uri": {back}, "response_type": {"code"},
		"scope": {"openid email profile"}, "state": {"a state+with/marks="}, "nonce": {"n-1"}}
}

func exchange(code string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {"app-one"},
		"client_secret": {"anything"}, "redirect_uri": {back}}
}

const googleAuth, googleToken = "https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token"

// verified reads an id_token the way a library does: the key comes from the jwks.
func verified(t *testing.T, s *Server, jwksAt, raw string) map[string]any {
	t.Helper()
	parts := strings.Split(raw, ".")
	require.Len(t, parts, 3)
	var head struct{ Alg, Kid string }
	h, err := base64.RawURLEncoding.DecodeString(parts[0])
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(h, &head))
	require.Equal(t, "RS256", head.Alg)
	var set struct {
		Keys []struct{ Kid, N, E string }
	}
	require.NoError(t, json.Unmarshal(ask(t, s, "GET", jwksAt, nil).Body, &set))
	require.Len(t, set.Keys, 1)
	require.Equal(t, set.Keys[0].Kid, head.Kid)
	n, err := base64.RawURLEncoding.DecodeString(set.Keys[0].N)
	require.NoError(t, err)
	e, err := base64.RawURLEncoding.DecodeString(set.Keys[0].E)
	require.NoError(t, err)
	key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	mark, err := base64.RawURLEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	require.NoError(t, rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], mark))
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var claims map[string]any
	require.NoError(t, json.Unmarshal(body, &claims))
	return claims
}

func TestGoogleSignsInThePersonaThatWasChosen(t *testing.T) {
	s := stand(t)
	now := time.Now().Truncate(time.Second)
	s.now = func() time.Time { return now }
	for _, name := range []string{"owner", "member"} {
		to := walk(t, s, googleAuth, googleAsk(), name)
		require.Equal(t, "127.0.0.1:4100", to.Host)
		require.Equal(t, "a state+with/marks=", to.Query().Get("state"), "the state must come back exactly as it went")
		got := object(t, ask(t, s, "POST", googleToken, exchange(to.Query().Get("code"))))
		claims := verified(t, s, "https://www.googleapis.com/oauth2/v3/certs", got["id_token"].(string))
		require.Equal(t, "https://accounts.google.com", claims["iss"])
		require.Equal(t, "app-one", claims["aud"])
		require.Equal(t, "n-1", claims["nonce"])
		require.Equal(t, name+"@example.test", claims["email"])
		require.Equal(t, true, claims["email_verified"])
		require.Equal(t, Subject(schema.LoginGoogle, name+"@example.test"), claims["sub"])
		require.EqualValues(t, now.Unix()+3600, claims["exp"])
		half := sha256.Sum256([]byte(got["access_token"].(string)))
		require.Equal(t, base64.RawURLEncoding.EncodeToString(half[:16]), claims["at_hash"])
		info := object(t, ask(t, s, "GET", "https://openidconnect.googleapis.com/v1/userinfo", nil, "Authorization", "Bearer "+got["access_token"].(string)))
		require.Equal(t, claims["sub"], info["sub"])
		require.Equal(t, claims["email"], info["email"])
	}
}

func TestAPersonWhoSignsInAnotherWayIsNotOffered(t *testing.T) {
	page := ask(t, stand(t), "GET", googleAuth+"?"+googleAsk().Encode(), nil)
	require.Contains(t, string(page.Body), "Sign in as owner")
	require.NotContains(t, string(page.Body), "typed")
}

func TestThePageSaysWhatItIsAndAsksForNothing(t *testing.T) {
	body := string(ask(t, stand(t), "GET", googleAuth+"?"+googleAsk().Encode(), nil).Body)
	require.Contains(t, body, "<h1>Antifailure test sign in</h1>")
	require.Contains(t, body, "This is not Google.")
	for _, field := range []string{`type="password"`, `type="text"`, `type="email"`, "<img"} {
		require.NotContains(t, body, field)
	}
}

func TestACodeIsRefusedWhenItIsNotTheOneThatWasGivenOut(t *testing.T) {
	for name, change := range map[string]struct {
		do  func(url.Values)
		why string
	}{
		"another app":     {func(v url.Values) { v.Set("client_id", "app-two") }, "The code was given to another app."},
		"another address": {func(v url.Values) { v.Set("redirect_uri", back+"2") }, "The redirect_uri is not the one the code was sent to."},
		"an invented one": {func(v url.Values) { v.Set("code", "invented") }, "The code is unknown or too old."},
		"a stray proof":   {func(v url.Values) { v.Set("code_verifier", "stray") }, "The code_verifier does not match the code_challenge."},
	} {
		t.Run(name, func(t *testing.T) {
			s := stand(t)
			form := exchange(walk(t, s, googleAuth, googleAsk(), "owner").Query().Get("code"))
			change.do(form)
			resp := ask(t, s, "POST", googleToken, form)
			require.Equal(t, 400, resp.Status)
			require.Equal(t, "invalid_grant", object(t, resp)["error"])
			require.Equal(t, change.why, object(t, resp)["error_description"])
		})
	}
}

func TestACodeWorksOnceAndASecondUseTakesTheTokensBack(t *testing.T) {
	s := stand(t)
	q := googleAsk()
	q.Set("access_type", "offline")
	form := exchange(walk(t, s, googleAuth, q, "owner").Query().Get("code"))
	first := object(t, ask(t, s, "POST", googleToken, form))
	bearer := "Bearer " + first["access_token"].(string)
	info := "https://openidconnect.googleapis.com/v1/userinfo"
	require.Equal(t, 200, ask(t, s, "GET", info, nil, "Authorization", bearer).Status)

	again := ask(t, s, "POST", googleToken, form)
	require.Equal(t, "The code was used before.", object(t, again)["error_description"])
	require.Contains(t, again.Route, "refused", "the decision log has to say that it was refused")
	require.Equal(t, 401, ask(t, s, "GET", info, nil, "Authorization", bearer).Status)
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {first["refresh_token"].(string)},
		"client_id": {"app-one"}, "client_secret": {"anything"}}
	require.Equal(t, 400, ask(t, s, "POST", googleToken, refresh).Status)
}

func TestCodesAndTokensGrowOld(t *testing.T) {
	s := stand(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	late := walk(t, s, googleAuth, googleAsk(), "owner").Query().Get("code")
	got := object(t, ask(t, s, "POST", googleToken, exchange(walk(t, s, googleAuth, googleAsk(), "owner").Query().Get("code"))))
	now = now.Add(codeLife)
	require.Equal(t, 400, ask(t, s, "POST", googleToken, exchange(late)).Status)
	now = now.Add(tokenLife)
	require.Equal(t, 401, ask(t, s, "GET", "https://openidconnect.googleapis.com/v1/userinfo", nil, "Authorization", "Bearer "+got["access_token"].(string)).Status)
}

func TestTheProofKeyIsChecked(t *testing.T) {
	sum := sha256.Sum256([]byte("the verifier"))
	for name, c := range map[string]struct {
		method, challenge, verifier string
		status                      int
	}{
		"S256":             {"S256", base64.RawURLEncoding.EncodeToString(sum[:]), "the verifier", 200},
		"S256, wrong":      {"S256", base64.RawURLEncoding.EncodeToString(sum[:]), "another", 400},
		"S256, left out":   {"S256", base64.RawURLEncoding.EncodeToString(sum[:]), "", 400},
		"plain":            {"plain", "the verifier", "the verifier", 200},
		"plain by default": {"", "the verifier", "another", 400},
	} {
		t.Run(name, func(t *testing.T) {
			s, q := stand(t), googleAsk()
			q.Set("code_challenge", c.challenge)
			q.Set("code_challenge_method", c.method)
			form := exchange(walk(t, s, googleAuth, q, "owner").Query().Get("code"))
			form.Set("code_verifier", c.verifier)
			require.Equal(t, c.status, ask(t, s, "POST", googleToken, form).Status)
		})
	}
}

func TestAStateThatNeverCameIsNotInvented(t *testing.T) {
	s, q := stand(t), googleAsk()
	q.Del("state")
	require.False(t, walk(t, s, googleAuth, q, "owner").Query().Has("state"))
}

func TestTheBrowserIsOnlySentBackToThisMachine(t *testing.T) {
	s := stand(t)
	for _, to := range []string{"https://app.example.com/callback", "http://localhost.example.com/", "http://10.0.0.4/", "javascript:alert(1)", "app://callback", "//127.0.0.1/", "http://127.0.0.1@example.com/"} {
		q := googleAsk()
		q.Set("redirect_uri", to)
		resp := ask(t, s, "GET", googleAuth+"?"+q.Encode(), nil)
		require.Equal(t, 400, resp.Status, to)
		require.Empty(t, resp.Headers["Location"], to)
		require.Contains(t, string(resp.Body), "which is not this environment")
		require.Contains(t, string(resp.Body), Marker)
	}
	for _, to := range []string{"http://localhost:3000/cb?a=1", "http://127.0.0.1:3000/cb", "http://app.localhost/cb", "http://[::1]:3000/cb"} {
		q := googleAsk()
		q.Set("redirect_uri", to)
		require.True(t, strings.HasPrefix(walk(t, s, googleAuth, q, "owner").String(), to), to)
	}
}

func TestOnAClusterTheAppsAddressIsUnderItsDomain(t *testing.T) {
	m := &schema.Manifest{
		Personas: []schema.Persona{{Name: "owner", Email: "owner@example.test", Login: schema.LoginGoogle}},
		Runtime:  &schema.Runtime{Provider: schema.RuntimeKubernetes, Domain: "preview.example.com", Targets: []schema.RuntimeTarget{{Domain: "eu.example.com"}}},
	}
	s := New(*For(m))
	for to, ok := range map[string]bool{
		"http://web-1.preview.example.com/cb": true, "http://web-1.eu.example.com/cb": true,
		"https://preview.example.com/cb": false, "https://app.example.com/cb": false, "https://evilpreview.example.com/cb": false,
	} {
		q := googleAsk()
		q.Set("redirect_uri", to)
		require.Equal(t, ok, ask(t, s, "GET", googleAuth+"?"+q.Encode(), nil).Status == 200, to)
	}
	m.Runtime.Provider = schema.RuntimeLocal
	require.Empty(t, For(m).Domains)
}

func TestCancelTellsTheAppAndGivesNoCode(t *testing.T) {
	to := walk(t, stand(t), googleAuth, googleAsk(), "")
	require.Equal(t, "access_denied", to.Query().Get("error"))
	require.False(t, to.Query().Has("code"))
	require.Equal(t, "a state+with/marks=", to.Query().Get("state"))
}

func TestGitHubAnswersInItsOwnShapes(t *testing.T) {
	s := stand(t)
	q := url.Values{"client_id": {"app-one"}, "redirect_uri": {back}, "scope": {"read:user user:email"}, "state": {"s"}}
	form := exchange(walk(t, s, "https://github.com/login/oauth/authorize", q, "member").Query().Get("code"))
	form.Del("grant_type")
	first := ask(t, s, "POST", "https://github.com/login/oauth/access_token", form)
	require.Contains(t, first.Headers["Content-Type"], "x-www-form-urlencoded")
	got, err := url.ParseQuery(string(first.Body))
	require.NoError(t, err)
	require.Equal(t, "read:user,user:email", got.Get("scope"))

	person := object(t, ask(t, s, "GET", "https://api.github.com/user", nil, "Authorization", "token "+got.Get("access_token")))
	require.Equal(t, "member", person["login"])
	require.Equal(t, Subject(schema.LoginGitHub, "member@example.test"), json.Number(strings.TrimSuffix(big.NewFloat(person["id"].(float64)).Text('f', 0), ".")).String())
	var list []map[string]any
	require.NoError(t, json.Unmarshal(ask(t, s, "GET", "https://api.github.com/user/emails", nil, "Authorization", "Bearer "+got.Get("access_token")).Body, &list))
	require.Equal(t, "member@example.test", list[0]["email"])

	again := ask(t, s, "POST", "https://github.com/login/oauth/access_token", form, "Accept", "application/json")
	require.Equal(t, 200, again.Status, "GitHub says no with a 200")
	require.Equal(t, "bad_verification_code", object(t, again)["error"])
}

func TestATokenOfTheAppsOwnIsLeftToTheOtherPacks(t *testing.T) {
	_, ok := stand(t).Answer(Request{Host: "api.github.com", Method: "GET", Path: "/user", Header: http.Header{"Authorization": {"Bearer its-own"}}})
	require.False(t, ok)
}

func TestACodeAndATokenOfOneProviderAreNothingToAnother(t *testing.T) {
	s := stand(t)
	form := exchange(walk(t, s, googleAuth, googleAsk(), "owner").Query().Get("code"))
	require.Equal(t, 400, ask(t, s, "POST", "https://login.example.test/acme/oauth/token", form).Status)
	good := ask(t, s, "POST", googleToken, form)
	require.Equal(t, 200, good.Status)
	require.Equal(t, 401, ask(t, s, "GET", "https://login.example.test/acme/userinfo", nil, "Authorization", "Bearer "+object(t, good)["access_token"].(string)).Status)
}

func TestACompanyIssuerIsFoundByDiscovery(t *testing.T) {
	s := stand(t)
	doc := object(t, ask(t, s, "GET", "https://login.example.test/acme/.well-known/openid-configuration", nil))
	require.Equal(t, "https://login.example.test/acme", doc["issuer"])
	to := walk(t, s, doc["authorization_endpoint"].(string), googleAsk(), "owner")
	got := object(t, ask(t, s, "POST", doc["token_endpoint"].(string), exchange(to.Query().Get("code"))))
	claims := verified(t, s, doc["jwks_uri"].(string), got["id_token"].(string))
	require.Equal(t, doc["issuer"], claims["iss"])

	q := googleAsk()
	q.Set("response_mode", "form_post")
	page := ask(t, s, "GET", doc["authorization_endpoint"].(string)+"?"+q.Encode(), nil)
	sent := ask(t, s, "POST", "https://login.example.test/acme/antifailure/sign-in", url.Values{"request": {string(requestField.FindSubmatch(page.Body)[1])}, "person": {"owner"}})
	require.Contains(t, string(sent.Body), `action="`+back+`"`)
	require.Contains(t, string(sent.Body), `name="code"`)
}

func TestGooglesOlderCertificatesHoldTheSameKey(t *testing.T) {
	s := stand(t)
	var held map[string]string
	require.NoError(t, json.Unmarshal(ask(t, s, "GET", "https://www.googleapis.com/oauth2/v1/certs", nil).Body, &held))
	require.Contains(t, held, s.keyID)
	block, _ := pem.Decode([]byte(held[s.keyID]))
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	require.True(t, s.key.PublicKey.Equal(cert.PublicKey))
}

func TestEveryRunHasKeysOfItsOwn(t *testing.T) {
	a, b := stand(t), stand(t)
	at := "https://www.googleapis.com/oauth2/v3/certs"
	require.NotEqual(t, ask(t, a, "GET", at, nil).Body, ask(t, b, "GET", at, nil).Body)
}

func TestAPageTheProviderHasAndTheStandInDoesNotIsSaidPlainly(t *testing.T) {
	for _, at := range []string{"https://github.com/login", "https://accounts.google.com/gsi/client"} {
		resp := ask(t, stand(t), "GET", at, nil)
		require.Equal(t, 404, resp.Status)
		require.Contains(t, string(resp.Body), "no page at this address")
	}
}

func TestWhatIsRememberedIsBounded(t *testing.T) {
	s := stand(t)
	for range keep + 50 {
		ask(t, s, "GET", googleAuth+"?"+googleAsk().Encode(), nil)
	}
	require.Len(t, s.asked.held, keep)
	require.Len(t, s.asked.order, keep)
}

func TestNoAnswersNameOrCodeReachesTheLog(t *testing.T) {
	s := stand(t)
	to := walk(t, s, googleAuth, googleAsk(), "owner")
	resp := ask(t, s, "POST", googleToken, exchange(to.Query().Get("code")))
	require.Equal(t, "google token", resp.Route)
	require.NotContains(t, resp.Route, to.Query().Get("code"))
}
