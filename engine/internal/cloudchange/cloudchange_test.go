package cloudchange

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// app is an application that listens on 3000, answers /healthz and reads two
// variables, one of them with something to fall back on.
const app = `const http = require("http");
const host = process.env.DATABASE_HOST;
const key = process.env.STRIPE_KEY;
const level = process.env.LOG_LEVEL || "info";
http.createServer((q, r) => r.end(q.url === "/healthz" ? "ok" : host + key + level)).listen(3000);
`

type files map[string]string

type project struct {
	t    *testing.T
	dir  string
	base string
}

func setup(t *testing.T) files {
	t.Helper()
	out := files{"server.js": app, "Dockerfile": "FROM node:22\nCOPY . .\nEXPOSE 3000\nCMD [\"node\", \"server.js\"]\n"}
	for name, to := range map[string]string{
		"aws/main.tf": "infra/aws/main.tf", "google/main.tf": "infra/google/main.tf",
		"azure/main.tf": "infra/azure/main.tf", "kube/app.yaml": "deploy/app.yaml",
	} {
		body, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(name)))
		require.NoError(t, err)
		out[to] = string(body)
	}
	return out
}

func (p project) git(args ...string) string {
	p.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", p.dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
	require.NoError(p.t, err, string(out))
	return strings.TrimSpace(string(out))
}

