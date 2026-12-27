package cloudchange

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/iac"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// problem is one thing the change does.
type problem struct {
	rule                report.PolicyKey
	address             string
	title, detail, fix  string
	where               string
	warn, off, intended bool
	// places are the folders it happens in.
	places []string
}

type comparison struct {
	Options
	touched   map[string]bool
	found     map[string]*problem
	code      code
	stacksNow []string
	// moves are the resources that only changed their address.
	moves []iac.Move
	// old and now are the two versions being compared, by address.
	old, now map[string]at
	// read has every file that was read or named as unread.
	read map[string]bool
	// lost are the files that are a link or too large.
	lost map[string]bool
	// off says that what is being compared is not production, and fresh that its
	// values were not there before. bare says that only the defaults are compared,
	// and that production has other values.
	off, fresh, bare bool
	// stack is the folder being compared. It is empty for Kubernetes.
	stack string
	// bytes and spent count towards what one run may read and work out.
	bytes int64
	spent int
}

// holdsData are the resources that lose what they hold when they are deleted, and
// the settings that make Terraform delete one and create another. Both come from
// the providers: ForceNew in their source, "forces a new resource" in their manual.
var holdsData = map[string]struct{ what, replaced string }{
	"aws_db_instance":         {"database", "engine username db_name storage_encrypted availability_zone snapshot_identifier character_set_name"},
	"aws_rds_cluster":         {"database", "engine cluster_identifier database_name master_username storage_encrypted snapshot_identifier"},
	"aws_docdb_cluster":       {"database", ""},
	"aws_dynamodb_table":      {"table", "name hash_key range_key"},
	"aws_s3_bucket":           {"bucket", "bucket"},
	"aws_ebs_volume":          {"disk", "availability_zone encrypted snapshot_id"},
	"aws_efs_file_system":     {"disk", "encrypted creation_token performance_mode"},
	"aws_redshift_cluster":    {"database", ""},
	"aws_opensearch_domain":   {"search database", ""},
	"google_sql_database":     {"database", "name instance"},
	"google_storage_bucket":   {"bucket", "name location project"},
	"google_compute_disk":     {"disk", "name zone type image snapshot"},
	"google_bigquery_dataset": {"dataset", "dataset_id location project"},
	"google_spanner_database": {"database", ""},
	"google_alloydb_cluster":  {"database", ""},

	"google_sql_database_instance": {"database", "name region project"},
	"google_firestore_database":    {"database", ""},

	"azurerm_postgresql_flexible_server": {"database",
		"name resource_group_name location delegated_subnet_id geo_redundant_backup_enabled storage_type"},
	"azurerm_postgresql_flexible_server_database": {"database", "name charset collation"},
	"azurerm_mysql_flexible_server": {"database",
		"name resource_group_name location administrator_login delegated_subnet_id geo_redundant_backup_enabled"},
	"azurerm_mysql_flexible_database": {"database", ""},
	"azurerm_mssql_server":            {"database", "name resource_group_name location version administrator_login"},
	"azurerm_mssql_database":          {"database", "name collation"},
	"azurerm_cosmosdb_account":        {"database", "name resource_group_name location kind"},
	"azurerm_storage_account":         {"storage account", "name resource_group_name location account_tier is_hns_enabled"},
	"azurerm_storage_container":       {"bucket", "name"},
	"azurerm_storage_share":           {"disk", ""},
	"azurerm_managed_disk":            {"disk", "name resource_group_name location create_option zone"},
	"PersistentVolumeClaim":           {"disk", ""},
}

// whenUnset is what a setting is when nobody writes it. A setting that is not here
// is only compared when both versions write it.
var whenUnset = map[string]string{
	"storage_encrypted": "false", "encrypted": "false", "geo_redundant_backup_enabled": "false",
	"is_hns_enabled": "false", "snapshot_identifier": "",
}

