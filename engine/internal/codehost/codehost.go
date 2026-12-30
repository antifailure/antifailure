// Package codehost reads what a CI system says about the pull request it started
// a job for.
//
// Two things are easily taken for one. The code host is where the pull request
// lives: GitHub, GitLab, Bitbucket or Azure Repos. The CI system is what runs the
// job. Often they are the same product, but a Jenkins or an Azure Pipelines job
// can serve any of the hosts, so the two are recognised separately.
//
// It exists because the engine asked GitHub's variables directly, in a dozen
// places, and on every other host none of them had an answer. Whoever wants to
// know something about the pull request asks here, so the answer is one answer.
//
// Everything here comes from variables the CI system sets for the job. Nothing is
// read from the checkout, because the checkout of a fork's pull request is the
// fork's. What a system does not say stays unknown, and a pull request whose code
// can come from anywhere counts as a fork's. Jenkins is the exception, see jenkins.
package codehost

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// System is what runs the job.
type System string

// The CI systems this package can read.
const (
	GitHubActions      System = "GitHub Actions"
	GitLabCI           System = "GitLab CI"
	BitbucketPipelines System = "Bitbucket Pipelines"
	AzurePipelines     System = "Azure Pipelines"
	Jenkins            System = "Jenkins"
)

// Host is where the pull request lives.
type Host string

// The code hosts this package can tell apart.
const (
	GitHub    Host = "GitHub"
	GitLab    Host = "GitLab"
	Bitbucket Host = "Bitbucket"
	// BitbucketDataCenter is the Bitbucket a company runs itself. It shares a name
	// with bitbucket.org and nothing of its API.
	BitbucketDataCenter Host = "Bitbucket Data Center"
	AzureRepos          Host = "Azure Repos"
)

// Origin says whose code a pull request brings.
type Origin int

const (
	// OriginUnknown is a pull request whose job was not told where the code comes
	// from. A caller that protects something treats it as a fork.
	OriginUnknown Origin = iota
	// SameRepository is code from somebody who can already push to the repository.
	SameRepository
	// Fork is code from somebody who cannot.
	Fork
)

// Two answers somebody can give for a CI system this package cannot read.
const (
	// BaseBranchEnv is the branch the pull request merges into.
	BaseBranchEnv = "AF_BASE_BRANCH"
	// BranchEnv is the name the environment is keyed on.
	BranchEnv = "AF_BRANCH"
	// BranchCheckoutEnv is the checkout that BranchEnv is for. The engine sets both
	// for the checks it runs. Such a check is started without the CI system's own
	// variables and may be af itself, which then has to find the environment that
	// stands. An af that works in another repository goes by that repository.
	BranchCheckoutEnv = "AF_BRANCH_CHECKOUT"
)

// Job is what a CI system says about the job it started. The zero value is a run
// that is not a CI job this package knows, such as one on a workstation.
type Job struct {
	// System runs the job and Host holds the pull request. Host is empty when the
	// system serves many hosts and did not say which one this is.
	System System
	Host   Host

	// Number is the pull request, or 0 when the job is not for one.
	Number int

	// Base is the branch the change merges into and Head the one it comes from,
	// by name, without refs/heads/. BaseAssumed says that no pull request named
	// the base, and that it is the default branch of the repository.
	Base        string
	BaseAssumed bool
	Head        string

	// Commit is the newest commit of the change. When the job tests a merge of it
	// with the base, this is the change's own commit where the system says so.
	Commit string

	// Repository is the repository the pull request belongs to and
	// HeadRepository the one its code comes from, when that is said.
	Repository     string
	HeadRepository string
	Origin         Origin
	// InTarget says that the job runs in the repository the pull request belongs
	// to, so what its checkout calls origin is that repository and not a fork.
	InTarget bool

	// Labels are the pull request's, and LabelsKnown says whether the system hands
	// them to a job at all. Without it an empty list says nothing. No system says
	// which commit a label was given for, so a label approves nothing here.
	Labels      []string
	LabelsKnown bool

	// API is the root of the host's API and Project what the API calls the
	// repository. Both are empty when the job was not told enough to know them.
	API     string
	Project string

	// RunURL is where a person reads this job.
	RunURL string

	// Run puts the runs of this job in order.
	Run Run

	// named is the environment's name when BranchEnv gives one, and namedFor the
	// checkout it is for when BranchCheckoutEnv says so.
	named, namedFor string
	// forBranch says that the job was started for a branch, also when a merge
	// request is open for that branch.
	forBranch bool
	// baseOnlyNamed says that somebody named the base and the system knows of no
	// pull request.
	baseOnlyNamed bool
}

