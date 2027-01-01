package env

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A database whose sessions could not be removed has to go. When it stays, it counts
// against the change, whoever made it, and whichever run or process looks at it next. So
// the state of this checkout remembers it until the database is gone or was emptied.

// heldNote is what is remembered of such a database.
type heldNote struct {
	Ref string `json:"ref"`
	// Provider, Account and ID are where it is, and what tells it from the next one with the
	// same reference. See identify.
	Provider string `json:"provider,omitempty"`
	Account  string `json:"account,omitempty"`
	ID       string `json:"id,omitempty"`
	// Source says that its address is that of production, or with Unsure that it could not be
	// told from it. Both are kept under sourceKey.
	Source bool `json:"-"`
	Unsure bool `json:"-"`
}

func heldKey(envID string) string { return "sessions_held:" + envID }

// noteHeld remembers that a branch still has its sessions, or with nil that it has not. It
// never takes back that the branch may be production, and "could not be compared" never
// takes the place of "the same".
func (o *Orchestrator) noteHeld(ctx context.Context, s *session, envID string, note *heldNote) error {
	if s.db == nil || envID == "" {
		return nil
	}
	value := ""
	if note != nil {
		o.identify(ctx, s, envID, note)
		raw, err := json.Marshal(note)
		if err != nil {
			return err
		}
		value = string(raw)
		if note.Source {
			value := "same"
			if was, err := s.db.Meta(ctx, sourceKey(envID)); note.Unsure && err == nil && (was == "" || was == unsureNote) {
				value = unsureNote
			}
			if err := s.db.SetMeta(context.WithoutCancel(ctx), sourceKey(envID), value); err != nil {
				return err
			}
		}
	} else if was, err := s.db.Meta(ctx, heldKey(envID)); err == nil && was == "" {
		return nil
	}
	return s.db.SetMeta(context.WithoutCancel(ctx), heldKey(envID), value)
}

// forgetHeld is for a database that is not there any more.
func (o *Orchestrator) forgetHeld(ctx context.Context, s *session, envID string) error {
	if s.db == nil {
		return nil
	}
	if err := s.db.SetMeta(context.WithoutCancel(ctx), sourceKey(envID), ""); err != nil {
		return err
	}
	return o.noteHeld(ctx, s, envID, nil)
}

// HeldDatabaseError says that a database was not removed which can still hold the sessions
// of real people.
type HeldDatabaseError struct {
	// Name is what the database is called where it is hosted.
	Name string
	// Source says that it may be production itself, so nobody may be told to delete it. With
	// Unsure its address could not be compared, and otherwise it was the same.
	Source, Unsure bool

	other  string // see whereabouts
	unseen error
	said   string
	err    error
}

func (e *HeldDatabaseError) Error() string { return e.said }
func (e *HeldDatabaseError) Unwrap() error { return e.err }

// Advice names the database and says what a person has to do about it.
func (e *HeldDatabaseError) Advice() string {
	kept := "The database " + e.Name + " was not deleted, and it can still hold real people's sessions. "
	if e.Source {
		kept += "Its address is that of your production database"
		if e.Unsure {
			kept += ", or could not be told from it"
		}
		kept += ". Do not delete it before you have made sure that it is a copy. "
	}
	switch {
	case e.unseen != nil || e.other != "":
		return kept + whatToDo(e.other, e.unseen)
	case e.Source && e.Unsure:
		return kept + "Correct the address of production and run the command again, which compares them once more. " +
			"If it is a copy, delete it where your databases are hosted and run the command again."
	case e.Source:
		return kept + "If it is one, delete it where your databases are hosted and run the command again. If it may be production, " + leaveIt
	}
	return kept + "Delete it where your databases are hosted, and then run 'af down' again. " +
		"Or empty its session tables there and start the app copy again, which checks them."
}

const leaveIt = "leave it there, correct your settings, and use another git branch for the app copy, for example with --branch."

// whatToDo is about a database that is not the copy any more, or that nobody can find.
func whatToDo(other string, unseen error) string {
	if errors.As(unseen, new(errMoved)) {
		return "Nobody can say now whether it is still there. " + useOldSettings +
			" If that is not possible, use another git branch for the app copy, for example with --branch."
	}
	if unseen != nil {
		return "Nobody can say now whether it is still there. Run the command again when that can be told. " +
			"If it never can, use another git branch for the app copy, for example with --branch."
	}
	return other + " If nobody needs it, delete it where your databases are hosted and run the command again. If somebody uses it, " + leaveIt
}

// leftDatabase is a database that must stay as it is. When something is remembered of it,
// it can still hold real people's sessions, and it becomes a HeldDatabaseError.
type leftDatabase struct {
	Name, ref      string
	Source, Unsure bool
	noted          bool
	why            string
	other          string
	unseen         error
}

func (e *leftDatabase) Error() string {
	return "The database " + e.Name + " was not deleted. " + whatToDo(e.other, e.unseen) + whyUnseen(e.unseen)
}
func (e *leftDatabase) Unwrap() error { return e.unseen }

