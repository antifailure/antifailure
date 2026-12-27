package iac_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/iac"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	return dir
}

func attr(t *testing.T, r *iac.Reading, address, name string) iac.Attr {
	t.Helper()
	for _, c := range r.Components {
		if c.Address != address {
			continue
		}
		for _, a := range c.Attrs {
			if a.Name == name {
				return a
			}
		}
	}
	return iac.Attr{}
}

const stack = `
variable "size" { default = "small" }
module "db" {
  source   = "../modules/db"
  size     = var.size
  password = "hunter22-Winter"
}
moved {
  from = aws_db_instance.old["a"]
  to   = module.db.aws_db_instance.this
}
removed {
  from = aws_s3_bucket.kept
  lifecycle { destroy = false }
}
removed {
  from = aws_s3_bucket.deleted
  lifecycle { destroy = true }
}
module "remote" { source = "terraform-aws-modules/s3-bucket/aws" }
`

const dbModule = `
variable "size" { default = "none" }
variable "password" {}
resource "aws_db_instance" "this" {
  instance_class = var.size
  password       = var.password
  lifecycle {
    prevent_destroy = true
    ignore_changes  = [tags, engine]
  }
}
moved {
  from = aws_db_instance.main
  to   = aws_db_instance.this
}
`

func TestDetailFollowsAModuleWithTheValuesItsCallerGives(t *testing.T) {
	dir := tree(t, map[string]string{"live/main.tf": stack, "modules/db/main.tf": dbModule,
		"env/prod.tfvars": `size = "large"`, "other/main.tf": `resource "aws_s3_bucket" "x" {}`})
	r, err := iac.Read(context.Background(), dir, iac.WithDetail("live", "env/prod.tfvars"))
	require.NoError(t, err)

	size, _ := attr(t, r, "module.db.aws_db_instance.this", "instance_class").Value.Get()
	require.Equal(t, "large", size)
	kept, _ := attr(t, r, "module.db.aws_db_instance.this", "lifecycle.ignore_changes").Value.Get()
	require.Equal(t, "[tags,engine]", kept)
	require.NotEmpty(t, attr(t, r, "module.remote", "source").Name)
	require.Equal(t, iac.Attr{}, attr(t, r, "aws_s3_bucket.x", "bucket"))
	require.Len(t, r.Components, 3)
	require.ElementsMatch(t, []iac.Move{
		{From: "aws_db_instance.old", FromKey: "a", To: "module.db.aws_db_instance.this"},
		{From: "aws_s3_bucket.kept"},
		{From: "module.db.aws_db_instance.main", To: "module.db.aws_db_instance.this"},
	}, r.Moves)

	password := attr(t, r, "module.db.aws_db_instance.this", "password")
	require.Equal(t, iac.Withheld, password.Value.State())
	require.True(t, password.Plain)
	body, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(body), "hunter22")
}

func TestDetailLoadsTheVariableFilesTerraformLoads(t *testing.T) {
	body := "variable \"a\" {}\nresource \"aws_instance\" \"x\" {\n  size = var.a\n}\n"
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"terraform.tfvars":   {map[string]string{"terraform.tfvars": `a = "1"`}, "1"},
		"the automatic wins": {map[string]string{"terraform.tfvars": `a = "1"`, "a.auto.tfvars": `a = "2"`}, "2"},
		"the named one wins": {map[string]string{"a.auto.tfvars": `a = "2"`, "prod.tfvars": `a = "3"`}, "3"},
		"another is ignored": {map[string]string{"dev.tfvars": `a = "4"`}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			c.files["main.tf"] = body
			r, err := iac.Read(context.Background(), tree(t, c.files), iac.WithDetail(".", "prod.tfvars"))
			require.NoError(t, err)
			got, _ := attr(t, r, "aws_instance.x", "size").Value.Get()
			require.Equal(t, c.want, got)
		})
	}
}

