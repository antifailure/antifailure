package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// The inbox is what makes an agent able to finish a sign up.
//
// A welcome email, a magic link, a one time code: the workflow is waiting on
// one, and in a preview environment nobody should receive it. Capture records
// the message and answers the provider's success shape, and these commands are
// how a person or an agent reads what arrived.

// MessageJSON is one captured message.
type MessageJSON struct {
	At       string   `json:"at"`
	Seq      uint64   `json:"seq"`
	Provider string   `json:"provider"`
	Kind     string   `json:"kind"`
	From     string   `json:"from,omitempty"`
	To       []string `json:"to,omitempty"`
	Subject  string   `json:"subject,omitempty"`
	Text     string   `json:"text,omitempty"`
	HTML     string   `json:"html,omitempty"`
	Links    []string `json:"links,omitempty"`
	Link     string   `json:"link,omitempty"`
	Code     string   `json:"code,omitempty"`
}

func messageJSON(m local.Message) MessageJSON {
	return MessageJSON{
		At: m.AtRaw, Seq: m.Seq, Provider: m.Provider, Kind: m.Kind,
		From: m.From, To: m.To, Subject: m.Subject, Text: m.Text, HTML: m.HTML,
		Links: m.Links, Link: m.Link(), Code: m.Code,
	}
}

// revealHelp is the help text of the reveal flag on every command that can
// print a single use value. Shared so the three commands cannot drift apart.
const revealHelp = "Print codes, links and message bodies. Off by default so a log never holds a single use value"

// redactedValue stands in for a single use value in JSON output without the
// reveal flag. A consumer can still tell that a code or link exists.
const redactedValue = "[redacted]"

// hiddenNote is the hint printed after a value that was not printed.
const hiddenNote = "(use --reveal to print it)"

// messageDoc is the JSON document for one message: exactly messageJSON when
// reveal is set, and the redacted form otherwise.
func messageDoc(m local.Message, reveal bool) MessageJSON {
	doc := messageJSON(m)
	if !reveal {
		doc = redactedMessageJSON(doc)
	}
	return doc
}

// listDocs is the JSON array that `af inbox list -o json` prints.
func listDocs(msgs []local.Message, reveal bool) []MessageJSON {
	docs := listJSON(msgs)
	if !reveal {
		for i := range docs {
			docs[i] = redactedMessageJSON(docs[i])
		}
	}
	return docs
}

// redactedMessageJSON replaces every single use value that is set with
// redactedValue. Empty fields stay empty and are omitted as before, so a
// consumer sees the same shape and can still tell a code or link exists.
func redactedMessageJSON(doc MessageJSON) MessageJSON {
	redact := func(s string) string {
		if s == "" {
			return ""
		}
		return redactedValue
	}
	doc.Code = redact(doc.Code)
	doc.Link = redact(doc.Link)
	doc.Text = redact(doc.Text)
	doc.HTML = redact(doc.HTML)
	if doc.Links != nil {
		links := make([]string, len(doc.Links))
		for i := range links {
			links[i] = redactedValue
		}
		doc.Links = links
	}
	return doc
}

func newInboxCommand(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "inbox",
		Short: "Read the mail and messages the environment sent",
		Long: strings.TrimSpace(`
Every message a captured provider was asked to send is recorded here instead of
being delivered. Nobody receives anything, and the workflow that was waiting on
it can carry on.

The link and code are extracted for you, because an agent following a magic
link should not have to parse HTML to find it.`),
	}
	cmd.AddCommand(newInboxListCommand(env))
	cmd.AddCommand(newInboxGetCommand(env))
	cmd.AddCommand(NewInboxWaitCommand(env))
	return cmd
}

func newInboxListCommand(env *Env) *cobra.Command {
	var limit int
	var branch, to string
	var reveal bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List what the environment sent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			msgs, err := readMessages(cmd, env, branch, limit)
			if err != nil {
				return err
			}
			msgs = filterTo(msgs, to)

			if env.Out.Format == FormatJSON {
				return env.Out.JSON(listDocs(msgs, reveal))
			}
			if len(msgs) == 0 {
				env.Out.Empty(
					"Nothing has been sent yet. Mail and messages appear here as the "+
						"environment's captured providers are asked to send them.",
					"Drive a flow that sends one with", "af test")
				return nil
			}
			rows := make([][]string, 0, len(msgs))
			for _, m := range msgs {
				rows = append(rows, []string{
					fmt.Sprint(m.Seq), shortTime(m.AtRaw), m.Provider,
					m.Recipient(), truncate(m.Subject, 40), containsColumn(m, reveal),
				})
			}
			env.Out.Table([]Column{
				Num("#"), Col("TIME"), Col("VIA"), Col("TO"), Flex("SUBJECT"), Flex("CONTAINS"),
			}, rows)
			env.Out.Println("")
			env.Out.Hint("Read one in full with",
				fmt.Sprintf("af inbox get %d", msgs[len(msgs)-1].Seq))
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "How many messages to show")
	cmd.Flags().StringVar(&to, "to", "", "Only messages addressed to this recipient")
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to read, defaulting to the checked out one")
	cmd.Flags().BoolVar(&reveal, "reveal", false, revealHelp)
	return cmd
}

