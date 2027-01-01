// Command af-proxy is the sidecar that decides what an environment may reach.
//
// It runs inside the environment on both networks: the inner one, which has no
// route to the internet, and the outer one, which does. Services are told to
// use it through the standard proxy variables. The thing that makes that
// trustworthy is not the variables, which any library is free to ignore, but
// the network: a service that ignores them has nowhere to send the packet. The
// failure mode of a badly behaved SDK is a connection error, not silent
// egress.
//
// It imports the same policy package the command line uses, so af net explain
// and this program cannot disagree about what a rule means. That is the whole
// reason the policy package has no dependencies beyond the standard library.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/livekey"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Config is what the runtime writes into the sidecar before it starts.
//
// A file rather than flags, because the sidecar's own address on the
// environment's network is only known after the container is created and
// attached, which is after its command line is fixed.
type Config struct {
	// Egress is the policy to enforce.
	Egress schema.Egress `json:"egress"`
	// Subnet is the environment's inner network in CIDR form.
	//
	// The sidecar finds its own address inside it rather than being told the
	// address, because Docker does not assign one until the container starts,
	// which is after the moment this file has to be written.
	Subnet string `json:"subnet"`
	// Internal are the names that must resolve normally rather than to this
	// sidecar: other services, the database, and the sidecar itself.
	Internal []string `json:"internal"`
	// EnvID identifies the environment in the decision log.
	EnvID string `json:"env_id"`
	// MockPacks are extra packs supplied by the manifest, as raw JSON. The
	// built in ones are compiled into the sidecar and always available.
	MockPacks []string `json:"mock_packs,omitempty"`
	// CodeNames and CodeValues are what the project's code writes itself. A name,
	// and a value of a few fixed fields, goes to the model of a synth rule only
	// when it is one of these.
	CodeNames  []string `json:"code_names,omitempty"`
	CodeValues []string `json:"code_values,omitempty"`
	// Credentials maps a rule's credential name to the sandbox value the
	// sidecar substitutes. Values never appear in a log line.
	Credentials map[string]string `json:"credentials,omitempty"`
	// Resolver is where internal names are forwarded, as host:port.
	//
	// Empty means Docker's embedded resolver, which is correct for the local
	// runtime and meaningless anywhere else. It is a name to forward to and
	// never a route out: an external name is still answered by this sidecar
	// whatever this is set to, so pointing it somewhere unexpected cannot
	// turn into a way around the policy.
	Resolver string `json:"resolver,omitempty"`
	// Emulators are the emulators this environment is running, keyed by the
	// name a rule refers to. Written by the engine after it has resolved the
	// registrations, because the sidecar cannot import the registry: it is
	// built from a fixed list of files that stops at policy and schema, so
	// that the image compiles with no network and no module download.
	Emulators map[string]emulatorRoute `json:"emulators,omitempty"`
	// CACert and CAKey are the environment's certificate authority, in PEM.
	//
	// Present only when something in the policy needs to read inside TLS. An
	// environment whose rules are all plain allow or block never terminates a
	// connection and never needs one.
	CACert string `json:"ca_cert,omitempty"`
	CAKey  string `json:"ca_key,omitempty"`
	// DatabaseRoutes are supplied by the orchestrator, never by an application.
	DatabaseRoutes []provider.DatabaseRoute `json:"database_routes,omitempty"`
	// HostScopes confine the environment to its own tenant of a platform that
	// keeps every customer under one domain. Supplied by the orchestrator from
	// what the database provider said about this environment's branch, never
	// by an application, and applied after the rules so that no rule and no
	// default can open another tenant's project.
	HostScopes []policy.Scope `json:"host_scopes,omitempty"`
}

