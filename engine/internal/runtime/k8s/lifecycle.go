package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/envcert"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/hostshell"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// emulatorList names the emulators an environment asked for, sorted, for a
// refusal that says which ones rather than how many.
func emulatorList(specs []provider.EmulatorSpec) string {
	names := make([]string, 0, len(specs))
	for _, e := range specs {
		names = append(names, e.Name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// Up creates the environment and returns once every service that declares
// readiness has answered.
//
// The namespace and policies come first, then the trusted sidecar and the
// trusted namespace preflight. Each customer pod additionally runs its own
// trusted init gate, because policy has to be installed for that pod before
// any customer process starts. A preflight in another pod cannot establish
// that ordering for a new replica.
func (r *Runtime) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	if spec.EnvID == "" {
		return provider.Env{}, aferrors.Coded(aferrors.AFRUN040, "detail", "the environment has no id")
	}
	databaseRoutes, err := provider.ResolveDatabaseRoutes(ctx, spec.DatabaseRoutes)
	if err != nil {
		return provider.Env{}, aferrors.Wrap(err, aferrors.AFRUN040, "detail", "the database route cannot be used: "+err.Error())
	}
	spec.DatabaseRoutes = databaseRoutes
	journal := spec.Journal
	if journal == nil {
		journal = func(string, string) error { return nil }
	}
	progress := spec.Progress
	if progress == nil {
		progress = func(string) {}
	}
	namespace := r.namespace(spec.EnvID)
	env := provider.Env{EnvID: spec.EnvID, NetworkID: namespace, CreatedAt: r.clock.Now().UTC()}

	// Refused rather than started without them, which is the rule EnvSpec's
	// own comment states. An emulate rule with no emulator behind it is an
	// environment whose calls to a cloud API fail, reported as an environment
	// that came up, and somebody is then one step away from believing their
	// application was tested against S3. A refusal naming what is missing is
	// the only honest answer this runtime can give today.
	if len(spec.Emulators) > 0 {
		return env, aferrors.Coded(aferrors.AFRUN040, "detail", fmt.Sprintf(
			"this environment declares %s in emulate mode, and the kubernetes runtime does not "+
				"run emulator containers yet. Run it on the local runtime, or give those hosts a "+
				"mode this runtime has: block, mock or capture all answer without an emulator",
			emulatorList(spec.Emulators)))
	}

	order, err := startOrder(spec.Services)
	if err != nil {
		return env, err
	}

	resolver, err := r.clusterResolver(ctx)
	if err != nil {
		return env, err
	}
	podCIDR, err := r.clusterPodCIDR(ctx)
	if err != nil {
		return env, err
	}

	// Before anything is created, and before the images, for the same reason
	// the image check is early: a size this cluster cannot place fails as a
	// pod that stays Pending until the readiness wait gives up, which reads as
	// a slow cluster rather than as a request nothing can satisfy.
	if err := r.checkCapacity(ctx, spec, progress); err != nil {
		return env, err
	}

	// Before anything is created, because an image that cannot be pulled
	// fails as a pod stuck in ImagePullBackOff several minutes later, which
	// reads as a slow cluster rather than as a missing image.
	if err := r.ensureImages(ctx, spec, progress); err != nil {
		return env, err
	}

	// The namespace is what is journalled, and almost the only thing, because
	// it is the unit of teardown: Down deletes it and everything inside goes
	// with it. A record naming a NetworkPolicy or a Secret inside it would be
	// a record teardown has no separate use for and the inventory does not
	// report, which is a row nothing can ever act on. The Deployments are
	// journalled as well because the inventory does report them and they are
	// what somebody reads to see what an environment is running.
	if err := journal(kindNamespace, namespace); err != nil {
		return env, err
	}
	if err := r.ensureNamespace(ctx, spec.EnvID); err != nil {
		return env, err
	}
	if err := r.applyPolicies(ctx, spec.EnvID, namespace, egressRules(spec.Egress), spec.DatabaseRoutes...); err != nil {
		return env, err
	}

	if spec.CACertPEM != "" || spec.DatabaseCACertPEM != "" {
		if err := r.ensureCASecret(ctx, spec, namespace); err != nil {
			return env, err
		}
	}

	proxyIP, err := r.startProxy(ctx, spec, namespace, podCIDR, resolver, journal, progress)
	if err != nil {
		return env, err
	}
	env.ProxyReady = true

	// The preflight needs the real sidecar as its positive network control.
	// Running it earlier once measured default-deny alone, before the policy
	// that permits the sidecar had a destination. A real UDP escape exposed
	// that false assurance. The preflight now uses the service rule set, and
	// every subsequent customer pod has its own gate for CNI startup there.
	if !r.skipContainmentCheck {
		if err := r.verifyContainment(ctx, spec, namespace, resolver, progress); err != nil {
			return env, err
		}
	}

	missing := map[string]bool{}
	for _, s := range order {
		for _, dep := range s.DependsOn {
			if missing[dep] {
				s.SkipReason = "needs " + dep + ", which did not start"
				break
			}
		}
		running, err := r.startOrSkip(ctx, spec, s, namespace, proxyIP, journal, progress)
		missing[s.Name] = running.State == provider.NotStarted
		env.Services = append(env.Services, running)
		if err != nil {
			// Returned with what came up so far, not with nothing. What
			// started is the evidence, and teardown finds it by namespace
			// whether or not this function reports it.
			return env, err
		}
	}
	// Every service is up, so every store a stance job talks to is listening.
	//
	// Here rather than beside the service that runs it: a rebuild reads one
	// store and writes another, and a topic creation needs a broker that has
	// finished starting. Ordering it against a single service would be
	// guessing which of the two it meant.
	if err := r.runStanceJobs(ctx, spec, namespace, proxyIP, journal, progress); err != nil {
		return env, err
	}
	return env, nil
}

// runStanceJobs brings every declared datastore to the state its stance asks
// for, once every service is up.
//
// The same contract the local runtime keeps, kept here rather than left out. A
// runtime that accepted StanceJobs and ignored them would be the worst of the
// three possible answers: the environment comes up green, the report reads the
// journal and finds no job, and the difference between the two runtimes is a
// broker with no topics that nothing says out loud.
func (r *Runtime) runStanceJobs(
	ctx context.Context,
	spec provider.EnvSpec,
	namespace, resolverIP string,
	journal func(string, string) error,
	progress func(string),
) error {
	for _, job := range spec.StanceJobs {
		s, ok := serviceNamed(spec.Services, job.Service)
		if !ok {
			// Named and not running. The manifest's own validation refuses a
			// rebuild naming a service that does not exist, so reaching here
			// means the service was dropped between the two, and saying which
			// store is now unrealizable beats a Job that sits in
			// ImagePullBackOff on an image nobody declared.
			return aferrors.Coded(aferrors.AFRUN040, "detail", fmt.Sprintf(
				"the %s datastore declares the stance %s, whose command runs in the image of "+
					"a service called %s, and this environment is not running one",
				job.Store, job.Stance, job.Service))
		}
		if err := r.runStanceJob(ctx, spec, s, job, namespace, resolverIP, journal, progress); err != nil {
			return err
		}
	}
	return nil
}

// runStanceJob runs one stance Job to completion and fails if it did not
// succeed.
func (r *Runtime) runStanceJob(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	job provider.StanceJob,
	namespace, resolverIP string,
	journalIntent func(string, string) error,
	progress func(string),
) error {
	obj := r.stanceJob(spec, s, job, namespace, resolverIP)
	// Recorded before it is created, like every other resource, and the
	// fidelity report reads this back to say whether this environment's own
	// run did what the stance asks.
	if err := journalIntent(kindDeployment, namespace+"/"+obj.Name); err != nil {
		return err
	}
	role := "the " + job.Store + " datastore's " + job.Stance + " stance"
	if err := r.startOneShot(ctx, namespace, obj, role); err != nil {
		return err
	}
	progress(fmt.Sprintf("%s: %s", job.Store, job.Line()))

	deadline := time.Now().Add(r.readyWait)
	for {
		got, err := r.cli.BatchV1().Jobs(namespace).Get(ctx, obj.Name, metav1.GetOptions{})
		if err != nil {
			return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		if got.Status.Succeeded > 0 {
			return nil
		}
		if got.Status.Failed > 0 || time.Now().After(deadline) {
			if failure := r.jobFailure(ctx, namespace, obj.Name, role, got.Status.Failed > 0); failure != nil {
				return failure
			}
			return aferrors.Coded(aferrors.AFRUN004, "service", role,
				"timeout", r.readyWait.Round(time.Second).String(),
				"health", "the stance job never finished")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// serviceNamed finds one service in a spec.
func serviceNamed(services []provider.ServiceSpec, name string) (provider.ServiceSpec, bool) {
	for _, s := range services {
		if s.Name == name {
			return s, true
		}
	}
	return provider.ServiceSpec{}, false
}

// ensureNamespace creates the environment's namespace, or leaves an existing
// one alone so that a second af up is not a second environment.
func (r *Runtime) ensureNamespace(ctx context.Context, envID string) error {
	ns := r.namespaceObject(envID)
	_, err := r.cli.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}
	if apierrors.IsAlreadyExists(err) {
		existing, getErr := r.cli.CoreV1().Namespaces().Get(ctx, ns.Name, metav1.GetOptions{})
		// A namespace that is on its way out cannot be reused: every create
		// inside it is refused, and the refusal names a terminating namespace
		// rather than the environment somebody is trying to start.
		if getErr == nil && existing.Status.Phase == corev1.NamespaceTerminating {
			return aferrors.Coded(aferrors.AFRUN002, "endpoint", r.rest.Host,
				"detail", fmt.Sprintf("namespace %s is still terminating from a previous "+
					"teardown. Wait for it to finish, or run af down again", ns.Name))
		}
		// The other half of the ownership question Down asks, and the worse
		// half. Reusing somebody else's namespace does not merely add objects
		// to it: applyPolicies runs next and its first policy denies all
		// traffic in both directions, so whatever was already running in there
		// stops talking to anything. Refusing to start is the only outcome
		// that leaves their cluster as it was.
		if getErr == nil && existing.Labels[LabelManaged] != "true" {
			return aferrors.Coded(aferrors.AFRUN045, "kind", "namespace", "name", ns.Name)
		}
		if getErr != nil {
			return aferrors.Wrap(getErr, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		if err := r.owner.Check(ctx, existing.Labels, "namespace "+ns.Name); err != nil {
			return err
		}
	}
	return nil
}

// egressRules is the policy's rules, for a spec that may carry no policy at
// all.
//
// A nil policy is an environment with no rules rather than an environment that
// cannot be described, and the NetworkPolicy below still needs the table.
func egressRules(e *schema.Egress) []schema.EgressRule {
	if e == nil {
		return nil
	}
	return e.Rules
}

// applyPolicies writes every NetworkPolicy the environment needs.
func (r *Runtime) applyPolicies(
	ctx context.Context, envID, namespace string, rules []schema.EgressRule, routes ...provider.DatabaseRoute,
) error {
	databasePolicies, err := databaseNetworkPolicies(envID, namespace, routes)
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	policies := append(networkPolicies(envID, namespace, r.domain != "", rules), databasePolicies...)
	for _, policy := range policies {
		_, err := r.cli.NetworkingV1().NetworkPolicies(namespace).Create(ctx, policy, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			continue
		}
		if err != nil {
			return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
	}
	return nil
}

// ensureCASecret places the environment certificate where services mount it.
func (r *Runtime) ensureCASecret(ctx context.Context, spec provider.EnvSpec, namespace string) error {
	certificates := make(map[string][]byte)
	if spec.CACertPEM != "" {
		certificates["ca.crt"] = []byte(spec.CACertPEM)
	}
	if spec.DatabaseCACertPEM != "" {
		certificates["database-ca.crt"] = []byte(spec.DatabaseCACertPEM)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: caSecretName, Namespace: namespace,
			Labels: labelsFor(spec.EnvID, ComponentService),
		},
		Data: certificates,
	}
	return r.createOrReplaceSecret(ctx, namespace, secret)
}

// startProxy places the sidecar and returns the address services resolve
// through.
func (r *Runtime) startProxy(
	ctx context.Context,
	spec provider.EnvSpec,
	namespace, podCIDR, resolver string,
	journal func(string, string) error,
	progress func(string),
) (string, error) {
	secret, deployment, service, err := r.proxyObjects(ctx, spec.EnvID, namespace, podCIDR, resolver, spec)
	if err != nil {
		return "", err
	}
	// Only the Deployment. The Secret and the Service live in the namespace
	// and go when it goes, and a journal entry naming something the inventory
	// does not report is a record nothing can act on.
	if err := journal(kindDeployment, namespace+"/"+deployment.Name); err != nil {
		return "", err
	}
	if err := r.createOrReplaceSecret(ctx, namespace, secret); err != nil {
		return "", err
	}
	if _, err := r.createOrReplaceDeployment(ctx, namespace, deployment); err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}
	created, err := r.createOrReplaceService(ctx, namespace, service)
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}
	progress("egress sidecar placed")

	// The sidecar starts before any service, for two reasons. A service that
	// makes an outbound call the instant it starts would otherwise get a
	// connection refused that looks exactly like a blocked host and is not
	// one. And every service resolves through the sidecar, so its address has
	// to exist before any of them are created.
	if err := r.waitForPods(ctx, namespace, map[string]string{
		LabelComponent: ComponentProxy, configurationLabel: deployment.Spec.Template.Labels[configurationLabel],
	}, 1, r.readyWait, "the egress sidecar"); err != nil {
		return "", err
	}
	if created.Spec.ClusterIP == "" || created.Spec.ClusterIP == corev1.ClusterIPNone {
		return "", aferrors.Coded(aferrors.AFRUN002, "endpoint", r.rest.Host,
			"detail", "the sidecar's service has no cluster address, so no service could "+
				"be told where to resolve names")
	}
	return created.Spec.ClusterIP, nil
}

// Authority reads back the certificate authority a running environment was given, and
// nil when it has none.
func (r *Runtime) Authority(ctx context.Context, envID string) (*envcert.Authority, error) {
	secret, err := r.cli.CoreV1().Secrets(r.namespace(envID)).Get(ctx, ProxyName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}
	var cfg sidecarConfig
	if !ownedConfiguration(secret.Labels, envID) || json.Unmarshal(secret.Data[configKey], &cfg) != nil || cfg.CACert == "" {
		return nil, nil
	}
	return &envcert.Authority{CertPEM: cfg.CACert, KeyPEM: secrets.New(cfg.CAKey)}, nil
}

// createOrReplaceSecret writes a secret, replacing one left by an earlier run.
//
// Replaced rather than left alone, because the policy lives in it: an af up
// with a changed egress section would otherwise reuse the old rules and
// enforce a policy nobody had written any more.
func (r *Runtime) createOrReplaceSecret(ctx context.Context, namespace string, secret *corev1.Secret) error {
	_, err := r.cli.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		existing, getErr := r.cli.CoreV1().Secrets(namespace).Get(ctx, secret.Name, metav1.GetOptions{})
		if getErr != nil {
			return aferrors.Wrap(getErr, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		if !ownedConfiguration(existing.Labels, secret.Labels[LabelEnv]) {
			return aferrors.Coded(aferrors.AFRUN040, "detail", "the existing secret does not belong to this environment")
		}
		secret.ResourceVersion = existing.ResourceVersion
		_, err = r.cli.CoreV1().Secrets(namespace).Update(ctx, secret, metav1.UpdateOptions{})
	}
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}
	return nil
}

// A failed deployment would keep restarting its pods. Only remove a
// deployment we own, even when its name matches a failed build.
func (r *Runtime) startOrSkip(ctx context.Context, spec provider.EnvSpec, s provider.ServiceSpec, namespace, proxyIP string, journal func(string, string) error, progress func(string)) (provider.RunningService, error) {
	if s.SkipReason == "" {
		running, err := r.startService(ctx, spec, s, namespace, proxyIP, journal, progress)
		if err == nil || !s.Optional || ctx.Err() != nil {
			return running, err
		}
		s.SkipReason = err.Error()
	}
	deployments := r.cli.AppsV1().Deployments(namespace)
	d, err := deployments.Get(ctx, s.Name, metav1.GetOptions{})
	if err == nil && ownedConfiguration(d.Labels, spec.EnvID) && d.Labels[LabelService] == s.Name {
		err = deployments.Delete(ctx, s.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &d.UID}})
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return provider.RunningService{}, err
	}
	return s.Skipped(s.SkipReason), nil
}

// startService runs a service's migration, then the service.
func (r *Runtime) startService(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	namespace, resolverIP string,
	journal func(string, string) error,
	progress func(string),
) (provider.RunningService, error) {
	running := provider.RunningService{Name: s.Name, Kind: s.Kind}

	if len(s.PublicURLNames) > 0 {
		if r.domain == "" {
			return running, aferrors.Coded(aferrors.AFRUN040, "detail", "Set an ingress domain to publish "+s.Name+".")
		}
		s.Env = maps.Clone(s.Env)
		if s.Env == nil {
			s.Env = map[string]secrets.Value{}
		}
		for _, key := range s.PublicURLNames {
			s.Env[key] = secrets.New("http://" + r.hostFor(spec.EnvID, s.Name))
		}
	}
	if s.Migrate != "" {
		if err := spec.RunMigration(ctx, s, func(command string) error {
			step := s
			step.Migrate = command
			return r.runMigration(ctx, spec, step, namespace, resolverIP, progress)
		}); err != nil {
			return running, err
		}
	}

	if err := journal(kindDeployment, namespace+"/"+s.Name); err != nil {
		return running, err
	}
	deployment := r.deploymentFor(spec, s, namespace, resolverIP)
	created, err := r.createOrReplaceDeployment(ctx, namespace, deployment)
	if err != nil {
		return running, aferrors.Wrap(err, aferrors.AFRUN040,
			"detail", fmt.Sprintf("creating %s: %v", s.Name, err))
	}
	// Off the object the API server stored, not off the spec that was sent.
	// Echoing the request back would agree with the manifest whether or not
	// anything was applied, and a runtime that emitted no requirement would
	// then report what a correct one reports.
	running.CPUMillis, running.MemoryBytes = appliedResources(created.Spec.Template.Spec)

	if _, err := r.createOrReplaceService(ctx, namespace,
		serviceObject(spec.EnvID, namespace, s)); err != nil {
		return running, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}

	if s.Kind == "web" && s.Port > 0 && r.domain != "" {
		if _, err := r.cli.NetworkingV1().Ingresses(namespace).Create(ctx,
			r.ingressFor(spec.EnvID, namespace, s), metav1.CreateOptions{}); err != nil &&
			!apierrors.IsAlreadyExists(err) {
			return running, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		running.URL = "http://" + r.hostFor(spec.EnvID, s.Name)
	}

	timeout := s.HealthTimeout
	if timeout <= 0 {
		timeout = r.readyWait
	}
	want := s.Instances()
	running.Instances = want
	if s.Port > 0 {
		checking := time.Now()
		if err := r.waitForPods(ctx, namespace, map[string]string{
			LabelService: s.Name,
		}, want, timeout, s.Name); err != nil {
			return running, err
		}
		if running.URL != "" {
			if err := r.probeIngress(ctx, running.URL, s.HealthPath, timeout); err != nil {
				return running, aferrors.Coded(aferrors.AFRUN004, "service", s.Name, "timeout", timeout.Round(time.Second).String(), "health", err.Error())
			}
		}
		running.HealthWait = time.Since(checking)
		running.Ready = true
		running.State = "running"
		return running, nil
	}
	// A service with no port is ready when it is running, and asking for more
	// would mean inventing a protocol the application does not speak. What is
	// still checked is that it has not already exited, because a worker that
	// died on startup must be reported rather than counted as up.
	running.State = "running"
	if want > 1 {
		// With more than one instance there is a second question that a look
		// at one moment cannot answer: are there N of them. The ReplicaSet
		// may have created two of three when it is asked, and returning then
		// reports a service as up whose third instance has not been
		// scheduled. So the count is waited for, and the exit codes are read
		// on every look rather than once at the end.
		if err := r.waitForInstances(ctx, namespace, s, want, timeout); err != nil {
			return running, err
		}
		running.Ready = true
		return running, nil
	}
	if err := r.confirmStarted(ctx, namespace, s); err != nil {
		return running, err
	}
	running.Ready = true
	return running, nil
}

// waitForInstances blocks until a service with no port has the number of pods
// it asked for, and none of them has already failed.
//
// Separate from waitForPods, and it has to be. waitForPods requires every pod
// to be READY, which for a service with no readiness probe means running with
// its container started. That is the right bar for a web service and the wrong
// one for a worker that does its work and exits: the suite runs workers that
// exit zero on purpose, and requiring readiness of those would wait out the
// whole timeout on a service that did exactly what it was told.
func (r *Runtime) waitForInstances(
	ctx context.Context, namespace string, s provider.ServiceSpec, want int, timeout time.Duration,
) error {
	return r.waitForWorkerInstances(ctx, namespace, s, want, timeout, 0)
}

// waitForWorkerInstances counts observed application states, never scheduled
// objects. A normal init must have completed successfully first. A short
// observation period for a single worker retains early-crash detection after
// the application starts, rather than spending that period on a pending pod.
func (r *Runtime) waitForWorkerInstances(
	ctx context.Context, namespace string, s provider.ServiceSpec, want int,
	timeout, observe time.Duration,
) error {
	if want < 1 {
		want = 1
	}
	if timeout <= 0 {
		timeout = DefaultReadyTimeout
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var readySince time.Time
	var previous string
	started := 0
	last := "no pod was scheduled"
	timeoutError := func() error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return aferrors.Coded(aferrors.AFRUN004, "service", s.Name,
			"timeout", timeout.Round(time.Second).String(),
			"health", fmt.Sprintf("%d of %d instances started: %s", started, want, last))
	}
	for {
		if waitCtx.Err() != nil {
			return timeoutError()
		}
		pods, err := r.cli.CoreV1().Pods(namespace).List(waitCtx, metav1.ListOptions{
			LabelSelector: LabelService + "=" + s.Name,
		})
		if err != nil {
			if waitCtx.Err() != nil {
				return timeoutError()
			}
			return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		started, last = 0, "no pod was scheduled"
		completed := 0
		var identities []string
		for _, pod := range pods.Items {
			if missing := podShellError(pod); missing != nil {
				return missing
			}
			if code, ok := exitCodeOf(pod); ok && code != 0 {
				return aferrors.Coded(aferrors.AFRUN005,
					"service", s.Name, "code", strconv.Itoa(code))
			}
			if running, done := applicationStarted(pod); running || done {
				started++
				if done {
					completed++
				}
				identities = append(identities, pod.Name+"/"+string(pod.UID))
			} else {
				last = podTrouble(pod)
			}
		}
		sort.Strings(identities)
		identity := strings.Join(identities, ",")
		if waitCtx.Err() != nil {
			return timeoutError()
		}
		if started >= want {
			if readySince.IsZero() || previous != identity {
				readySince = time.Now()
			}
			if completed >= want || time.Since(readySince) >= observe {
				return nil
			}
			last = "observing the started application for an immediate exit"
		} else {
			readySince = time.Time{}
		}
		previous = identity
		select {
		case <-waitCtx.Done():
			return timeoutError()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func applicationStarted(pod corev1.Pod) (running, completed bool) {
	if pod.DeletionTimestamp != nil || (pod.Status.Phase != corev1.PodRunning && pod.Status.Phase != corev1.PodSucceeded) {
		return false, false
	}
	if ready, _ := initContainersReady(pod); !ready {
		return false, false
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name != "app" {
			continue
		}
		return cs.State.Running != nil, cs.State.Terminated != nil && cs.State.Terminated.ExitCode == 0
	}
	return false, false
}

// runMigration runs the migration Job to completion and fails if it did not
// succeed.
func (r *Runtime) runMigration(
	ctx context.Context,
	spec provider.EnvSpec,
	s provider.ServiceSpec,
	namespace, resolverIP string,
	progress func(string),
) error {
	job := r.migrationJob(spec, s, namespace, resolverIP)
	if err := r.startOneShot(ctx, namespace, job, s.Name); err != nil {
		return err
	}
	progress(fmt.Sprintf("%s: running migration", s.Name))

	deadline := time.Now().Add(r.readyWait)
	for {
		got, err := r.cli.BatchV1().Jobs(namespace).Get(ctx, job.Name, metav1.GetOptions{})
		if err != nil {
			return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		if got.Status.Succeeded > 0 {
			return nil
		}
		if got.Status.Failed > 0 || time.Now().After(deadline) {
			if failure := r.jobFailure(ctx, namespace, job.Name, s.Name, got.Status.Failed > 0); failure != nil {
				return failure
			}
			return aferrors.Coded(aferrors.AFRUN004,
				"service", s.Name, "timeout", r.readyWait.Round(time.Second).String(),
				"health", "the migration never finished")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// startOneShot creates a one shot Job that is this run's own, replacing one an
// earlier run left under the same name.
//
// A Job's name is the same on every af up, and a finished Job stays in the
// namespace for as long as the namespace does. The create used to be allowed
// to find one already there, and the wait that follows then read the earlier
// run's result as this one's. A migration that had succeeded on the first af
// up was reported as run by the second, with the second's image, and the
// migration somebody had just added to it, never started. One that had failed
// was reported as failing again however it had been fixed, until af down. The
// Deployment beside it is replaced when its configuration changes; the Job
// could only be reused.
//
// So a Job left under the name is deleted and this waits for it to be gone
// before creating its own. In the foreground, which keeps the Job until its
// pods have gone: a Job deleted the default way leaves its pods behind, still
// carrying the job-name label that jobFailure finds a pod by.
//
// A Job this environment did not make is refused and left alone, for the
// reason a namespace or a secret that is not ours is. Its status was read as
// the migration's result before, the same as any other.
func (r *Runtime) startOneShot(ctx context.Context, namespace string, job *batchv1.Job, role string) error {
	jobs := r.cli.BatchV1().Jobs(namespace)
	_, err := jobs.Create(ctx, job, metav1.CreateOptions{})
	if err == nil {
		return nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}

	existing, err := jobs.Get(ctx, job.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		// Gone between the two calls, which is what the delete is for.
	case err != nil:
		return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	case !ownedConfiguration(existing.Labels, job.Labels[LabelEnv]):
		return aferrors.Coded(aferrors.AFRUN045, "kind", "job", "name", namespace+"/"+job.Name)
	default:
		if err := r.awaitEarlierOneShot(ctx, namespace, existing, role); err != nil {
			return err
		}
		foreground := metav1.DeletePropagationForeground
		err := jobs.Delete(ctx, job.Name, metav1.DeleteOptions{PropagationPolicy: &foreground})
		if err != nil && !apierrors.IsNotFound(err) {
			return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
	}

	deadline := time.Now().Add(r.readyWait)
	for {
		_, err := jobs.Create(ctx, job, metav1.CreateOptions{})
		if err == nil {
			return nil
		}
		if !apierrors.IsAlreadyExists(err) {
			return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		if time.Now().After(deadline) {
			return aferrors.Coded(aferrors.AFRUN004, "service", role,
				"timeout", r.readyWait.Round(time.Second).String(),
				"health", "the job an earlier run left under the same name was still being removed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// awaitEarlierOneShot waits for a Job an earlier run left under the name to
// finish before it is replaced.
//
// One still running belongs to an af up that was interrupted or is still going,
// and deleting it would stop its migration part way through. So it is left to
// finish, within the same wait a run gives its own Job, and only then removed.
// One that never finishes in that time is reported and left as it is.
func (r *Runtime) awaitEarlierOneShot(ctx context.Context, namespace string, job *batchv1.Job, role string) error {
	deadline := time.Now().Add(r.readyWait)
	for job.Status.Succeeded == 0 && job.Status.Failed == 0 {
		if time.Now().After(deadline) {
			return aferrors.Coded(aferrors.AFRUN004, "service", role,
				"timeout", r.readyWait.Round(time.Second).String(),
				"health", "the job an earlier run left under the same name was still running")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		got, err := r.cli.BatchV1().Jobs(namespace).Get(ctx, job.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		job = got
	}
	return nil
}

// A missing executable can leave a Job waiting without an exit code.
func (r *Runtime) jobFailure(ctx context.Context, namespace, job, role string, failed bool) error {
	pods, err := r.cli.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "job-name=" + job,
	})
	code := 1
	if err == nil {
		for _, pod := range pods.Items {
			if missing := podShellError(pod); missing != nil {
				return missing
			}
			if exit, ok := exitCodeOf(pod); ok && exit != 0 {
				code = exit
			}
		}
	}
	if !failed {
		return nil
	}
	return aferrors.Coded(aferrors.AFRUN005, "service", role, "code", strconv.Itoa(code))
}

func podShellError(pod corev1.Pod) error {
	for _, cs := range pod.Status.ContainerStatuses {
		if w := cs.State.Waiting; w != nil {
			if err := hostshell.ShellError(w.Message); err != nil {
				return err
			}
		}
		for _, end := range []*corev1.ContainerStateTerminated{cs.State.Terminated, cs.LastTerminationState.Terminated} {
			if end != nil && (end.Reason == "StartError" || end.Reason == "ContainerCannotRun") {
				if err := hostshell.ShellError(end.Message); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// confirmStarted reports a service that has already exited rather than
// counting it as running.
func (r *Runtime) confirmStarted(ctx context.Context, namespace string, s provider.ServiceSpec) error {
	timeout := s.HealthTimeout
	if timeout <= 0 {
		timeout = r.readyWait
	}
	return r.waitForWorkerInstances(ctx, namespace, s, 1, timeout, 2*time.Second)
}

// waitForPods blocks until at least want pods matching the selector are ready.
//
// want, rather than "every pod there is". The count used to be whatever the
// list happened to return, so a Deployment asking for three was reported ready
// the moment the ReplicaSet had created one and that one had answered. Every
// dependant then started against a service two thirds of which was still
// coming up, and nothing said so.
func (r *Runtime) waitForPods(
	ctx context.Context, namespace string, selector map[string]string,
	want int, timeout time.Duration, what string,
) error {
	if want < 1 {
		want = 1
	}
	deadline := time.Now().Add(timeout)
	var last string
	for {
		pods, err := r.cli.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
			LabelSelector: selectorString(selector),
		})
		if err != nil {
			return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		ready, total := 0, len(pods.Items)
		for _, pod := range pods.Items {
			if missing := podShellError(pod); missing != nil {
				return missing
			}
			if code, ok := exitCodeOf(pod); ok && code != 0 {
				return aferrors.Coded(aferrors.AFRUN005, "service", what, "code", strconv.Itoa(code))
			}
			if podReady(pod) {
				ready++
			} else {
				last = podTrouble(pod)
			}
		}
		if total >= want && ready >= want {
			return nil
		}
		if time.Now().After(deadline) {
			detail := last
			if detail == "" {
				detail = "no pod was scheduled"
			}
			if want > 1 {
				detail = fmt.Sprintf("%d of %d instances were ready: %s", ready, want, detail)
			}
			return aferrors.Coded(aferrors.AFRUN004,
				"service", what, "timeout", timeout.Round(time.Second).String(),
				"health", detail)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func selectorString(selector map[string]string) string {
	keys := make([]string, 0, len(selector))
	for k := range selector {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+selector[k])
	}
	return strings.Join(parts, ",")
}

func podReady(pod corev1.Pod) bool {
	if ready, _ := initContainersReady(pod); !ready || pod.DeletionTimestamp != nil {
		return false
	}
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if !cs.Ready {
			return false
		}
	}
	return len(pod.Status.ContainerStatuses) > 0
}

// podTrouble says, in one line, why a pod is not ready.
//
// The reason matters more here than anywhere else in this package: the two
// most common failures on a cluster are an image that cannot be pulled and a
// pod that cannot be scheduled, and both look identical from outside as a wait
// that never finishes.
func podTrouble(pod corev1.Pod) string {
	if ready, detail := initContainersReady(pod); !ready {
		return detail
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
			return fmt.Sprintf("%s: %s", cs.State.Waiting.Reason, cs.State.Waiting.Message)
		}
	}
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse {
			return fmt.Sprintf("not scheduled: %s", cond.Message)
		}
	}
	return string(pod.Status.Phase)
}

// A restartable init sidecar stays running instead of terminating. Its Started
// signal means its startup probe passed; a declared readiness probe also has
// to pass. Ordinary init containers, including the network gate, must exit 0.
func initContainersReady(pod corev1.Pod) (bool, string) {
	for _, init := range pod.Spec.InitContainers {
		var status *corev1.ContainerStatus
		for i := range pod.Status.InitContainerStatuses {
			if pod.Status.InitContainerStatuses[i].Name == init.Name {
				status = &pod.Status.InitContainerStatuses[i]
				break
			}
		}
		if status == nil {
			return false, "init " + init.Name + " has not started"
		}
		if init.RestartPolicy != nil && *init.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			// Kubernetes stops restartable sidecars after successful job
			// completion; their shutdown exit code does not fail the job.
			if pod.Status.Phase == corev1.PodSucceeded && status.State.Terminated != nil {
				continue
			}
			if status.State.Running != nil && status.Started != nil && *status.Started && (init.ReadinessProbe == nil || status.Ready) {
				continue
			}
		} else if status.State.Terminated != nil && status.State.Terminated.ExitCode == 0 {
			continue
		}
		failed := status.State.Terminated
		if failed == nil {
			failed = status.LastTerminationState.Terminated
		}
		if failed != nil && failed.ExitCode != 0 {
			return false, fmt.Sprintf("init %s exited %d: %s %s", init.Name, failed.ExitCode, failed.Reason, strings.TrimSpace(failed.Message))
		}
		if waiting := status.State.Waiting; waiting != nil {
			return false, fmt.Sprintf("init %s: %s %s", init.Name, waiting.Reason, waiting.Message)
		}
		return false, "init " + init.Name + " has not completed startup"
	}
	return true, ""
}

// exitCodeOf reports the code a pod's application container exited with.
//
// Terminated first, then the last termination, because a Deployment's pods
// must declare restartPolicy Always (Kubernetes rejects anything else), so a
// service that exits is restarted and its exit code moves from the current
// state to the previous one within a second or two. Reading only the current
// state loses the code for exactly the services whose code somebody wanted.
func exitCodeOf(pod corev1.Pod) (int, bool) {
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name != "app" && cs.Name != "migrate" {
			continue
		}
		if cs.State.Terminated != nil {
			return int(cs.State.Terminated.ExitCode), true
		}
		if cs.LastTerminationState.Terminated != nil {
			return int(cs.LastTerminationState.Terminated.ExitCode), true
		}
	}
	return 0, false
}

// startOrder sorts services so a dependency starts before what depends on it,
// and reports a cycle rather than deadlocking on one.
//
// The same algorithm the local runtime uses, deliberately duplicated rather
// than shared: it is twenty lines, and the alternative is a package that
// exists so that two runtimes can agree about something they are each free to
// decide. If a third runtime appears, that is the moment to lift it.
func startOrder(services []provider.ServiceSpec) ([]provider.ServiceSpec, error) {
	byName := make(map[string]provider.ServiceSpec, len(services))
	for _, s := range services {
		byName[s.Name] = s
	}
	var out []provider.ServiceSpec
	state := make(map[string]int, len(services))

	var visit func(name string, path []string) error
	visit = func(name string, path []string) error {
		switch state[name] {
		case 2:
			return nil
		case 1:
			return aferrors.Coded(aferrors.AFRUN041,
				"cycle", strings.Join(append(path, name), " -> "))
		}
		s, ok := byName[name]
		if !ok {
			return aferrors.Coded(aferrors.AFRUN042,
				"service", strings.Join(path, " -> "), "missing", name)
		}
		state[name] = 1
		deps := append([]string(nil), s.DependsOn...)
		sort.Strings(deps)
		for _, d := range deps {
			if err := visit(d, append(path, name)); err != nil {
				return err
			}
		}
		state[name] = 2
		out = append(out, s)
		return nil
	}
	for _, s := range services {
		if err := visit(s.Name, nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CheckOwner refuses an environment whose namespace another checkout made.
func (r *Runtime) CheckOwner(ctx context.Context, envID string) error {
	namespace := r.namespace(envID)
	existing, err := r.cli.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}
	if existing.Labels[LabelManaged] != "true" {
		return aferrors.Coded(aferrors.AFRUN045, "kind", "namespace", "name", namespace)
	}
	return r.owner.Check(ctx, existing.Labels, "the environment "+envID)
}

// Down removes everything belonging to an environment.
//
// Deleting the namespace is the whole teardown, which is the one genuine
// advantage this runtime has over the local one: there is no list of resource
// kinds to keep in step with what Up creates, so a resource added later cannot
// be forgotten here. What it costs is the wait: a namespace is not gone when
// the API returns, and reporting success while it is still terminating would
// make the next af up fail with a message about a terminating namespace.
func (r *Runtime) Down(ctx context.Context, envID string) (provider.Teardown, error) {
	var td provider.Teardown
	if envID == "" {
		return td, aferrors.Coded(aferrors.AFRUN040, "detail", "the environment has no id")
	}
	namespace := r.namespace(envID)

	existing, err := r.cli.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		// af down runs on a schedule, after a failed af up, and from a pull
		// request that closed before the environment finished starting. All
		// three can reach an environment that is not there.
		return td, nil
	}
	if err != nil {
		return td, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}

	// The name is not the proof of ownership, the label is.
	//
	// Everything up to here derived the namespace from an environment id, and
	// deleting a namespace takes everything inside it with no undo. A
	// namespace this runtime created carries the managed label because Create
	// sets it in the same call that makes the object, so there is no window in
	// which one of ours exists without it. A namespace with the right name and
	// no label is therefore definitively somebody else's, and the only correct
	// thing to do with it is nothing.
	//
	// The local runtime has never had this hole: it removes by label filter,
	// so it can only touch what it labelled. This runtime deleted by computed
	// name, and the conformance suite cannot see the difference, because its
	// leak check is scoped to what the runtime's own Inventory reports and
	// Inventory reports only what is managed. An assertion scoped to exclude
	// the casualty cannot fail on it.
	if existing.Labels[LabelManaged] != "true" {
		return td, aferrors.Coded(aferrors.AFRUN045, "kind", "namespace", "name", namespace)
	}
	if err := r.owner.Check(ctx, existing.Labels, "namespace "+namespace); err != nil {
		td.Pending = append(td.Pending, provider.PendingResource{
			Kind: "namespace", ID: namespace, Reason: err.Error(),
		})
		return td, nil
	}

	// Counted before the delete, because afterwards there is nothing to count
	// and a teardown that always reported zero would be indistinguishable
	// from one that removed nothing.
	td.Removed = r.countResources(ctx, namespace) + 1

	if existing.Status.Phase != corev1.NamespaceTerminating {
		if err := r.cli.CoreV1().Namespaces().Delete(ctx, namespace, metav1.DeleteOptions{
			// Only the namespace whose labels were read, never another one that
			// took its name since.
			Preconditions: &metav1.Preconditions{UID: &existing.UID},
		}); err != nil &&
			!apierrors.IsNotFound(err) {
			return td, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
	}

	deadline := time.Now().Add(r.readyWait)
	for {
		got, err := r.cli.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return td, nil
		}
		if err != nil {
			return td, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
		}
		if time.Now().After(deadline) {
			// A namespace that will not finish terminating is almost always a
			// finalizer waiting on something, so the finalizers are the
			// reason and belong in the message rather than in a support
			// conversation.
			reason := "still terminating"
			if len(got.Spec.Finalizers) > 0 {
				reason = fmt.Sprintf("still terminating, waiting on finalizers %v", got.Spec.Finalizers)
			}
			td.Removed = 0
			td.Pending = append(td.Pending, provider.PendingResource{
				Kind: "namespace", ID: namespace, Reason: reason,
			})
			return td, nil
		}
		select {
		case <-ctx.Done():
			return td, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// countResources counts what an environment holds, for the teardown report.
func (r *Runtime) countResources(ctx context.Context, namespace string) int {
	n := 0
	if list, err := r.cli.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		n += len(list.Items)
	}
	if list, err := r.cli.CoreV1().Services(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		n += len(list.Items)
	}
	if list, err := r.cli.NetworkingV1().NetworkPolicies(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		n += len(list.Items)
	}
	if list, err := r.cli.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		n += len(list.Items)
	}
	// Migration Jobs count too. A service that declared migrate leaves one
	// behind, and a teardown that did not count it would report fewer
	// resources removed than the environment held, which is the number
	// somebody compares against the leak detector.
	if list, err := r.cli.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		n += len(list.Items)
	}
	return n
}

// Status reports what is running for an environment.
func (r *Runtime) Status(ctx context.Context, envID string) (provider.Env, error) {
	namespace := r.namespace(envID)
	env := provider.Env{EnvID: envID, NetworkID: namespace}

	pods, err := r.cli.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: LabelManaged + "=true," + LabelComponent + "=" + ComponentService,
	})
	if apierrors.IsNotFound(err) {
		// An environment that was never created is empty, not an error. af
		// status runs against whatever the branch is, including branches that
		// never had one.
		return env, nil
	}
	if err != nil {
		return env, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}

	proxy, err := r.cli.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: LabelComponent + "=" + ComponentProxy,
	})
	if err == nil {
		for _, pod := range proxy.Items {
			if podReady(pod) {
				env.ProxyReady = true
			}
		}
	}

	// One entry per service rather than per pod, with a count on it. A
	// Deployment with two replicas is one service in the manifest and
	// reporting it twice would make af status disagree with the file somebody
	// wrote. The count is what distinguishes three asked for and three
	// running from three asked for and one running, and without it those two
	// environments read identically.
	//
	// Ready is the AND across the pods rather than the last one's answer.
	// This loop used to overwrite State and Ready on every pod, so a service
	// with two healthy instances and one in CrashLoopBackOff reported
	// whichever pod the API server listed last, which is not a decision
	// anybody made.
	//
	// The pods are put in name order first, for the same reason: which pod
	// supplies the id and the trouble text must not depend on list order.
	sorted := append([]corev1.Pod(nil), pods.Items...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	byService := map[string]provider.RunningService{}
	troubled := map[string]bool{}
	for _, pod := range sorted {
		name := pod.Labels[LabelService]
		// The pods of the one shot jobs are excluded, both of them. A
		// migration and a stance job run in a service's image, exit, and are
		// left behind so their logs still explain what happened; reporting
		// either as a running service would put a container that has already
		// finished into af status and into the count of what came up.
		if name == "" ||
			strings.HasSuffix(name, "-migrate") ||
			strings.HasSuffix(name, provider.StanceJobSuffix) {
			continue
		}
		rs, seen := byService[name]
		if !seen {
			rs = provider.RunningService{
				Name: name, Kind: pod.Labels[LabelServiceKind], ContainerID: string(pod.UID),
				State: string(pod.Status.Phase), Detail: podTrouble(pod), Ready: true,
			}
			// From the pod the cluster is running, which is where a size that
			// was accepted and not applied stops looking like one that was.
			rs.CPUMillis, rs.MemoryBytes = appliedResources(pod.Spec)
			if podReady(pod) {
				rs.State = "running"
			}
		}
		rs.Instances++
		if !podReady(pod) {
			rs.Ready = false
			if !troubled[name] {
				troubled[name] = true
				rs.ContainerID = string(pod.UID)
				rs.State = string(pod.Status.Phase)
				rs.Detail = podTrouble(pod)
			}
			if code, ok := exitCodeOf(pod); ok {
				c := code
				rs.ExitCode = &c
			}
		}
		if rs.Kind == "web" && r.domain != "" {
			rs.URL = "http://" + r.hostFor(envID, name)
		}
		byService[name] = rs
	}
	for _, rs := range byService {
		env.Services = append(env.Services, rs)
	}
	sort.Slice(env.Services, func(i, j int) bool { return env.Services[i].Name < env.Services[j].Name })
	return env, nil
}

// Inventory lists everything this runtime holds.
func (r *Runtime) Inventory(ctx context.Context) ([]provider.Resource, error) {
	namespaces, err := r.cli.CoreV1().Namespaces().List(ctx, managedSelector())
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}
	var out []provider.Resource
	for _, ns := range namespaces.Items {
		envID := ns.Labels[LabelEnv]
		out = append(out, provider.Resource{
			Kind: "namespace", ID: ns.Name, EnvID: envID,
			CreatedAt: ns.CreationTimestamp.UTC(),
			Labels: map[string]string{
				"name": ns.Name, "phase": string(ns.Status.Phase),
				// Carried through so the reaper reads one shape of resource
				// rather than talking to each runtime's own client.
				"expires": ns.Labels[dockerutil.LabelExpires],
				"owner":   ns.Labels[dockerutil.LabelOwner],
			},
		})
		deployments, err := r.cli.AppsV1().Deployments(ns.Name).List(ctx, metav1.ListOptions{})
		if err != nil {
			continue
		}
		for _, d := range deployments.Items {
			out = append(out, provider.Resource{
				Kind: "deployment/" + componentOf(d), ID: ns.Name + "/" + d.Name, EnvID: envID,
				CreatedAt: d.CreationTimestamp.UTC(),
				Labels: map[string]string{
					"name": d.Name, "service": d.Labels[LabelService],
					"ready": strconv.Itoa(int(d.Status.ReadyReplicas)),
				},
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func componentOf(d appsv1.Deployment) string {
	if c := d.Labels[LabelComponent]; c != "" {
		return c
	}
	return "unknown"
}

// Logs returns recent output from an environment's services.
//
// Redacted on the way out rather than at the call site, the same as the local
// runtime: a service's own log is the second likeliest place for a secret to
// surface after a build log, and redacting at the writer means a call site
// somebody forgot cannot leak.
func (r *Runtime) Logs(ctx context.Context, envID, service string, tail int) ([]provider.LogLine, error) {
	if tail <= 0 {
		tail = 200
	}
	namespace := r.namespace(envID)
	selector := LabelManaged + "=true," + LabelComponent + "=" + ComponentService
	if service != "" {
		selector += "," + LabelService + "=" + service
	}
	pods, err := r.cli.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}

	lines := int64(tail)
	var out []provider.LogLine
	for _, pod := range pods.Items {
		name := pod.Labels[LabelService]
		body, err := r.podLogs(ctx, namespace, pod.Name, lines)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(body, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			out = append(out, provider.LogLine{
				Service: name, Stream: "stdout", Text: r.redactor.String(line),
			})
		}
	}
	return out, nil
}

func (r *Runtime) podLogs(ctx context.Context, namespace, pod string, tail int64) (string, error) {
	req := r.cli.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
		TailLines: &tail,
	})
	rc, err := req.Stream(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()
	body, err := io.ReadAll(io.LimitReader(rc, 8<<20))
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return string(body), nil
}
