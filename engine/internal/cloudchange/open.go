package cloudchange

import (
	"fmt"
	"maps"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/iac"
)

// opened reports what everybody on the internet can reach after the change and
// could not before it.
func (c *comparison) opened(a, b at) {
	isNew := a.Type == ""
	say := func(name, title, detail, fix string, warn bool) {
		c.report(Open, b, name, title, detail, fix, warn)
	}
	set := func(name, value string) bool {
		is, ok := b.get(name)
		was, had := a.get(name)
		return ok && strings.EqualFold(is, value) && (!had || !strings.EqualFold(was, value))
	}
	if set("publicly_accessible", "true") {
		say("publicly_accessible", "This change puts a database on the internet",
			fmt.Sprintf("publicly_accessible of %s is now true, so the database gets a public address.", b.Address),
			"Set publicly_accessible to false and reach the database from inside the network.", false)
	}
	if set("public_network_access_enabled", "true") && !isNew {
		say("public_network_access_enabled", "This change gives a service a public address",
			fmt.Sprintf("public_network_access_enabled of %s is now true.", b.Address), "Check its firewall rules, because only they protect it now.", true)
	}
	for _, name := range []string{"block_public_acls", "block_public_policy", "restrict_public_buckets", "ignore_public_acls"} {
		if was, _ := a.get(name); was == "true" && set(name, "false") {
			say("block_public", "This change lets a bucket be made public",
				fmt.Sprintf("%s of %s is now false.", name, b.Address), "Leave it on unless every file in the bucket is meant for everybody.", true)
		}
	}
	public := func(name, bucket string) {
		which := c.bucket(b)
		if which == unknown && isNew {
			c.cannot(b.At.String(), b.Address, "bucket", "This opens a bucket to everybody, and we could not tell which bucket")
			return
		}
		say(name, "This change opens a bucket to everybody",
			fmt.Sprintf("With %s, anybody on the internet can read what is in %s.", b.Address, bucket),
			"Keep the bucket closed and hand out signed links. If it only holds files for everybody, such as a website, say that this is intended.",
			which == fresh)
	}
	for name, x := range b.attrs {
		plain := index.ReplaceAllString(name, "")
		w := x.Written()
		switch {
		case x.Value.State() != iac.Unreadable && a.attrs[name].Value.State() != iac.Unreadable || !c.unread(a, b, name):
		case !opens.MatchString(plain) || strings.Contains(w, "arn:"):
		case plain == "policy" && strings.HasPrefix(w, "data.aws_iam_policy_document."): // compared by itself
		case isNew && plain != "policy": // see firewall
		case !strings.HasPrefix(b.Type, "aws_s3_") && strings.HasPrefix(plain, "policy"):
		default:
			c.cannot(b.At.String(), b.Address, name, fmt.Sprintf("Who can reach %s changes, and %s could not be read", b.Address, plain))
		}
	}
	// The place in a list is left out, because an entry can move up in it.
	had := map[string]bool{}
	for name := range a.attrs {
		v, _ := a.get(name)
		had[index.ReplaceAllString(name, "")+" "+v] = true
	}
	for name := range b.attrs {
		v, _ := b.get(name)
		plain := index.ReplaceAllString(name, "")
		if v == "" || had[plain+" "+v] {
			continue
		}
		switch {
		case plain == "acl" && strings.HasPrefix(v, "public-read") && strings.HasPrefix(b.Type, "aws_s3_"),
			plain == "container_access_type" && (v == "blob" || v == "container"):
			public(name, b.Address)
		case strings.HasPrefix(b.Type, "google_storage_bucket_") && (v == "allUsers" || v == "allAuthenticatedUsers"):
			public(name, "that bucket")
		case b.Type == "data.google_iam_policy" && plain == "binding.members" && v == "allUsers" && storageRole(b, name):
			public(name, "a bucket")
		case plain == "settings.ip_configuration.authorized_networks.value" && v == everybody:
			say(name, "This change opens a database to everybody",
				fmt.Sprintf("%s now accepts connections from every address on the internet.", b.Address),
				"Allow only the addresses that need it, or connect over a private network.", false)
		}
	}
	if b.Type == "aws_s3_bucket_policy" || b.Type == "aws_s3_bucket" || b.Type == "data.aws_iam_policy_document" {
		was, is := publicPolicy(a), publicPolicy(b)
		switch {
		case is == forAll && was != forAll:
			public("policy", "its bucket")
		case is == unsure && was == "":
			c.cannot(b.At.String(), b.Address, "policy", fmt.Sprintf("%s now names everybody, with a condition that may let everybody in", b.Address))
		}
	}
	if start, _ := b.get("start_ip_address"); start == "0.0.0.0" && strings.HasSuffix(b.Type, "firewall_rule") {
		was, _ := a.get("end_ip_address")
		if end, _ := b.get("end_ip_address"); end == "255.255.255.255" && was != end {
			say("end_ip_address", "This change opens a database to everybody",
				fmt.Sprintf("%s now lets every address on the internet connect.", b.Address),
				"Allow only the addresses that need it, or connect over a private network.", false)
		}
	}
	c.firewall(a, b, isNew)
}