func (p project) write(all files) {
	p.t.Helper()
	for name, body := range all {
		full := filepath.Join(p.dir, filepath.FromSlash(name))
		if body == "" {
			require.NoError(p.t, os.Remove(full))
			continue
		}
		require.NoError(p.t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(p.t, os.WriteFile(full, []byte(body), 0o644))
	}
}

// change commits one version, then another one, and returns the project. An empty
// body deletes a file.
func change(t *testing.T, before, edits files) project {
	t.Helper()
	p := project{t: t, dir: t.TempDir()}
	p.git("init", "-q", "-b", "main")
	p.write(before)
	p.git("add", "-A")
	p.git("commit", "-q", "-m", "before")
	p.base = p.git("rev-parse", "HEAD")
	p.write(edits)
	p.git("add", "-A")
	p.git("commit", "-q", "--allow-empty", "-m", "after")
	return p
}

func (p project) check(edit ...func(*Options)) ([]report.Finding, []string) {
	p.t.Helper()
	var notes []string
	o := Options{Dir: p.dir, Note: func(n string) { notes = append(notes, n) },
		Base: func(context.Context) (string, error) { return p.base, nil }}
	for _, f := range edit {
		f(&o)
	}
	found, err := Check(context.Background(), o)
	require.NoError(p.t, err)
	return found, notes
}

// swap replaces words that must be in a file of the healthy setup.
func swap(t *testing.T, all files, name string, pairs ...string) files {
	t.Helper()
	body := all[name]
	for i := 0; i < len(pairs); i += 2 {
		require.Contains(t, body, pairs[i])
		body = strings.Replace(body, pairs[i], pairs[i+1], 1)
	}
	return files{name: body}
}

// block is a whole top block of a Terraform file.
func block(t *testing.T, body, opening string) string {
	t.Helper()
	i := strings.Index(body, opening)
	require.GreaterOrEqual(t, i, 0, opening)
	return body[i : i+strings.Index(body[i:], "\n}\n")+3]
}

const (
	aws    = "infra/aws/main.tf"
	google = "infra/google/main.tf"
	azure  = "infra/azure/main.tf"
	kube   = "deploy/app.yaml"
)

func with(a files, more ...files) files {
	out := files{}
	for _, m := range append([]files{a}, more...) {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func policyBlock(t *testing.T, body string) string {
	return block(t, body, `resource "aws_s3_bucket_policy" "uploads"`)
}

// jsonPolicy is a bucket policy the way the manuals write it: text, with a tab in it
// and one part only Terraform knows.
func jsonPolicy(principal, action string) string {
	return "resource \"aws_s3_bucket_policy\" \"uploads\" {\n  bucket = aws_s3_bucket.uploads.id\n  policy = <<EOF\n{\n\t\"Version\": \"2012-10-17\",\n  \"Statement\": [{\"Effect\": \"Allow\", \"Principal\": " +
		principal + ", \"Action\": \"" + action + "\", \"Resource\": \"${aws_s3_bucket.uploads.arn}/*\"}]\n}\nEOF\n}\n"
}

func manyBuckets(keys string) string {
	return "resource \"aws_s3_bucket\" \"many\" {\n  for_each = toset([" + keys + "])\n  bucket   = each.key\n}\n"
}

func oneTable(name string) string {
	return "resource \"aws_dynamodb_table\" \"" + name + "\" {\n  hash_key = \"id\"\n}\n"
}

func publicDocument(key, value, who string) string {
	return "data \"aws_iam_policy_document\" \"p\" {\n  statement {\n    actions = [\"s3:GetObject\"]\n    principals {\n      type = \"AWS\"\n      identifiers = [\"" + who +
		"\"]\n    }\n    condition {\n      test = \"IpAddress\"\n      variable = \"" + key + "\"\n      values = [\"" + value + "\"]\n    }\n  }\n}\n"
}

// openTo is a rule of a security group, or several, for a database port.
func openTo(who, port, more string) string {
	return "resource \"aws_vpc_security_group_ingress_rule\" \"db\" {\n" + more + "  cidr_ipv4   = " + who + "\n  from_port   = " + port + "\n  to_port     = " + port + "\n  ip_protocol = \"tcp\"\n}\n"
}

// loop is a security group whose rules come from a list.
func loop(list string) string {
	return "variable \"more\" {}\nresource \"aws_security_group\" \"db\" {\n  dynamic \"ingress\" {\n    for_each = " + list +
		"\n    content {\n      from_port   = 5432\n      to_port     = 5432\n      protocol    = \"tcp\"\n      cidr_blocks = [ingress.value.from]\n    }\n  }\n}\n"
}

// databases are two, each with a size of its own.
func databases(eu, more string) string {
	return "resource \"aws_db_instance\" \"shop\" {\n  for_each       = { eu = { size = \"" + eu + "\" }, us = { size = \"db.r6g.large\" }" + more + " }\n  engine         = \"postgres\"\n  instance_class = each.value.size\n}\n"
}

const module = "module \"db\" {\n  source  = \"terraform-aws-modules/rds/aws\"\n  version = \"6.1.0\"\n  size    = 100\n}\n"

func moved(from, to string) string {
	return "\nmoved {\n  from = " + from + "\n  to   = " + to + "\n}\n"
}

func openFirewall(more string) string {
	return "resource \"google_compute_firewall\" \"web\" {\n  name = \"web\"\n  allow {\n    protocol = \"tcp\"\n    ports    = [\"443\"]\n  }\n" + more + "  source_ranges = [\"0.0.0.0/0\"]\n}\n"
}

// TestHealthyChangesAreQuiet is the half that decides whether anybody keeps this
// check on: people move their setup around far more often than they break it.
func TestHealthyChangesAreQuiet(t *testing.T) {
	all := setup(t)
	db := block(t, all[aws], `resource "aws_db_instance" "main"`)
	bucket := block(t, all[aws], `resource "aws_s3_bucket" "uploads"`)
	table := block(t, all[aws], `resource "aws_dynamodb_table" "sessions"`)
	renamed := strings.ReplaceAll(all[aws], "aws_db_instance.main", "aws_db_instance.primary")
	renamed = strings.Replace(renamed, `"aws_db_instance" "main"`, `"aws_db_instance" "primary"`, 1)

	inModule := strings.Replace(all[aws], db, `module "database" {
  source         = "./modules/database"
  name           = local.name
  password       = var.db_password
  instance_class = "db.r6g.large"
}
`, 1)
	inModule = strings.ReplaceAll(inModule, "aws_db_instance.main.address", "module.database.address")
	moduleFiles := files{
		"infra/aws/modules/database/main.tf": strings.NewReplacer(`"main"`, `"this"`, "local.name", "var.name",
			"var.db_password", "var.password", `"db.r6g.large"`, "var.instance_class").Replace(db),
		"infra/aws/modules/database/variables.tf": "variable \"name\" {}\nvariable \"password\" {\n  sensitive = true\n}\nvariable \"instance_class\" {\n  default = \"db.t3.micro\"\n}\n",
		"infra/aws/modules/database/outputs.tf":   "output \"address\" {\n  value = aws_db_instance.this.address\n}\n",
	}
	prod := swap(t, all, aws, "default = 1024", "default = 512")
	prodVars := files{"infra/aws/env/prod.tfvars": "web_memory = 1024\n"}

	for name, c := range map[string]struct{ before, edits files }{
		"nothing":                 {all, files{}},
		"formatting and comments": {all, files{aws: "# The shop.\n\n" + strings.NewReplacer("  = ", " = ", "   = ", " = ").Replace(all[aws])}},
		"tags":                    {all, swap(t, all, aws, "app = local.name", "app = local.name\n    team = \"web\"")},
		"a newer provider":        {all, swap(t, all, aws, "~> 5.60", "~> 5.80")},
		"a newer image":           {all, with(swap(t, all, aws, "web:1.2.0", "web:1.3.0"), swap(t, all, kube, "web:1.2.0", "web:1.3.0"))},
		"a newer database engine": {all, swap(t, all, aws, `"16.3"`, `"16.4"`)},
		"more of everything": {all, with(
			swap(t, all, aws, "db.r6g.large", "db.r6g.xlarge", "desired_count = 3", "desired_count = 5", "default = 1024", "default = 2048"),
			swap(t, all, google, `"1Gi"`, `"2Gi"`, "min_instance_count = 2", "min_instance_count = 3", "db-custom-4-15360", "db-custom-8-30720"),
			swap(t, all, azure, `"1Gi"`, `"2Gi"`, "min_replicas = 2", "min_replicas = 4", "D4s", "D8s"),
			swap(t, all, kube, "memory: 1Gi", "memory: 2Gi", "replicas: 3", "replicas: 4"))},
		"the same amount in another unit": {all, swap(t, all, kube, "memory: 1Gi, cpu: 500m", "memory: 1024Mi, cpu: 0.5")},
		"new resources":                   {all, with(files{"infra/aws/queue.tf": "resource \"aws_sqs_queue\" \"mail\" {\n  name = \"mail\"\n}\n\nresource \"aws_s3_bucket\" \"logs\" {\n  bucket = \"shop-logs\"\n}\n"})},
		"a new module":                    {all, files{"infra/aws/cdn.tf": "module \"cdn\" {\n  source  = \"terraform-aws-modules/cloudfront/aws\"\n  version = \"3.4.0\"\n}\n"}},
		"a new variable for the app":      {all, swap(t, all, aws, `{ name = "OLD_FLAG"`, "{ name = \"NEW_FLAG\", value = \"1\" },\n      { name = \"OLD_FLAG\"")},
		"a new secret by its name": {all, with(swap(t, all, azure, "      env {\n        name        = \"STRIPE_KEY\"", "      env {\n        name        = \"MAILER_API_KEY\"\n        secret_name = \"mailer-api-key\"\n      }\n      env {\n        name        = \"STRIPE_KEY\""),
			swap(t, all, kube, "            - name: STRIPE_KEY\n", "            - name: MAILER_API_KEY\n              valueFrom:\n                secretKeyRef: {name: mailer-api-key, key: mailer-key}\n            - name: STRIPE_KEY\n"),
			swap(t, all, aws, "secrets = [{", "secrets = [{ name = \"MAILER_API_KEY\", valueFrom = \"mailer-api-key\" }, {"))},
		"a port the app has as well":        {with(all, files{"Dockerfile": "FROM node:22\nEXPOSE 3000 9090\n"}), swap(t, all, azure, "target_port      = 3000", "target_port      = 9090")},
		"a health path the app has as well": {all, swap(t, all, kube, "path: /healthz", "path: /")},
		"a port the app is told":            {all, swap(t, all, azure, "target_port      = 3000", "target_port      = 8080", "      env {\n", "      env {\n        name  = \"PORT\"\n        value = \"8080\"\n      }\n      env {\n")},
		"a proxy in front of the app":       {all, swap(t, all, azure, "target_port      = 3000", "target_port      = 80", "    container {\n", "    container {\n      name  = \"proxy\"\n      image = \"nginx:1.29\"\n    }\n    container {\n")},
		"a variable moves to a ConfigMap":   {all, files{kube: strings.Replace(all[kube], "            - name: DATABASE_HOST\n              value: db\n", "", 1) + "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: web\ndata:\n  DATABASE_HOST: db\n"}},
		"a read replica goes":               {with(all, files{"infra/aws/replica.tf": "resource \"aws_db_instance\" \"replica\" {\n  replicate_source_db = aws_db_instance.main.identifier\n}\n"}), files{"infra/aws/replica.tf": ""}},
		"a setting Terraform was told to ignore": {with(all, swap(t, all, aws, "    prevent_destroy = true", "    prevent_destroy = true\n    ignore_changes  = [username]")),
			swap(t, all, aws, "    prevent_destroy = true", "    prevent_destroy = true\n    ignore_changes  = [username]", `username                = "shop"`, `username                = "other"`)},
		"a public policy with a condition": {all, swap(t, all, aws, `Principal = { AWS = "arn:aws:iam::123456789012:role/shop" }`, "Principal = \"*\"\n      Condition = { StringEquals = { \"aws:SourceVpce\" = \"vpce-1\" } }")},
		"an entry before one that was open": {with(all, swap(t, all, google, "203.0.113.7/32", "0.0.0.0/0", "        name  = \"office\"\n", "")),
			swap(t, all, google, "203.0.113.7/32", "0.0.0.0/0", "        name  = \"office\"\n", "", "      authorized_networks {\n", "      authorized_networks {\n        value = \"203.0.113.9/32\"\n      }\n      authorized_networks {\n")},
		"an open rule gets another name": {with(all, swap(t, all, aws, "10.0.0.0/16", "0.0.0.0/0")), swap(t, all, aws, "10.0.0.0/16", "0.0.0.0/0", `"aws_security_group" "db"`, `"aws_security_group" "database"`)},
		"the same policy as JSON text":   {all, files{aws: strings.Replace(all[aws], policyBlock(t, all[aws]), jsonPolicy(`{"AWS": "arn:aws:iam::123456789012:role/shop"}`, "s3:GetObject"), 1)}},
		"another action in a policy":     {files{aws: jsonPolicy(`{"AWS": "arn:aws:iam::${var.account}:role/shop"}`, "s3:GetObject")}, files{aws: jsonPolicy(`{"AWS": "arn:aws:iam::${var.account}:role/shop"}`, "s3:ListBucket")}},
		"for_each instead of a count of 2": {files{aws: strings.Replace(table, "= 1", "= 2", 1)}, files{aws: strings.Replace(table, "count        = 1", `for_each     = toset(["a", "b"])`, 1) +
			moved("aws_dynamodb_table.sessions[0]", `aws_dynamodb_table.sessions["a"]`) + moved("aws_dynamodb_table.sessions[1]", `aws_dynamodb_table.sessions["b"]`)}},
		"one more of everything":         {files{aws: table + manyBuckets(`"a"`)}, files{aws: strings.Replace(table, "= 1", "= 2", 1) + manyBuckets(`"b", "a"`)}},
		"an override of a tag":           {all, files{"infra/aws/override.tf": "resource \"aws_db_instance\" \"main\" {\n  tags = { app = \"x\" }\n}\n"}},
		"an old secret and a new tag":    {with(all, swap(t, all, aws, "= var.db_password", `= "hunter22-Winter"`)), swap(t, all, aws, "= var.db_password", `= "hunter22-Winter"`, "app = local.name", `app = "x"`)},
		"a ping rule beside an open one": {files{google: openFirewall("")}, files{google: openFirewall("  allow {\n    protocol = \"icmp\"\n  }\n")}},
		"a module nobody here calls":     {files{"modules/db/main.tf": db}, files{"modules/db/main.tf": "# The database.\n" + db}},
		"another name for what a value comes from": {files{azure: "resource \"azurerm_resource_group\" \"a\" {\n  name = \"x\"\n}\nresource \"azurerm_storage_account\" \"s\" {\n  name = \"s\"\n  resource_group_name = azurerm_resource_group.a.name\n}\n"},
			files{azure: "resource \"azurerm_resource_group\" \"b\" {\n  name = \"x\"\n}\nresource \"azurerm_storage_account\" \"s\" {\n  name = \"s\"\n  resource_group_name = azurerm_resource_group.b.name\n}\n" + moved("azurerm_resource_group.a", "azurerm_resource_group.b")}},
		"a broken file that is no setup":                 {files{"words.yaml": "a: 1\n"}, files{"words.yaml": "a: [\n"}},
		"a public policy document for one address":       {files{aws: publicDocument("aws:SourceIp", "203.0.113.4", "arn:aws:iam::1:root")}, files{aws: publicDocument("aws:SourceIp", "203.0.113.4", "*")}},
		"a public policy document for one large network": {files{aws: publicDocument("aws:SourceIp", "10.0.0.0/8", "arn:aws:iam::1:root")}, files{aws: publicDocument("aws:SourceIp", "10.0.0.0/8", "*")}},
		"a public policy document for one network":       {files{aws: publicDocument("aws:SourceIp", "203.0.113.0/24", "arn:aws:iam::1:root")}, files{aws: publicDocument("aws:SourceIp", "203.0.113.0/24", "*")}},
		"a new version of a chart":                       {with(all, files{"chart/Chart.yaml": "version: 1\n"}), files{"chart/Chart.yaml": "version: 2\n"}},
		"a variable the code does not read":              {all, swap(t, all, aws, "      { name = \"OLD_FLAG\", value = \"1\" },\n", "")},
		"variables in another order": {all, swap(t, all, aws, "      { name = \"NODE_ENV\", value = \"production\" },\n", "",
			"      { name = \"OLD_FLAG\"", "      { name = \"NODE_ENV\", value = \"production\" },\n      { name = \"OLD_FLAG\"")},
		"split files": {all, files{aws: strings.Replace(strings.Replace(all[aws], db, "", 1), bucket, "", 1),
			"infra/aws/database.tf": db, "infra/aws/storage.tf": bucket}},
		"renamed with moved":         {all, files{aws: renamed + moved("aws_db_instance.main", "aws_db_instance.primary")}},
		"into a module":              {all, with(files{aws: inModule + moved("aws_db_instance.main", "module.database.aws_db_instance.this")}, moduleFiles)},
		"out of a module":            {with(all, files{aws: inModule}, moduleFiles), files{aws: all[aws] + moved("module.database.aws_db_instance.this", "aws_db_instance.main"), "infra/aws/modules/database/main.tf": "", "infra/aws/modules/database/variables.tf": "", "infra/aws/modules/database/outputs.tf": ""}},
		"a module gets another name": {with(all, files{aws: inModule}, moduleFiles), files{aws: strings.NewReplacer(`module "database"`, `module "db"`, "module.database.", "module.db.").Replace(inModule) + moved("module.database", "module.db")}},
		"for_each instead of count": {all, files{aws: strings.Replace(all[aws], table, strings.NewReplacer("count        = 1", `for_each     = toset(["sessions"])`,
			`name         = "sessions"`, `name         = each.key`).Replace(table), 1) + moved("aws_dynamodb_table.sessions[0]", `aws_dynamodb_table.sessions["sessions"]`)}},
		"count instead of nothing":          {all, swap(t, all, aws, "bucket = \"shop-uploads-prod\"", "count  = 1\n  bucket = \"shop-uploads-prod\"")},
		"a value into a local":              {all, swap(t, all, aws, "  name = \"shop\"\n", "  name = \"shop\"\n  bucket = \"shop-uploads-prod\"\n", "bucket = \"shop-uploads-prod\"\n}", "bucket = local.bucket\n}")},
		"a value into a variable":           {all, swap(t, all, aws, "locals {", "variable \"class\" {\n  default = \"db.r6g.large\"\n}\n\nlocals {", "= \"db.r6g.large\"\n  allocated", "= var.class\n  allocated")},
		"no longer managed, kept":           {all, files{aws: strings.Replace(all[aws], bucket, "removed {\n  from = aws_s3_bucket.uploads\n  lifecycle {\n    destroy = false\n  }\n}\n", 1)}},
		"the folder moves":                  {all, files{aws: "", "terraform/prod/main.tf": all[aws]}},
		"the Kubernetes files move":         {all, files{kube: "", "k8s/base/app.yaml": all[kube]}},
		"a default production does not use": {with(all, prodVars), prod},
		"another entry before the open one": {with(all, swap(t, all, aws, `["0.0.0.0/0"]`, `["0.0.0.0/0", "::/0"]`)), swap(t, all, aws, `["0.0.0.0/0"]`, `["::/0", "0.0.0.0/0"]`)},
		"port and app change together": {all, with(swap(t, all, azure, "target_port      = 3000", "target_port      = 8080", "port      = 3000", "port      = 8080"),
			files{"Dockerfile": "FROM node:22\nCOPY . .\nEXPOSE 8080\nCMD [\"node\", \"server.js\"]\n", "server.js": strings.Replace(app, "3000", "8080", 1)})},
		"health path and app change together": {all, with(swap(t, all, kube, "/healthz", "/ready"), files{"server.js": strings.Replace(app, "/healthz", "/ready", 1)})},
		"variable and code go together": {all, with(swap(t, all, kube, "            - name: DATABASE_HOST\n              value: db\n", ""),
			swap(t, all, azure, "      env {\n        name  = \"DATABASE_HOST\"\n        value = \"shop-db.postgres.database.azure.com\"\n      }\n", ""),
			files{"server.js": strings.Replace(app, "process.env.DATABASE_HOST", `"db"`, 1)})},
		"a workflow and other YAML": {all, files{".github/workflows/ci.yml": "on: push\n", "openapi.yaml": "openapi: 3.1.0\ninfo: {title: shop}\n"}},
		"values for one more place": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  storage_encrypted   = var.safe\n  deletion_protection = var.safe\n  password            = \"hunter22-Winter\"\n}\n"},
			files{"infra/env/prod-us.tfvars": "safe = false\n"}},
		"two modules become one": {with(files{aws: "module \"db_eu\" {\n  source = \"./db\"\n}\nmodule \"db_us\" {\n  source = \"./db\"\n}\n", "infra/aws/db/main.tf": table}),
			files{aws: "module \"db\" {\n  source   = \"./db\"\n  for_each = toset([\"eu\", \"us\"])\n}\n" + moved("module.db_eu", `module.db["eu"]`) + moved("module.db_us", `module.db["us"]`)}},
		"two folders move together, and a third is new": {files{"infra/a/eu/main.tf": oneTable("eu"), "infra/b/us/main.tf": oneTable("us"), "infra/a/eu/versions.tf": "terraform {}\n", "infra/a/eu/more.tf": "locals {}\n", "infra/b/us/versions.tf": "terraform {}\n", "infra/b/us/more.tf": "locals {}\n"},
			files{"infra/a/eu/main.tf": "", "infra/b/us/main.tf": "", "infra/a/eu/versions.tf": "", "infra/a/eu/more.tf": "", "infra/b/us/versions.tf": "", "infra/b/us/more.tf": "",
				"infra/c/us/main.tf": oneTable("us"), "infra/d/eu/main.tf": oneTable("eu"), "infra/e/asia/main.tf": oneTable("asia"),
				"infra/c/us/versions.tf": "terraform {}\n", "infra/c/us/more.tf": "locals {}\n", "infra/d/eu/versions.tf": "terraform {}\n", "infra/d/eu/more.tf": "locals {}\n", "infra/e/asia/versions.tf": "terraform {}\n", "infra/e/asia/more.tf": "locals {}\n"}},
		"two folders move and are edited": {files{"infra/a/eu/main.tf": oneTable("eu"), "infra/a/us/main.tf": oneTable("us"), "infra/a/eu/versions.tf": "terraform {}\n", "infra/a/eu/more.tf": "locals {}\n", "infra/a/us/versions.tf": "terraform {}\n", "infra/a/us/more.tf": "locals {}\n"},
			files{"infra/a/eu/main.tf": "", "infra/a/us/main.tf": "", "infra/a/eu/versions.tf": "", "infra/a/eu/more.tf": "", "infra/a/us/versions.tf": "", "infra/a/us/more.tf": "",
				"infra/c/us/main.tf": "# moved\n" + oneTable("us"), "infra/d/eu/main.tf": "# moved\n" + oneTable("eu"), "infra/c/us/versions.tf": "terraform {}\n", "infra/c/us/more.tf": "locals {}\n", "infra/d/eu/versions.tf": "terraform {}\n", "infra/d/eu/more.tf": "locals {}\n"}},
		"a default that production sets itself": {files{"infra/main.tf": "variable \"safe\" {}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "infra/terraform.tfvars": "safe = true\n", "infra/prod.tfvars": "safe = true\n"},
			files{"infra/terraform.tfvars": "safe = false\n"}},
		"a values file with a new name": {files{"infra/main.tf": strings.Replace("variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "true", "false", 1), "infra/prod.tfvars": "safe = true\n"},
			files{"infra/prod.tfvars": "", "infra/live.tfvars": "safe = true\n"}},
		"a sealed secret":                  {all, files{"deploy/sealed.yaml": "apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\nmetadata:\n  name: web\nspec:\n  encryptedData:\n    password: AgBy3i4OJSWK+PiTySYZZA9rO43cGDEq\n"}},
		"a setting in SSM":                 {all, files{"infra/aws/ssm.tf": "resource \"aws_ssm_parameter\" \"mode\" {\n  name  = \"/shop/mode\"\n  type  = \"String\"\n  value = \"read-only-mode\"\n}\n"}},
		"the name of a secret":             {all, files{"infra/google/job.tf": "resource \"google_cloud_run_v2_job\" \"j\" {\n  template {\n    volumes {\n      name = \"s\"\n      secret {\n        secret = \"stripe-key-live\"\n      }\n    }\n  }\n}\n"}},
		"a proxy beside the app":           {all, swap(t, all, kube, "targetPort: 3000", "targetPort: 8081", "      containers:\n", "      containers:\n        - name: proxy\n          image: nginx:1.29\n          ports:\n            - containerPort: 8081\n")},
		"a port told in the pod":           {all, swap(t, all, kube, "targetPort: 3000", "targetPort: 8081", "          env:\n", "          env:\n            - name: PORT\n              value: \"8081\"\n")},
		"a health path by its file":        {all, with(swap(t, all, kube, "path: /healthz", "path: /api/ready"), files{"app/api/ready/route.ts": "export const GET = () => new Response(\"ok\");\n"})},
		"one more database":                {files{aws: databases("db.r6g.large", "")}, files{aws: databases("db.r6g.large", ", asia = { size = \"db.t4g.micro\" }")}},
		"a rule for the network beside it": {all, files{"infra/aws/rule.tf": openTo("aws_vpc.main.cidr_block", "5432", "")}},
		"a rule for a web port":            {all, files{"infra/aws/rule.tf": openTo("var.office", "443", "")}},
		"one more rule in a list":          {files{aws: loop(`[{ from = "10.0.0.0/8" }]`)}, files{aws: loop(`[{ from = "10.0.0.0/8" }, { from = "192.168.0.0/16" }]`)}},
		"a tag of a module":                {files{aws: module}, files{aws: strings.Replace(module, "  size ", "  tags    = { app = \"x\" }\n  size ", 1)}},
		"no setup file":                    {all, files{"server.js": app + "// more\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			found, notes := change(t, c.before, c.edits).check()
			require.Empty(t, found)
			require.Empty(t, notes)
		})
	}
}

type loud struct {
	before, edits files
	rule          report.PolicyKey
	level         report.Level
	// says are words of the finding, in its detail or in what to do.
	says []string
}

// TestWhatAChangeWouldDo has one case for each thing the check promises to say, and
// each asks for that finding and for no other.
func TestWhatAChangeWouldDo(t *testing.T) {
	all := setup(t)
	fail, warn := report.LevelFail, report.LevelWarn
	one := func(file string, pairs ...string) files { return swap(t, all, file, pairs...) }
	gone := func(file, opening string) files {
		return files{file: strings.Replace(all[file], block(t, all[file], opening), "", 1)}
	}
	table := block(t, all[aws], `resource "aws_dynamodb_table" "sessions"`)
	loose := strings.Replace(all[aws], "    prevent_destroy = true\n", "", 1)
	policy := `Principal = { AWS = "arn:aws:iam::123456789012:role/shop" }`
	everyone := `Principal = "*"`
	kubeEnv := "            - name: DATABASE_HOST\n              value: db\n"

	for name, c := range map[string]loud{
		"a database is removed":       {all, gone(aws, `resource "aws_db_instance" "main"`), DataLoss, fail, []string{"aws_db_instance.main is no longer in the files", "destroy = false"}},
		"a bucket is removed":         {all, gone(google, `resource "google_storage_bucket" "uploads"`), DataLoss, fail, []string{"google_storage_bucket.uploads"}},
		"a container is removed":      {all, gone(azure, `resource "azurerm_storage_container" "uploads"`), DataLoss, fail, []string{"azurerm_storage_container.uploads"}},
		"a count goes to 0":           {all, one(aws, "count        = 1", "count        = 0"), DataLoss, fail, []string{"aws_dynamodb_table.sessions"}},
		"renamed without moved":       {all, one(aws, `"aws_s3_bucket" "uploads"`, `"aws_s3_bucket" "files"`), DataLoss, fail, []string{"is now called aws_s3_bucket.files", "moved { from = aws_s3_bucket.uploads"}},
		"for_each without moved":      {all, one(aws, "count        = 1", `for_each     = toset(["sessions"])`), DataLoss, fail, []string{"aws_dynamodb_table.sessions[0] is no longer there"}},
		"a volume claim is removed":   {all, files{kube: all[kube][:strings.LastIndex(all[kube], "---")]}, DataLoss, warn, []string{"PersistentVolumeClaim/uploads"}},
		"the whole folder is removed": {all, files{google: ""}, DataLoss, warn, []string{"no file looks after it"}},

		"storage encryption replaces": {all, one(aws, "storage_encrypted       = true", "storage_encrypted       = false"), DataLoss, fail, []string{"storage_encrypted of aws_db_instance.main changes from true to false"}},
		"unset encryption is off":     {all, one(aws, "  storage_encrypted       = true\n", ""), DataLoss, fail, []string{"from true to false"}},
		"encryption switched on":      {with(all, one(aws, "  storage_encrypted       = true\n", "")), files{aws: all[aws]}, DataLoss, fail, []string{"from false to true"}},
		"a bucket name replaces":      {all, one(aws, `"shop-uploads-prod"`+"\n}", `"shop-files-prod"`+"\n}"), DataLoss, fail, []string{"bucket of aws_s3_bucket.uploads"}},
		"a hash key replaces":         {all, one(aws, `hash_key     = "id"`, `hash_key     = "user"`), DataLoss, fail, []string{"hash_key"}},
		"a region replaces":           {all, one(google, `region              = "europe-west1"`, `region              = "europe-west4"`), DataLoss, fail, []string{"region of google_sql_database_instance.main"}},
		"a location replaces": {with(all, files{azure: strings.Replace(all[azure], block(t, all[azure], `resource "azurerm_storage_account" "files"`), "", 1)}),
			files{azure: strings.Replace(strings.Replace(all[azure], block(t, all[azure], `resource "azurerm_storage_account" "files"`), "", 1), `"westeurope"`, `"northeurope"`, 1)},
			DataLoss, fail, []string{"location of azurerm_postgresql_flexible_server.main changes from westeurope to northeurope"}},

		"deletion protection off":        {all, one(aws, "deletion_protection     = true", "deletion_protection     = false"), Protection, fail, []string{"deletion_protection of aws_db_instance.main was true and is now false"}},
		"deletion protection not set":    {all, one(aws, "  deletion_protection     = true\n", ""), Protection, fail, []string{"is now not set"}},
		"prevent_destroy taken away":     {all, files{aws: loose}, Protection, fail, []string{"lifecycle.prevent_destroy"}},
		"backups off on AWS":             {all, one(aws, "backup_retention_period = 7", "backup_retention_period = 0"), Protection, fail, []string{"daily backups"}},
		"backups off on Google Cloud":    {all, one(google, "enabled = true", "enabled = false"), Protection, fail, []string{"settings.backup_configuration.enabled"}},
		"deletion protection off Google": {all, one(google, "deletion_protection = true", "deletion_protection = false"), Protection, fail, []string{"google_sql_database_instance.main"}},
		"old versions no longer kept":    {all, one(aws, `status = "Enabled"`, `status = "Suspended"`), Protection, fail, []string{"old versions of files"}},

		"a public database on AWS":            {all, one(aws, "publicly_accessible     = false", "publicly_accessible     = true"), Open, fail, []string{"publicly_accessible"}},
		"a public database on Google Cloud":   {all, one(google, "203.0.113.7/32", "0.0.0.0/0"), Open, fail, []string{"every address on the internet"}},
		"a public database on Azure":          {all, one(azure, `start_ip_address = "203.0.113.7"`, `start_ip_address = "0.0.0.0"`, `end_ip_address   = "203.0.113.7"`, `end_ip_address   = "255.255.255.255"`), Open, fail, []string{"firewall_rule.office"}},
		"a public address on Azure":           {all, one(azure, "public_network_access_enabled = false", "public_network_access_enabled = true"), Open, warn, []string{"public_network_access_enabled"}},
		"a database port on AWS":              {all, one(aws, "10.0.0.0/16", "0.0.0.0/0"), Open, fail, []string{"aws_security_group.db", "port 5432"}},
		"every port of an open rule":          {all, one(aws, "from_port   = 443\n    to_port     = 443\n    protocol    = \"tcp\"", "from_port   = 0\n    to_port     = 65535\n    protocol    = \"tcp\""), Open, fail, []string{"aws_security_group.lb"}},
		"a database port on Google Cloud":     {all, one(google, "10.0.0.0/8", "0.0.0.0/0"), Open, fail, []string{"google_compute_firewall.db"}},
		"a database port on Azure":            {all, one(azure, `"10.0.0.0/16"`, `"*"`), Open, fail, []string{"azurerm_network_security_rule.db"}},
		"a public bucket policy on AWS":       {all, one(aws, policy, everyone), Open, fail, []string{"aws_s3_bucket_policy.uploads"}},
		"a public bucket on Google Cloud":     {all, one(google, "serviceAccount:shop@example.iam.gserviceaccount.com", "allUsers"), Open, fail, []string{"google_storage_bucket_iam_member.reader"}},
		"a public container on Azure":         {all, one(azure, `= "private"`, `= "blob"`), Open, fail, []string{"azurerm_storage_container.uploads"}},
		"a new bucket that starts out public": {all, files{"infra/aws/site.tf": "resource \"aws_s3_bucket\" \"site\" {\n  bucket = \"shop-site\"\n  acl    = \"public-read\"\n}\n"}, Open, warn, []string{"aws_s3_bucket.site"}},

		"a password in the file":        {all, one(aws, "= var.db_password", `= "hunter22-Winter"`), Secret, fail, []string{"password in aws_db_instance.main"}},
		"a key in a variable of an app": {all, one(kube, "              value: db\n", "              value: db\n            - name: JWT_SECRET\n              value: hunter22-Winter\n"), Secret, fail, []string{"JWT_SECRET"}},
		"a password in a tfvars file": {with(all, one(aws, "  sensitive = true\n", "")),
			files{"infra/aws/terraform.tfvars": "db_password = \"hunter22-Winter\"\n"}, Secret, fail, []string{"password"}},

		"the wrong port on AWS":           {all, one(aws, "containerPort = 3000", "containerPort = 4000"), StopsApp, fail, []string{"from 3000 to 4000", "still listens on 3000"}},
		"the wrong port on Azure":         {all, one(azure, "target_port      = 3000", "target_port      = 80"), StopsApp, fail, []string{"ingress.target_port"}},
		"the wrong port in Kubernetes":    {all, one(kube, "targetPort: 3000", "targetPort: 8080"), StopsApp, fail, []string{"Service/web"}},
		"the wrong health path on AWS":    {all, one(aws, `"/healthz"`, `"/health"`), StopsApp, fail, []string{"/health", "aws_lb_target_group.web"}},
		"the wrong health path on Google": {all, one(google, `"/healthz"`, `"/up"`), StopsApp, fail, []string{"nothing in the code mentions /up"}},
		"the wrong health path on Azure":  {all, one(azure, `"/healthz"`, `"/live"`), StopsApp, fail, []string{"/live"}},
		"a variable gone on AWS":          {all, one(aws, "      { name = \"DATABASE_HOST\", value = aws_db_instance.main.address },\n", ""), StopsApp, fail, []string{"DATABASE_HOST"}},
		"a secret gone on AWS":            {all, one(aws, `secrets = [{ name = "STRIPE_KEY", valueFrom = "arn:aws:ssm:eu-west-1:123456789012:parameter/stripe" }]`, "secrets = []"), StopsApp, fail, []string{"STRIPE_KEY"}},
		"a variable gone in Kubernetes":   {all, one(kube, kubeEnv, ""), StopsApp, fail, []string{"Deployment/web", "DATABASE_HOST"}},
		"a variable with a fallback gone": {with(all, one(kube, kubeEnv, kubeEnv+"            - name: LOG_LEVEL\n              value: warn\n")), files{kube: all[kube]}, StopsApp, warn, []string{"LOG_LEVEL"}},
		"no copy left":                    {all, one(aws, "desired_count = 3", "desired_count = 0"), StopsApp, fail, []string{"no copy of it runs"}},

		"less memory through a variable": {all, one(aws, "default = 1024", "default = 512"), Smaller, warn, []string{"memory of aws_ecs_task_definition.web goes from 1024 to 512"}},
		"less memory on Google Cloud":    {all, one(google, `"1Gi"`, `"512Mi"`), Smaller, warn, []string{"from 1Gi to 512Mi"}},
		"less memory in Kubernetes":      {all, one(kube, "memory: 1Gi", "memory: 300M"), Smaller, warn, []string{"from 1Gi to 300M"}},
		"less processor time":            {all, one(kube, "cpu: 500m", "cpu: 0.25"), Smaller, warn, []string{"from 500m to 0.25"}},
		"fewer copies on AWS":            {all, one(aws, "desired_count = 3", "desired_count = 1"), Smaller, warn, []string{"from 3 to 1"}},
		"fewer copies on Azure":          {all, one(azure, "min_replicas = 2", "min_replicas = 0"), Smaller, warn, []string{"template.min_replicas"}},
		"a smaller database on AWS":      {all, one(aws, "db.r6g.large", "db.t4g.medium"), Smaller, warn, []string{"instance_class"}},
		"half the memory, same size":     {all, one(aws, "db.r6g.large", "db.m6g.large"), Smaller, warn, []string{"instance_class"}},
		"a smaller database on Google":   {all, one(google, "db-custom-4-15360", "db-custom-2-7680"), Smaller, warn, []string{"settings.tier"}},
		"a smaller database on Azure":    {all, one(azure, "D4s_v3", "D2s_v3"), Smaller, warn, []string{"sku_name"}},

		"one copy of two goes":          {files{aws: strings.Replace(table, "= 1", "= 2", 1)}, files{aws: table}, DataLoss, fail, []string{"aws_dynamodb_table.sessions[1] is no longer there"}},
		"one key of a for_each goes":    {files{aws: manyBuckets(`"a", "b"`)}, files{aws: manyBuckets(`"a"`)}, DataLoss, fail, []string{"aws_s3_bucket.many[b]"}},
		"a key that looks like a count": {files{aws: table}, files{aws: strings.Replace(table, "count        = 1", `for_each     = toset(["0"])`, 1)}, DataLoss, fail, []string{"sessions[0] is no longer there"}},
		"only one of two moved": {files{aws: strings.Replace(table, "= 1", "= 2", 1)}, files{aws: strings.Replace(table, "count        = 1", `for_each     = toset(["a", "b"])`, 1) + "moved {\n  from = aws_dynamodb_table.sessions[0]\n  to   = aws_dynamodb_table.sessions[\"a\"]\n}\n"},
			DataLoss, fail, []string{"aws_dynamodb_table.sessions[1]"}},
		"one key of a module goes": {with(files{aws: "module \"db\" {\n  source   = \"./db\"\n  for_each = toset([\"eu\", \"us\"])\n}\n", "infra/aws/db/main.tf": table}),
			files{aws: "module \"db\" {\n  source   = \"./db\"\n  for_each = toset([\"eu\"])\n}\n"}, DataLoss, fail, []string{"module.db[us]"}},
		"a count nobody can read":                   {files{aws: strings.Replace(table, "= 1", "= var.on ? 1 : 0", 1)}, files{aws: strings.Replace(table, "= 1", "= var.on ? 0 : 1", 1)}, NotChecked, warn, []string{"How many of aws_dynamodb_table.sessions"}},
		"gone, and maybe never there":               {files{aws: strings.Replace(table, "= 1", "= var.on ? 1 : 0", 1)}, files{aws: "# nothing\n"}, NotChecked, warn, []string{"whether there was one could not be read"}},
		"an override switches it off":               {all, files{"infra/aws/override.tf": "resource \"aws_db_instance\" \"main\" {\n  deletion_protection = false\n}\n"}, Protection, fail, []string{"deletion_protection of aws_db_instance.main"}},
		"an override of a module":                   {with(all, files{"infra/aws/override.tf": "# nothing\n"}), files{"infra/aws/override.tf": "module \"x\" {\n  size = 1\n}\n"}, NotChecked, warn, []string{"infra/aws/override.tf"}},
		"another secret in the file":                {with(all, one(aws, "= var.db_password", `= "hunter22-Winter"`)), one(aws, "= var.db_password", `= "hunter22-Summer"`), Secret, fail, []string{"password in aws_db_instance.main"}},
		"values in JSON":                            {all, files{"infra/aws/prod.tfvars.json": "{}\n"}, NotChecked, warn, []string{"infra/aws/prod.tfvars.json"}},
		"Terraform in JSON":                         {all, files{"infra/aws/more.tf.json": "{}\n"}, NotChecked, warn, []string{"infra/aws/more.tf.json"}},
		"values nobody can place":                   {all, files{"values/prod.tfvars": "a = 1\n"}, NotChecked, warn, []string{"values/prod.tfvars"}},
		"a module nobody calls":                     {files{"modules/db/main.tf": table, aws: "# nothing\n"}, files{"modules/db/main.tf": strings.Replace(table, `= "id"`, `= "user"`, 1)}, DataLoss, fail, []string{"hash_key"}},
		"every port, by naming none":                {files{google: openFirewall("")}, files{google: openFirewall("  allow {\n    protocol = \"tcp\"\n  }\n")}, Open, fail, []string{"google_compute_firewall.web"}},
		"a public policy as JSON text":              {files{aws: jsonPolicy(`{"AWS": "arn:aws:iam::1:role/shop"}`, "s3:GetObject")}, files{aws: jsonPolicy(`"*"`, "s3:GetObject")}, Open, fail, []string{"aws_s3_bucket_policy.uploads"}},
		"a policy for nobody knows whom":            {files{aws: jsonPolicy(`{"AWS": "arn:aws:iam::1:role/shop"}`, "s3:GetObject")}, files{aws: jsonPolicy(`"${var.who}"`, "s3:GetObject")}, NotChecked, warn, []string{"policy.Statement.Principal"}},
		"a policy from another file":                {all, files{aws: strings.Replace(all[aws], policyBlock(t, all[aws]), "resource \"aws_s3_bucket_policy\" \"uploads\" {\n  policy = file(\"p.json\")\n}\n", 1)}, NotChecked, warn, []string{"Who can reach aws_s3_bucket_policy.uploads"}},
		"memory nobody can read":                    {all, one(aws, "= var.web_memory", "= floor(var.web_memory / 2)"), NotChecked, warn, []string{"memory of aws_ecs_task_definition.web"}},
		"protection nobody can read":                {all, one(aws, "deletion_protection     = true", "deletion_protection     = var.protect"), NotChecked, warn, []string{"deletion_protection of aws_db_instance.main"}},
		"a public policy for any address":           {files{aws: publicDocument("aws:SourceIp", "0.0.0.0/0", "arn:aws:iam::1:root")}, files{aws: publicDocument("aws:SourceIp", "0.0.0.0/0", "*")}, NotChecked, warn, []string{"with a condition that may let everybody in"}},
		"a public policy for half of all addresses": {files{aws: publicDocument("aws:SourceIp", "0.0.0.0/1", "arn:aws:iam::1:root")}, files{aws: publicDocument("aws:SourceIp", "0.0.0.0/1", "*")}, NotChecked, warn, []string{"with a condition that may let everybody in"}},
		"a condition nobody can read":               {files{aws: publicDocument("aws:SourceIp", "${var.office}", "arn:aws:iam::1:root")}, files{aws: publicDocument("aws:SourceIp", "${var.office}", "*")}, NotChecked, warn, []string{"with a condition that may let everybody in"}},
		"a condition for any organisation":          {all, one(aws, policy, "Principal = \"*\"\n      Condition = { StringLike = { \"aws:PrincipalOrgID\" = \"o-*\" } }"), NotChecked, warn, []string{"with a condition that may let everybody in"}},
		"a condition that limits nobody":            {all, one(aws, policy, "Principal = \"*\"\n      Condition = { Bool = { \"aws:SecureTransport\" = \"true\" } }"), NotChecked, warn, []string{"with a condition that may let everybody in"}},
		"a condition anybody can meet":              {all, one(aws, policy, "Principal = \"*\"\n      Condition = { StringEquals = { \"aws:UserAgent\" = \"123456789012\" } }"), NotChecked, warn, []string{"with a condition that may let everybody in"}},
		"a condition that turns it round":           {all, one(aws, policy, "Principal = \"*\"\n      Condition = { StringNotEquals = { \"aws:SourceVpce\" = \"vpce-1\" } }"), NotChecked, warn, []string{"with a condition that may let everybody in"}},
		"moved onto one that moves on": {files{aws: oneTable("a") + oneTable("b")}, files{aws: oneTable("b") + oneTable("c") +
			"moved {\n  from = aws_dynamodb_table.b\n  to   = aws_dynamodb_table.c\n}\nmoved {\n  from = aws_dynamodb_table.a\n  to   = aws_dynamodb_table.b\n}\n"},
			DataLoss, fail, []string{"aws_dynamodb_table.a has a moved block to aws_dynamodb_table.b, but aws_dynamodb_table.b was there already"}},
		"moved onto one that is there":       {files{aws: oneTable("a") + oneTable("b")}, files{aws: oneTable("b") + "moved {\n  from = aws_dynamodb_table.a\n  to   = aws_dynamodb_table.b\n}\n"}, DataLoss, fail, []string{"aws_dynamodb_table.b was there already"}},
		"a key moved onto one that is there": {files{aws: manyBuckets(`"a", "b"`)}, files{aws: manyBuckets(`"a"`) + "moved {\n  from = aws_s3_bucket.many[\"b\"]\n  to   = aws_s3_bucket.many[\"a\"]\n}\n"}, DataLoss, fail, []string{"aws_s3_bucket.many[b]"}},
		"a key moved to nowhere":             {files{aws: manyBuckets(`"a", "b"`)}, files{aws: manyBuckets(`"a"`) + "moved {\n  from = aws_s3_bucket.many[\"b\"]\n  to   = aws_s3_bucket.many[\"c\"]\n}\n"}, DataLoss, fail, []string{"aws_s3_bucket.many[b]"}},
		"a value nobody can read":            {all, one(aws, `engine                  = "postgres"`, `engine                  = lookup(local.engines, "main")`), NotChecked, warn, []string{"engine of aws_db_instance.main"}},
		"values one place finds in its folder": {with(files{"infra/main.tf": "variable \"safe\" {}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "infra/env/prod/terraform.tfvars": "safe = true\n"}),
			files{"infra/env/prod/terraform.tfvars": "safe = false\n"}, Protection, fail, []string{"deletion_protection of aws_db_instance.a"}},
		"new values Terraform finds by itself": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n"},
			files{"infra/terraform.tfvars": "safe = false\n"}, Protection, warn, []string{"deletion_protection of aws_db_instance.a"}},
		"a default beside new values": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n"},
			files{"infra/main.tf": strings.Replace("variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "true", "false", 1), "infra/prod.tfvars": "safe = true\n"}, Protection, warn, []string{"deletion_protection of aws_db_instance.a"}},
		"a default beside new values for staging": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n"},
			files{"infra/main.tf": strings.Replace("variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "true", "false", 1), "infra/staging.tfvars": "safe = true\n"}, Protection, fail, []string{"deletion_protection of aws_db_instance.a"}},
		"a setting written out beside new values": {files{"infra/main.tf": strings.Replace("variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "var.safe", "true", 1)},
			files{"infra/main.tf": strings.Replace("variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "var.safe", "false", 1), "infra/prod.tfvars": "safe = true\n"}, Protection, fail, []string{"deletion_protection of aws_db_instance.a"}},
		"an address written out beside new values": {files{"infra/main.tf": openTo(`"10.0.0.0/8"`, "5432", "")},
			files{"infra/main.tf": openTo(`"0.0.0.0/0"`, "5432", ""), "infra/prod.tfvars": "a = 1\n"}, Open, fail, []string{"port 5432"}},
		"an address written out beside values Terraform finds": {files{"infra/main.tf": openTo(`"10.0.0.0/8"`, "5432", "  security_group_id = var.group\n")},
			files{"infra/main.tf": openTo(`"0.0.0.0/0"`, "5432", "  security_group_id = var.group\n"), "infra/terraform.tfvars": "a = 1\n"}, Open, fail, []string{"port 5432"}},
		"an address from new values": {files{"infra/main.tf": "variable \"who\" {\n  default = \"10.0.0.0/8\"\n}\n" + openTo("var.who", "5432", "")},
			files{"infra/terraform.tfvars": "who = \"0.0.0.0/0\"\n"}, Open, warn, []string{"port 5432"}},
		"a list from new values": {files{"infra/main.tf": strings.Replace(loop("var.more"), "variable \"more\" {}", "variable \"more\" {\n  default = [{ from = \"10.0.0.0/8\" }]\n}", 1)},
			files{"infra/terraform.tfvars": "more = [{ from = \"0.0.0.0/0\" }]\n"}, Open, warn, []string{"port 5432"}},
		"a value written out for a module": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nmodule \"m\" {\n  source = \"../modules/m\"\n  safe   = true\n}\n", "modules/m/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n"},
			files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nmodule \"m\" {\n  source = \"../modules/m\"\n  safe   = false\n}\n", "infra/terraform.tfvars": "a = 1\n"}, Protection, fail, []string{"deletion_protection of module.m.aws_db_instance.a"}},
		"a new value for a module": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nmodule \"m\" {\n  source = \"../modules/m\"\n  safe   = var.safe\n}\n", "modules/m/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n"},
			files{"infra/terraform.tfvars": "safe = false\n"}, Protection, warn, []string{"deletion_protection of module.m.aws_db_instance.a"}},
		"a database gone beside new values": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n"},
			files{"infra/main.tf": "variable \"safe\" {}\n", "infra/prod.tfvars": "safe = true\n"}, DataLoss, fail, []string{"aws_db_instance.a is no longer in the files"}},
		"new values beside known ones": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "infra/terraform.tfvars": "safe = true\n"},
			files{"infra/terraform.tfvars": "safe = false\n", "infra/prod.tfvars": "a = 1\n"}, Protection, fail, []string{"deletion_protection of aws_db_instance.a"}},
		"a values file with a new name": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "infra/prod.tfvars": "safe = true\n"},
			files{"infra/main.tf": strings.Replace("variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "var.safe", "false", 1), "infra/prod.tfvars": "", "infra/live.tfvars": "safe = true\n"}, Protection, fail, []string{"deletion_protection of aws_db_instance.a"}},
		"a values file with a new name and content": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "infra/prod.tfvars": "safe = true\n"},
			files{"infra/prod.tfvars": "", "infra/live.tfvars": "safe = false\n"}, NotChecked, warn, []string{"infra/live.tfvars is new and infra/prod.tfvars is gone"}},
		"a values file that needs to be named now": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "infra/terraform.tfvars": "safe = true\n"},
			files{"infra/terraform.tfvars": "", "infra/prod.tfvars": "safe = false\n"}, NotChecked, warn, []string{"infra/prod.tfvars is new and infra/terraform.tfvars is gone"}},
		"a values file Terraform finds now": {files{"infra/main.tf": strings.Replace("variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "true", "false", 1), "infra/prod.tfvars": "safe = true\n"},
			files{"infra/main.tf": strings.Replace(strings.Replace("variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "true", "false", 1), "var.safe", "false", 1), "infra/prod.tfvars": "", "infra/terraform.tfvars": "safe = true\n"}, Protection, fail, []string{"deletion_protection of aws_db_instance.a"}},
		"values files nobody can pair": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "infra/prod.tfvars": "safe = true\n", "infra/live.tfvars": "safe = true\n"},
			files{"infra/prod.tfvars": "", "infra/live.tfvars": "", "infra/eu.tfvars": "safe = false\n"}, NotChecked, warn, []string{"infra/eu.tfvars is new and infra/live.tfvars, infra/prod.tfvars is gone"}},
		"values for another kind of place": {files{"infra/main.tf": "variable \"safe\" {\n  default = true\n}\nresource \"aws_db_instance\" \"a\" {\n  deletion_protection = var.safe\n}\n", "infra/staging.tfvars": "safe = true\n"},
			files{"infra/staging.tfvars": "", "infra/prod.tfvars": "safe = false\n"}, NotChecked, warn, []string{"infra/prod.tfvars is new and infra/staging.tfvars is gone"}},
		"a policy for a bucket nobody names": {all, files{"infra/aws/site.tf": "variable \"site\" {}\nresource \"aws_s3_bucket\" \"site\" {\n  bucket = \"shop-site\"\n}\nresource \"aws_s3_bucket_policy\" \"site\" {\n  bucket = var.site\n  policy = jsonencode({\n    Statement = [{ Effect = \"Allow\", Principal = \"*\", Action = \"s3:GetObject\", Resource = \"${var.site}/*\" }]\n  })\n}\n"},
			NotChecked, warn, []string{"opens a bucket to everybody, and we could not tell which bucket"}},
		"a new website on Google": {all, files{"infra/google/site.tf": "resource \"google_storage_bucket\" \"site\" {\n  name = \"shop-site\"\n}\ndata \"google_iam_policy\" \"site\" {\n  binding {\n    role    = \"roles/storage.objectViewer\"\n    members = [\"allUsers\"]\n  }\n}\nresource \"google_storage_bucket_iam_policy\" \"site\" {\n  bucket      = google_storage_bucket.site.name\n  policy_data = data.google_iam_policy.site.policy_data\n}\n"},
			NotChecked, warn, []string{"we could not tell which bucket"}},
		"an old policy for a bucket nobody names": {files{aws: strings.Replace("resource \"aws_s3_bucket_policy\" \"site\" {\n  bucket = module.site.id\n  policy = jsonencode({\n    Statement = [{ Effect = \"Allow\", Principal = \"*\", Action = \"s3:GetObject\", Resource = \"*\" }]\n  })\n}\n", "\"*\", Action", "{ AWS = \"arn:aws:iam::1:root\" }, Action", 1)}, files{aws: "resource \"aws_s3_bucket_policy\" \"site\" {\n  bucket = module.site.id\n  policy = jsonencode({\n    Statement = [{ Effect = \"Allow\", Principal = \"*\", Action = \"s3:GetObject\", Resource = \"*\" }]\n  })\n}\n"}, Open, fail, []string{"aws_s3_bucket_policy.site"}},
		"a new policy for an old module":          {files{aws: "module \"site\" {\n  source = \"terraform-aws-modules/s3-bucket/aws\"\n}\n"}, files{aws: "module \"site\" {\n  source = \"terraform-aws-modules/s3-bucket/aws\"\n}\n" + "resource \"aws_s3_bucket_policy\" \"site\" {\n  bucket = module.site.id\n  policy = jsonencode({\n    Statement = [{ Effect = \"Allow\", Principal = \"*\", Action = \"s3:GetObject\", Resource = \"*\" }]\n  })\n}\n"}, Open, fail, []string{"aws_s3_bucket_policy.site"}},
		"a new policy for a new module":           {files{aws: "# nothing\n"}, files{aws: "module \"site\" {\n  source = \"terraform-aws-modules/s3-bucket/aws\"\n}\n" + "resource \"aws_s3_bucket_policy\" \"site\" {\n  bucket = module.site.id\n  policy = jsonencode({\n    Statement = [{ Effect = \"Allow\", Principal = \"*\", Action = \"s3:GetObject\", Resource = \"*\" }]\n  })\n}\n"}, Open, warn, []string{"aws_s3_bucket_policy.site"}},
		"into a module nobody can read": {files{aws: oneTable("a")}, files{aws: "module \"site\" {\n  source = \"terraform-aws-modules/s3-bucket/aws\"\n}\n" + moved("aws_dynamodb_table.a", "module.site.aws_dynamodb_table.this")},
			NotChecked, warn, []string{"aws_dynamodb_table.a goes into a module that could not be read"}},
		"one key into a module nobody can read": {files{aws: manyBuckets(`"a", "b"`)}, files{aws: manyBuckets(`"a"`) + "module \"site\" {\n  source = \"terraform-aws-modules/s3-bucket/aws\"\n}\n" + moved(`aws_s3_bucket.many["b"]`, "module.site.aws_s3_bucket.this")},
			NotChecked, warn, []string{"A part of aws_s3_bucket.many goes into a module"}},
		"a folder with one file in common": {files{"infra/google/main.tf": oneTable("a"), "infra/google/more.tf": "locals {}\n", "infra/google/versions.tf": "terraform {}\n"},
			files{"infra/google/main.tf": "", "infra/google/more.tf": "", "infra/google/versions.tf": "", "infra/b/main.tf": oneTable("b"), "infra/b/versions.tf": "terraform {}\n"},
			DataLoss, warn, []string{"infra/google is gone, and a table was set up there"}},
		"a value of one entry":          {files{aws: databases("db.r6g.large", "")}, files{aws: databases("db.t4g.micro", "")}, NotChecked, warn, []string{"instance_class of aws_db_instance.shop"}},
		"a list opens a database":       {files{aws: loop(`[{ from = "10.0.0.0/8" }]`)}, files{aws: loop(`[{ from = "10.0.0.0/8" }, { from = "0.0.0.0/0" }]`)}, Open, fail, []string{"port 5432"}},
		"a list nobody can read":        {files{aws: loop("concat(var.more, [])")}, files{aws: loop(`concat(var.more, ["0.0.0.0/0"])`)}, NotChecked, warn, []string{"Who can reach aws_security_group.db"}},
		"another version of a module":   {files{aws: module}, files{aws: strings.NewReplacer("6.1.0", "7.0.0", "100", "200").Replace(module)}, NotChecked, warn, []string{"What module.db is given changes"}},
		"a new rule for a variable":     {all, files{"infra/aws/rule.tf": openTo("var.office", "5432", "")}, NotChecked, warn, []string{"aws_vpc_security_group_ingress_rule.db is a new network rule"}},
		"a new rule for a hidden port":  {all, files{"infra/aws/rule.tf": openTo(`"0.0.0.0/0"`, "var.port", "")}, NotChecked, warn, []string{"aws_vpc_security_group_ingress_rule.db is a new network rule"}},
		"one more address in a rule":    {files{aws: openTo("each.value", "5432", "  for_each = { a = \"10.0.0.0/8\" }\n")}, files{aws: openTo("each.value", "5432", "  for_each = { a = \"10.0.0.0/8\", b = \"0.0.0.0/0\" }\n")}, NotChecked, warn, []string{"whom it lets in could not be read"}},
		"a new database rule on Azure":  {all, files{"infra/azure/rule.tf": "resource \"azurerm_postgresql_flexible_server_firewall_rule\" \"x\" {\n  start_ip_address = var.from\n  end_ip_address   = var.to\n}\n"}, NotChecked, warn, []string{"firewall_rule.x is a new network rule"}},
		"a password in SSM":             {all, files{"infra/aws/ssm.tf": "resource \"aws_ssm_parameter\" \"key\" {\n  type  = \"SecureString\"\n  value = \"hunter22-Winter\"\n}\n"}, Secret, fail, []string{"value in aws_ssm_parameter.key"}},
		"a variable something else has": {with(all, files{"deploy/worker.yaml": strings.NewReplacer("name: web", "name: worker").Replace(all[kube][:strings.Index(all[kube], "---")])}), one(kube, kubeEnv, ""), StopsApp, warn, []string{"Deployment/web no longer gets DATABASE_HOST"}},
		"a port and another image":      {all, one(kube, "targetPort: 3000", "targetPort: 8081", "example/web:1.2.0", "example/gateway:1.2.0"), StopsApp, warn, []string{"from 3000 to 8081"}},
		"a port and a newer image":      {all, one(kube, "targetPort: 3000", "targetPort: 8081", "example/web:1.2.0", "example/web:1.3.0"), StopsApp, fail, []string{"from 3000 to 8081"}},
		"a new website beside an old bucket": {all, files{"infra/aws/site.tf": "resource \"aws_s3_bucket\" \"site\" {\n  bucket = \"shop-site\"\n}\nresource \"aws_s3_bucket_policy\" \"site\" {\n  bucket = aws_s3_bucket.site.id\n  policy = jsonencode({\n    Statement = [{ Effect = \"Allow\", Principal = \"*\", Action = \"s3:GetObject\", Resource = \"arn:aws:s3:::shop-site/*\" }]\n  })\n}\n"},
			Open, warn, []string{"aws_s3_bucket_policy.site"}},
		"an old bucket opened beside a new one": {all, with(one(aws, policy, everyone), files{"infra/aws/site.tf": "resource \"aws_s3_bucket\" \"site\" {\n  bucket = \"shop-site\"\n}\n"}), Open, fail, []string{"aws_s3_bucket_policy.uploads"}},
		"brackets without end":                  {all, files{"infra/aws/more.tf": "locals {\n  a = " + strings.Repeat("[", 500) + strings.Repeat("]", 500) + "\n}\n"}, NotChecked, warn, []string{"infra/aws/more.tf"}},
		"a file nobody can read":                {all, files{"infra/aws/more.tf": "resource \"aws_db_instance\" {{{\n"}, NotChecked, warn, []string{"infra/aws/more.tf"}},
		"a module nobody can read is removed": {with(all, files{"infra/aws/db.tf": "module \"db\" {\n  source = \"terraform-aws-modules/rds/aws\"\n}\n"}),
			files{"infra/aws/db.tf": "# nothing\n"}, NotChecked, warn, []string{"module.db"}},
	} {
		t.Run(name, func(t *testing.T) {
			p := change(t, c.before, c.edits)
			found, _ := p.check()
			require.Len(t, found, 1, "%+v", found)
			f := found[0]
			require.Equal(t, string(c.rule), f.Rule)
			require.Equal(t, c.level, f.Level)
			require.Equal(t, c.rule == NotChecked, f.NotChecked)
			for _, words := range c.says {
				require.Contains(t, f.Title+" "+f.Detail+" "+f.Fix, words)
			}
			require.NotContains(t, f.Title+f.Detail+f.Fix, "hunter22")
			require.NotContains(t, f.Title+f.Detail+f.Fix, "--")
			require.Regexp(t, `^(infra|deploy|modules)/.*:\d+|^infra/google$|^(infra|values)/.*\.(tf|tfvars|json)$`, f.Where)
		})
	}
}

// TestADatabaseInsideAModuleIsSeen: the module's own settings change, and only its
// caller says which values it gets.
func TestADatabaseInsideAModuleIsSeen(t *testing.T) {
	call := "module \"db\" {\n  source  = \"../modules/db\"\n  protect = true\n  class   = \"db.r6g.large\"\n}\n"
	before := files{"infra/live/main.tf": call,
		"infra/modules/db/main.tf": "variable \"protect\" {}\nvariable \"class\" {}\n\nresource \"aws_db_instance\" \"this\" {\n  engine              = \"postgres\"\n  deletion_protection = var.protect\n  instance_class      = var.class\n}\n"}
	found, _ := change(t, before, files{"infra/live/main.tf": strings.Replace(call, "true", "false", 1)}).check()
	require.Len(t, found, 1)
	require.Equal(t, string(Protection), found[0].Rule)
	require.Contains(t, found[0].Detail, "module.db.aws_db_instance.this")

	found, _ = change(t, before, files{"infra/live/main.tf": "# nothing\n"}).check()
	require.Len(t, found, 1)
	require.Equal(t, string(DataLoss), found[0].Rule)
}

// TestOnlyProductionFails: the same change by name of folder, of variable file and
// of namespace is a warning where it is not production.
func TestOnlyProductionFails(t *testing.T) {
	db := "variable \"protect\" {\n  default = true\n}\n\nresource \"aws_db_instance\" \"main\" {\n  engine              = \"postgres\"\n  deletion_protection = var.protect\n}\n"
	off := strings.Replace(db, "var.protect", "false", 1)
	for name, c := range map[string]struct {
		before, edits files
		level         report.Level
	}{
		"a production folder":   {files{"infra/production/main.tf": db}, files{"infra/production/main.tf": off}, report.LevelFail},
		"a staging folder":      {files{"infra/staging/main.tf": db}, files{"infra/staging/main.tf": off}, report.LevelWarn},
		"values for production": {files{"infra/main.tf": db, "infra/prod.tfvars": "protect = true\n"}, files{"infra/prod.tfvars": "protect = false\n"}, report.LevelFail},
		"values for staging":    {files{"infra/main.tf": db, "infra/staging.tfvars": "protect = true\n"}, files{"infra/staging.tfvars": "protect = false\n"}, report.LevelWarn},
	} {
		t.Run(name, func(t *testing.T) {
			found, _ := change(t, c.before, c.edits).check()
			require.Len(t, found, 1)
			require.Equal(t, c.level, found[0].Level)
			require.Equal(t, c.level == report.LevelWarn, strings.Contains(found[0].Detail, "not production"))
		})
	}
}

// TestAnIntendedChange: the comment excuses one kind of finding about one resource
// in one place, and only in the change that adds it.
func TestAnIntendedChange(t *testing.T) {
	all := setup(t)
	table := block(t, all[aws], `resource "aws_dynamodb_table" "sessions"`)
	without := strings.Replace(all[aws], table, "", 1)
	const line = "# antifailure: intended data_loss aws_dynamodb_table.sessions\n"
	level := func(before, edits files) report.Level {
		found, _ := change(t, before, edits).check()
		require.Len(t, found, 1)
		return found[0].Level
	}

	found, _ := change(t, all, files{aws: without}).check()
	require.Len(t, found, 1)
	require.Contains(t, found[0].Fix, "add this line to a setup file in infra/aws in the same change.")
	require.Equal(t, strings.TrimSpace(line), found[0].FixLine)
	found, _ = change(t, all, files{aws: without + line}).check()
	require.Len(t, found, 1)
	require.Equal(t, string(Intended), found[0].Rule)
	require.Equal(t, report.LevelWarn, found[0].Level)

	require.Equal(t, report.LevelFail, level(all, files{aws: without + "# antifailure: intended data_loss aws_s3_bucket.uploads\n"}), "another resource")
	require.Equal(t, report.LevelFail, level(all, files{aws: without + "# antifailure: intended protection_off aws_dynamodb_table.sessions\n"}), "another kind")
	require.Equal(t, report.LevelFail, level(all, files{aws: without, "infra/google/more.tf": line}), "another place")
	require.Equal(t, report.LevelFail, level(with(all, files{aws: all[aws] + line}), files{aws: without + line}), "an older change")
	require.Equal(t, report.LevelFail, level(files{"infra/a/main.tf": table + line, "infra/a/versions.tf": "terraform {}\n"},
		files{"infra/a/main.tf": "", "infra/a/versions.tf": "", "live/a/main.tf": line, "live/a/versions.tf": "terraform {}\n"}), "an older change, in a folder that moves")

	// Two places share a module, and only one of them means it.
	call := "module \"m\" {\n  source = \"../m\"\n}\n"
	both := files{"infra/eu/main.tf": call, "infra/us/main.tf": call, "infra/m/main.tf": table}
	mine := "# antifailure: intended data_loss module.m.aws_dynamodb_table.sessions\n"
	require.Equal(t, report.LevelFail, level(both, files{"infra/m/main.tf": "# nothing\n", "infra/eu/main.tf": call + mine}))
	require.Equal(t, report.LevelWarn, level(both, files{"infra/m/main.tf": "# nothing\n", "infra/eu/main.tf": call + mine, "infra/us/main.tf": call + mine}))
}

func TestTheProjectSetsTheLevel(t *testing.T) {
	all := setup(t)
	p := change(t, all, swap(t, all, aws, "deletion_protection     = true", "deletion_protection     = false"))
	level := func(l report.Level) func(*Options) {
		return func(o *Options) { o.Policy.Security = map[report.PolicyKey]report.Level{Protection: l} }
	}
	found, _ := p.check(level(report.LevelIgnore))
	require.Empty(t, found)
	found, _ = p.check(level(report.LevelWarn))
	require.Equal(t, report.LevelWarn, found[0].Level)
}

// TestFormatsNobodyReadsAreNamed: silence would read as "looked at, and fine".
func TestFormatsNobodyReadsAreNamed(t *testing.T) {
	found, notes := change(t, files{"chart/Chart.yaml": "name: web\n", "chart/templates/web.yaml": "a: 1\n", "main.bicep": "a\n"},
		files{"chart/templates/web.yaml": "a: 2\n", "main.bicep": "b\n"}).check()
	require.Empty(t, found)
	require.Len(t, notes, 1)
	require.Contains(t, notes[0], "chart/templates/web.yaml, main.bicep")

	const template = "AWSTemplateFormatVersion: \"2010-09-09\"\n"
	for _, name := range []string{"stack.yaml", "stack.json", "infra/compose.yaml", "docker-compose.prod.yml"} {
		body := template
		if strings.Contains(name, "compose") {
			body = "services: {}\n"
		}
		after := body + "a: 1\n"
		if strings.HasSuffix(name, ".json") {
			body = "{\n  \"AWSTemplateFormatVersion\": \"2010-09-09\"\n}\n"
			after = strings.Replace(body, "\n}", ",\n  \"Resources\": {}\n}", 1)
		}
		p := change(t, files{name: body}, files{name: after})
		for _, onDisk := range []bool{false, true} {
			found, notes = p.check(func(o *Options) { o.OnDisk = onDisk })
			require.Empty(t, found, name)
			require.Len(t, notes, 1, name)
			require.Contains(t, notes[0], name+". ")
		}
	}
}

// TestTheLookOfAFileHidesNothing: Kubernetes is read under any file name and with any
// text in it. What looks like another format is named as well.
func TestTheLookOfAFileHidesNothing(t *testing.T) {
	const claim = "apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata:\n  name: orders\nspec:\n  accessModes: [ReadWriteOnce]\n"
	const inside = "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\ndata:\n  stack: |\n    AWSTemplateFormatVersion: 1\n"
	for name, c := range map[string]struct {
		file, extra string
		notes       int
	}{
		"a template as text": {"deploy/store.yaml", inside, 0},
		"a word in a remark": {"deploy/store.yaml", "# AWSTemplateFormatVersion: 1\n", 0},
		"a name":             {"deploy/cloudformation-store.yaml", "", 1},
		"both in one file":   {"deploy/store.yaml", "---\nAWSTemplateFormatVersion: 1\n", 1},
	} {
		t.Run(name, func(t *testing.T) {
			for _, onDisk := range []bool{false, true} {
				found, notes := change(t, files{c.file: claim + c.extra, "a.txt": "a\n"}, files{c.file: "# nothing\n" + c.extra}).check(func(o *Options) { o.OnDisk = onDisk })
				require.Len(t, found, 1)
				require.Equal(t, string(DataLoss), found[0].Rule)
				require.Len(t, notes, c.notes)
			}
		})
	}
	for _, name := range []string{"stack.json", "stack.template"} {
		_, notes := change(t, files{name: "{}\n"}, files{name: `{"Resources": {}, "AWSTemplateFormatVersion": "2010-09-09"}`}).check()
		require.Len(t, notes, 1, name)
		require.Contains(t, notes[0], name)
	}
	for _, body := range []string{"Transform: AWS::Serverless-2016-10-31\n", "Transform:\n  - AWS::LanguageExtensions\n"} {
		_, notes := change(t, files{"api.yaml": body}, files{"api.yaml": body + "a: 1\n"}).check()
		require.Len(t, notes, 1)
	}
}

// TestATemplateNotYetCommittedIsNamed: af test looks at the files on disk.
func TestATemplateNotYetCommittedIsNamed(t *testing.T) {
	p := change(t, files{"server.js": app}, files{})
	p.write(files{"stack.yaml": "AWSTemplateFormatVersion: \"2010-09-09\"\n"})
	found, notes := p.check(func(o *Options) { o.OnDisk = true })
	require.Empty(t, found)
	require.Len(t, notes, 1)
	require.Contains(t, notes[0], "stack.yaml. ")
}

// TestTheTopFolderIsAStackToo: many projects keep their Terraform beside the code.
func TestTheTopFolderIsAStackToo(t *testing.T) {
	found, _ := change(t, files{"database.tf": oneTable("orders"), "main.tf": "# nothing\n"}, files{"database.tf": ""}).check()
	require.Len(t, found, 1)
	require.Equal(t, string(DataLoss), found[0].Rule)
	require.Equal(t, report.LevelFail, found[0].Level)
	require.Contains(t, found[0].Fix, "a setup file in the main folder in")
}

// TestTheNewestCommitAlone: a workflow checks out one commit unless it is told to
// take more, and then there is nothing to compare with.
func TestTheNewestCommitAlone(t *testing.T) {
	p := change(t, files{"infra/main.tf": oneTable("a")}, files{"infra/main.tf": "# nothing\n"})
	dir := filepath.Join(t.TempDir(), "copy")
	p.git("clone", "-q", "--depth", "1", "file://"+p.dir, dir)
	_, err := Check(context.Background(), Options{Dir: dir, Note: func(string) {}, Base: func(context.Context) (string, error) { return p.base, nil }})
	require.ErrorContains(t, err, "Set fetch-depth: 0")
}

// TestWhatChangedIsReadFirst: when one run cannot read all, it reads what the change
// touches and names the rest.
func TestWhatChangedIsReadFirst(t *testing.T) {
	was := maxSpent
	defer func() { maxSpent = was }()
	maxSpent = 0
	found, _ := change(t, files{"infra/a/main.tf": oneTable("a"), "infra/b/main.tf": oneTable("b")}, files{"infra/b/main.tf": "# nothing\n"}).check()
	require.Len(t, found, 2)
	require.Equal(t, string(DataLoss), found[0].Rule)
	require.Equal(t, string(NotChecked), found[1].Rule)
	require.Contains(t, found[1].Detail, "more folders and variable files than one run reads")
}

// TestTooMuchForOneRunIsSaid: a limit that ends the work without a word would read as
// a clean result.
func TestTooMuchForOneRunIsSaid(t *testing.T) {
	pairs, searches, total := maxPairs, maxSearches, maxTotal
	defer func() { maxPairs, maxSearches, maxTotal = pairs, searches, total }()
	all := setup(t)

	maxPairs = 0
	found, _ := change(t, files{"infra/main.tf": oneTable("a") + oneTable("b")}, files{"infra/main.tf": oneTable("b")}).check()
	require.Len(t, found, 1)
	require.Contains(t, found[0].Detail, "more in the setup files than one run compares")

	maxPairs, maxSearches = pairs, 0
	found, _ = change(t, all, swap(t, all, kube, "path: /healthz", "path: /health")).check()
	require.True(t, slices.ContainsFunc(found, func(f report.Finding) bool {
		return f.NotChecked && strings.Contains(f.Detail, "than one run looks up in the code")
	}))

	maxSearches, maxTotal = searches, 10
	p := change(t, files{"infra/main.tf": "# a\n"}, files{"infra/main.tf": oneTable("a")})
	for _, onDisk := range []bool{false, true} {
		found, _ := p.check(func(o *Options) { o.OnDisk = onDisk })
		require.Len(t, found, 1)
		require.True(t, found[0].NotChecked)
		require.Contains(t, found[0].Detail, "too large for one run")
	}
}

// TestAModuleIsNamedInEveryFolder: the same name in two folders is two modules, and
// another finding about one does not stand for the rest of it.
func TestAModuleIsNamedInEveryFolder(t *testing.T) {
	newer := strings.Replace(module, "6.1.0", "7.0.0", 1)
	found, _ := change(t, files{"infra/a/main.tf": module, "infra/b/main.tf": module}, files{"infra/a/main.tf": newer, "infra/b/main.tf": newer}).check()
	require.Len(t, found, 2)
	for _, f := range found {
		require.Contains(t, f.Detail, "What module.db is given changes")
	}
}

// TestTheRestOfAMovedResourceIsCompared: one key goes into a module nobody can read,
// and another one is gone.
func TestTheRestOfAMovedResourceIsCompared(t *testing.T) {
	found, _ := change(t, files{aws: manyBuckets(`"a", "b", "c"`)}, files{aws: manyBuckets(`"a"`) + strings.Replace(module, "db", "site", 1) + moved(`aws_s3_bucket.many["b"]`, "module.site.aws_s3_bucket.this")}).check()
	require.Len(t, found, 2)
	require.Equal(t, string(DataLoss), found[0].Rule)
	require.Contains(t, found[0].Detail, "aws_s3_bucket.many[c]")
	require.True(t, found[1].NotChecked)
}

// TestALocalModuleBecomesOneFromARegistry: what was in it may be in the new one.
func TestALocalModuleBecomesOneFromARegistry(t *testing.T) {
	found, _ := change(t, files{aws: "module \"db\" {\n  source = \"./db\"\n}\n", "infra/aws/db/main.tf": oneTable("a")}, files{aws: module}).check()
	require.Len(t, found, 2)
	for _, f := range found {
		require.True(t, f.NotChecked, f.Title)
	}
}

// TestAPolicyThatNamesTwoBuckets: one old bucket is enough, wherever it stands.
func TestAPolicyThatNamesTwoBuckets(t *testing.T) {
	bucket := func(name string) string {
		return "resource \"aws_s3_bucket\" \"" + name + "\" {\n  bucket = \"shop-" + name + "\"\n}\n"
	}
	for _, c := range []struct {
		first, second string
		rule          report.PolicyKey
		level         report.Level
	}{
		{"old", "site", Open, report.LevelFail},
		{"old", "nobody_has_it", Open, report.LevelFail},
		{"site", "nobody_has_it", NotChecked, report.LevelWarn},
	} {
		opens := "resource \"aws_s3_bucket_policy\" \"site\" {\n  bucket = coalesce(aws_s3_bucket." + c.first + ".id, aws_s3_bucket." + c.second + ".id)\n  policy = jsonencode({\n" +
			"    Statement = [{ Effect = \"Allow\", Principal = \"*\", Action = \"s3:GetObject\", Resource = \"${aws_s3_bucket." + c.second + ".arn}/*\" }]\n  })\n}\n"
		p := change(t, files{aws: bucket("old")}, files{aws: bucket("old") + bucket("site") + opens})
		for range 30 {
			found, _ := p.check()
			require.Len(t, found, 1)
			require.Equal(t, string(c.rule), found[0].Rule, c.first+" "+c.second)
			require.Equal(t, c.level, found[0].Level)
		}
	}
}

// TestANewNameIsComparedTheSameWayEveryTime: two rules are gone and one is new.
func TestANewNameIsComparedTheSameWayEveryTime(t *testing.T) {
	rule := func(name, who string) string {
		return strings.Replace(openTo(who, "5432", ""), "\"db\"", "\""+name+"\"", 1)
	}
	p := change(t, files{"infra/main.tf": rule("a", `"0.0.0.0/0"`) + rule("b", `"10.0.0.0/8"`)}, files{"infra/main.tf": rule("c", `"0.0.0.0/0"`)})
	for range 30 {
		found, _ := p.check()
		require.Len(t, found, 1)
		require.Equal(t, report.LevelFail, found[0].Level)
	}
}

// TestAFileThatCanBeReadNow: nobody read the version before, so what is open or in
// plain text now is said, and nothing in it counts as new.
func TestAFileThatCanBeReadNow(t *testing.T) {
	const bucket = "resource \"aws_s3_bucket\" \"files\" {\n  bucket = \"shop-files\"\n  acl    = \"public-read\"\n}\n"
	secret := "resource \"aws_db_instance\" \"a\" {\n  password = \"hunter22-Winter\"\n}\n"
	long := "# " + strings.Repeat("x", maxFile) + "\n"
	link := change(t, files{"infra/other.tf": "# nothing\n"}, files{})
	require.NoError(t, os.Symlink("other.tf", filepath.Join(link.dir, "infra/main.tf")))
	link.git("add", "-A")
	link.git("commit", "-q", "-m", "a link")
	link.base = link.git("rev-parse", "HEAD")
	require.NoError(t, os.Remove(filepath.Join(link.dir, "infra/main.tf")))
	link.write(files{"infra/main.tf": bucket + secret})
	link.git("add", "-A")
	link.git("commit", "-q", "-m", "a file")
	for name, p := range map[string]project{
		"it was too large": change(t, files{"infra/main.tf": bucket + secret + long}, files{"infra/main.tf": bucket + secret}),
		"it was a link":    link,
		"to another file":  change(t, files{"infra/main.tf": bucket + secret + long}, files{"infra/main.tf": "# nothing\n", "infra/more.tf": bucket + secret}),
	} {
		t.Run(name, func(t *testing.T) {
			for _, onDisk := range []bool{false, true} {
				found, _ := p.check(func(o *Options) { o.OnDisk = onDisk })
				level := map[string]report.Level{}
				for _, f := range found {
					level[f.Rule] = f.Level
				}
				require.Equal(t, map[string]report.Level{string(Open): report.LevelFail, string(Secret): report.LevelFail, string(NotChecked): report.LevelWarn}, level)
			}
		})
	}
}

// TestWhatNobodyLookedAtIsInPlainSight: the report has a folded part, and a run of
// which a part was not looked at must not read as one that is fine.
func TestWhatNobodyLookedAtIsInPlainSight(t *testing.T) {
	total := maxTotal
	defer func() { maxTotal = total }()
	read := func(found []report.Finding, notes []string) (above, all string) {
		all = report.Run{NothingToCheck: "nothing here needs the app", Findings: found, Notes: notes}.Markdown()
		above, _, _ = strings.Cut(all, "<details>")
		return above, all
	}
	_, fine := read(nil, nil)
	require.Contains(t, fine, "Ready to merge")

	// More warnings than are shown must not push it out.
	var many strings.Builder
	for i := range 2 * maxFindings {
		fmt.Fprintf(&many, "resource \"aws_db_instance\" \"a%d\" {\n  instance_class = \"db.r6g.large\"\n}\n", i)
	}
	opens := "variable \"site\" {}\nresource \"aws_s3_bucket_policy\" \"site\" {\n  bucket = var.site\n  policy = jsonencode({\n    Statement = [{ Effect = \"Allow\", Principal = \"*\", Action = \"s3:GetObject\", Resource = \"${var.site}/*\" }]\n  })\n}\n"
	above, all := read(change(t, files{"infra/main.tf": many.String()}, files{"infra/main.tf": strings.ReplaceAll(many.String(), "r6g", "t4g"), "infra/site.tf": opens}).check())
	require.Contains(t, above, "This opens a bucket to everybody, and we could not tell which bucket")
	require.NotContains(t, all, "Ready to merge")

	// A change that is padded, and deletes a table.
	p := change(t, files{"infra/main.tf": oneTable("a")}, files{"infra/main.tf": "# nothing\n", "infra/more.tf": "# " + strings.Repeat("x", 1000) + "\n"})
	maxTotal = 500
	above, all = read(p.check())
	require.Contains(t, above, "The setup files are too large for one run")
	require.Contains(t, above, "Could not be checked")
	require.NotContains(t, all, "Ready to merge")
	require.NotContains(t, strings.ToLower(all), "passed")
}

// TestAFileThatGrowsTooLarge deletes nothing. Nobody read it, and that is all.
func TestAFileThatGrowsTooLarge(t *testing.T) {
	found, _ := change(t, files{"infra/main.tf": oneTable("a")}, files{"infra/main.tf": oneTable("a") + "# " + strings.Repeat("x", maxFile) + "\n"}).check()
	require.Len(t, found, 1)
	require.True(t, found[0].NotChecked)
}

// TestAChartHidesOnlyItsOwnFiles: a Chart.yaml beside them does not make other setup
// files a part of the chart, and a chart this change adds hides nothing.
func TestAChartHidesOnlyItsOwnFiles(t *testing.T) {
	all := setup(t)
	bad := swap(t, all, kube, "targetPort: 3000", "targetPort: 8080")
	for name, before := range map[string]files{
		"at the root":   with(all, files{"Chart.yaml": "name: web\n"}),
		"in the folder": with(all, files{"deploy/Chart.yaml": "name: web\n"}),
	} {
		found, notes := change(t, before, with(bad, swap(t, all, aws, "backup_retention_period = 7", "backup_retention_period = 0"))).check()
		require.Len(t, found, 2, name)
		require.Empty(t, notes)
	}
	in := func(body string) files { return files{"k/templates/app.yaml": body, "server.js": app} }
	found, _ := change(t, in(all[kube]), with(in(bad[kube]), files{"k/Chart.yaml": "name: k\n", "Dockerfile": all["Dockerfile"]})).check()
	require.Len(t, found, 1)
	require.Equal(t, string(StopsApp), found[0].Rule)
}

// TestAFileTooLargeIsNamed: the reader refuses it, and that must be said.
func TestAFileTooLargeIsNamed(t *testing.T) {
	big := "resource \"aws_db_instance\" \"x\" {\n  publicly_accessible = true\n}\n# " + strings.Repeat("x", maxFile+1) + "\n"
	p := change(t, files{"infra/main.tf": "# nothing\n"}, files{"infra/big.tf": big})
	for _, onDisk := range []bool{false, true} {
		found, _ := p.check(func(o *Options) { o.OnDisk = onDisk })
		require.Len(t, found, 1)
		require.Contains(t, found[0].Detail, "infra/big.tf")
		require.True(t, found[0].NotChecked)
	}
}

// TestTooMuchToWorkOutIsNamed: a few lines that name each other ask for more work
// than there is time.
func TestTooMuchToWorkOutIsNamed(t *testing.T) {
	const twice, list = "  a%d = \"${local.a%d}${local.a%d}\"\n", "  a%d = [local.a%d, local.a%d]\n"
	for name, c := range map[string]struct{ first, next, use string }{
		"text nobody can read": {"${var.x}-hello", twice, "local.a59"},
		"text":                 {"1-hello", twice, "local.a59"},
	} {
		t.Run(name, func(t *testing.T) {
			var b strings.Builder
			b.WriteString("locals {\n  a0 = \"" + c.first + "\"\n")
			for i := 1; i < 60; i++ {
				fmt.Fprintf(&b, c.next, i, i-1, i-1)
			}
			b.WriteString("}\nresource \"aws_db_instance\" \"x\" {\n  engine = " + c.use + "\n}\n")
			start := time.Now()
			found, _ := change(t, files{"infra/main.tf": "# nothing\n"}, files{"infra/main.tf": b.String()}).check()
			require.Less(t, time.Since(start), 30*time.Second)
			require.Len(t, found, 1)
			require.True(t, found[0].NotChecked)
			require.Contains(t, found[0].Detail, "infra/main.tf")
		})
	}
}

// TestAValuePassedOnManyTimesIsNamed: a value that a module is given is worked out
// once, and is still written out in full wherever it is used.
func TestAValuePassedOnManyTimesIsNamed(t *testing.T) {
	list := func(n int, v string) string { return "[" + strings.Repeat(v+", ", n) + "]" }
	for name, c := range map[string]struct {
		times []int
		use   string
	}{
		"longer in every module": {[]int{100, 100, 100, 100, 100}, "var.x"},
		"often in other text":    {[]int{100, 100, 5}, "\"" + strings.Repeat("${var.y}${jsonencode(var.x)}", 20_000) + "\""},
	} {
		t.Run(name, func(t *testing.T) {
			now, dir, value := files{}, "infra", "1"
			for i, n := range c.times {
				now[dir+"/main.tf"] = fmt.Sprintf("variable \"x\" {}\nmodule \"m\" {\n  source = \"./m%d\"\n  x = %s\n}\n", i, list(n, value))
				dir, value = fmt.Sprintf("%s/m%d", dir, i), "var.x"
			}
			now[dir+"/main.tf"] = "variable \"x\" {}\nvariable \"y\" {}\nresource \"aws_db_instance\" \"x\" {\n  engine = " + c.use + "\n}\n"
			start := time.Now()
			found, _ := change(t, files{"infra/main.tf": "# nothing\n"}, now).check()
			require.Less(t, time.Since(start), 2*time.Minute, "it takes a second or two, and with the race detector on a busy machine 50")
			require.NotEmpty(t, found)
			for _, f := range found {
				require.True(t, f.NotChecked, f.Detail)
			}
		})
	}
}

// TestFilesOnDisk is `af test`, where the change is not committed yet.
func TestFilesOnDisk(t *testing.T) {
	all := setup(t)
	p := change(t, all, files{})
	p.write(files{kube: "", "infra/google/main.tf": strings.Replace(all[google], "deletion_protection = true", "deletion_protection = false", 1)})
	found, _ := p.check()
	require.Empty(t, found)
	found, _ = p.check(func(o *Options) { o.OnDisk = true })
	require.Len(t, found, 2)
	require.Equal(t, string(Protection), found[0].Rule)
	require.Equal(t, string(DataLoss), found[1].Rule)
}

// TestALinkIsNotFollowed: the files of a pull request are a stranger's.
func TestALinkIsNotFollowed(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.tf")
	require.NoError(t, os.WriteFile(outside, []byte("resource \"aws_db_instance\" \"x\" {\n  password = \"hunter22-Winter\"\n}\n"), 0o600))
	p := change(t, files{"infra/main.tf": "# nothing\n"}, files{})
	require.NoError(t, os.Symlink(outside, filepath.Join(p.dir, "infra", "x.tf")))
	named := func(found []report.Finding) {
		require.Len(t, found, 1)
		require.Equal(t, string(NotChecked), found[0].Rule)
		require.Contains(t, found[0].Detail, "infra/x.tf, which is a link")
	}
	found, _ := p.check(func(o *Options) { o.OnDisk = true })
	named(found)
	p.git("add", "-A")
	p.git("commit", "-q", "-m", "link")
	found, _ = p.check()
	named(found)
}

func TestCloudCommentSurvivesALongAddress(t *testing.T) {
	address := strings.Repeat("module.stack.", 45) + "aws_dynamodb_table.sessions"
	c := comparison{found: map[string]*problem{"table": {rule: DataLoss, address: address, places: []string{"infra/aws"}}}}
	body := (report.Run{Findings: c.findings()}).Comment()
	require.Contains(t, body, "\n`# antifailure: intended data_loss "+address+"`\n")
}

func TestCloudAddressThatCannotBeDeclared(t *testing.T) {
	c := comparison{found: map[string]*problem{"bucket": {rule: DataLoss, address: "bucket.a b", places: []string{"."}}}}
	body := (report.Run{Findings: c.findings()}).Comment()
	require.Contains(t, body, "https://antifailure.dev/docs/concepts/cloud-setup#when-it-is-meant-to-happen")
	require.NotContains(t, body, "antifailure: intended")
}