// TestDetailPutsAnOverrideFileOnTop: such a file changes blocks of the others.
func TestDetailPutsAnOverrideFileOnTop(t *testing.T) {
	r, err := iac.Read(context.Background(), tree(t, map[string]string{
		"a_override.tf": "resource \"aws_instance\" \"x\" {\n  size = \"large\"\n}\nvariable \"zone\" {\n  default = \"b\"\n}\n",
		"main.tf":       "variable \"zone\" {\n  default = \"a\"\n}\nresource \"aws_instance\" \"x\" {\n  size = \"small\"\n  zone = var.zone\n}\n",
	}), iac.WithDetail("."))
	require.NoError(t, err)
	require.Len(t, r.Components, 1)
	size, _ := attr(t, r, "aws_instance.x", "size").Value.Get()
	zone, _ := attr(t, r, "aws_instance.x", "zone").Value.Get()
	require.Equal(t, "large b", size+" "+zone)
}

// TestDetailTellsUnreadableValuesApart: neither can be read, and it still shows that
// one of them changed.
func TestDetailTellsUnreadableValuesApart(t *testing.T) {
	written := func(body string) string {
		r, err := iac.Read(context.Background(), tree(t, map[string]string{"main.tf": body}), iac.WithDetail("."))
		require.NoError(t, err)
		a := attr(t, r, "x.y", "v")
		require.Equal(t, iac.Unreadable, a.Value.State())
		require.NotEmpty(t, a.Written())
		return a.Written()
	}
	one := written("locals {\n  a = 1\n}\nresource \"x\" \"y\" {\n  v = max(local.a, 2)\n}\n")
	require.Equal(t, one, written("# more\nlocals {\n  a = 1\n}\n\nresource \"x\" \"y\" {\n  v   =  max( local.a, 2 )\n}\n"))
	require.NotEqual(t, one, written("locals {\n  a = 3\n}\nresource \"x\" \"y\" {\n  v = max(local.a, 2)\n}\n"))
	require.NotEqual(t, one, written("locals {\n  a = 1\n}\nresource \"x\" \"y\" {\n  v = min(local.a, 2)\n}\n"))
	require.Equal(t, written("resource \"x\" \"y\" {\n  v = a.b.id\n}\n"), written("locals {\n  z = a.b.id\n}\nresource \"x\" \"y\" {\n  v = local.z\n}\n"))
	require.NotEmpty(t, written("locals {\n  a = f(local.a, local.a)\n}\nresource \"x\" \"y\" {\n  v = local.a\n}\n"))
}

// TestDetailEndsOnAModuleThatCallsItself: the files are a stranger's.
func TestDetailEndsOnAModuleThatCallsItself(t *testing.T) {
	dir := tree(t, map[string]string{"main.tf": "module \"a\" {\n  source = \"./\"\n}\nmodule \"b\" {\n  source = \"./\"\n}\n"})
	r, err := iac.Read(context.Background(), dir, iac.WithDetail("."))
	require.NoError(t, err)
	require.Less(t, len(r.Components), 2000)
}