// Run says which run came later. It does not say that the earlier one has ended, so
// nothing may take a database or an environment over because of it.
//
// It is empty for GitHub Actions and GitLab CI.
type Run struct {
	// ID grows with every run and Attempt with every repetition of one.
	ID      int64
	Attempt int
}

// ForPullRequest reports whether the job checks a pull request. A push to a branch
// with no pull request is not one, and its base is only assumed.
func (j Job) ForPullRequest() bool {
	return j.Number > 0 || (j.Base != "" && !j.BaseAssumed)
}

// MayBeFork reports whether the job checks a pull request whose code can come from
// somebody who cannot push to the repository. A base that somebody named for every
// pipeline does not make a push to a branch into a pull request.
func (j Job) MayBeFork() bool {
	return j.ForPullRequest() && !j.baseOnlyNamed && j.Origin != SameRepository
}

// Known reports whether a CI system this package can read started the job.
func (j Job) Known() bool { return j.System != "" }

// Noun is what the host calls a pull request.
func (j Job) Noun() string {
	if j.Host == GitLab {
		return "merge request"
	}
	return "pull request"
}

// Ref is how the host writes the pull request's number.
func (j Job) Ref() string {
	if j.Number == 0 {
		return ""
	}
	if j.Host == GitLab {
		return "!" + strconv.Itoa(j.Number)
	}
	return "#" + strconv.Itoa(j.Number)
}

// NoBranch is what an environment is keyed on when nothing names a branch: outside
// a git checkout, for one.
const NoBranch = "default"

// EnvironmentBranch is the name an environment of this job is keyed on. checkedOut
// is the branch git has checked out, or NoBranch.
//
// A CI system checks out a commit and no branch, so git has no name to give, and
// every pull request of a project used to get the environment called "default".
// That went unnoticed where each job has a machine of its own. On a machine that is
// kept, or with a database at a provider, two pull requests met in one
// environment: the second was refused, or got what the first had left behind.
//
// The number and not the name of the branch, because two forks can both call
// their branch main. It is written with a colon, which git takes in no branch, so a
// branch called pr-42 has another environment than pull request 42. A job that
// GitLab started for a branch keeps the name of the branch: a merge request can be
// opened between two jobs, and the second has to find what the first one started.
//
// GitHub Actions keeps the name it always had. A workflow can start an environment
// on pull_request and remove it on pull_request_target or workflow_run, where
// nothing names the number, and one name for both is what makes that work.
func (j Job) EnvironmentBranch(checkedOut string) string {
	switch {
	case j.named != "" && j.namedFor == "":
		return j.named
	case j.System == GitHubActions && checkedOut != "":
		return checkedOut
	case j.System == GitHubActions:
		return NoBranch
	case j.Number > 0 && !j.forBranch:
		return j.numbered()
	case checkedOut != "" && checkedOut != NoBranch:
		return checkedOut
	case j.Head != "":
		return j.Head
	}
	return NoBranch
}

func (j Job) numbered() string { return "pr:" + strconv.Itoa(j.Number) }