// guards are the settings that keep data safe: their value when they do, and
// whether leaving the setting out switches it off.
var guards = map[string]struct {
	on, what  string
	unsetsOff bool
}{
	"deletion_protection":                              {"true", "protection against deletion", true},
	"deletion_protection_enabled":                      {"true", "protection against deletion", true},
	"settings.deletion_protection_enabled":             {"true", "protection against deletion", true},
	"lifecycle.prevent_destroy":                        {"true", "protection against deletion", true},
	"backup_retention_period":                          {"", "daily backups", false},
	"settings.backup_configuration.enabled":            {"true", "daily backups", false},
	"point_in_time_recovery.enabled":                   {"true", "backups", false},
	"versioning.enabled":                               {"true", "old versions of files", false},
	"versioning_configuration.status":                  {"enabled", "old versions of files", false},
	"blob_properties.versioning_enabled":               {"true", "old versions of files", false},
	"blob_properties.delete_retention_policy.days":     {"", "recovery of deleted files", false},
	"settings.backup_configuration.binary_log_enabled": {"true", "recovery to a point in time", false},
}

var (
	runsApp = regexp.MustCompile(`^(module|aws_ecs_\w+|aws_lambda_function|aws_apprunner_service|google_cloud_run\w*|` +
		`google_cloudfunctions\w+|azurerm_container_\w+|azurerm_(linux|windows)_web_app|kubernetes_\w+|aws_appautoscaling_target|` +
		`aws_lb_target_group|aws_alb_target_group|Deployment|StatefulSet|DaemonSet|ReplicaSet|Service|HorizontalPodAutoscaler|Kustomization|ConfigMap|Secret)$`)
	memory        = regexp.MustCompile(`(^|\.)(memory|memory_size)$`)
	cpu           = regexp.MustCompile(`(^|\.)cpu$`)
	requests      = regexp.MustCompile(`\.requests\.`)
	copies        = regexp.MustCompile(`^(desired_count|template\.min_replicas|(template\.)?scaling\.min_instance_count|min_capacity|spec\.replicas|spec\.minReplicas|replicas\.count)$`)
	allGone       = regexp.MustCompile(`^(desired_count|spec\.replicas|replicas\.count)$`)
	dbSize        = regexp.MustCompile(`^(instance_class|settings\.tier|sku_name)$`)
	port          = regexp.MustCompile(`(^|\.)(target_port|ports\.container_port|load_balancer\.container_port|portMappings\.containerPort|targetPort|(http_?[gG]et|tcp_?[sS]ocket)\.port|health_check\.port|(liveness|readiness|startup)_probe\.port)$|^port$`)
	health        = regexp.MustCompile(`(^|\.)(health_check\.path|health_check_path|http_?[gG]et\.path|(liveness|readiness|startup)_probe\.path)$`)
	containerPort = regexp.MustCompile(`(^|\.)(containerPort|container_port)$`)
	tag           = regexp.MustCompile(`(:[^:/]*)?(@.*)?$`)
	envHole       = regexp.MustCompile(`(^|\.)(container_definitions|env|environment|variables|app_settings|environment_variables|env\.name)$|envFrom`)
	index         = regexp.MustCompile(`\[[^\]]*\]`)

	otherPlace = regexp.MustCompile(`(?i)(^|[/._-])(dev|develop|development|stag|stage|staging|test|tests|testing|qa|sandbox|preview|demo|local|uat|nonprod|non-prod)([/._-]|$)`)
	mayBeUnset = regexp.MustCompile(`(?i)\|\||\?\?|:-|\?:|default|optional|lookupenv|\bget\(|getenv\([^)]*,|env\([^)]*,|fetch\([^)]*,`)
	comment    = regexp.MustCompile(`^\s*(#|//|\*|/\*|--)`)
)

// sized are the settings of an app that are compared.
var sized = []*regexp.Regexp{memory, cpu, copies, port, health}

const everybody = "0.0.0.0/0"

// databasePorts are the ports a database, a cache or a search server listens on.
var databasePorts = []int{1433, 1521, 3306, 5432, 5439, 6379, 9200, 11211, 27017}

// at is a resource with its settings by path. plain has the paths without the
// names of list entries, which is how the rules write them.
type at struct {
	iac.Component
	attrs map[string]iac.Attr
	env   map[string]bool
	hole  bool
}