func (e *leftDatabase) held() *HeldDatabaseError {
	held := &HeldDatabaseError{Name: e.Name, Source: e.Source, Unsure: e.Unsure, other: e.other, unseen: e.unseen}
	held.said = held.Advice() + whyUnseen(e.unseen)
	return held
}

// whyUnseen are the words of the provider, which are not part of the advice: they can hold
// anything.
func whyUnseen(err error) string {
	if err == nil {
		return ""
	}
	return " Why it cannot be told: " + strings.TrimSuffix(err.Error(), ".") + "."
}

// stillHeld adds to the outcome of a removal what is remembered of the database. One that
// is there still is an error also when the removal had nothing to say against that.
func (o *Orchestrator) stillHeld(ctx context.Context, s *session, envID string, outcome error) error {
	var known *HeldDatabaseError
	note, noted := o.heldNoteOf(ctx, s, envID)
	if !noted || errors.As(outcome, &known) {
		return outcome
	}
	w := o.lookFor(ctx, s, envID, note.Ref, note, true)
	// Where one database cannot be looked for, a removal that worked and an empty list are all
	// that can be had. That is not enough for one that may be production.
	gone := w.gone || w.noWay && outcome == nil && !note.Source
	if gone && (outcome == nil || errors.Is(outcome, errNoBranchMadeHere)) {
		if cerr := o.forgetHeld(ctx, s, envID); cerr != nil {
			return errors.Join(outcome, cerr)
		}
		return outcome
	}
	held := &HeldDatabaseError{Name: w.name, Source: note.Source, Unsure: note.Unsure, other: w.other, unseen: w.unseen}
	held.said = held.Advice() + whyUnseen(w.unseen)
	why := "It is still there, and this checkout has no record that it made it."
	switch {
	case outcome == nil:
		why = "It is still there after it was to be deleted, or another run uses it now."
	case !errors.Is(outcome, errNoBranchMadeHere):
		held.err, why = outcome, reasonOf(outcome)
	}
	if held.err != nil || w.unseen == nil && w.other == "" {
		held.said += " Why it was not deleted: " + why
	}
	return held
}

// hostedName is the name under which the provider lists the database of an environment, and
// whether it does. ref is the reference it had.
func (o *Orchestrator) hostedName(ctx context.Context, s *session, envID, ref string) (string, bool, error) {
	name := ref
	if name == "" {
		name = envID
	}
	if s.dbProv == nil {
		return name, true, nil // The manifest names no database any more, so nobody can look.
	}
	if insp, ok := s.dbProv.(provider.BranchInspector); ok {
		ex, there, err := insp.Existing(ctx, envID)
		if err == nil && there && ref != "" && ex.Branch.ProviderRef != "" && ex.Branch.ProviderRef != ref {
			there = false // another run replaced it by a new one
		}
		return name, there, err
	}
	held, err := s.dbProv.Inventory(ctx)
	i := slices.IndexFunc(held, func(r provider.Resource) bool { return r.EnvID == envID && r.Kind != "golden" })
	if i >= 0 {
		return nameOf(held[i]), true, nil
	}
	if store, ok := s.dbProv.(branchOwner); ok {
		there, refusal := store.CheckBranch(ctx, envID)
		return name, there || refusal != nil, nil
	}
	return name, false, err
}

// withHeld is the error of a run whose app copy was removed, with what a person has to do
// about the database that was not.
func (o *Orchestrator) withHeld(cause error, td *Teardown) error {
	var coded *aferrors.Error
	if td.held == nil || !aferrors.As(cause, &coded) || coded.Code() != aferrors.AFDB053 {
		return cause
	}
	said, held := *coded, *td.held
	said.Fields = map[string]string{"reason": strings.TrimSuffix(coded.Fields["reason"], ".") + ". " + o.hide(held.Advice())}
	held.err, held.said = &said, said.Error()
	return &held
}

func viewsKey(envID string) string { return "sessions_views:" + envID }

// viewsLeft says whether an earlier start removed rows from this database and may have left
// a stored view that shows them. The rows are gone by now, so nothing else tells it.
func (o *Orchestrator) viewsLeft(ctx context.Context, s *session, envID string) bool {
	if s.db == nil || envID != o.envID {
		return false
	}
	was, err := s.db.Meta(ctx, viewsKey(envID))
	return was != "" || err != nil
}

// noteViewsLeft remembers it for the next start. Only the database of the app copy itself
// has one: the temporary copies are used once.
func (o *Orchestrator) noteViewsLeft(ctx context.Context, s *session, envID string, left bool) error {
	if s.db == nil || envID != o.envID || left == o.viewsLeft(ctx, s, envID) {
		return nil
	}
	value := ""
	if left {
		value = "left"
	}
	return s.db.SetMeta(context.WithoutCancel(ctx), viewsKey(envID), value)
}