// NamedAfterNumber reports whether name is the one EnvironmentBranch made of the
// pull request's number, and so not the name of a branch.
func (j Job) NamedAfterNumber(name string) bool {
	return j.System != GitHubActions && j.Number > 0 && name == j.numbered()
}

// Checkout is the folder that BranchCheckoutEnv names a checkout by: the top of the
// repository that root is in, or root itself outside of one.
func Checkout(root string) string {
	if top, err := projectgit.Top(root); err == nil {
		return top
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		return real
	}
	return root
}

// Refusal is why the fork policy stops this job, or "" when it may run.
//
// The words are for the person who opened the pull request and for the maintainer
// who decides, so they say what the maintainer can do on this host. An approval
// counts only for the commit it was given to, as in package ghevent, and no system
// tells a job which commit a label was given to. So no label is asked for.
func (j Job) Refusal(policy schema.ForkPolicy) string {
	if !j.MayBeFork() || policy == schema.ForkAlways {
		return ""
	}
	from := fmt.Sprintf("This %s is from a fork", j.Noun())
	if j.HeadRepository != "" {
		from = fmt.Sprintf("This %s is from the fork %s", j.Noun(), j.HeadRepository)
	}
	if j.Origin == OriginUnknown {
		from = fmt.Sprintf("%s did not say whether the code of this %s comes from a fork, so it is treated as if it did",
			j.System, j.Noun())
	}
	if policy == schema.ForkNever {
		return from + ", and antifailure.yaml sets `github.fork_policy: never`, so no app copy is started for a fork."
	}
	return from + fmt.Sprintf(". Nothing runs until a maintainer has looked at the code. %s does not tell a job "+
		"which commit a label was given to, so the `%s` label can't approve it here. To have it checked, "+
		"a maintainer pushes its commits to a branch of your own repository.", j.System, ghevent.ApprovalLabel)
}

// FullHistory is the setting that makes the CI system fetch what a comparison with
// the base branch needs, in the words of its own configuration.
func (j Job) FullHistory() string {
	switch j.System {
	case GitLabCI:
		return "the variable `GIT_DEPTH: \"0\"`"
	case BitbucketPipelines:
		return "`clone: { depth: full }`"
	case AzurePipelines:
		return "`fetchDepth: 0` in the checkout step"
	case Jenkins:
		return "a checkout that is not shallow and also fetches the target branch"
	}
	return "`fetch-depth: 0`"
}

// ReadIn is Read for the project in root. Only this one takes a name of the
// environment that is for one checkout, and only in that checkout.
func ReadIn(getenv func(string) string, root string) Job {
	j := Read(getenv)
	if j.namedFor != "" && Checkout(j.namedFor) == Checkout(root) {
		j.namedFor = ""
	}
	return j
}

// Read answers from the variables of the process. getenv may be nil.
func Read(getenv func(string) string) Job {
	if getenv == nil {
		return Job{}
	}
	get := func(name string) string { return value(getenv(name)) }
	j := read(get)
	// What the system says about the pull request wins. An assumed base does not:
	// somebody who names the branch knows more than a default. GITHUB_BASE_REF is
	// what the documentation told people on other systems to set.
	named := branch(get(BaseBranchEnv))
	if named == "" {
		named = branch(get("GITHUB_BASE_REF"))
	}
	if named != "" && (j.Base == "" || j.BaseAssumed) {
		j.baseOnlyNamed = !j.ForPullRequest()
		j.Base, j.BaseAssumed = named, false
	}
	j.named, j.namedFor = get(BranchEnv), get(BranchCheckoutEnv)
	return j
}