func main() {
	configPath := flag.String("config", "/etc/antifailure/proxy.json", "path to the sidecar configuration")
	networkGate := flag.Bool("network-gate", false, "wait for this pod's network containment before starting customer code")
	gateControl := flag.String("gate-control", "", "actual sidecar IP and port for the network readiness control")
	forwardListen := flag.String("forward-listen", "", "run as the ingress forwarder: accept on this address and relay to -forward-to, reading no configuration")
	forwardTo := flag.String("forward-to", "", "the host and port every connection accepted on -forward-listen is relayed to")
	forwardWithin := flag.String("forward-within", "", "the environment's network as an address range: -forward-to is looked up as an absolute name and dialed only at an address inside it")
	dialTarget := flag.String("dial", "", "connect once to this host and port on the environment's own network, and report whether anything is listening")
	dialTimeout := flag.Duration("dial-timeout", dialDefaultTimeout, "how long the -dial attempt waits")
	evidenceStatus := flag.Bool("evidence-status", false, "read the running sidecar evidence watermark over its private control socket")
	browser := flag.Bool("browser", false, "carry one connection of the test browser's, on standard input and output, to the running sidecar")
	listeners := flag.Bool("listeners", false, "list TCP ports in this network")
	flag.Parse()
	if *listeners {
		for {
			var ports []string
			for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
				data, err := os.ReadFile(file)
				if file == "/proc/net/tcp6" && os.IsNotExist(err) {
					continue
				}
				if err != nil {
					log.Fatal(err)
				}
				for _, line := range strings.Split(string(data), "\n") {
					fields := strings.Fields(line)
					if len(fields) > 3 && fields[3] == "0A" {
						ports = append(ports, fields[1])
					}
				}
			}
			fmt.Println(strings.Join(ports, " "))
			time.Sleep(time.Second)
		}
	}
	if *browser {
		if err := browserMode(browserSocket, os.Stdin, os.Stdout); err != nil {
			log.Fatalf("af-proxy browser: %v", err)
		}
		return
	}
	if *evidenceStatus {
		if err := evidenceStatusMode(os.Stdout); err != nil {
			log.Fatalf("af-proxy evidence unavailable: %v", err)
		}
		return
	}
	if *networkGate {
		if err := networkGateMode(*gateControl); err != nil {
			log.Fatalf("AF-CONTAINMENT refused: %v", err)
		}
		fmt.Println("AF-CONTAINMENT contained")
		return
	}
	// Before the configuration is read, because the forwarder is given none:
	// it publishes a service on the host's loopback and applies no policy, and
	// a forwarder that failed for want of a policy file would take the
	// service's only address down with it. Either flag selects the mode, so
	// one given without the other is refused by name rather than falling
	// through to start a proxy nobody asked for.
	if *forwardListen != "" || *forwardTo != "" {
		if err := forwardMode(*forwardListen, *forwardTo, *forwardWithin); err != nil {
			log.Fatalf("af-proxy forward: %v", err)
		}
		return
	}
	// Also before the configuration, and for a sharper reason than the
	// forwarder's. This mode runs INSIDE the already running sidecar, as a
	// second process, while the first one is serving the environment. Reading
	// proxy.json here would mean a readiness probe that fails when the policy
	// file is unreadable, and reporting the emulator down because a file the
	// probe did not need could not be read is the shape of failure this whole
	// change exists to remove.
	if *dialTarget != "" {
		if err := dialMode(*dialTarget, *dialTimeout); err != nil {
			log.Fatalf("af-proxy dial: %v", err)
		}
		return
	}

	cfg, err := loadConfig(*configPath)
	if err != nil {
		log.Fatalf("af-proxy: %v", err)
	}
	engine, err := cfg.engine()
	if err != nil {
		log.Fatalf("af-proxy: %v", err)
	}

	p := &proxy{
		engine: engine, envID: cfg.EnvID, out: json.NewEncoder(os.Stdout),
		credentials: cfg.Credentials,
		emulators:   cfg.Emulators,
		limits:      newLimiter(),
		destinations: newDestinations(
			engine.Rules(), cfg.Subnet, engine.AllowsIPv6()),
		internal: newInside(cfg.Internal),
		// Read from this process's environment rather than from the
		// configuration file, so a key never passes through something the
		// engine wrote to disk.
		synth:       synthFromEnvironment(os.Getenv),
		words:       modelcall.NewWords(cfg.CodeNames, cfg.CodeValues),
		transport:   newForwardTransport(nil),
		transportH2: newForwardTransport(h2ALPN()),
		// Three transports rather than one, because the protocol the client
		// spoke is the protocol its answer has to be framed in. A gRPC status
		// travels in HTTP/2 trailers and an HTTP/1.1 forward would drop it,
		// and an HTTP/2 response written onto an HTTP/1.1 connection carries
		// its own version into the status line. Which one is used follows the
		// connection the request arrived on and nothing else.
		transportH2C: newForwardTransport(h2cPriorKnowledge()),
	}
	// Set after construction because the dialer is a method on the proxy it
	// belongs to. Every re-originated request goes through it, so the address
	// guard applies to the inspected path as well as to the tunnelled one, and
	// to every protocol rather than to the one that existed first.
	control, err := p.startEvidenceControl(evidenceSocket)
	if err != nil {
		p.emit(record{Event: "evidence_unavailable", Reason: "private evidence control unavailable"})
	} else {
		defer func() { _ = control.Close() }()
	}
	p.transport.DialContext = p.dialGuarded
	p.transportH2.DialContext = p.dialGuarded
	p.transportH2C.DialContext = p.dialGuarded

	packs, err := mockpack.Builtin()
	if err != nil {
		log.Fatalf("af-proxy: %v", err)
	}
	for _, raw := range cfg.MockPacks {
		pack, parseErr := mockpack.Parse([]byte(raw))
		if parseErr != nil {
			// Refused rather than skipped. A pack that silently did not load
			// would leave its host answering nothing, and the failure would
			// look like a missing route rather than a broken file.
			log.Fatalf("af-proxy: %v", parseErr)
		}
		// Appended after the built in packs, and the engine lets a later pack
		// win a specificity tie. That is what lets a manifest's pack for a
		// host override the shipped one answering the same request.
		packs = append(packs, pack)
	}
	p.mocks = mockpack.New(packs)

	if cfg.CACert != "" {
		ca, caErr := newCertAuthority(cfg.CACert, cfg.CAKey)
		if caErr != nil {
			log.Fatalf("af-proxy: %v", caErr)
		}
		p.ca = ca
	}

	// Without it the browser reaches nothing outside, which the engine reports, and
	// the services are not affected.
	if fromBrowser, bErr := p.serveBrowser(browserSocket); bErr != nil {
		p.emit(record{Event: "browser_unavailable", Reason: bErr.Error()})
	} else {
		defer func() { _ = fromBrowser.Close() }()
	}

	self, err := addressInside(cfg.Subnet)
	if err != nil {
		log.Fatalf("af-proxy: %v", err)
	}
	resolver := cfg.Resolver
	if resolver == "" {
		resolver = dockerResolver
	}
	dns := newDNSServer(self, cfg.Internal, resolver, p.emit)
	dns.track = p.beginEvidenceWork

	// Every listener is started before anything is announced as ready, so a
	// service that begins its first outbound call the instant it starts finds
	// a decision rather than a closed port.
	errs := make(chan error, 4+len(schema.ByteStreamProtocols)+len(engine.Rules())+len(cfg.DatabaseRoutes))
	databaseRelays, err := p.startDatabaseRelays(context.Background(), self.String(), cfg.DatabaseRoutes, func(err error) {
		errs <- err
	})
	if err != nil {
		log.Fatalf("af-proxy: %v", err)
	}
	defer databaseRelays.Close()
	udp, err := net.ListenPacket("udp", ":53")
	if err != nil {
		log.Fatalf("af-proxy: %v", err)
	}
	go func() { errs <- dns.serve(udp) }()

	go func() { errs <- p.listen(":80", p.serveTransparentHTTP) }()
	go func() { errs <- p.listen(":443", p.serveTransparentTLS) }()

	// The ports that do not carry HTTP. Before these existed a connection to
	// a message broker or a managed database arrived at this sidecar, found
	// nothing listening, and failed identically whether its host was allowed
	// or blocked. See stream.go for what this path can and cannot know.
	streams := schema.StreamPorts(engine.Rules())
	for _, proto := range streams {
		go func() {
			errs <- p.listen(":"+strconv.Itoa(proto.Port), p.serveStream(proto))
		}()
	}

	// The explicit proxy port stays, for clients that do read their proxy
	// variables. It is the same policy either way; this one can see the full
	// request on an HTTPS call's CONNECT line, which the transparent path
	// cannot, so a client that opts in gets a slightly better decision.
	go func() {
		srv := &http.Server{
			Addr:      ":" + strconv.Itoa(3128),
			Handler:   p,
			ConnState: p.evidenceConnections(),
			// A request that is never finished must not hold a connection
			// forever, and an environment under load will have thousands.
			ReadHeaderTimeout: 20 * time.Second,
			IdleTimeout:       90 * time.Second,
		}
		errs <- srv.ListenAndServe()
	}()

	p.emit(record{
		Event: "ready", Rules: len(engine.Rules()), Default: string(engine.Default()),
		Reason: describeDNS(self, cfg.Internal),
		// The count, never the values. A sandbox rule whose credential never
		// arrived forwards whatever the application sent, and the only way to
		// notice is a number that says zero.
		Credentials: len(cfg.Credentials),
		// The count of non-HTTP ports answered, so the first line of a
		// decision log says whether this environment can carry a broker
		// connection at all rather than leaving it to be discovered by a
		// timeout.
		Streams: len(streams),
	})

	log.Fatalf("af-proxy: %v", <-errs)
}