// What is known about the bucket something opens.
const (
	existing = iota
	fresh    // a website starts out like this, and it holds nothing yet
	unknown
)

func (c *comparison) bucket(b at) int {
	age := func(address string) int {
		_, was := c.old[address]
		for f := range c.lost { // it can have been in there
			was = was || path.Dir(f) == path.Dir(c.now[address].At.File)
		}
		if was || slices.ContainsFunc(c.moves, func(m iac.Move) bool { return strings.HasPrefix(address+".", m.To+".") }) {
			return existing
		}
		return fresh
	}
	if b.Type == "aws_s3_bucket" || b.Type == "azurerm_storage_container" {
		return age(b.Address)
	}
	said := ""
	for name, x := range b.attrs {
		if plain := index.ReplaceAllString(name, ""); plain == "bucket" || strings.HasSuffix(strings.ToLower(plain), "resource") || strings.HasSuffix(plain, "resources") {
			v, _ := b.get(name)
			said += " " + v + " " + x.Written()
		}
	}
	which, hidden := unknown, false
	for _, m := range bucketName.FindAllString(said, -1) {
		// It can be one of the module this is in, or of one that calls it.
		here := inModule.FindString(b.Address)
		for ; here != "" && c.now[here+m].Type == ""; here = callers.ReplaceAllString(here, "") {
		}
		switch {
		case c.now[here+m].Type == "":
			hidden = true
		case age(here+m) == existing:
			return existing
		default:
			which = fresh
		}
	}
	if hidden {
		return unknown
	}
	return which
}

var (
	bucketName = regexp.MustCompile(`((aws_s3|google_storage)_bucket|module)\.[\w-]+`)
	callers    = regexp.MustCompile(`module\.[^.]+\.$`)
)

var statement = regexp.MustCompile(`^(policy\.Statement|statement)(\[[^\]]*\])?\.`)

// opens are the settings that decide who can reach something.
var opens = regexp.MustCompile(`^(publicly_accessible|acl|container_access_type|members?|policy|(start|end)_ip_address|` +
	`source_ranges|source_address_prefix(es)?|cidr_ipv[46]|policy\.Statement\.(Principal.*|Effect))$|cidr_blocks$|authorized_networks\.value$`)

// storageRole reports whether the binding a member is in gives access to buckets.
func storageRole(b at, member string) bool {
	role, _ := b.get(member[:strings.Index(member, "members")] + "role")
	return strings.HasPrefix(role, "roles/storage.")
}

const forAll, unsure = "everybody", "unsure"