// read picks the system. Each one has a variable of its own that says so. GitHub's
// other names come last: a job on another system can carry a GITHUB_REPOSITORY that
// somebody set for a mirror, and that must not turn it into a GitHub job.
func read(get func(string) string) Job {
	switch {
	case get("GITHUB_ACTIONS") != "":
		return github(get)
	case get("GITLAB_CI") != "":
		return gitlab(get)
	case get("BITBUCKET_BUILD_NUMBER") != "":
		return bitbucket(get)
	case get("TF_BUILD") != "":
		return azure(get)
	case get("JENKINS_URL") != "" || (get("JENKINS_HOME") != "" && get("CHANGE_ID") != ""):
		// A Jenkins that was never told its own address leaves the first one out.
		return jenkins(get)
	}
	for _, name := range []string{
		"GITHUB_BASE_REF", "GITHUB_HEAD_REF", "GITHUB_EVENT_NAME",
		"GITHUB_REF", "GITHUB_SHA", "GITHUB_REPOSITORY",
	} {
		if get(name) != "" {
			return github(get)
		}
	}
	return Job{}
}

// github reads a GitHub Actions job. Whose code it is stays unknown here: only the
// event's payload says that, and package ghevent reads it.
func github(get func(string) string) Job {
	j := Job{
		System: GitHubActions, Host: GitHub,
		Base: branch(get("GITHUB_BASE_REF")), Head: branch(get("GITHUB_HEAD_REF")),
		Commit: get("GITHUB_SHA"), Repository: get("GITHUB_REPOSITORY"),
		API: address(get("GITHUB_API_URL")),
	}
	if j.API == "" {
		j.API = "https://api.github.com"
	}
	j.Project = j.Repository
	// refs/pull/<n>/merge on a pull request and something else on every other
	// event, so the shape is checked rather than assumed.
	j.Number = pullRef(get("GITHUB_REF"))
	if j.Head == "" {
		j.Head = heads(get("GITHUB_REF"))
	}
	if server, run := address(get("GITHUB_SERVER_URL")), get("GITHUB_RUN_ID"); server != "" && run != "" {
		j.RunURL = server + "/" + j.Repository + "/actions/runs/" + run
	}
	return j
}

// gitlab reads a GitLab CI job.
//
// A project runs its tests in one of two kinds of pipeline. A merge request
// pipeline names its merge request and the target branch. A branch pipeline names
// the merge requests that are open for the branch, if any, and no target, so the
// default branch stands in for it.
func gitlab(get func(string) string) Job {
	j := Job{
		System: GitLabCI, Host: GitLab,
		API: address(get("CI_API_V4_URL")), RunURL: address(get("CI_JOB_URL")),
		Repository: get("CI_PROJECT_PATH"), Project: get("CI_PROJECT_ID"),
		Commit: get("CI_COMMIT_SHA"), Head: branch(get("CI_COMMIT_BRANCH")),
	}
	if n := number(get("CI_MERGE_REQUEST_IID")); n > 0 {
		j.Number = n
		j.Base = branch(get("CI_MERGE_REQUEST_TARGET_BRANCH_NAME"))
		j.Head = branch(get("CI_MERGE_REQUEST_SOURCE_BRANCH_NAME"))
		// Set only when the job tests a merge of the change with its target, and
		// then CI_COMMIT_SHA is that merge, which nobody can look up.
		if sha := get("CI_MERGE_REQUEST_SOURCE_BRANCH_SHA"); sha != "" {
			j.Commit = sha
		}
		// The pipeline of a fork's merge request runs in the fork, so the
		// project that holds the merge request is not always CI_PROJECT_ID.
		if p := get("CI_MERGE_REQUEST_PROJECT_ID"); p != "" {
			j.Project = p
		}
		if p := get("CI_MERGE_REQUEST_PROJECT_PATH"); p != "" {
			j.Repository = p
		}
		j.HeadRepository = get("CI_MERGE_REQUEST_SOURCE_PROJECT_PATH")
		j.Origin = sameProject(get("CI_MERGE_REQUEST_SOURCE_PROJECT_ID"), get("CI_MERGE_REQUEST_PROJECT_ID"))
		j.InTarget = sameProject(get("CI_PROJECT_ID"), get("CI_MERGE_REQUEST_PROJECT_ID")) == SameRepository
		// GitLab leaves the variable out when there is no label, so an absent one
		// means none and not unknown.
		j.Labels, j.LabelsKnown = list(get("CI_MERGE_REQUEST_LABELS")), true
		return j
	}
	home := branch(get("CI_DEFAULT_BRANCH"))
	if j.Head == "" || j.Head == home {
		return j
	}
	j.Base, j.BaseAssumed, j.forBranch = home, home != "", true
	// The branch is in this project, so whoever pushed it can push here.
	j.Origin, j.InTarget = SameRepository, true
	j.Number = openMergeRequest(get("CI_OPEN_MERGE_REQUESTS"), j.Repository)
	return j
}