// addressInside finds this container's address on a given network.
//
// A sidecar with no address on the environment's network cannot intercept
// anything, and starting anyway would produce an environment that looks
// contained and is not, so this is fatal rather than a warning.
func addressInside(cidr string) (net.IP, error) {
	if cidr == "" {
		return nil, fmt.Errorf("no network was named for this sidecar to answer on")
	}
	_, subnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, fmt.Errorf("%q is not a network: %w", cidr, err)
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		if v4 := ipnet.IP.To4(); v4 != nil && subnet.Contains(v4) {
			return v4, nil
		}
	}
	return nil, fmt.Errorf("this sidecar has no address on %s", cidr)
}

// listen accepts connections and hands each to a handler.
func (p *proxy) listen(addr string, handle func(net.Conn)) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		done := p.beginEvidenceWork()
		go func() { defer done(); handle(conn) }()
	}
}

func loadConfig(path string) (*Config, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading the configuration: %w", err)
	}
	var c Config
	if err := json.Unmarshal(body, &c); err != nil {
		return nil, fmt.Errorf("parsing the configuration: %w", err)
	}
	if c.Egress.Default == "" {
		// An absent default is block, the same as everywhere else. Defaulting
		// to allow here would make a malformed configuration open rather than
		// closed, which is the wrong direction for the one component whose
		// job is to refuse things.
		c.Egress.Default = schema.ModeBlock
	}
	return &c, nil
}

// engine compiles what this sidecar enforces: the rules, and the scopes that
// confine the environment to its own tenant of a shared platform.
//
// One function, so that the scopes cannot be read from the file and then left
// out of the engine. That would be a sidecar which parses its confinement,
// reports ready, and lets a wildcard for the platform reach production's
// project, which is the failure the scopes exist to end.
func (c *Config) engine() (*policy.Engine, error) {
	return policy.NewScoped(&c.Egress, c.HostScopes)
}