// onlySome are the conditions that let in only certain callers or networks, and
// compares the ways to ask for one that do not also accept a request without it.
var (
	onlySome = regexp.MustCompile(`(?i)^aws:(SourceVpce|SourceVpc|PrincipalOrgID|SourceArn|SourceAccount|SourceIp)$`)
	compares = regexp.MustCompile(`(?i)^(StringEquals(IgnoreCase)?|StringLike|ArnEquals|ArnLike|IpAddress)$`)
	oneOwner = regexp.MustCompile(`^(\d{12}|o-[a-z0-9]{10,32}|vpce?-[0-9a-f]+|arn:aws[a-z-]*:[^:*?]*:[^:*?]*:\d{12}:.+)$`)
	inPolicy = regexp.MustCompile(`^Condition\.([^.]+)\.([^.]+)$`)
)

// smallRange reports whether an address range is a /8 or smaller. For the longer
// addresses of IPv6 that is a /32.
func smallRange(v string) bool {
	if _, err := netip.ParseAddr(v); err == nil {
		return true
	}
	p, err := netip.ParsePrefix(v)
	return err == nil && p.Bits() >= p.Addr().BitLen()/4
}

// publicPolicy reads a bucket policy, or a policy document about S3, and says
// whether it lets in everybody.
func publicPolicy(a at) string {
	type rule struct {
		all, deny, read bool
		// some has each condition, and whether it lets in only some.
		some map[string]bool
	}
	rules := map[string]*rule{}
	for _, name := range slices.Sorted(maps.Keys(a.attrs)) {
		m := statement.FindString(name)
		if m == "" {
			continue
		}
		if rules[m] == nil {
			rules[m] = &rule{read: strings.HasPrefix(a.Type, "aws_s3_"), some: map[string]bool{}}
		}
		r, own := rules[m], strings.TrimPrefix(name, m)
		rest := index.ReplaceAllString(own, "")
		v, read := a.get(name)
		narrows := func(id, operator, key string) {
			before, seen := r.some[id]
			r.some[id] = (before || !seen) && compares.MatchString(operator) && onlySome.MatchString(key) && read && (oneOwner.MatchString(v) || smallRange(v))
		}
		switch {
		case strings.HasPrefix(rest, "Principal") && v == "*", rest == "principals.identifiers" && v == "*":
			r.all = true
		case strings.EqualFold(rest, "effect") && strings.EqualFold(v, "deny"):
			r.deny = true
		case inPolicy.MatchString(rest):
			c := inPolicy.FindStringSubmatch(rest)
			narrows(rest, c[1], c[2])
		case strings.HasPrefix(rest, "Condition"):
			narrows(rest, "", "")
		case rest == "condition.values":
			block := m + own[:strings.Index(own, "values")]
			operator, _ := a.get(block + "test")
			key, _ := a.get(block + "variable")
			narrows(block, operator, key)
		case rest == "actions" && strings.HasPrefix(v, "s3:"):
			r.read = true
		}
	}
	out := ""
	for _, r := range rules {
		if !r.all || !r.read || r.deny || slices.Contains(slices.Collect(maps.Values(r.some)), true) {
			continue
		}
		if len(r.some) == 0 {
			return forAll
		}
		out = unsure
	}
	return out
}

// firewall looks for a rule that lets everybody reach the port of a database.
func (c *comparison) firewall(a, b at, isNew bool) {
	was, _ := openPorts(a)
	is, hidden := openPorts(b)
	for block, ports := range is {
		for _, p := range ports {
			if slices.ContainsFunc(mapPorts(was), func(q int) bool { return q == p }) {
				continue
			}
			c.report(Open, b, block, "This change opens a database port to everybody",
				fmt.Sprintf("%s now lets every address on the internet reach port %d.", b.Address, p),
				"Allow only the network the app is in.", false)
			break
		}
	}
	if hidden && (isNew || c.more(a, b)) {
		c.cannot(b.At.String(), b.Address, "rule", fmt.Sprintf("%s is a new network rule for a database, or for a port nobody can read, and whom it lets in could not be read", b.Address))
	}
}

// more reports whether a for_each has an entry it did not have before.
func (c *comparison) more(a, b at) bool {
	before, _, _ := instances(a)
	after, each, known := instances(b)
	if !each || !known {
		return each && c.unread(a, b, "for_each")
	}
	return slices.ContainsFunc(slices.Collect(maps.Keys(after)), func(k string) bool { return !before[k] })
}

