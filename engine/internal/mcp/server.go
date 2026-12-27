package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"sync/atomic"
)

// The protocol versions this server speaks, newest first.
//
// A client naming one of these gets it back. A client naming anything else
// gets the newest, which is what the specification asks for: the version is
// negotiated rather than demanded, and a client too old or too new is told
// what it is talking to rather than disconnected.
var supportedProtocols = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// serverName identifies this implementation in the handshake.
const serverName = "antifailure"

// Handler runs one tool call.
//
// It returns the result document, or a fault. It never returns both, and it
// never returns a bare error: everything a caller sees has passed through the
// closed vocabulary in errors.go.
type Handler func(ctx context.Context, call *Call, args map[string]any) (any, *Fault)

// Tool is one published capability.
type Tool struct {
	// Name is what the caller invokes.
	Name string
	// Title is a short human label for a tool picker.
	Title string
	// Description is what the model reads to decide whether to call it. It
	// says what question the tool answers and what it costs. It never
	// describes a way to weaken an experiment, because there is not one.
	Description string
	// Input is the argument schema, which is both validated and published.
	Input *Schema
	// Handler runs the call.
	Handler Handler
	// ReadOnly marks a tool that observes without changing anything. It is
	// published as a hint so a client can decide what to prompt for.
	ReadOnly bool
	// Destructive marks a tool that removes something the caller owns and
	// cannot get back by calling again.
	//
	// It is published as the protocol's destructiveHint, which is what a
	// client uses to decide whether to stop and ask a person. That makes it a
	// claim rather than a label: the hint used to be false on every tool, with
	// a comment saying nothing here destroys anything a caller owns, which was
	// true while every tool made a throwaway environment and removed it again.
	// A tool that deletes somebody's environments or their masked copies of
	// production breaks that, and publishing false for one of those would be
	// this server telling a client it is safe to run unattended.
	Destructive bool
}

// Call is the per call context handed to a handler.
//
// Caller and Project are established by the server, never by the arguments of
// the call. That distinction is the whole of rule five: a field in a tool's
// arguments can narrow what a call does, and can never widen who it is or what
// it may reach.
type Call struct {
	// Caller identifies the connected client, from the initialize handshake.
	//
	// It is NOT an authenticated identity and must never be used to decide
	// what is permitted. This server speaks over standard input and output to
	// a client that started it, so it runs with exactly the privileges of the
	// person who launched it and there is nobody else on the connection to be
	// distinguished from. The name is used only to partition idempotency
	// keys, so that two clients sharing a checkout do not collide on a key,
	// and for the server log.
	Caller string
	// Project is the repository this server was started against. Fixed at
	// startup, identical for every call, and never taken from arguments.
	Project string

	// log is the server's diagnostic stream, standard error, so that a
	// handler that has something for the operator writes it where every other
	// diagnostic goes and never onto the protocol stream.
	log io.Writer
}

// Logf writes one diagnostic line to the server log.
//
// Nothing written here reaches a caller. A handler that logs text a caller
// supplied bounds and neutralises it first, because the log is read by a
// person at a terminal and a newline in an argument would forge a line.
func (c *Call) Logf(format string, args ...any) {
	if c == nil || c.log == nil {
		return
	}
	_, _ = fmt.Fprintf(c.log, "af mcp: "+format+"\n", args...)
}

// Server serves the Model Context Protocol over a pair of streams.
type Server struct {
	tools map[string]*Tool
	order []string

	store   *Store
	project string
	// log receives every diagnostic. It is standard error, always, and the
	// reason is in the package comment: one human readable line on standard
	// output corrupts the session.
	log io.Writer

	mu          sync.Mutex
	out         *frameWriter
	initialized bool
	caller      string

	// The fields below belong to the read loop. Every call is handled on it,
	// one at a time, so they need no lock.

	// open is the tools that tools/list shows. Nil shows every tool.
	open map[string]bool
	// listUnread says the list changed and the client has not read it since.
	listUnread bool
	// bind finds the project before a call that needs one. Nil means the
	// server was built with its project already known.
	bind func(ctx context.Context) (id string, err error)
	// missing is why there is no project yet, or nil when there is one.
	missing error
}