func byAddress(r *iac.Reading) map[string]at {
	out := map[string]at{}
	for _, c := range r.Components {
		if here, ok := c.Present.Get(); ok && !here {
			continue
		}
		a := at{Component: c, attrs: map[string]iac.Attr{}, env: map[string]bool{}}
		for _, x := range c.Attrs {
			a.attrs[x.Name] = x
			if name, ok := iac.EnvName(x.Name); ok {
				a.env[name] = true
			} else if n, ok := strings.CutPrefix(x.Name, "data."); ok && (c.Type == "ConfigMap" || c.Type == "Secret") {
				a.env[n] = true
			}
			plain := index.ReplaceAllString(x.Name, "")
			a.hole = a.hole || envHole.MatchString(plain) && (x.Value.State() == iac.Unreadable || strings.Contains(plain, "envFrom"))
		}
		key := c.Address
		if c.From == iac.DialectKubernetes {
			// The same object can be in a base and in every overlay on it.
			key = path.Dir(c.At.File) + " " + key
		}
		out[key] = a
	}
	return out
}

func (a at) get(name string) (string, bool) { return a.attrs[name].Value.Get() }

func (c *comparison) report(rule report.PolicyKey, a at, setting, title, detail, fix string, warn bool) {
	place := a.At.String()
	if at := a.attrs[setting].At; setting != "" && at.File != "" {
		place = at.String()
	}
	// A secret in a file can be read by everybody, whatever production uses.
	warn = warn || c.bare && rule != Secret && c.fromVariable(rule, a, setting)
	p := &problem{rule: rule, address: a.Address, title: title, detail: detail, fix: fix, where: place, warn: warn, off: c.off, places: []string{c.stack}}
	if c.stack == "" {
		p.places[0] = path.Dir(a.At.File)
	}
	key := string(rule) + a.At.File + a.Address + setting
	switch was := c.found[key]; {
	case was == nil || was.off && !p.off:
		c.found[key] = p
	case was.off == p.off:
		was.places, was.warn = append(was.places, p.places...), was.warn && p.warn
	}
}

// fromVariable reports whether a finding is about a setting that a variable decides,
// before or after this change.
func (c *comparison) fromVariable(rule report.PolicyKey, a at, setting string) bool {
	for _, x := range []at{a, c.old[a.Address]} {
		for name, attr := range x.attrs {
			// An open port is found in a block, and its addresses and ports count.
			inside := rule == Open && strings.HasPrefix(name, setting) && reach.MatchString(name)
			if attr.FromVariable() && (name == setting || inside) {
				return true
			}
		}
	}
	return false
}

var reach = regexp.MustCompile(`cidr|source|port|policy`)

func (c *comparison) cannot(file, address, setting, why string) {
	key := string(NotChecked) + file + address + setting
	if was := c.found[key]; was != nil && (!was.off || c.off) {
		return
	}
	c.found[key] = &problem{rule: NotChecked, address: address, where: file, off: c.off,
		title: "A part of the cloud setup could not be read", detail: why + ". So nobody looked at what this change does there.",
		fix: "Look at this part yourself before you merge."}
}

// compare looks at one stack, or at all Kubernetes files, before and after.
func (c *comparison) compare(before, after *iac.Reading, stack, varFile string) {
	old, now := byAddress(before), byAddress(after)
	c.off = otherPlace.MatchString(stack) || otherPlace.MatchString(varFile)
	c.stack = stack
	broken := maps.Clone(c.lost)
	for _, r := range []*iac.Reading{before, after} {
		for _, x := range r.Refused {
			broken[x.Path] = true
			if c.touched[x.Path] {
				c.cannot(x.Path, "", "", "Nothing could be read from "+x.Path)
			}
		}
		for _, s := range r.Sources {
			c.read[s.Path] = c.read[s.Path] || s.Read
			if s.Read || strings.HasSuffix(s.Path, ".tfvars") && s.Path != varFile {
				continue
			}
			broken[s.Path] = true
			if c.touched[s.Path] {
				c.cannot(s.Path, "", "", "Nothing could be read from "+s.Path)
			}
		}
	}
	c.moves, c.old, c.now = after.Moves, old, now
	if (len(old)+len(c.moves))*len(now) > maxPairs {
		c.cannot(stack, "", "", "There is more in the setup files than one run compares")
		return
	}
	secrets := map[string]bool{} // the ones that were in plain text before
	for _, a := range old {
		for _, x := range a.attrs {
			if x.Plain {
				secrets[x.Written()] = true
			}
		}
	}
	was := map[string]at{} // what each resource of the new version was before
	keys := slices.Sorted(maps.Keys(old))
	for _, key := range keys {
		a := old[key]
		if stack == "" {
			c.off = otherPlace.MatchString(a.At.File) || otherPlace.MatchString(a.Address)
		}
		to, forgotten := c.moved(key)
		if _, stays := now[key]; stays && c.closed(to) {
			to = key // only some of its keys go there
		}
		b, still := now[to]
		if _, taken := was[to]; taken && to != key && !c.oneInstance(key) {
			still = false // two resources cannot both become this one
		}
		if still {
			was[to] = a
			if !c.fresh {
				c.settings(a, b)
			}
			continue
		}
		if forgotten || c.fresh || broken[a.At.File] {
			continue
		}
		if stack == "" && c.elsewhere(a) {
			continue // the same object in another file
		}
		if _, holds := holdsData[a.Type]; holds && !copyOf(a) && c.closed(to) {
			c.cannot(a.At.String(), a.Address, "", fmt.Sprintf("%s goes into a module that could not be read. If it is not in there, it is deleted with everything in it", a.Address))
			continue
		}
		c.removed(a, stack)
	}
	for key, b := range now {
		if stack == "" {
			c.off = otherPlace.MatchString(b.At.File) || otherPlace.MatchString(b.Address)
		}
		a, stayed := was[key]
		if !stayed {
			// Under a new name without a `moved` block. What was already open before is
			// not something this change did.
			for _, k := range keys {
				x := old[k]
				if _, still := now[k]; !still && x.Type == b.Type {
					a = x
				}
			}
		}
		if !stayed || c.fresh {
			c.opened(a, b)
		}
		for name, x := range b.attrs {
			if x.Plain && !secrets[x.Written()] {
				c.report(Secret, b, name, "This change writes a secret into a file",
					fmt.Sprintf("%s in %s is written out in plain text. Everybody who can read the repository can read it, also after the line is gone.", lastName(name), b.Address),
					"Change that secret, keep the new one in the secret store of your cloud, and write only its name here.", false)
			}
		}
	}
}