// record is one line of the decision log.
//
// Every request produces one, allowed or not. A log that only records refusals
// answers "why was this blocked" and not "did anything reach Stripe", and the
// second question is the one somebody asks after an incident.
type record struct {
	// Peer is the socket peer on a policy refusal, never a forwarded header.
	Peer     string `json:"peer,omitempty"`
	Event    string `json:"event"`
	Env      string `json:"env,omitempty"`
	At       string `json:"at,omitempty"`
	Method   string `json:"method,omitempty"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Path     string `json:"path,omitempty"`
	TLS      bool   `json:"tls,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Rule     string `json:"rule,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Allowed  bool   `json:"allowed"`
	Status   int    `json:"status,omitempty"`
	Bytes    int64  `json:"bytes,omitempty"`
	Duration string `json:"duration,omitempty"`
	Error    string `json:"error,omitempty"`
	Rules    int    `json:"rules,omitempty"`
	Default  string `json:"default,omitempty"`
	Seq      uint64 `json:"seq,omitempty"`
	// Via says how the request arrived: as a proxy request from a client that
	// read its proxy variables, or transparently from one that did not.
	Via string `json:"via,omitempty"`
	// Substituted marks a request whose credential was replaced on the way
	// out, so a reader can tell a sandbox call from a live one.
	Substituted bool `json:"substituted,omitempty"`
	// Synthesized marks a response a model invented, so a workflow that
	// touched one reports unverified rather than passed.
	Synthesized bool `json:"synthesized,omitempty"`
	// WaitedMs is how long a rate limit held this request. Recorded because a
	// request that took a second is a request somebody will otherwise blame
	// on the application.
	WaitedMs int64 `json:"waited_ms,omitempty"`
	// Limit is that rate in words, "10 a second, bursting to 10". The
	// milliseconds alone say a request was slow and not what slowed it, and
	// the rule's raw spec is in the manifest rather than in front of whoever
	// is reading the log.
	Limit string `json:"limit,omitempty"`
	// Credentials counts the sandbox values loaded, on the ready line.
	Credentials int `json:"credentials,omitempty"`
	// Streams counts the non-HTTP ports answered, on the ready line.
	Streams int `json:"streams,omitempty"`
	// Pack and Fixture name what answered a mocked request. A mock that
	// cannot say which fixture produced a response is a mock nobody can
	// debug.
	Pack    string `json:"pack,omitempty"`
	Fixture string `json:"fixture,omitempty"`
	// RequestBytes and RequestType describe an upload a mock route discarded:
	// how many body bytes arrived and their media type. Neither the bytes nor
	// anything from them is recorded, so this is the whole of what is known
	// about an upload that was not kept.
	RequestBytes int64  `json:"request_bytes,omitempty"`
	RequestType  string `json:"request_type,omitempty"`
	// Emulator names what answered an emulated request, for the same reason
	// Pack does: a reader has to be able to tell which of several emulators
	// in one environment produced a response.
	Emulator string `json:"emulator,omitempty"`
	// KeyID is the access key identifier the request was signed with, and
	// never the secret. An emulator verifies no signature, so the only thing
	// between a misconfigured application and a real cloud account is the
	// tripwire, and a refusal is auditable only if the requests that were
	// ACCEPTED say which key they carried.
	KeyID string `json:"key_id,omitempty"`
	// Stream marks a decision made on a connection that is not HTTP, where
	// the host came from the TLS handshake and nothing inside the connection
	// was read or could be. Recorded as its own field rather than left to be
	// inferred from Via, because the question a reader asks after an incident
	// is "how much of this environment's traffic did we never look inside",
	// and that has to be countable rather than reconstructable from a string.
	Stream bool `json:"stream,omitempty"`
	// HostOnly marks a decision made without seeing the path or the method,
	// which is every HTTPS request until the environment certificate lands.
	// Recorded rather than assumed away, so a reader can tell the difference
	// between a rule that matched and a rule that could only half apply.
	HostOnly bool `json:"host_only,omitempty"`
	// Browser marks a request of the test browser's. Everything else is a service's.
	Browser bool `json:"browser,omitempty"`
	// Credential says whether a page carried a credential of its own under a sandbox
	// rule: yes, no, or unknown. Never which. See pagecredential.go.
	Credential string `json:"credential,omitempty"`
}

type proxy struct {
	// parent is set on the proxy the test browser meets, and owns the log and the
	// count of work both share. See forBrowser.
	parent *proxy
	engine *policy.Engine
	envID  string
	out    *json.Encoder
	// ca signs a certificate per host, for the connections the policy needs
	// to read inside. Nil when the environment has no authority, in which
	// case every TLS connection is tunnelled.
	ca *certAuthority
	// transport re-originates inspected requests over HTTP/1.1.
	transport *http.Transport
	// transportH2 re-originates a request that arrived over HTTP/2 inside a
	// terminated TLS connection, negotiating h2 with the origin.
	transportH2 *http.Transport
	// transportH2C re-originates a request that arrived over cleartext
	// HTTP/2, which has no handshake to negotiate in.
	transportH2C *http.Transport
	// credentials are the sandbox values, by the name a rule refers to.
	credentials map[string]string
	// mocks answers requests for hosts set to mock.
	mocks *mockpack.Engine
	// emulators are where each registered emulator answers, by the name a
	// rule refers to. Empty in the community build, where nothing is
	// registered, and an emulate rule in that build is refused rather than
	// falling through to something plausible.
	emulators map[string]emulatorRoute
	// limits shape traffic to a rule's declared rate, so a load run does not
	// get somebody's sandbox account throttled.
	limits *limiter
	// destinations refuse the addresses the environment must not reach
	// through this sidecar, whatever the policy says about the name.
	destinations *destinations
	// internal are the environment's own names, and a request for one is not
	// egress. It is the SAME predicate the resolver uses, which is the point:
	// a name the resolver sends to the real container and the proxy refuses is
	// one the sidecar has two opinions about.
	internal inside
	// resolve turns a name into addresses. Nil means the system resolver,
	// which is what the sidecar always uses; a test sets it to say what a
	// name resolves to.
	resolve func(context.Context, string) ([]net.IP, error)
	// databaseDial supplies the transport in protocol tests. The process uses
	// a normal TCP dialer, with its destination already pinned and validated.
	databaseDial func(context.Context, string) (net.Conn, error)
	// synth invents a response when a rule asks for one. Nil when no model
	// key is available, in which case a synth rule refuses and says so.
	synth *synthConfig
	// words are Config.CodeNames and CodeValues, ready to be looked up in.
	words modelcall.Words
	// synthCalls counts the calls to the model in this environment.
	synthCalls       atomic.Int64
	seq              uint64
	logFailed        bool
	evidenceInstance string
	activeEvidence   uint64
	evidenceWork     uint64
	// records remembers which responses are already kept, for af net record.
	records recordState
	// mu serialises writes to the encoder. A JSON encoder is not safe for
	// concurrent use, and every request writes a line, so without it a busy
	// environment produces a decision log with interleaved bytes: the one
	// artifact whose whole value is that it can be trusted after the fact.
	mu sync.Mutex
}

func peerIP(address string) string {
	addr, err := netip.ParseAddrPort(address)
	if err != nil {
		return ""
	}
	return addr.Addr().Unmap().String()
}

