package k8s

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const rerunNamespace = "af-env-rerun"

// rerunCluster is a namespace an earlier af up already ran in, holding the
// Jobs given, and a cluster in which every Job created from now on succeeds
// at once. A Job that was already there keeps whatever status it was given,
// which is the point: it is the earlier run's answer and not this one's.
func rerunCluster(t *testing.T, left ...*batchv1.Job) *Runtime {
	t.Helper()
	objects := make([]runtime.Object, 0, len(left))
	for _, job := range left {
		objects = append(objects, job)
	}
	client := k8sfake.NewSimpleClientset(objects...)
	client.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, runtime.Object, error) {
		action.(k8stesting.CreateAction).GetObject().(*batchv1.Job).Status.Succeeded = 1
		return false, nil, nil
	})
	return &Runtime{cli: client, rest: &rest.Config{Host: "https://cluster.test"}, readyWait: time.Second}
}

// leftJob is a Job as an earlier run of this environment left it.
func leftJob(name, image string, status batchv1.JobStatus) *batchv1.Job {
	labels := labelsFor("env-rerun", ComponentService)
	labels[LabelService] = name
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: rerunNamespace, Labels: labels},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "migrate", Image: image}},
		}}},
		Status: status,
	}
}

func imageOfJob(t *testing.T, r *Runtime, name string) string {
	t.Helper()
	job, err := r.cli.BatchV1().Jobs(rerunNamespace).Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err)
	return job.Spec.Template.Spec.Containers[0].Image
}

var (
	rerunSpec    = provider.EnvSpec{EnvID: "env-rerun"}
	rerunService = provider.ServiceSpec{Name: "web", Kind: "web", Image: "registry.test/web:second", Migrate: "migrate up"}
)

// A second af up runs its own migration.
//
// A Job's name is the same on every af up and a finished Job stays in the
// namespace, so the second run's create found the first run's Job, was allowed
// to, and then read that Job's status as its own. A migration that had
// succeeded yesterday was reported as run today, and today's image, with the
// migration somebody had just added to it, was never started.
func TestRunMigration_ASecondUpRunsItsOwnMigrationAndNotTheLastOnesResult(t *testing.T) {
	r := rerunCluster(t, leftJob("web-migrate", "registry.test/web:first", batchv1.JobStatus{Succeeded: 1}))

	err := r.runMigration(context.Background(), rerunSpec, rerunService, rerunNamespace, "10.43.0.9", func(string) {})
	require.NoError(t, err)

	require.Equal(t, "registry.test/web:second", imageOfJob(t, r, "web-migrate"),
		"the migration was reported as run and the Job in the cluster is still the earlier run's")
}

// The same defect from the other side: a migration that failed, was fixed, and
// was run again reported the first failure for as long as the environment
// existed, because the failed Job was still the one under the name.
func TestRunMigration_AFixedMigrationIsNotFailedByTheRunBeforeIt(t *testing.T) {
	r := rerunCluster(t, leftJob("web-migrate", "registry.test/web:first", batchv1.JobStatus{Failed: 1}))

	err := r.runMigration(context.Background(), rerunSpec, rerunService, rerunNamespace, "10.43.0.9", func(string) {})
	require.NoError(t, err, "the earlier run's failure was reported as this run's")
	require.Equal(t, "registry.test/web:second", imageOfJob(t, r, "web-migrate"))
}

// A Job under the name that this environment did not make is neither read as
// the migration's result nor removed to make room for it.
func TestRunMigration_RefusesAJobItDidNotMakeAndLeavesIt(t *testing.T) {
	stranger := leftJob("web-migrate", "somebody/elses:job", batchv1.JobStatus{Succeeded: 1})
	stranger.Labels = map[string]string{"app": "theirs"}
	r := rerunCluster(t, stranger)

	err := r.runMigration(context.Background(), rerunSpec, rerunService, rerunNamespace, "10.43.0.9", func(string) {})
	require.Error(t, err, "somebody else's finished Job was taken for this environment's migration")
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFRUN045, coded.Code())

	require.Equal(t, "somebody/elses:job", imageOfJob(t, r, "web-migrate"), "a Job this runtime did not make was replaced")
}