// NewServer builds a server bound to one project and one run store.
//
// log must not be the same stream as the protocol output. There is no way for
// this package to check that, so it is stated here and honoured at the one
// place a server is constructed.
func NewServer(project string, store *Store, log io.Writer) *Server {
	if log == nil {
		log = io.Discard
	}
	return &Server{
		tools: map[string]*Tool{}, store: store,
		project: project, log: log,
	}
}

// Register publishes a tool. Registering the same name twice is a programming
// error and panics at startup rather than serving two meanings for one name.
func (s *Server) Register(t *Tool) {
	if _, exists := s.tools[t.Name]; exists {
		panic(fmt.Sprintf("mcp: the tool %q is registered twice", t.Name))
	}
	t.Input = projectIDOptional(t.Input)
	s.tools[t.Name] = t
	s.order = append(s.order, t.Name)
	sort.Strings(s.order)
}

// projectIDOptional lets a caller leave project_id out. A server serves one
// project, so there is nothing to choose, and a wrong value is still refused.
//
// It is done here, for every tool, so that no tool can ask for it on its own.
func projectIDOptional(in *Schema) *Schema {
	if in == nil {
		return nil
	}
	out := *in
	out.Required = nil
	for _, name := range in.Required {
		if name != "project_id" {
			out.Required = append(out.Required, name)
		}
	}
	return &out
}

// ShowOnly limits tools/list to these tools until find_tools opens more. Every
// other registered tool still answers a call made by its name.
func (s *Server) ShowOnly(names []string) {
	s.open = map[string]bool{}
	for _, name := range names {
		if _, known := s.tools[name]; !known {
			panic(fmt.Sprintf("mcp: the default tool %q is not registered", name))
		}
		s.open[name] = true
	}
}

// listed reports whether tools/list shows a tool.
func (s *Server) listed(name string) bool { return s.open == nil || s.open[name] }

// openTool adds a tool to tools/list, and reports whether that changed it.
func (s *Server) openTool(name string) bool {
	if s.listed(name) {
		return false
	}
	s.open[name] = true
	return true
}

// toolsChanged tells the client to read tools/list again.
func (s *Server) toolsChanged() {
	s.listUnread = true
	s.send(map[string]any{"jsonrpc": jsonRPCVersion, "method": "notifications/tools/list_changed"})
}

// logf writes one diagnostic line to standard error.
func (s *Server) logf(format string, args ...any) {
	_, _ = fmt.Fprintf(s.log, "af mcp: "+format+"\n", args...)
}

// Serve reads frames until the input ends or the context is cancelled.
//
// It returns nil for an ordinary end of stream, which is how a client closes a
// session. Nothing a client can send makes this function return early: a
// malformed frame, an oversized frame, an unknown method and a panicking tool
// are each answered and the loop continues. A server that could be stopped by
// one bad message would be a server a single confused client could take down.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	reader := newFrameReader(in, maxFrameBytes)
	s.mu.Lock()
	s.out = newFrameWriter(out)
	s.mu.Unlock()

	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		frame, err := reader.readFrame()
		switch {
		case err == nil:
		case errors.Is(err, errFrameTooLarge):
			s.logf("refused a frame larger than %d bytes", maxFrameBytes)
			// Answered with a null id, because the frame was never parsed and
			// its id is unknown. That is what the specification prescribes for
			// a message that could not be read.
			s.respondError(nil, codeInvalidRequest,
				fmt.Sprintf("The message exceeds the maximum of %d bytes.", maxFrameBytes), nil)
			continue
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			return nil
		default:
			// A closed pipe is how a client disconnects and is not a failure
			// worth reporting as one.
			s.logf("reading from the client: %v", err)
			return nil
		}

		var req request
		if err := json.Unmarshal(frame, &req); err != nil {
			s.respondError(nil, codeParseError, "The message is not valid JSON.", nil)
			continue
		}
		if req.JSONRPC != jsonRPCVersion || req.Method == "" {
			// A notification with a bad envelope is dropped rather than
			// answered, because answering a notification is itself a protocol
			// error.
			if !req.isNotification() {
				s.respondError(req.ID, codeInvalidRequest,
					"The message is not a JSON-RPC 2.0 request.", nil)
			}
			continue
		}
		s.dispatch(ctx, req)
	}
}