func (p *proxy) emit(r record) {
	if p.parent != nil {
		r.Browser = true
		p.parent.emit(r)
		return
	}
	r.Env = p.envID
	if r.At == "" {
		r.At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	r.Seq = p.seq
	if err := p.out.Encode(r); err != nil {
		p.logFailed = true
	}
}

// emitMessage writes a captured message to the log.
//
// It shares the encoder's lock with the decisions, so the two streams
// interleave by line rather than by byte, and a reader can take the log apart
// with nothing more than a JSON decoder per line.
func (p *proxy) emitMessage(m message) {
	if p.parent != nil {
		p.parent.emitMessage(m)
		return
	}
	m.Env = p.envID
	if m.At == "" {
		m.At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	m.Seq = p.seq
	if err := p.out.Encode(m); err != nil {
		p.logFailed = true
	}
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	done := p.beginEvidenceWork()
	defer done()
	if p.refusesInside(w, r) {
		return
	}
	if r.Method == http.MethodConnect {
		p.serveConnect(w, r)
		return
	}
	p.serveHTTP(w, r)
}

// serveConnect handles the tunnel every HTTPS request opens.
//
// Only the host and port are visible here, which is a real limitation and is
// stated rather than hidden: a rule that names paths or methods cannot be
// enforced on an HTTPS request until the environment certificate lands, so
// such a rule is evaluated on its host alone. A rule that would have matched
// on the path is reported in the decision log as host-only, so the difference
// is visible to whoever reads it rather than silently assumed away.
func (p *proxy) serveConnect(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	host, port, _, ok := p.sentHost(r.Host, 443, true, http.MethodConnect, "proxy")
	if !ok {
		http.Error(w, unclearHost, http.StatusBadRequest)
		return
	}

	// Inside the environment, so not egress. The same reasoning as the plain
	// path, and the tunnel is opened without reading inside it: an internal
	// connection is not something the policy has an opinion about, and
	// terminating one would need a certificate for a name that is not on the
	// public internet.
	if p.internal.has(host) && p.resolvesInside(r.Context(), host) {
		p.tunnelInternal(w, host, port, started)
		return
	}

	req := policy.Request{Host: host, Port: port, Method: http.MethodConnect, Path: "/", TLS: true}
	d := p.engine.Evaluate(req)

	rec := record{
		Event: "decision", Method: http.MethodConnect, Host: host, Port: port,
		TLS: true, Mode: string(d.Mode), Rule: d.RuleHost,
		Reason: d.Reason(), Allowed: d.Allowed(), Via: "proxy",
	}
	// Whether to read inside comes before whether to allow, and the order is
	// load bearing. Capture, mock, and sandbox all answer from inside the
	// tunnel and none of them counts as reaching out, so testing Allowed first
	// refuses the CONNECT and the request that would have been captured never
	// exists. That is exactly what happened: a client that honoured its proxy
	// variables got a 403 for a host set to capture, while a client that
	// ignored them was captured correctly, so the mode worked or did not
	// depending on which HTTP library the application happened to use.
	inspect := p.ca != nil && p.engine.InspectsHost(host, port)
	// A tunnel nobody reads inside was decided from the host and the port and
	// nothing else, exactly as the transparent one was, so it is recorded the
	// same way. The inspected tunnel is not marked, because the requests
	// inside it are decided on their paths and carry their own records.
	rec.HostOnly = !inspect
	if !inspect && p.parent != nil && d.Mode == schema.ModeSandbox {
		// Nobody reads inside this tunnel, so nobody knows what the page put in it.
		rec.Credential = carriedUnknown
	}

	if !inspect && !d.Allowed() {
		rec.Peer = peerIP(r.RemoteAddr)
		rec.Status = http.StatusForbidden
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		// A refused CONNECT gets a body even though most clients discard it,
		// because the ones that show it turn a mystifying failure into a
		// readable one at no cost.
		writeRefusal(w, d, req)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		rec.Error = "the connection cannot be hijacked"
		p.emit(rec)
		http.Error(w, "af-proxy: cannot tunnel", http.StatusInternalServerError)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		rec.Error = err.Error()
		p.emit(rec)
		return
	}
	defer func() { _ = client.Close() }()

	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		rec.Error = err.Error()
		p.emit(rec)
		return
	}

	// A client that opted into the proxy still gets its request read when the
	// policy needs it read. The tunnel it just opened carries a TLS handshake
	// like any other, and the same rule decides what happens to it.
	if inspect {
		rec.Status = http.StatusOK
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		// The tunnel can be to a plain port, as a websocket client opens one for ws, and
		// then there is no handshake in it. Its requests are decided like any other.
		d := door{host: host, port: port, via: "proxy"}
		isTLS, isH2C, err := opening(client, buffered.Reader, 30*time.Second)
		switch {
		case err != nil:
		case isTLS:
			p.inspectTLS(client, buffered.Reader, host, port)
		case isH2C:
			p.serveTransparentH2C(client, buffered.Reader, d)
		default:
			p.serveRequests(client, buffered.Reader, d)
		}
		return
	}

	// A tunnel nobody reads inside is decided on the name in the CONNECT line
	// and nothing else. On a platform that serves every customer from the
	// same addresses, the far end picks the project from the name in the TLS
	// handshake, so a client could open the tunnel for the environment's own
	// project and then ask for production's inside it. For a host a platform
	// scope governs, the handshake therefore has to name the host the tunnel
	// was opened for, and one that names another, or cannot be read, is
	// closed before a byte reaches anybody.
	peeked := false
	if p.engine.Confined(host) {
		_ = client.SetReadDeadline(time.Now().Add(30 * time.Second))
		sni, sniErr := peekSNI(buffered.Reader)
		_ = client.SetReadDeadline(time.Time{})
		if sniErr != nil || !sameHost(sni, host) {
			rec.Allowed = false
			rec.Mode = string(schema.ModeBlock)
			rec.Status = http.StatusForbidden
			rec.Reason = fmt.Sprintf(
				"The tunnel was opened for %s and the TLS handshake inside it did not name that "+
					"host, so it was closed. On a platform that serves every project from the same "+
					"addresses, the handshake is what chooses the project.", host)
			if sniErr != nil {
				rec.Error = sniErr.Error()
			}
			rec.Duration = time.Since(started).String()
			p.emit(rec)
			return
		}
		// The handshake was only peeked at, so it is still in the reader and
		// has to be what goes upstream first.
		peeked = true
	}

	// Background rather than the request's context. The connection was
	// hijacked a few lines up, so this handler owns it now and no longer
	// wants a deadline that belongs to a request net/http considers finished.
	upstream, err := p.dialGuarded(context.Background(), "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		rec.Error = err.Error()
		rec.Status = http.StatusBadGateway
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		return
	}
	defer func() { _ = upstream.Close() }()

	rec.Status = http.StatusOK
	if peeked {
		rec.Bytes = pipeBuffered(client, buffered.Reader, upstream)
	} else {
		rec.Bytes = pipe(client, upstream)
	}
	rec.Duration = time.Since(started).String()
	p.emit(rec)
}

// sameHost reports whether two names are one host, as the policy compares
// them: without regard to case or a trailing dot.
func sameHost(a, b string) bool {
	norm := func(h string) string { return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".") }
	return norm(a) == norm(b)
}

