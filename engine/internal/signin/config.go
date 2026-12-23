// Package signin answers for Google, GitHub or a company's OpenID Connect issuer
// inside an environment.
//
// An application whose only door is "Continue with Google" could not be tested,
// because the usual way through it is somebody's real Google account. The
// environment's network belongs to the engine, so the provider's own addresses are
// answered here instead: the application is sent to the provider, comes back with a
// code and changes it for a token, all in its own unchanged code.
//
// It is a mock like any other. The manifest gains ordinary mock rules for the
// provider's addresses, and the sidecar asks this package first when one of them is
// requested. See mockpack.Pack.SignIn.
//
// Everything here is the standard library, because it runs inside the sidecar,
// whose image is built with no module downloads.
package signin

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// PackName is what the decision log says answered.
const PackName = "test-sign-in"

// Config is who can sign in, and with which provider.
type Config struct {
	Providers []Provider `json:"providers"`
	// Domains are what this environment's own hosts are under, on a cluster. One on
	// this machine needs none.
	Domains []string `json:"domains,omitempty"`
}

// Provider is one provider this environment answers for.
type Provider struct {
	Kind schema.LoginStrategy `json:"kind"`
	// Issuer is set for oidc, exactly as the application is given it.
	Issuer string   `json:"issuer,omitempty"`
	People []Person `json:"people"`
}

// Person is one persona, as the provider knows them.
type Person struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// For reads the personas that sign in with a provider. It is nil when there are none.
func For(m *schema.Manifest) *Config {
	if m == nil {
		return nil
	}
	var out Config
	for _, kind := range []schema.LoginStrategy{schema.LoginGoogle, schema.LoginGitHub, schema.LoginOIDC} {
		var people []Person
		for _, p := range m.Personas {
			if p.Login == kind {
				people = append(people, Person{Name: p.Name, Email: p.Email})
			}
		}
		if len(people) == 0 {
			continue
		}
		one := Provider{Kind: kind, People: people}
		if kind == schema.LoginOIDC {
			one.Issuer = IssuerOf(m.Auth)
		}
		out.Providers = append(out.Providers, one)
	}
	if len(out.Providers) == 0 {
		return nil
	}
	if r := m.Runtime; r != nil && r.Provider == schema.RuntimeKubernetes {
		out.Domains = append(out.Domains, r.Domain)
		for _, t := range r.Targets {
			out.Domains = append(out.Domains, t.Domain)
		}
	}
	return &out
}

// IssuerOf is the issuer the manifest's auth block names. A domain is an Auth0
// tenant, whose issuer ends in a slash that applications compare.
func IssuerOf(a *schema.Auth) string {
	switch {
	case a == nil:
		return ""
	case a.URL != "":
		return a.URL
	case a.Domain != "":
		return "https://" + a.Domain + "/"
	}
	return ""
}

// CheckIssuer says why an issuer cannot be answered for, or nothing.
func CheckIssuer(issuer string) error {
	u, err := url.Parse(issuer)
	switch {
	case issuer == "":
		return errors.New("no issuer is named")
	case err != nil:
		return errors.New("it is not an address")
	case u.Scheme != "https" || u.Hostname() == "":
		return errors.New("it does not start with https://")
	case u.Port() != "" && u.Port() != "443":
		return errors.New("it names a port, and only 443 is answered")
	case u.RawQuery != "" || u.Fragment != "" || u.User != nil:
		return errors.New("it holds more than a host and a path")
	}
	return nil
}

// Title is the provider's name in a sentence.
func (p Provider) Title() string {
	switch p.Kind {
	case schema.LoginGoogle:
		return "Google"
	case schema.LoginGitHub:
		return "GitHub"
	}
	if u, err := url.Parse(p.Issuer); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "the company login"
}

// address is a host and the part of it the provider's sign in uses.
type address struct{ host, path string }

func (p Provider) addresses() []address {
	switch p.Kind {
	case schema.LoginGoogle:
		return []address{
			{"accounts.google.com", "/"}, {"oauth2.googleapis.com", "/"},
			{"openidconnect.googleapis.com", "/"}, {"www.googleapis.com", "/oauth2"},
		}
	case schema.LoginGitHub:
		// The whole of /login, so that the real password form cannot be opened by a
		// rule that allows github.com for something else.
		return []address{{"github.com", "/login"}, {"api.github.com", "/user"}}
	case schema.LoginOIDC:
		if CheckIssuer(p.Issuer) == nil {
			u, _ := url.Parse(p.Issuer)
			return []address{{strings.ToLower(u.Hostname()), "/"}}
		}
	}
	return nil
}

// Hosts are the hosts the stand in answers for.
func (c *Config) Hosts() []string {
	var out []string
	for _, p := range c.Providers {
		for _, a := range p.addresses() {
			out = append(out, a.host)
		}
	}
	return out
}

// Rules are the egress rules that send the provider's sign in addresses to the
// stand in. A path outranks a rule for the same host without one, so a rule that
// allows the host for something else does not open its sign in.
func (c *Config) Rules() []schema.EgressRule {
	if c == nil {
		return nil
	}
	var out []schema.EgressRule
	for _, p := range c.Providers {
		for _, a := range p.addresses() {
			out = append(out, schema.EgressRule{
				Host: a.host, Paths: []string{a.path}, Mode: schema.ModeMock,
				Note: "Antifailure's test sign in answers here, because a persona signs in with " + p.Title(),
			})
		}
	}
	return out
}

// Probe is a request that must never leave the environment.
type Probe struct{ Host, Method, Path string }

// Probes are the requests a sign in makes, for proving that no rule lets one out.
func (c *Config) Probes() []Probe {
	if c == nil {
		return nil
	}
	var out []Probe
	for _, p := range c.Providers {
		for _, e := range p.endpoints() {
			for _, method := range []string{"GET", "POST"} {
				out = append(out, Probe{Host: e.host, Method: method, Path: e.path})
			}
		}
		if p.Kind == schema.LoginGitHub {
			out = append(out, Probe{Host: "github.com", Method: "GET", Path: "/login"})
		}
	}
	return out
}

// Subject is the identifier the provider gives a person. It follows from the address
// alone, so the account link written into the branch and the token agree without
// either being told about the other.
func Subject(kind schema.LoginStrategy, email string) string {
	sum := sha256.Sum256([]byte("antifailure test sign in\x00" + string(kind) + "\x00" + strings.ToLower(email)))
	n := binary.BigEndian.Uint64(sum[:8])
	switch kind {
	case schema.LoginGoogle:
		// Google's are 21 digits. No database column of a number holds one, which is a
		// bug an application can have and this should show.
		return fmt.Sprintf("1%020d", n)
	case schema.LoginGitHub:
		// GitHub's are numbers, and its newest have nine digits.
		return strconv.FormatUint(900_000_000+n%99_999_999, 10)
	}
	return "test|" + hex.EncodeToString(sum[:12])
}