func newInboxGetCommand(env *Env) *cobra.Command {
	var branch string
	var reveal bool
	cmd := &cobra.Command{
		Use:   "get <number>",
		Short: "Show one message in full",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			msgs, err := readMessages(cmd, env, branch, 500)
			if err != nil {
				return err
			}
			var found *local.Message
			for i := range msgs {
				if fmt.Sprint(msgs[i].Seq) == args[0] {
					found = &msgs[i]
					break
				}
			}
			if found == nil {
				return aferrors.Coded(aferrors.AFNET011,
					"match", "message "+args[0], "timeout", "0s")
			}
			if env.Out.Format == FormatJSON {
				return env.Out.JSON(messageDoc(*found, reveal))
			}
			writeGet(env.Out, *found, reveal)
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to read, defaulting to the checked out one")
	cmd.Flags().BoolVar(&reveal, "reveal", false, revealHelp)
	return cmd
}

// writeGet prints one message for `af inbox get`. Without reveal the code and
// links are counted and the body is not printed, so the text output never holds
// a single use value.
func writeGet(out *Output, m local.Message, reveal bool) {
	out.Section(orPlaceholder(m.Subject, "(no subject)"))
	out.Printf("  From     %s\n", m.From)
	out.Printf("  To       %s\n", strings.Join(m.To, ", "))
	out.Printf("  Sent     %s via %s\n", shortTime(m.AtRaw), m.Provider)
	if !reveal {
		if m.Code != "" {
			out.Printf("  %-8s %s\n", "Code", "hidden")
		}
		if n := len(m.Links); n > 0 {
			out.Printf("  %-8s %d hidden\n", "Links", n)
		}
		out.Println("")
		if strings.TrimSpace(bodyText(m)) != "" {
			out.Printf("  Body hidden. Rerun with --reveal to print it.\n")
		}
		return
	}
	if m.Code != "" {
		out.Printf("  Code     %s\n", out.S(StyleBold, m.Code))
	}
	for i, link := range m.Links {
		label := "Links"
		if i > 0 {
			label = ""
		}
		out.Printf("  %-8s %s\n", label, link)
	}
	out.Println("")
	for _, line := range strings.Split(strings.TrimSpace(bodyText(m)), "\n") {
		out.Printf("  %s\n", line)
	}
}

// bodyText is the readable body of a message: its text, or its HTML as text.
func bodyText(m local.Message) string {
	if m.Text != "" {
		return m.Text
	}
	return htmlToText(m.HTML)
}

// ValidateWaitSelector returns an error when both --to and --persona are set.
func ValidateWaitSelector(to, persona string) error {
	if to != "" && persona != "" {
		return fmt.Errorf("use --to or --persona, not both")
	}
	return nil
}

func NewInboxWaitCommand(env *Env) *cobra.Command {
	var branch, to, subject, persona string
	var since uint64
	var noMint, reveal bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "wait",
		Short: "Block until a matching message arrives",
		Long: strings.TrimSpace(`
Waits for a message, checking what already arrived first.

That order matters. The message has usually been sent before anybody starts
waiting for it, and a wait that only looks forward is how a test passes on a
slow machine and fails on a fast one.

For a persona that signs in by a mailed code or link this command returns the
newest code issued after the wait began or after since. When none has arrived
it asks the branch auth for one once and waits out the per address cooldown
within timeout. af inbox list never makes a code.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := ValidateWaitSelector(to, persona); err != nil {
				return err
			}
			o, manifest, err := orchestratorWithManifest(env, branch)
			if err != nil {
				return err
			}
			target, err := inboxWaitTarget(manifest.Personas, to, persona)
			if err != nil {
				return err
			}
			var sincePtr *uint64
			if cmd.Flags().Changed("since") {
				sincePtr = &since
			}
			msg, err := o.WaitForMessageSince(cmd.Context(), target, subject, sincePtr, !noMint, timeout)
			if err != nil {
				return err
			}
			if env.Out.Format == FormatJSON {
				return env.Out.JSON(messageDoc(msg, reveal))
			}
			now := time.Now()
			if env.Clock != nil {
				now = env.Clock.Now()
			}
			writeWait(env.Out, msg, reveal, now)
			return nil
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "Wait for a message addressed to this recipient")
	cmd.Flags().StringVar(&persona, "persona", "", "Wait for a message for this persona by name")
	cmd.Flags().StringVar(&subject, "subject", "", "Wait for a subject containing this text")
	cmd.Flags().Uint64Var(&since, "since", 0, "Only messages with sequence greater than this")
	cmd.Flags().BoolVar(&noMint, "no-mint", false, "Only wait for what already arrived, do not mint a code")
	cmd.Flags().DurationVar(&timeout, "timeout", 60*time.Second, "How long to wait")
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to read, defaulting to the checked out one")
	cmd.Flags().BoolVar(&reveal, "reveal", false, revealHelp)
	return cmd
}

// writeWait prints the message a wait found. Without reveal the link and code
// are named but not printed, and the age of the message stands in for them.
func writeWait(out *Output, m local.Message, reveal bool, now time.Time) {
	out.Status(out.S(StyleGood, SymbolOK),
		orPlaceholder(m.Subject, "(no subject)"), "to "+m.Recipient())
	if !reveal {
		if ago := issuedAgo(m, now); ago != "" {
			out.Printf("  Issued  %s\n", ago)
		}
		if m.Link() != "" {
			out.Printf("  Link  hidden %s\n", hiddenNote)
		}
		if m.Code != "" {
			out.Printf("  Code  hidden %s\n", hiddenNote)
		}
		return
	}
	if m.Link() != "" {
		out.Printf("  Link  %s\n", m.Link())
	}
	if m.Code != "" {
		out.Printf("  Code  %s\n", m.Code)
	}
}

// issuedAgo says how long ago the message was captured, such as "4s ago". It is
// empty when the capture time cannot be read, and never negative.
func issuedAgo(m local.Message, now time.Time) string {
	at := m.At()
	if at.IsZero() {
		return ""
	}
	d := now.Sub(at).Round(time.Second)
	if d < 0 {
		d = 0
	}
	return d.String() + " ago"
}

func readMessages(cmd *cobra.Command, env *Env, branch string, limit int) ([]local.Message, error) {
	o, err := orchestrator(env, branch, false)
	if err != nil {
		return nil, err
	}
	return o.PersonaMail(cmd.Context(), limit)
}

// listJSON converts messages to the JSON array that `af inbox list -o json` prints.
// Bodies are dropped: Text and HTML are set to empty strings.
func listJSON(msgs []local.Message) []MessageJSON {
	docs := make([]MessageJSON, 0, len(msgs))
	for _, m := range msgs {
		doc := messageJSON(m)
		doc.Text, doc.HTML = "", ""
		docs = append(docs, doc)
	}
	return docs
}

func filterTo(msgs []local.Message, to string) []local.Message {
	if to == "" {
		return msgs
	}
	kept := msgs[:0]
	for _, m := range msgs {
		for _, r := range m.To {
			if strings.EqualFold(r, to) {
				kept = append(kept, m)
				break
			}
		}
	}
	return kept
}

// summarize says what is in a message that somebody might want.
func summarize(m local.Message) string {
	var parts []string
	if m.Code != "" {
		parts = append(parts, "code "+m.Code)
	}
	if n := len(m.Links); n == 1 {
		parts = append(parts, "1 link")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d links", n))
	}
	return strings.Join(parts, ", ")
}

// containsColumn is the CONTAINS column of `af inbox list`.
func containsColumn(m local.Message, reveal bool) string {
	if reveal {
		return summarize(m)
	}
	return summarizeHidden(m)
}

// summarizeHidden says what is in a message without printing any of it. A code
// is never shown even in part, so the text names it and nothing else.
func summarizeHidden(m local.Message) string {
	var parts []string
	if m.Code != "" {
		parts = append(parts, "code (hidden)")
	}
	if n := len(m.Links); n == 1 {
		parts = append(parts, "1 link (hidden)")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d links (hidden)", n))
	}
	return strings.Join(parts, ", ")
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func orPlaceholder(s, placeholder string) string {
	if strings.TrimSpace(s) == "" {
		return placeholder
	}
	return s
}

// htmlToText makes an HTML body readable in a terminal.
//
// Not a parser, and not trying to be. It strips tags and collapses whitespace,
// which is enough to read a transactional email and find the sentence with the
// code in it.
func htmlToText(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '<':
			depth++
		case r == '>':
			if depth > 0 {
				depth--
				b.WriteByte('\n')
			}
		case depth == 0:
			b.WriteRune(r)
		}
	}
	var lines []string
	for _, line := range strings.Split(b.String(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, unescapeEntities(line))
		}
	}
	return strings.Join(lines, "\n")
}

func unescapeEntities(s string) string {
	return strings.NewReplacer(
		"&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`,
		"&#39;", "'", "&nbsp;", " ",
	).Replace(s)
}