// pipe copies in both directions and returns the bytes sent upstream.
func pipe(client, upstream net.Conn) int64 {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(client, upstream)
		// Closing the write side rather than the whole connection lets the
		// other direction finish, which is what a half closed TCP stream is
		// for and what a plain Close would cut off mid response.
		if c, ok := client.(*net.TCPConn); ok {
			_ = c.CloseWrite()
		}
		close(done)
	}()
	sent, _ := io.Copy(upstream, client)
	if c, ok := upstream.(*net.TCPConn); ok {
		_ = c.CloseWrite()
	}
	<-done
	return sent
}

// serveHTTP handles a plain request, where the whole thing is visible.
//
// This is the path a client that reads its proxy variables takes for an http
// URL, and until this was written it was the one path that did not enforce the
// whole policy. It read the mode and forwarded: the live credential tripwire
// never ran, a sandbox rule sent the application's own credential to the
// provider untouched, and capture, mock and synth were refused with a body
// claiming they were not wired up in this build. Which of those happened
// depended on whether the application's HTTP library honoured http_proxy,
// which is not a property anybody reasons about while writing a rule. The
// same defect was found and fixed on the CONNECT path and left here.
func (p *proxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	if !r.URL.IsAbs() {
		// A request that is not in absolute form was sent to the proxy as if
		// it were an origin server, which means something is pointed at the
		// wrong address rather than proxying through it.
		http.Error(w,
			"af-proxy: this is a proxy, not an origin server. Set HTTP_PROXY and HTTPS_PROXY to reach it.",
			http.StatusBadRequest)
		return
	}
	// The scheme says which port is dialed and whether with TLS, so it says which one is
	// judged.
	port, isTLS := 80, r.URL.Scheme == "https"
	if isTLS {
		port = 443
	}
	// Both before the question whether the host is inside, which an empty name would
	// answer with yes.
	path, ok := p.sentPath(r, policy.QuotePath(r.URL.Host), port, isTLS, "proxy")
	if !ok {
		http.Error(w, opaqueAddress, http.StatusBadRequest)
		return
	}
	host, port, header, ok := p.sentHost(r.URL.Host, port, isTLS, r.Method, "proxy")
	if !ok {
		http.Error(w, unclearHost, http.StatusBadRequest)
		return
	}
	r.Host, r.URL.Host = header, header

	// A request for something inside the environment is not egress, whichever
	// door it arrived through.
	//
	// A well behaved client never sends one here at all: the name resolves to
	// the real container and no_proxy keeps it off this port. A client that
	// reads http_proxy and ignores no_proxy sends it anyway, and until this
	// existed it was evaluated against the egress policy and refused, so
	// whether one service could reach another depended on which HTTP library
	// the application happened to use. It is the same defect the CONNECT path
	// and the plain path each had for the modes, arriving a third time.
	//
	// Nothing is reachable here that was not reachable already: this is the
	// same connection the client would have made directly, made on its behalf.
	if p.internal.has(host) && p.resolvesInside(r.Context(), host) {
		p.serveInternal(w, r, host, port, started)
		return
	}

	req := policy.Request{Host: host, Port: port, Method: r.Method, Path: path, TLS: isTLS}
	d := p.engine.Evaluate(req)

	rec := record{
		Event: "decision", Method: r.Method, Host: host, Port: port, Path: r.URL.Path,
		TLS: isTLS, Mode: string(d.Mode), Rule: d.RuleHost, Reason: d.Reason(), Allowed: d.Allowed(),
		Via: "proxy",
	}
	p.notePageCredential(&rec, r, d)

	// Before anything is forwarded and before the mode is acted on, in every
	// mode, exactly as on the other two paths. A credential that can act on
	// production must not leave an environment running unreviewed code against
	// a copy of production data, and which HTTP library the application chose
	// has nothing to do with that.
	if found, scanErr := p.liveCredentials(r, host); scanErr != nil {
		rec.Status = http.StatusForbidden
		rec.Allowed = false
		rec.Reason = "Credential inspection could not complete: " + scanErr.Error()
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		http.Error(w, "Antifailure refused a request it could not inspect for live credentials.", http.StatusForbidden)
		return
	} else if len(found) > 0 {
		rec.Status = http.StatusForbidden
		rec.Allowed = false
		rec.Reason = "This request carries a live credential: " + livekey.Describe(found)
		if rec.Credential != "" {
			rec.Credential = carriedYes
		}
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Antifailure-Decision", "block")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, refusalForLiveCredential(req, found))
		return
	}

	if _, ok := insideModes[d.Mode]; ok {
		p.serveInsideTheEnvironment(w, r, req, d, &rec, started)
		return
	}

	if !d.Allowed() {
		rec.Peer = peerIP(r.RemoteAddr)
		rec.Status = http.StatusForbidden
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		p.letPageRead(w.Header(), r)
		writeRefusal(w, d, req)
		return
	}

	if d.RateLimit != "" {
		if waited := p.limits.wait(d.RuleHost, d.RateLimit); waited > 0 {
			rec.WaitedMs = waited.Milliseconds()
			rec.Limit = describeRate(d.RateLimit)
		}
	}

	outbound := r.Clone(r.Context())
	outbound.RequestURI = ""
	// Hop by hop headers are ours, not the origin's, and forwarding them is
	// how a proxy ends up asking an upstream to keep a connection alive that
	// only makes sense between the client and the proxy.
	for _, h := range hopByHop {
		outbound.Header.Del(h)
	}
	if d.Mode == schema.ModeSandbox {
		// Whatever the application sent is discarded before the request
		// leaves, which is the whole difference between sandbox mode and
		// asking somebody to configure a sandbox key correctly.
		applySandbox(outbound, host, p.credentials[d.Credential])
		rec.Substituted = p.credentials[d.Credential] != ""
	}

	// p.transport rather than http.DefaultTransport, because the address
	// guard hangs off its dialer and the default one has no guard at all.
	resp, err := roundTrip(p.transport, outbound)
	if err != nil {
		rec.Error = err.Error()
		rec.Status = http.StatusBadGateway
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		http.Error(w, "af-proxy: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	dropOurHeaders(resp.Header)
	p.recordResponse(d, host, r.Method, r.URL.Path, resp)

	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	n, _ := io.Copy(w, resp.Body)

	rec.Status = resp.StatusCode
	rec.Bytes = n
	rec.Duration = time.Since(started).String()
	p.emit(rec)
}

// serveInsideTheEnvironment answers a capture, mock or synth request that
// arrived through the explicit proxy port.
//
// All three write a whole HTTP response rather than filling in a
// ResponseWriter, because the other two paths hold a raw connection and have
// nothing else to write onto. Rather than a second implementation of each
// mode for this path, the connection is taken over and handed to the same
// code. The body is read first, because a hijacked request's Body is no
// longer safe to touch.
func (p *proxy) serveInsideTheEnvironment(
	w http.ResponseWriter, r *http.Request, preq policy.Request, d policy.Decision,
	rec *record, started time.Time,
) {
	host := preq.Host
	// The larger of the two limits the modes below apply, so neither is
	// handed a body this function truncated first. Each still applies its own.
	//
	// One byte past it, because emulate cannot tolerate a truncation the way
	// capture can. A captured message that lost its last kilobyte is a log
	// entry somebody reads; an emulated PUT that lost its last kilobyte is an
	// object the emulator now holds, wrong, with a 200 in front of it. So the
	// extra byte is how this tells "exactly at the limit" from "over it", and
	// over it is refused below rather than silently cut.
	body, _ := io.ReadAll(io.LimitReader(r.Body, insideBodyLimit+1))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))

	if d.Mode == schema.ModeEmulate && len(body) > insideBodyLimit {
		rec.Status = http.StatusRequestEntityTooLarge
		rec.Allowed = false
		rec.Reason = oversizedEmulateReason
		rec.Duration = time.Since(started).String()
		p.emit(*rec)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = io.WriteString(w, oversizedEmulateBody(host, r))
		return
	}
	if len(body) > insideBodyLimit {
		body = body[:insideBodyLimit]
		r.Body = io.NopCloser(bytes.NewReader(body))
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		rec.Error = "the connection cannot be taken over"
		rec.Duration = time.Since(started).String()
		p.emit(*rec)
		http.Error(w, "af-proxy: cannot answer this request", http.StatusInternalServerError)
		return
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		rec.Error = err.Error()
		rec.Duration = time.Since(started).String()
		p.emit(*rec)
		return
	}
	defer func() { _ = conn.Close() }()

	insideModes[d.Mode](p, conn, r, preq, d, rec)
	rec.Duration = time.Since(started).String()
	p.emit(*rec)
}