// closed reports whether an address is in a module that could not be read.
func (c *comparison) closed(address string) bool {
	for in := inModule.FindString(address); in != ""; in = callers.ReplaceAllString(in, "") {
		if c.now[strings.TrimSuffix(in, ".")].Type == "module" {
			return true
		}
	}
	return false
}

// elsewhere finds the same Kubernetes object in a folder that did not have it.
func (c *comparison) elsewhere(a at) bool {
	for key, b := range c.now {
		if _, had := c.old[key]; !had && b.Address == a.Address {
			return true
		}
	}
	return false
}

func lastName(name string) string {
	if n, ok := iac.EnvName(name); ok {
		return n
	}
	return name[strings.LastIndex(name, ".")+1:]
}

// moved follows what the `moved` and `removed` blocks of the new version say.
func (c *comparison) moved(address string) (to string, forgotten bool) {
	for range 10 {
		next := address
		for _, m := range c.moves {
			if rest, ok := strings.CutPrefix(address, m.From); ok && (rest == "" || rest[0] == '.') {
				if m.To == "" {
					return "", true
				}
				if !c.occupied(m.To+rest, m.ToKey, rest != "") {
					next = m.To + rest
				}
			}
		}
		if next == address {
			break
		}
		address = next
	}
	return address, false
}

// occupied reports whether something was at an address already. Terraform then skips
// the move and deletes the one that has no block any more. That holds even when the
// other one moves on in the same change, because it goes through the chain from its
// start.
func (c *comparison) occupied(address, key string, whole bool) bool {
	b, was := c.old[address]
	if !was {
		return false
	}
	keys, _, known := instances(b)
	return whole || !known || keys[instance(key)]
}

// oneInstance reports whether a block moves a single instance of a resource.
func (c *comparison) oneInstance(address string) bool {
	return slices.ContainsFunc(c.moves, func(m iac.Move) bool { return strings.HasPrefix(address+".", m.From+".") && m.FromKey+m.ToKey != "" })
}

// instance is the key of an instance. Terraform takes a resource without a key for
// the first one of a count.
func instance(key string) string {
	if key == "" {
		return "0"
	}
	return key
}

func copyOf(a at) bool {
	for _, n := range []string{"replicate_source_db", "master_instance_name", "source_server_id", "replication_source_identifier"} {
		if v := a.attrs[n].Value; v.State() != iac.Absent && v.Or("x") != "" {
			return true
		}
	}
	return false
}