// dispatch routes one request and guarantees a reply for anything that is not
// a notification.
//
// The recover is not decoration. A panic in a tool would otherwise unwind
// through Serve and end the session, taking every other pending answer with
// it; here it becomes one internal error on one call and the session
// continues.
func (s *Server) dispatch(ctx context.Context, req request) {
	defer func() {
		if r := recover(); r != nil {
			s.logf("the method %s panicked: %v", req.Method, r)
			if !req.isNotification() {
				s.respondError(req.ID, codeInternalError,
					"The server failed to complete this call.", nil)
			}
		}
	}()

	switch req.Method {
	case "initialize":
		s.handleInitialize(req)
	case "notifications/initialized", "notifications/cancelled":
		// Notifications. Nothing to answer and nothing to do: this server
		// holds no per request state a cancellation notice could release,
		// because a long experiment is cancelled through cancel_rehearsal_run
		// rather than through the transport.
	case "ping":
		s.respond(req.ID, map[string]any{})
	case "tools/list":
		s.handleToolsList(req)
	case "tools/call":
		s.handleToolsCall(ctx, req)
	default:
		if req.isNotification() {
			return
		}
		s.respondError(req.ID, codeMethodNotFound,
			fmt.Sprintf("This server does not serve the method %q.", req.Method), nil)
	}
}