func mapPorts(m map[string][]int) (out []int) {
	for _, p := range m {
		out = append(out, p...)
	}
	return out
}

var inBlock = regexp.MustCompile(`^(ingress(\[[^\]]*\])?\.|)`)

// asks is an address somebody outside the files decides. One that names a network
// made beside it is not.
var asks = regexp.MustCompile(`\b(var|each)\.`)

// openPorts are the database ports a firewall opens to the whole internet, by the
// block that does it. hidden is whether it may open one more, for whoever a variable
// names or on a port that could not be read.
func openPorts(a at) (out map[string][]int, hidden bool) {
	open, ranges := map[string]bool{}, map[string][]string{}
	asked, dark := map[string]bool{}, map[string]bool{}
	unread := func(n string) bool { return a.attrs[n].Value.State() == iac.Unreadable }
	str := func(n string) string { v, _ := a.get(n); return strings.ToLower(v) }
	switch a.Type {
	case "aws_security_group", "aws_security_group_rule", "aws_vpc_security_group_ingress_rule":
		if str("type") == "egress" {
			return nil, false
		}
	case "azurerm_network_security_rule":
		if str("direction") != "inbound" || str("access") != "allow" {
			return nil, false
		}
	case "google_compute_firewall":
		if str("direction") == "egress" {
			return nil, false
		}
	default:
		who := "start_ip_address"
		if a.Type == "google_sql_database_instance" {
			who = "settings.ip_configuration.authorized_networks.value"
		}
		return nil, unread(who) && asks.MatchString(a.attrs[who].Written())
	}
	for name := range a.attrs {
		block := inBlock.FindString(name)
		if a.Type == "aws_security_group" && block == "" {
			continue
		}
		v, _ := a.get(name)
		switch index.ReplaceAllString(strings.TrimPrefix(name, block), "") {
		case "cidr_blocks", "ipv6_cidr_blocks", "cidr_ipv4", "cidr_ipv6", "source_ranges", "source_address_prefix", "source_address_prefixes":
			open[block] = open[block] || slices.Contains([]string{everybody, "::/0", "*", "Internet"}, v)
			asked[block] = asked[block] || unread(name) && asks.MatchString(a.attrs[name].Written())
		case "from_port":
			dark[block] = dark[block] || unread(name) || unread(block+"to_port")
			to, ok := a.get(block + "to_port")
			if ok {
				ranges[block] = append(ranges[block], v+"-"+to)
			}
		case "allow.ports", "destination_port_range", "destination_port_ranges":
			dark[block] = dark[block] || unread(name)
			ranges[block] = append(ranges[block], v)
		case "protocol", "ip_protocol":
			if v == "-1" || v == "all" {
				ranges[block] = append(ranges[block], "*")
			}
		case "allow.protocol":
			// Each allow block has its own ports, and one without any means all.
			ports := strings.TrimSuffix(name, "protocol") + "ports"
			some := slices.ContainsFunc(slices.Collect(maps.Keys(a.attrs)), func(n string) bool { return strings.HasPrefix(n, ports) })
			if v = strings.ToLower(v); v == "all" || (v == "tcp" || v == "6") && !some {
				ranges[block] = append(ranges[block], "*")
			}
		}
	}
	out = map[string][]int{}
	for block := range open {
		hidden = hidden || dark[block] && (open[block] || asked[block])
		for _, p := range databasePorts {
			if !slices.ContainsFunc(ranges[block], func(r string) bool { return covers(r, p) }) {
				continue
			}
			hidden = hidden || asked[block]
			if open[block] {
				out[block] = append(out[block], p)
			}
		}
	}
	return out, hidden
}

func covers(r string, p int) bool {
	if r == "*" {
		return true
	}
	from, to, isRange := strings.Cut(r, "-")
	if !isRange {
		to = from
	}
	x, err1 := strconv.Atoi(from)
	y, err2 := strconv.Atoi(to)
	return err1 == nil && err2 == nil && x <= p && p <= y
}