// TestDetailNeverCarriesASecret: values under every name the files can write one.
func TestDetailNeverCarriesASecret(t *testing.T) {
	r, err := iac.Read(context.Background(), tree(t, map[string]string{"main.tf": `
resource "kubernetes_secret" "s" {
  data = { note = "hunter22-one" }
}
resource "aws_ecs_task_definition" "t" {
  container_definitions = jsonencode([{ name = "web", environment = [
    { name = "PLAIN", value = "hunter22-two" }, { name = "API_TOKEN", value = "hunter22-three" }, { name = "PORT", value = "80" }] }])
}
resource "aws_lambda_function" "f" {
  environment { variables = { PLAIN = "hunter22-four" } }
}
variable "p" {
  sensitive = true
  default   = "hunter22-five"
}
resource "x" "y" { note = var.p }
`}), iac.WithDetail("."))
	require.NoError(t, err)
	body, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(body), "hunter22")
	require.True(t, attr(t, r, "aws_ecs_task_definition.t", "container_definitions[web].environment[API_TOKEN].value").Plain)
	require.False(t, attr(t, r, "aws_ecs_task_definition.t", "container_definitions[web].environment[PLAIN].value").Plain)
	port, _ := attr(t, r, "aws_ecs_task_definition.t", "container_definitions[web].environment[PORT].value").Value.Get()
	require.Equal(t, "80", port)

	r, err = iac.Read(context.Background(), tree(t, map[string]string{"s.yaml": "apiVersion: v1\nkind: Secret\nmetadata: {name: s}\nstringData: {note: hunter22-six}\n---\n" +
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c}\ndata: {DB_PASSWORD: hunter22-seven}\n"}), iac.WithDetail(""))
	require.NoError(t, err)
	body, err = json.Marshal(r)
	require.NoError(t, err)
	require.Len(t, r.Components, 2)
	require.NotContains(t, string(body), "hunter22")
}

// TestNothingNestsWithoutEnd: a stack that runs full cannot be caught, so a small
// file could end the whole run.
func TestNothingNestsWithoutEnd(t *testing.T) {
	const deep = 1_000_000
	var chain strings.Builder
	chain.WriteString("locals {\n  a0 = \"db\"\n")
	for i := 1; i < 50_000; i++ {
		fmt.Fprintf(&chain, "  a%d = local.a%d\n", i, i-1)
	}
	chain.WriteString("}\nresource \"aws_db_instance\" \"x\" {\n  engine = local.a49999\n}\n")
	for name, body := range map[string]string{
		"lists":          "a = " + strings.Repeat("[", deep),
		"brackets":       "a = " + strings.Repeat("(", deep) + "1" + strings.Repeat(")", deep),
		"blocks":         strings.Repeat("a {\n", deep),
		"text in text":   "a = " + strings.Repeat("\"${", deep),
		"value by value": chain.String(),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "main.tf"), []byte(body), 0o600))
			r, err := iac.Read(context.Background(), dir, iac.WithDetail("."))
			require.NoError(t, err)
			require.Len(t, r.Sources, 1)
			require.False(t, r.Sources[0].Read)
			_, err = iac.Read(context.Background(), dir)
			require.NoError(t, err)
		})
	}
}

// TestALongChainEnds: operators nest without any bracket.
func TestALongChainEnds(t *testing.T) {
	for name, value := range map[string]string{
		"not not":        strings.Repeat("!", 1_000_000) + "true",
		"one or another": strings.Repeat("true ? 1 : ", 100_000) + "1",
		"or else":        strings.Repeat("1 + ", 100_000) + "1",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "main.tf"), []byte("resource \"aws_db_instance\" \"x\" {\n  engine = "+value+"\n}\n"), 0o600))
			r, err := iac.Read(context.Background(), dir, iac.WithDetail("."))
			require.NoError(t, err)
			for _, c := range r.Components {
				for _, a := range c.Attrs {
					require.NotEqual(t, iac.Known, a.Value.State(), a.Name)
				}
			}
			require.NotEmpty(t, r.Components)
		})
	}
}

// TestEmptyBlocksAreWorkToo: blocks inside blocks multiply, and an empty one takes
// room like any other.
func TestEmptyBlocksAreWorkToo(t *testing.T) {
	dir := t.TempDir()
	var before, after runtime.MemStats
	body := "locals {\n  all = [" + strings.Repeat("1,", 3000) + "]\n}\nresource \"aws_security_group\" \"x\" {\n" +
		"  dynamic \"a\" {\n    for_each = [local.all]\n    content {\n      dynamic \"b\" {\n        for_each = a.value\n        content {\n" +
		"          dynamic \"c\" {\n            for_each = a.value\n            content {}\n          }\n        }\n      }\n    }\n  }\n}\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.tf"), []byte(body), 0o600))
	runtime.ReadMemStats(&before)
	r, err := iac.Read(context.Background(), dir, iac.WithDetail("."))
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(1<<30), "it stops before it has made nine million blocks")
	require.Len(t, r.Sources, 1)
	require.False(t, r.Sources[0].Read)
	require.Contains(t, r.Sources[0].Why, "too much to work out")
}