func (c *comparison) removed(a at, stack string) {
	gone := stack != "" && !slices.Contains(c.stacksNow, stack)
	if a.Type == "module" && !gone {
		c.cannot(a.At.String(), a.Address, "", fmt.Sprintf("This change removes %s, and what is in that module could not be read", a.Address))
		return
	}
	kind, holds := holdsData[a.Type]
	if !holds || copyOf(a) {
		return
	}
	if a.Present.State() == iac.Unreadable && !gone {
		c.cannot(a.At.String(), a.Address, "", fmt.Sprintf("%s is no longer in the files, and whether there was one could not be read. If there was, it is deleted with everything in it", a.Address))
		return
	}
	title := "This change deletes a " + kind.what
	switch {
	case gone:
		// One finding for the folder, whatever it held.
		a.Address, a.At = stack, iac.Position{File: stack}
		c.report(DataLoss, a, "", "This change removes a folder that sets up places where data is kept",
			fmt.Sprintf("%s is gone, and a %s was set up there. Nothing deletes it now, but no file looks after it any more.", stack, kind.what),
			"If another folder takes it over, move its Terraform state there too. Without that, Terraform creates a second, empty one.", true)
	case a.From != iac.DialectTerraform:
		c.report(DataLoss, a, "", title, fmt.Sprintf("%s is no longer in the files. A tool that deletes what is not in the files, such as Argo CD with pruning, deletes the disk and what is on it.", a.Address),
			"Check that nothing needs this disk any more.", true)
	default:
		fix := "Take the resource back in. To stop managing it and keep the data, use a removed block with destroy = false."
		detail := fmt.Sprintf("%s is no longer in the files. The next terraform apply deletes it with everything in it.", a.Address)
		for _, m := range c.moves {
			if _, there := c.old[m.To]; m.From == a.Address && there {
				c.report(DataLoss, a, "", title, fmt.Sprintf("%s has a moved block to %s, but %s was there already. So Terraform does not move it and deletes it with everything in it.", a.Address, m.To, m.To),
					"Move it to an address that was free before this change.", false)
				return
			}
		}
		for key, b := range c.now {
			target := slices.ContainsFunc(c.moves, func(m iac.Move) bool { return m.To == b.Address })
			if _, was := c.old[key]; b.Type == a.Type && !was && !target {
				detail = fmt.Sprintf("%s is now called %s. Terraform does not know that they are the same, so it deletes the old one with everything in it and creates an empty one.", a.Address, b.Address)
				fix = fmt.Sprintf("Add this block: moved { from = %s, to = %s }, with each on a line of its own.", a.Address, b.Address)
			}
		}
		c.report(DataLoss, a, "", title, detail, fix, false)
	}
}

// settings compares one resource that is in both versions.
func (c *comparison) settings(a, b at) {
	kind, holds := holdsData[b.Type]
	kept, _ := b.get("lifecycle.ignore_changes")
	if b.Type == iac.LocalModule {
		for _, key := range slices.Sorted(maps.Keys(c.old)) {
			if k, ok := holdsData[c.old[key].Type]; ok && strings.HasPrefix(key, a.Address+".") && !copyOf(c.old[key]) {
				c.fewer(a, b, k.what)
				return
			}
		}
	}
	if holds && !copyOf(b) {
		c.fewer(a, b, kind.what)
		for _, name := range strings.Fields(kind.replaced) {
			from, to, differ := c.pair(a, b, name)
			if !differ || regexp.MustCompile(`\b(all|`+name+`)\b`).MatchString(kept) {
				continue
			}
			c.report(DataLoss, b, name, "This change replaces a "+kind.what+" with an empty one",
				fmt.Sprintf("%s of %s changes from %s to %s. That cannot be changed on one that exists, so Terraform deletes it with everything in it and creates a new one.", name, b.Address, shown(from), shown(to)),
				"Take the old value back. If the new one is needed, create a second "+kind.what+" beside it, copy the data over, and remove the old one later.", false)
		}
	}
	for name, g := range guards {
		if !holds && b.Type != "module" && !strings.HasPrefix(b.Type, "aws_s3_bucket_versioning") {
			break
		}
		was, had := a.get(name)
		is, has := b.get(name)
		on := func(v string) bool { return g.on == "" && v != "0" || strings.EqualFold(v, g.on) }
		switch {
		case has && on(is) || !had && a.attrs[name].Value.State() != iac.Unreadable:
		case c.unread(a, b, name):
			c.cannot(b.At.String(), b.Address, name, fmt.Sprintf("%s of %s changes, and one of the two values could not be read", name, b.Address))
		case !had || !on(was):
		case !has && b.Type == "module":
			c.cannot(b.At.String(), b.Address, name, fmt.Sprintf("%s no longer gets %s, and what the module does without it could not be read", b.Address, name))
		case has || g.unsetsOff && (b.Type != "google_sql_database_instance" || name != "deletion_protection"):
			c.report(Protection, b, name, "This change switches off "+g.what,
				fmt.Sprintf("%s of %s was %s and is now %s.", name, b.Address, was, orNothing(is, has)),
				"Leave it on. If it has to be off for one step, switch it back on in the change after that.", false)
		}
	}
	c.opened(a, b)
	if !runsApp.MatchString(b.Type) && !holds && b.Type != "aws_rds_cluster_instance" {
		return
	}
	for name := range b.attrs {
		c.sizes(a, b, name, index.ReplaceAllString(name, ""))
	}
	c.variables(a, b)
	if b.Type == "module" && c.differs(a, b) {
		c.cannot(b.At.String(), b.Address, "", fmt.Sprintf("What %s is given changes, and what is in that module could not be read", b.Address))
	}
}