// sameProject compares two of GitLab's project numbers. One that is missing leaves
// the answer open.
func sameProject(source, target string) Origin {
	switch {
	case source == "" || target == "":
		return OriginUnknown
	case source == target:
		return SameRepository
	}
	return Fork
}

// openMergeRequest picks this project's merge request out of a list such as
// "group/app!333,other/app!11". One in another project belongs to an upstream that
// this job has no business writing to.
func openMergeRequest(open, project string) int {
	for _, entry := range list(open) {
		at := strings.LastIndex(entry, "!")
		if at > 0 && strings.EqualFold(entry[:at], project) {
			if n := number(entry[at+1:]); n > 0 {
				return n
			}
		}
	}
	return 0
}

// bitbucket reads a Bitbucket Pipelines job, which is always on bitbucket.org.
func bitbucket(get func(string) string) Job {
	j := Job{
		System: BitbucketPipelines, Host: Bitbucket,
		API:    "https://api.bitbucket.org/2.0",
		Number: number(get("BITBUCKET_PR_ID")),
		Base:   branch(get("BITBUCKET_PR_DESTINATION_BRANCH")),
		Head:   branch(get("BITBUCKET_BRANCH")),
		Commit: get("BITBUCKET_COMMIT"),
		// "Pull requests from a forked repository don't trigger the pipeline",
		// says Atlassian's documentation, so a job that runs is never one.
		Origin: SameRepository, InTarget: true,
		// The build number grows by one with each build of a repository, and the
		// step's own number with each time somebody runs that step again.
		Run: Run{ID: int64(number(get("BITBUCKET_BUILD_NUMBER"))), Attempt: number(get("BITBUCKET_STEP_RUN_NUMBER"))},
	}
	if ws, slug := get("BITBUCKET_WORKSPACE"), get("BITBUCKET_REPO_SLUG"); ws != "" && slug != "" {
		j.Repository = ws + "/" + slug
		j.RunURL = "https://bitbucket.org/" + j.Repository + "/pipelines/results/" + get("BITBUCKET_BUILD_NUMBER")
	}
	j.Project = j.Repository
	return j
}