// initializeParams is the client half of the handshake.
type initializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
	ClientInfo      struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"clientInfo"`
}

func (s *Server) handleInitialize(req request) {
	var p initializeParams
	if len(req.Params) > 0 {
		// A handshake that will not decode is answered with the defaults
		// rather than refused. The client has told us its version in a shape
		// we do not recognise, which is exactly the case version negotiation
		// exists for.
		_ = json.Unmarshal(req.Params, &p)
	}

	version := supportedProtocols[0]
	for _, v := range supportedProtocols {
		if p.ProtocolVersion == v {
			version = v
			break
		}
	}
	caller := p.ClientInfo.Name
	if caller == "" {
		caller = "unknown-client"
	}
	if len(caller) > 128 {
		caller = caller[:128]
	}

	s.mu.Lock()
	s.initialized = true
	s.caller = caller
	s.mu.Unlock()
	if listChangedIgnoredBy[caller] {
		s.open = nil
	}

	s.logf("session with %s, protocol %s, project %q", caller, version, s.project)
	s.respond(req.ID, map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			// find_tools adds specialist tools to the list during a session.
			"tools": map[string]any{"listChanged": true},
		},
		"serverInfo": map[string]any{
			"name": serverName, "version": engineVersion(), "title": "Antifailure",
		},
		"instructions": s.instructions(),
	})
}

// instructions is what a client shows a model about this server. Some clients
// load only this and the tool names at first, so it says which tool to call.
func (s *Server) instructions() string {
	where := "This server serves one project."
	if name := shownName(s.project); name != "" {
		where = fmt.Sprintf("This server serves the project %q.", name)
	}
	if s.missing != nil {
		where = "This server has no project yet. " + noProjectFault(s.missing).document().Detail
	}
	return "Antifailure tests a change on an app copy before you merge it. An app copy is a " +
		"temporary copy of your app, with a copy of your database in which personal " +
		"details are replaced.\n\n" +
		where + " project_id is optional. If you pass another project's name, the call is " +
		"refused.\n\nAfter you edit code, call check_change. It returns a run_id. Poll " +
		"get_rehearsal_run with it. The finished run says whether the change may " +
		"merge, what is wrong and what to do next. INCONCLUSIVE means there is no " +
		"answer, and NOT CHECKED means that nothing looked. Neither is ever a " +
		"pass.\n\nYour tool list is short on purpose. Call find_tools with a plain " +
		"question to open a specialist tool, for example to read captured email, send " +
		"load or make a new safe database copy.\n\nNo tool here can turn off replacing " +
		"personal details, open the network rules, lower a pass mark or choose " +
		"another database. The project's own antifailure.yaml decides those."
}

// projectNote ends every description with the project it serves.
func (s *Server) projectNote() string {
	name := shownName(s.project)
	if name == "" {
		return ""
	}
	return fmt.Sprintf(" Project: %q.", name)
}

// findProject looks for the project again. It is called until it succeeds, so a
// file written by set_up_project, a person or an editor is found on the next
// call, with whatever edits it has by then.
func (s *Server) findProject(ctx context.Context) error {
	id, err := s.bind(ctx)
	if err != nil {
		s.missing = err
		return err
	}
	s.project, s.missing = id, nil
	s.logf("serving project %q", id)
	// Every description names the project, so the list is different now.
	s.toolsChanged()
	return nil
}

func (s *Server) handleToolsList(req request) {
	s.listUnread = false
	list := make([]map[string]any, 0, len(s.order))
	for _, name := range s.order {
		if !s.listed(name) {
			continue
		}
		t := s.tools[name]
		entry := map[string]any{
			"name": t.Name,
			// Every description names the project. An agent connected to
			// several of these servers may see only this text when it chooses.
			"description": t.Description + s.projectNote(),
			"inputSchema": t.Input.document(),
		}
		if t.Title != "" {
			entry["title"] = t.Title
		}
		entry["annotations"] = map[string]any{
			"readOnlyHint": t.ReadOnly,
			// Declared per tool rather than fixed. Most of them destroy
			// nothing a caller owns, because an experiment creates a
			// throwaway environment and removes it again; the few that sweep
			// away environments or masked copies of production say so, so a
			// client can prompt before one runs.
			"destructiveHint": t.Destructive,
			"openWorldHint":   false,
		}
		list = append(list, entry)
	}
	s.respond(req.ID, map[string]any{"tools": list})
}

// callParams is the client half of a tool call.
type callParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (s *Server) handleToolsCall(ctx context.Context, req request) {
	s.mu.Lock()
	ready, caller := s.initialized, s.caller
	s.mu.Unlock()
	if !ready {
		s.respondError(req.ID, codeInvalidRequest,
			"This session has not been initialized.", nil)
		return
	}

	var p callParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		s.respondError(req.ID, codeInvalidParams, "The parameters are not valid.", nil)
		return
	}
	tool, known := s.tools[p.Name]
	if !known {
		// A method that does not exist is a protocol error; a TOOL that does
		// not exist is answered as a tool result, because the caller is a
		// model that should read the refusal and pick a real tool rather than
		// see a transport failure.
		s.respondToolFault(req.ID, faultf(FaultUnsupported,
			"This server does not serve a tool called %q.", trimForMessage(p.Name)))
		return
	}

	args, fault := validateArguments(tool.Input, p.Arguments)
	if fault != nil {
		s.respondToolFault(req.ID, fault)
		return
	}
	if s.bind != nil && s.missing != nil && !worksWithoutProject[tool.Name] {
		if err := s.findProject(ctx); err != nil {
			s.respondToolFault(req.ID, noProjectFault(err))
			return
		}
	}
	if _, takes := tool.Input.Properties["project_id"]; takes && s.project != "" {
		// A call that leaves the project out means this one. Filling it in makes
		// both forms the same request to the idempotency check.
		if _, given := args["project_id"]; !given {
			args["project_id"] = s.project
		}
	}

	call := &Call{Caller: caller, Project: s.project, log: s.log}
	result, fault := tool.Handler(ctx, call, args)
	if fault != nil {
		fault = refineBranchFault(refineForkFault(refineCopyFault(refineLockFault(fault))))
		s.logf("%s refused: %s", p.Name, fault.Error())
		if fault.wrapped != nil {
			s.logf("%s cause: %v", p.Name, fault.wrapped)
		}
		s.respondToolFault(req.ID, fault)
		return
	}
	s.respondToolResult(req.ID, p.Name, result)
}

// respondToolResult sends a successful tool result.
//
// The document is sent twice: once as structured content, which a client that
// understands it can hand to a model as data, and once as text, for a client
// that only renders text. Encoding it twice rather than picking one keeps the
// server useful across client versions, and the two are the same bytes so they
// cannot disagree.
func (s *Server) respondToolResult(id json.RawMessage, tool string, answer any) {
	doc, err := deliver(tool, answer)
	var body bytes.Buffer
	if err == nil {
		err = json.Indent(&body, doc, "", "  ")
	}
	if err != nil {
		s.logf("encoding a result: %v", err)
		s.respondToolFault(id, internalFault(err))
		return
	}
	s.respond(id, map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": body.String()}},
		"structuredContent": doc,
		"isError":           false,
	})
}

// respondToolFault sends a refusal as a tool result rather than a protocol
// error, with isError set so a client renders it as a failure.
func (s *Server) respondToolFault(id json.RawMessage, f *Fault) {
	doc := f.document()
	body, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		body = []byte(`{"kind":"error","code":"INTERNAL"}`)
	}
	s.respond(id, map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": string(body)}},
		"structuredContent": doc,
		"isError":           true,
	})
}

// respond writes one successful response.
func (s *Server) respond(id json.RawMessage, result any) {
	if len(id) == 0 {
		return
	}
	s.write(response{JSONRPC: jsonRPCVersion, ID: id, Result: result})
}

// respondError writes one protocol level error.
func (s *Server) respondError(id json.RawMessage, code int, message string, data any) {
	if len(id) == 0 {
		// A notification gets no reply, not even a failure. The null id form
		// is reserved for a frame whose id could not be read at all, which the
		// caller signals by passing a literal null rather than nothing.
		id = json.RawMessage("null")
	}
	s.write(response{
		JSONRPC: jsonRPCVersion, ID: id,
		Error: &rpcError{Code: code, Message: message, Data: data},
	})
}

// write serialises one response onto the protocol stream.
func (s *Server) write(r response) { s.send(r) }

// send serialises one frame of any kind.
func (s *Server) send(r any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.out == nil {
		return
	}
	if err := s.out.write(r); err != nil {
		s.logf("writing to the client: %v", err)
	}
}

// trimForMessage bounds caller supplied text before it appears in a message.
func trimForMessage(s string) string {
	if len(s) > 64 {
		return s[:64] + "..."
	}
	return s
}

// buildVersion is stamped by the command that constructs the server.
//
// An atomic rather than a plain string, because Serve writes it and every
// tool that reports the engine version reads it, and two servers can be
// constructed in one process: the test suite does exactly that, one per test,
// in parallel, and the race detector caught SetBuildVersion racing
// checkPrerequisites on the engine job of an unrelated commit. A plain
// variable was correct for one server per process and wrong the first time
// there were two.
var buildVersion atomic.Pointer[string]

func init() {
	dev := "dev"
	buildVersion.Store(&dev)
}

// SetBuildVersion records the engine version for the handshake.
func SetBuildVersion(v string) {
	if v != "" {
		buildVersion.Store(&v)
	}
}

// engineVersion is the version the handshake and the tools report.
func engineVersion() string {
	return *buildVersion.Load()
}