// writeRefusal explains a refusal in the response body.
//
// The audience is a developer reading a stack trace at three in the afternoon,
// so it says what was refused, which rule refused it, and what to change. A
// bare 403 sends them to the wrong place every time.
func writeRefusal(w http.ResponseWriter, d policy.Decision, req policy.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Antifailure-Decision", string(d.Mode))
	if d.RuleHost != "" {
		w.Header().Set("X-Antifailure-Rule", d.RuleHost)
	}
	w.WriteHeader(http.StatusForbidden)
	_, _ = io.WriteString(w, refusalBody(d, req))
}

// refusalBody is what a developer reads in a stack trace at three in the
// afternoon: what was refused, which rule refused it, and what to change. A
// bare 403 sends them to the wrong place every time.
func refusalBody(d policy.Decision, req policy.Request) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Antifailure refused this request.\n\n")
	fmt.Fprintf(&b, "  %s\n\n", req.String())
	fmt.Fprintf(&b, "%s\n\n", d.Reason())
	fmt.Fprintf(&b, "Ask about it with:\n\n  af net explain %s %s\n",
		req.Method, schemeOf(req)+"://"+req.Host+req.Path)
	return b.String()
}

func schemeOf(r policy.Request) string {
	if r.TLS {
		return "https"
	}
	return "http"
}