// differs reports whether anything but a tag of a module call changed.
func (c *comparison) differs(a, b at) bool {
	for _, x := range []at{a, b} {
		for name := range x.attrs {
			was, ok1 := a.get(name)
			is, ok2 := b.get(name)
			if !strings.HasPrefix(name, "tags") && (was != is || ok1 != ok2 || c.unread(a, b, name)) {
				return true
			}
		}
	}
	return false
}

func orNothing(v string, has bool) string {
	if !has {
		return "not set"
	}
	return v
}

func shown(v string) string {
	if v == "" {
		return "nothing"
	}
	return v
}

// pair is a setting before and after, and whether it surely changed.
func (c *comparison) pair(a, b at, name string) (from, to string, differ bool) {
	x, y := a.attrs[name].Value, b.attrs[name].Value
	from, okFrom := x.Get()
	to, okTo := y.Get()
	unset, known := whenUnset[name]
	if x.State() == iac.Absent && known {
		from, okFrom = unset, true
	}
	if y.State() == iac.Absent && known {
		to, okTo = unset, true
	}
	if okFrom && okTo {
		same := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, " ", "")) }
		return from, to, same(from) != same(to)
	}
	if keys, _, _ := instances(b); okFrom && keys[from] {
		return from, from, false // each.key, and the old value is one of the keys
	}
	if c.unread(a, b, name) {
		c.cannot(b.At.String(), b.Address, name, fmt.Sprintf("%s of %s changes, and one of the two values could not be read. If they differ, the data in it is deleted", name, b.Address))
	}
	return from, to, false
}

// unread reports whether a setting changed and one of its two values could not be
// read. Another name for a resource that only moved is no change.
func (c *comparison) unread(a, b at, name string) bool {
	x, y := a.attrs[name], b.attrs[name]
	if x.Value.State() != iac.Unreadable || y.Value.State() != iac.Unreadable {
		return x.Value.State() == iac.Unreadable || y.Value.State() == iac.Unreadable
	}
	before := x.Written()
	for _, m := range c.moves {
		before = strings.ReplaceAll(before, inModule.ReplaceAllString(m.From, ""), inModule.ReplaceAllString(m.To, ""))
	}
	return !iac.SameWritten(before, y.Written())
}

var inModule = regexp.MustCompile(`^(module\.[^.]+\.)+`)

// instances are the keys of the instances a count or a for_each makes, whether they
// come from a for_each, and whether they could be read.
func instances(a at) (keys map[string]bool, each, known bool) {
	keys = map[string]bool{}
	if _, each = a.attrs["for_each"]; each {
		v, ok := a.get("for_each")
		for _, k := range strings.Split(v, "\n") {
			if ok && k != "" {
				keys[k] = true
			}
		}
		return keys, true, ok
	}
	n := 1
	if x := a.attrs["count"]; x.Value.State() != iac.Absent {
		v, _ := x.Value.Get()
		var err error
		if n, err = strconv.Atoi(v); err != nil || n > 10_000 {
			return keys, false, false
		}
	}
	for i := range n {
		keys[strconv.Itoa(i)] = true
	}
	return keys, false, true
}

