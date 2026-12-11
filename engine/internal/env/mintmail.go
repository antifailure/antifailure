package env

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// mintedFresh is how long a code the engine made stays the one the inbox
// shows. The runner reads the inbox every second or so during a sign in, and a
// new code on every read would replace the one it is about to type.
const mintedFresh = 30 * time.Second

// authAdminer is a database provider that can say where a branch's auth admin
// API is and give the key that opens it. Only a hosted Supabase branch can.
type authAdminer interface {
	AuthAdmin(ctx context.Context, b provider.Branch) (string, secrets.Value, error)
}

// emailedPersona is the manifest persona signing in by a mailed code or link
// with this address, if there is one.
func (o *Orchestrator) emailedPersona(to string) (schema.Persona, bool) {
	for _, p := range o.opts.Manifest.Personas {
		if (p.Login == schema.LoginEmailCode || p.Login == schema.LoginMagicLink) &&
			p.Email != "" && strings.EqualFold(p.Email, to) {
			return p, true
		}
	}
	return schema.Persona{}, false
}

// mintPersonaMail makes the message a persona's sign in mail would have
// carried, without any mail being sent.
//
// A hosted Supabase branch's mailer cannot send (fifth Posthouse proof: "Error
// sending magic link email"), and the egress proxy that captures an
// application's own mail never sees the platform's, so the inbox stayed empty
// and every persona stopped at the code step. The branch's auth admin API makes
// the same token on request, and the result goes where the runner already
// looks. The second return is false, with no error, when this environment is
// not one that can do it, and the wait carries on as before.
func (o *Orchestrator) mintPersonaMail(ctx context.Context, to string) (local.Message, bool, error) {
	if _, ok := o.emailedPersona(to); !ok {
		return local.Message{}, false, nil
	}
	s, err := o.openReading(ctx)
	if err != nil {
		return local.Message{}, false, err
	}
	defer s.close()
	return o.mintFor(ctx, s, to)
}

// mintFor is mintPersonaMail for a session the caller holds.
func (o *Orchestrator) mintFor(ctx context.Context, s *session, to string) (local.Message, bool, error) {
	if _, ok := o.emailedPersona(to); !ok {
		return local.Message{}, false, nil
	}
	admin, ok := s.dbProv.(authAdminer)
	if !ok {
		return local.Message{}, false, nil
	}
	b := o.environmentBranch(ctx, s)
	if b.ProviderRef == "" {
		return local.Message{}, false, nil
	}
	base, key, err := admin.AuthAdmin(ctx, b)
	if err != nil {
		return local.Message{}, false, err
	}
	o.opts.Redactor.Register(key.Reveal())
	minted, err := personas.MintSignIn(ctx, &http.Client{Timeout: 20 * time.Second}, base, key, to)
	if err != nil {
		return local.Message{}, false, err
	}
	now := o.opts.Clock.Now()
	msg := local.Message{
		Event: "message", AtRaw: now.UTC().Format(time.RFC3339Nano),
		Provider: "supabase-auth", Kind: "email",
		From: "supabase-auth", To: []string{to},
		Subject: "Your sign in code (made by Antifailure, not mailed)",
		Code:    minted.Code,
	}
	if minted.Link != "" {
		msg.Links = []string{minted.Link}
	}
	return msg, true, nil
}

// mintedFile holds the codes the engine made for this environment, so a second
// `af inbox` process shows the same one the first did.
func (o *Orchestrator) mintedFile() string {
	return filepath.Join(o.opts.Root, StateDir, "minted-"+o.envID+".json")
}

func (o *Orchestrator) readMinted() []local.Message {
	body, err := os.ReadFile(o.mintedFile())
	if err != nil {
		return nil
	}
	var out []local.Message
	if json.Unmarshal(body, &out) != nil {
		return nil
	}
	return out
}

func (o *Orchestrator) writeMinted(msgs []local.Message) {
	body, err := json.Marshal(msgs)
	if err != nil {
		return
	}
	// Owner only: it holds sign in codes for the environment's personas.
	_ = os.WriteFile(o.mintedFile(), body, 0o600)
}

// PersonaMail is what the environment's inbox holds when a persona signs in by
// a mailed code: the capture, plus a current code the engine made for each such
// persona. It is what `af inbox list` and `af inbox wait` read, and the only
// reader that makes anything, so a read by something else (the security
// baseline) never rotates a code.
//
// A code made here gets a sequence number one above everything the inbox holds,
// so the runner, which only accepts messages newer than the highest it saw
// before it pressed the button, treats it as new. Proxy captures that arrive
// later count on from their own sequence, which can equal one of these; a run
// that mixes the two can miss a capture, and this is named in the docs.
func (o *Orchestrator) PersonaMail(ctx context.Context, limit int) ([]local.Message, error) {
	captured, err := o.Messages(ctx, limit)
	if err != nil {
		return nil, err
	}
	var emailed []schema.Persona
	for _, p := range o.opts.Manifest.Personas {
		if p.Login == schema.LoginEmailCode || p.Login == schema.LoginMagicLink {
			emailed = append(emailed, p)
		}
	}
	if len(emailed) == 0 {
		return captured, nil
	}

	minted := o.readMinted()
	highest := uint64(0)
	for _, m := range captured {
		if m.Seq > highest {
			highest = m.Seq
		}
	}
	for _, m := range minted {
		if m.Seq > highest {
			highest = m.Seq
		}
	}
	changed := false
	for _, p := range emailed {
		fresh := false
		for _, m := range minted {
			if strings.EqualFold(m.Recipient(), p.Email) && o.opts.Clock.Since(m.At()) < mintedFresh {
				fresh = true
			}
		}
		if fresh {
			continue
		}
		msg, ok, err := o.mintPersonaMail(ctx, p.Email)
		if err != nil {
			o.progress("could not make a sign in code for " + p.Email + ": " + err.Error())
			continue
		}
		if !ok {
			continue
		}
		highest++
		msg.Seq = highest
		minted = append(minted, msg)
		changed = true
	}
	if changed {
		o.writeMinted(minted)
	}
	all := append(append([]local.Message{}, captured...), minted...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Seq < all[j].Seq })
	return all, nil
}