// sentHost is the host and port a client named, and the Host header to send: one name for
// the policy, the dial and the service. Every way into the proxy goes through here.
//
// net/http maps a name with other letters than ASCII before it dials, so a fullwidth
// letter or an ideographic full stop would be judged as one name and dialed as another.
// So only a plain name or address passes, and the rest is refused and logged before the
// policy is asked. A browser sends the plain form itself.
func (p *proxy) sentHost(named string, port int, isTLS bool, method, via string) (string, int, string, bool) {
	host, sentPort, header, ok := plainHost(named, port)
	if !ok {
		p.emit(record{
			Event: "decision", Method: method, Host: policy.QuotePath(named), Port: port, TLS: isTLS,
			Mode: string(schema.ModeBlock), Reason: unclearHost, Status: http.StatusBadRequest, Via: via,
		})
	}
	return host, sentPort, header, ok
}

const unclearHost = "Antifailure could not tell which host this request was for. Name it as a plain host name or an " +
	"address, and write a name with other letters in its xn-- form."

// plainHost splits a host from its port, and reports false for anything that is not a
// plain host name, an IPv4 address or an IPv6 address in brackets. The host comes in its one
// form: small letters, no brackets, and not the dot a full name may end in. Whatever picks
// a credential or a fixture by the host compares it as it is. The header has both parts as
// they are to be sent.
func plainHost(named string, port int) (host string, sentPort int, header string, ok bool) {
	named = strings.ToLower(named)
	rest := ""
	if strings.HasPrefix(named, "[") {
		end := strings.IndexByte(named, ']')
		if end < 0 {
			return "", port, "", false
		}
		host, rest = named[1:end], named[end+1:]
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", port, "", false
		}
		host = ip.String()
		header = "[" + host + "]"
	} else {
		host = named
		if i := strings.IndexByte(named, ':'); i >= 0 {
			host, rest = named[:i], named[i:]
		}
		host = strings.TrimSuffix(host, ".")
		if !plainName(host) {
			return "", port, "", false
		}
		header = host
	}
	if rest == "" || rest == ":" {
		return host, port, header, true
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(rest, ":"), 10, 16)
	if err != nil || n == 0 || rest[0] != ':' {
		return "", port, "", false
	}
	return host, int(n), header + rest, true
}

// plainName reports whether a name in small letters is made of ordinary labels. One that ends in a number
// has to be an IPv4 address, because some resolvers read 127.1 or 0x7f.1 as one.
func plainName(name string) bool {
	if len(name) > 253 {
		return false
	}
	last := ""
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return false
			}
		}
		last = label
	}
	digits, set := last, "0123456789"
	if strings.HasPrefix(last, "0x") {
		digits, set = last[2:], "0123456789abcdef"
	}
	if strings.Trim(digits, set) == "" {
		_, err := netip.ParseAddr(name)
		return err == nil
	}
	return true
}

// urlHost is a host that sentHost let through, as it stands in an address.
func urlHost(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

// This socket is inside the sidecar filesystem, not its shared network namespace.
// Application containers cannot ask it for evidence or alter its failure latch.
const evidenceSocket = "/tmp/af-evidence.sock"

type evidenceStatus struct {
	Version  int    `json:"version"`
	Env      string `json:"env"`
	Instance string `json:"instance"`
	Sequence uint64 `json:"sequence"`
	Failed   bool   `json:"failed"`
	Active   uint64 `json:"active"`
	Work     uint64 `json:"work"`
}

func (p *proxy) evidenceSnapshot() evidenceStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return evidenceStatus{Version: 1, Env: p.envID, Instance: p.evidenceInstance, Sequence: p.seq, Failed: p.logFailed, Active: p.activeEvidence, Work: p.evidenceWork}
}

// listenPrivate opens a socket only this container's own processes can use, in place
// of one an earlier process of the same container left behind.
func listenPrivate(path string) (net.Listener, error) {
	if err := os.MkdirAll("/tmp", 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}

func (p *proxy) startEvidenceControl(path string) (net.Listener, error) {
	var instance [16]byte
	if _, err := rand.Read(instance[:]); err != nil {
		return nil, err
	}
	p.evidenceInstance = hex.EncodeToString(instance[:])
	listener, err := listenPrivate(path)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			// A bounded write keeps a broken observer from blocking later observers.
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			_ = json.NewEncoder(conn).Encode(p.evidenceSnapshot())
			_ = conn.Close()
		}
	}()
	return listener, nil
}

func evidenceStatusMode(out io.Writer) error {
	conn, err := net.DialTimeout("unix", evidenceSocket, 5*time.Second)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	var status evidenceStatus
	if err := json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&status); err != nil {
		return err
	}
	if status.Version != 1 || status.Instance == "" {
		return fmt.Errorf("invalid evidence watermark")
	}
	return json.NewEncoder(out).Encode(status)
}

// Work is registered before spawning a handler, so buffered accepted requests
// cannot look like an idle writer merely because they have not emitted yet.
func (p *proxy) beginEvidenceWork() func() {
	if p.parent != nil {
		return p.parent.beginEvidenceWork()
	}
	p.mu.Lock()
	p.activeEvidence++
	p.evidenceWork++
	p.mu.Unlock()
	return func() { p.mu.Lock(); p.activeEvidence--; p.mu.Unlock() }
}

func (p *proxy) evidenceConnections() func(net.Conn, http.ConnState) {
	var connections sync.Map
	return func(conn net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			connections.Store(conn, p.beginEvidenceWork())
		case http.StateClosed, http.StateHijacked:
			if done, ok := connections.LoadAndDelete(conn); ok {
				done.(func())()
			}
		}
	}
}