// fewer reports the instances that are gone while the resource itself stays.
func (c *comparison) fewer(a, b at, what string) {
	before, eachBefore, known := instances(a)
	after, eachAfter, knownAfter := instances(b)
	moved := false
	for _, m := range c.moves {
		if m.From == a.Address && c.closed(m.To) {
			c.cannot(b.At.String(), b.Address, "", fmt.Sprintf("A part of %s goes into a module that could not be read. If it is not in there, it is deleted with everything in it", b.Address))
			delete(before, instance(m.FromKey))
		}
		to, there := c.now[m.To]
		if m.From != a.Address || m.FromKey+m.ToKey == "" || !there || c.occupied(m.To, m.ToKey, false) {
			continue
		}
		if keys, _, known := instances(to); known && !keys[instance(m.ToKey)] {
			continue // it moves to a place that is not there
		}
		moved = true
		delete(before, instance(m.FromKey))
	}
	setting := "count"
	if eachBefore || eachAfter {
		setting = "for_each"
	}
	var lost []string
	for _, k := range slices.Sorted(maps.Keys(before)) {
		if eachBefore != eachAfter || !after[k] {
			lost = append(lost, k)
		}
	}
	switch {
	case known && len(lost) == 0:
	case known && (knownAfter || eachBefore != eachAfter):
		c.report(DataLoss, b, setting, "This change deletes a "+what,
			fmt.Sprintf("%s[%s] is no longer there. The next terraform apply deletes it with everything in it.", b.Address, lost[0]),
			"Keep it. If it only gets another name, add a moved block from the old one to the new one.", false)
	case eachBefore != eachAfter && !moved, eachBefore == eachAfter && c.unread(a, b, setting):
		c.cannot(b.At.String(), b.Address, setting, fmt.Sprintf("How many of %s there are changes, and that could not be read. If one goes, it is deleted with everything in it", b.Address))
	}
}

func (c *comparison) sizes(a, b at, name, plain string) {
	was, ok1 := a.get(name)
	is, ok2 := b.get(name)
	if _, had := a.attrs[name]; had && c.unread(a, b, name) && !requests.MatchString(plain) &&
		(dbSize.MatchString(plain) || runsApp.MatchString(b.Type) && slices.ContainsFunc(sized, func(r *regexp.Regexp) bool { return r.MatchString(plain) })) {
		c.cannot(b.At.String(), b.Address, name, fmt.Sprintf("%s of %s changes, and one of the two values could not be read", plain, b.Address))
		return
	}
	if !ok1 || !ok2 || was == is {
		return
	}
	less := func(size func(string) float64) bool { x, y := size(was), size(is); return x > 0 && y >= 0 && y < x }
	smaller := func(title, then string) {
		c.report(Smaller, b, name, title, fmt.Sprintf("%s of %s goes from %s to %s.", plain, b.Address, was, is), then, true)
	}
	switch {
	case dbSize.MatchString(plain) && less(serverSize):
		smaller("This change gives the database a smaller machine", "Compare it with how much memory the database uses at its busiest hour.")
	case !runsApp.MatchString(b.Type) || requests.MatchString(plain):
	case memory.MatchString(plain) && less(quantity):
		smaller("This change gives the app less memory", "Compare it with how much memory the app uses at its busiest hour. An app that needs more is stopped.")
	case cpu.MatchString(plain) && less(quantity):
		smaller("This change gives the app less processor time", "Compare it with how much the app uses at its busiest hour.")
	case copies.MatchString(plain) && less(quantity):
		if quantity(is) == 0 && allGone.MatchString(plain) {
			c.report(StopsApp, b, name, "This change stops the app", fmt.Sprintf("%s of %s goes from %s to 0, so no copy of it runs.", plain, b.Address, was),
				"Keep at least one copy.", false)
			return
		}
		smaller("This change runs fewer copies of the app", "Check that the rest can carry the busiest hour, and that one may fail.")
	case port.MatchString(plain) && (plain != "port" || strings.HasSuffix(b.Type, "_target_group")):
		if _, err := strconv.Atoi(is); err != nil || !c.code.ports[was] || c.code.ports[is] || newContainer(a, b) ||
			strings.HasPrefix(b.Type, "google_cloud") && len(c.code.mentions("PORT")) > 0 || c.answers(is) {
			return
		}
		c.report(StopsApp, b, name, "The cloud would look for the app on the wrong port",
			fmt.Sprintf("%s of %s goes from %s to %s, and the app still listens on %s.", plain, b.Address, was, is, was),
			"Take "+was+" back, or change the port of the app in the same change.", c.otherImage())
	case health.MatchString(plain) && c.noSuchPath(was, is):
		c.report(StopsApp, b, name, "The health check would ask for a page the app does not have",
			fmt.Sprintf("%s of %s goes from %s to %s, and nothing in the code mentions %s. The cloud would call every new copy broken.", plain, b.Address, was, is, is),
			"Take "+was+" back, or add "+is+" to the app in the same change.", false)
	}
}