// azure reads an Azure Pipelines job. Its repository can be on Azure Repos, GitHub
// or Bitbucket, and two variables change their meaning with that.
func azure(get func(string) string) Job {
	j := Job{
		System:     AzurePipelines,
		Base:       heads(get("SYSTEM_PULLREQUEST_TARGETBRANCH")),
		Head:       heads(get("SYSTEM_PULLREQUEST_SOURCEBRANCH")),
		Commit:     get("SYSTEM_PULLREQUEST_SOURCECOMMITID"),
		Repository: get("BUILD_REPOSITORY_NAME"),
		// The code of a fork is fetched from the repository the pull request goes
		// to, as refs/pull/<n>/merge.
		InTarget: true,
		Run:      Run{ID: int64(number(get("BUILD_BUILDID"))), Attempt: number(get("SYSTEM_JOBATTEMPT"))},
	}
	if j.Commit == "" {
		j.Commit = get("BUILD_SOURCEVERSION")
	}
	if j.Head == "" && strings.HasPrefix(get("BUILD_SOURCEBRANCH"), "refs/heads/") {
		j.Head = heads(get("BUILD_SOURCEBRANCH"))
	}
	collection := address(get("SYSTEM_COLLECTIONURI"))
	project := get("SYSTEM_TEAMPROJECT")
	if collection != "" && project != "" && get("BUILD_BUILDID") != "" {
		j.RunURL = collection + "/" + url.PathEscape(project) + "/_build/results?buildId=" +
			url.QueryEscape(get("BUILD_BUILDID"))
	}
	id := number(get("SYSTEM_PULLREQUEST_PULLREQUESTID"))
	switch get("BUILD_REPOSITORY_PROVIDER") {
	case "TfsGit":
		j.Host, j.Number = AzureRepos, id
		if collection != "" && project != "" {
			j.API = collection + "/" + url.PathEscape(project) + "/_apis"
		}
		j.Project = get("BUILD_REPOSITORY_ID")
		if project != "" && j.Repository != "" {
			j.Repository = project + "/" + j.Repository
		}
	case "GitHub":
		// For GitHub the ID is a number of its own, and the one people see is here.
		j.Host, j.Number = GitHub, number(get("SYSTEM_PULLREQUEST_PULLREQUESTNUMBER"))
		j.API, j.Project = "https://api.github.com", j.Repository
	case "Bitbucket":
		j.Host, j.Number = Bitbucket, id
		j.API, j.Project = "https://api.bitbucket.org/2.0", j.Repository
	default:
		j.Number = id
	}
	switch strings.ToLower(get("SYSTEM_PULLREQUEST_ISFORK")) {
	case "true":
		j.Origin = Fork
	case "false":
		j.Origin = SameRepository
	}
	if j.Number == 0 && j.Base == "" {
		// Somebody can start a run by hand for refs/pull/<n>/merge. It has the code
		// of the pull request and none of the variables about it, so nothing said
		// whose code it is.
		if j.Number = pullRef(get("BUILD_SOURCEBRANCH")); j.Number > 0 && j.Origin == SameRepository {
			j.Origin = OriginUnknown
		}
	}
	return j
}

// pullRef is the number in a ref such as refs/pull/42/merge, or 0.
func pullRef(ref string) int {
	rest, ok := strings.CutPrefix(ref, "refs/pull/")
	n, _, more := strings.Cut(rest, "/")
	if !ok || !more {
		return 0
	}
	return number(n)
}

// jenkins reads the job of a Jenkins multibranch project, whose branch source sets
// the CHANGE_ variables for a pull request. A job of another kind has none of them,
// so it is for no pull request as far as anybody can tell here.
//
// Jenkins names a fork in CHANGE_FORK and says nothing about a pull request of the
// repository itself. So a pull request without that name counts as our own: to
// refuse all of them would leave nothing that runs. Whether a branch source reports
// forks at all is what docs/guides/github asks the owner to look at.
func jenkins(get func(string) string) Job {
	j := Job{
		System: Jenkins, Head: branch(get("BRANCH_NAME")),
		Commit: get("GIT_COMMIT"), RunURL: address(get("BUILD_URL")),
		// Starting a job again makes a new build with a higher number, so there are
		// no attempts.
		Run: Run{ID: int64(number(get("BUILD_NUMBER")))},
	}
	if get("CHANGE_ID") == "" {
		return j
	}
	at := FromAddress(get("CHANGE_URL"))
	j.Host, j.API, j.Project, j.Repository = at.Host, at.API, at.Project, at.Repository
	j.Number = number(get("CHANGE_ID"))
	if j.Number == 0 {
		j.Number = at.Number
	}
	j.Base = branch(get("CHANGE_TARGET"))
	// BRANCH_NAME is PR-42 here, which is Jenkins' name for it and not a branch.
	j.Head = branch(get("CHANGE_BRANCH"))
	j.Origin = SameRepository
	if fork := get("CHANGE_FORK"); fork != "" {
		j.Origin, j.HeadRepository = Fork, fork
	}
	return j
}