// A datastore's stance job is the same kind of object with the same name on
// every run, and it had the same defect: a rebuild that succeeded once was
// reported as done by every later run without being started.
func TestRunStanceJob_ASecondUpRunsItsOwnJob(t *testing.T) {
	job := provider.StanceJob{Store: "search", Stance: "derived", Service: "web", Command: "rebuild-index"}
	name := provider.StanceJobName(job.Store)
	r := rerunCluster(t, leftJob(name, "registry.test/web:first", batchv1.JobStatus{Succeeded: 1}))

	err := r.runStanceJob(context.Background(), rerunSpec, rerunService, job, rerunNamespace, "10.43.0.9",
		func(string, string) error { return nil }, func(string) {})
	require.NoError(t, err)
	require.Equal(t, "registry.test/web:second", imageOfJob(t, r, name),
		"the stance was reported as reached and the Job in the cluster is still the earlier run's")
}

// With nothing left under the name, which is every first run, the Job is
// created once and its own result is what is reported.
func TestRunMigration_AFirstRunCreatesItsJob(t *testing.T) {
	r := rerunCluster(t)
	err := r.runMigration(context.Background(), rerunSpec, rerunService, rerunNamespace, "10.43.0.9", func(string) {})
	require.NoError(t, err)
	require.Equal(t, "registry.test/web:second", imageOfJob(t, r, "web-migrate"))
}

// A Job an earlier run left still running is waited for and not deleted part
// way through its migration. One that is still running when the wait is over
// is reported and left in place.
func TestRunMigration_WaitsForAnEarlierJobStillRunningAndLeavesIt(t *testing.T) {
	r := rerunCluster(t, leftJob("web-migrate", "registry.test/web:first", batchv1.JobStatus{Active: 1}))

	err := r.runMigration(context.Background(), rerunSpec, rerunService, rerunNamespace, "10.43.0.9", func(string) {})
	require.Error(t, err, "the earlier run's Job was replaced while it was still running")
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFRUN004, coded.Code())
	require.Equal(t, "registry.test/web:first", imageOfJob(t, r, "web-migrate"),
		"a Job still running its migration was deleted")
}

// One that finishes while it is waited for is then replaced, and the result
// reported is the new Job's.
func TestRunMigration_ReplacesAnEarlierJobOnceItHasFinished(t *testing.T) {
	r := rerunCluster(t, leftJob("web-migrate", "registry.test/web:first", batchv1.JobStatus{Active: 1}))
	r.readyWait = 5 * time.Second
	go func() {
		time.Sleep(200 * time.Millisecond)
		jobs := r.cli.BatchV1().Jobs(rerunNamespace)
		job, err := jobs.Get(context.Background(), "web-migrate", metav1.GetOptions{})
		if err != nil {
			return
		}
		job.Status = batchv1.JobStatus{Succeeded: 1}
		_, _ = jobs.UpdateStatus(context.Background(), job, metav1.UpdateOptions{})
	}()

	err := r.runMigration(context.Background(), rerunSpec, rerunService, rerunNamespace, "10.43.0.9", func(string) {})
	require.NoError(t, err)
	require.Equal(t, "registry.test/web:second", imageOfJob(t, r, "web-migrate"))
}

func TestCreateThenMigrateAtPublicAddress(t *testing.T) {
	r := rerunCluster(t)
	s := rerunService
	s.Kind = "web"
	s.Port = 8080
	s.PublicURLNames = []string{"ROOT_URL"}
	s.CreateIfEmpty = "setup"
	s.Migrate = "upgrade"
	spec := rerunSpec
	spec.OnEmptyDatabase = func(_ context.Context, create func() error) error { return create() }
	stop := func(string, string) error { return context.Canceled }
	_, err := r.startService(t.Context(), spec, s, rerunNamespace, "10.43.0.9", stop, func(string) {})
	require.ErrorContains(t, err, "domain")
	r.domain = "*.example.test"
	_, err = r.startService(t.Context(), spec, s, rerunNamespace, "10.43.0.9", stop, func(string) {})
	require.ErrorIs(t, err, context.Canceled)
	var commands []string
	for _, action := range r.cli.(*k8sfake.Clientset).Actions() {
		if action.GetVerb() != "create" || action.GetResource().Resource != "jobs" {
			continue
		}
		job := action.(k8stesting.CreateAction).GetObject().(*batchv1.Job)
		c := job.Spec.Template.Spec.Containers[0]
		require.Equal(t, "http://"+r.hostFor(spec.EnvID, s.Name), envValue(t, c.Env, "ROOT_URL"))
		commands = append(commands, strings.Join(append(c.Command, c.Args...), " "))
	}
	require.Equal(t, []string{"setup", "upgrade"}, commands)
}