// answers reports whether something in the setup says that it listens on this port:
// the platform tells an app so in PORT, or a container that was there already, or
// one that is new, names it.
func (c *comparison) answers(want string) bool {
	names := func(x at) bool {
		for name := range x.attrs {
			if v, _ := x.get(name); v == want && containerPort.MatchString(name) {
				return true
			}
		}
		return false
	}
	for key, x := range c.now {
		for name := range x.attrs {
			if n, ok := iac.EnvName(name); ok && n == "PORT" {
				if v, known := x.get(name); known && v == want {
					return true
				}
			}
		}
		if names(x) && (names(c.old[key]) || newContainer(c.old[key], x)) {
			return true
		}
	}
	return false
}

// otherImage reports whether anything runs an image that nothing ran before. Then
// the code here may not be what answers.
func (c *comparison) otherImage() bool {
	images := func(all map[string]at) map[string]bool {
		out := map[string]bool{}
		for _, x := range all {
			for name := range x.attrs {
				if v, ok := x.get(name); ok && strings.HasSuffix(name, "image") {
					out[tag.ReplaceAllString(v, "")] = true
				}
			}
		}
		return out
	}
	before := images(c.old)
	for name := range images(c.now) {
		if !before[name] {
			return true
		}
	}
	return false
}

// newContainer reports whether something new stands in front of the app.
func newContainer(a, b at) bool {
	images := func(x at) (n int) {
		for name := range x.attrs {
			if strings.HasSuffix(name, ".image") {
				n++
			}
		}
		return n
	}
	return images(b) > images(a)
}

// noSuchPath needs the old path to be in the code. When it is not, a framework
// answers it, and then the code says nothing about the new one either.
func (c *comparison) noSuchPath(was, is string) bool {
	known := func(p string) bool {
		if c.Manifest != nil {
			for _, s := range c.Manifest.Services {
				if s.HealthPath != "" && s.HealthPath == p {
					return true
				}
			}
		}
		if p == "/" || len(c.code.mentions(path.Base(p))) > 0 {
			return true
		}
		// Many frameworks take the path from the name of a file or folder.
		file := regexp.MustCompile(`(^|/)` + regexp.QuoteMeta(path.Base(p)) + `(\.[\w.]+)?(/|$)`)
		return slices.ContainsFunc(c.code.files, func(f string) bool { return !setupFile.MatchString(f) && file.MatchString(f) })
	}
	is, _, _ = strings.Cut(is, "?")
	return was != "/" && known(was) && !known(is)
}

func (c *comparison) variables(a, b at) {
	for _, n := range slices.Sorted(maps.Keys(a.env)) {
		if b.env[n] || n == "PORT" {
			continue
		}
		given, still := false, false // by something else, which is new or was there before
		for key, other := range c.now {
			given = given || other.env[n] && !c.old[key].env[n]
			still = still || other.env[n]
		}
		if given {
			continue
		}
		needs, reads := false, false
		for _, line := range c.code.mentions(n) {
			if strings.HasPrefix(strings.TrimSpace(line), "ENV "+n) {
				needs, reads = false, false
				break
			}
			if !comment.MatchString(line) {
				reads, needs = true, needs || !mayBeUnset.MatchString(line)
			}
		}
		switch {
		case !reads:
		case b.hole:
			c.cannot(b.At.String(), b.Address, n, fmt.Sprintf("%s no longer gets %s by name, and not all of its variables could be read", b.Address, n))
		default:
			c.report(StopsApp, b, "env "+n, "The app would lose a variable it reads",
				fmt.Sprintf("%s no longer gets %s, and the code still reads it.", b.Address, n),
				"Take "+n+" back, or remove it from the code in the same change.", !needs || still)
		}
	}
}