// FromAddress reads the host, the repository and the number out of a pull request's
// address, such as https://github.com/acme/shop/pull/42. An address of another
// shape gives an empty Job.
func FromAddress(raw string) Job {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return Job{}
	}
	root := u.Scheme + "://" + u.Host
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := range parts {
		if parts[i] == "" || parts[i] == "." || parts[i] == ".." {
			return Job{}
		}
	}
	at := func(i int) string {
		if i < 0 || i >= len(parts) {
			return ""
		}
		return parts[i]
	}
	for i := len(parts) - 1; i > 0; i-- {
		n := number(at(i))
		if n == 0 {
			continue
		}
		switch at(i - 1) {
		case "pull":
			if i != 3 {
				return Job{}
			}
			api := root + "/api/v3"
			if strings.EqualFold(u.Host, "github.com") {
				api = "https://api.github.com"
			}
			repo := at(0) + "/" + at(1)
			return Job{Host: GitHub, Number: n, API: api, Project: repo, Repository: repo}
		case "merge_requests":
			end := i - 1
			if at(end-1) == "-" {
				end--
			}
			if end < 2 {
				return Job{}
			}
			repo := strings.Join(parts[:end], "/")
			// A project is addressed by its number or by its whole path, escaped.
			return Job{Host: GitLab, Number: n, API: root + "/api/v4",
				Project: url.PathEscape(repo), Repository: repo}
		case "pull-requests":
			if strings.EqualFold(u.Host, "bitbucket.org") && i == 3 {
				repo := at(0) + "/" + at(1)
				return Job{Host: Bitbucket, Number: n, API: "https://api.bitbucket.org/2.0",
					Project: repo, Repository: repo}
			}
			if at(i-3) == "repos" {
				owner := at(i - 4)
				if at(i-5) == "users" {
					owner = "~" + owner // the project of one person, as in the address of a clone
				}
				return Job{Host: BitbucketDataCenter, Number: n, Repository: owner + "/" + at(i-2)}
			}
			return Job{}
		case "pullrequest":
			if at(i-3) != "_git" || i < 4 {
				return Job{}
			}
			return Job{Host: AzureRepos, Number: n, Repository: at(i-4) + "/" + at(i-2),
				API:     root + "/" + strings.Join(escaped(parts[:i-3]), "/") + "/_apis",
				Project: url.PathEscape(at(i - 2))}
		}
	}
	return Job{}
}

func escaped(parts []string) []string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = url.PathEscape(p)
	}
	return out
}

// value trims a variable. Azure Pipelines leaves the text $(NAME) in place of a
// variable nobody defined, and that is an absent value and not a strange one.
func value(v string) string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "$(") && strings.HasSuffix(v, ")") {
		return ""
	}
	return v
}

// heads strips refs/heads/ from a full ref and leaves a plain name alone. Any
// other full ref, such as a tag, is not a branch.
func heads(ref string) string {
	if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return branch(name)
	}
	if strings.HasPrefix(ref, "refs/") {
		return ""
	}
	return branch(ref)
}

// branch drops a name that git would not take as a branch. These names go to git as
// arguments, and one that starts with a hyphen would be read as an option.
func branch(name string) string {
	if strings.HasPrefix(name, "-") || strings.ContainsAny(name, " ~^:?*[\\\x7f") ||
		strings.Contains(name, "..") || strings.Contains(name, "@{") {
		return ""
	}
	for _, r := range name {
		if r < ' ' {
			return ""
		}
	}
	return name
}

// number reads a positive number, or 0.
func number(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// address keeps an http or https address without its last slash, and drops anything
// else, including one that carries a user name or a password.
func address(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	return strings.TrimRight(raw, "/")
}

// list splits a comma separated value and drops empty entries.
func list(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
