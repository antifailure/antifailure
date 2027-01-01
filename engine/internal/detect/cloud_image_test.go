package detect_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const cloudTask = `{"family":"shop","containerDefinitions":[{"name":"api","image":"registry.example.org/shop:v1","portMappings":[{"containerPort":8123}],"command":["node","fixture-command"],"environment":[{"name":"REGION_ID","value":"fixture-value"}],"secrets":[{"name":"SIGNING_KEY","valueFrom":"fixture-ref"}]}]}`

func TestCloudImage(t *testing.T) {
	for file, body := range map[string]string{
		"task.json":     cloudTask,
		"describe.json": `{"taskDefinition":` + cloudTask + `}`,
		"run.yaml": `apiVersion: serving.knative.dev/v1
kind: Service
metadata: {name: api}
spec: {template: {spec: {containers: [{image: "repo/shop:v1", ports: [{containerPort: 8123}], args: [fixture-command], env: [{name: REGION_ID, value: fixture-value}]}]}}}`,
		"app.yml": `type: Microsoft.App/containerApps
name: shop
properties:
 configuration: {ingress: {targetPort: 8123}}
 template: {containers: [{name: api, image: repo/shop, command: [fixture-command], env: [{name: REGION_ID, value: fixture-value}]}]}`,
		"aws.tf": `resource "aws_ecs_task_definition" "shop" {
 family = "shop"
 container_definitions = jsonencode([{name="api",image="repo/shop",command=["fixture-command"],portMappings=[{containerPort=8123}],environment=[{name="REGION_ID",value=var.region}]}])
}`,
		"google.tf": `resource "google_cloud_run_v2_service" "app" {
 name = "api"
 template {
  containers {
   image = "repo/shop"
   command = var.fixture
   ports { container_port = 8123 }
   env { name = "REGION_ID" }
  }
 }
}`,
		"azure.tf": `resource "azurerm_container_app" "app" {
 ingress { target_port = 8123 }
 template {
  container {
   name = "api"
   image = "repo/shop"
   command = ["fixture-command"]
   env { name = "REGION_ID" }
  }
 }
}`,
	} {
		t.Run(file, func(t *testing.T) {
			files := map[string]string{file: body, "Dockerfile.cloud": "FROM scratch\nCOPY app /app\nENTRYPOINT [\"/app\"]", "app": ""}
			r := run(t, "shop", files)
			require.Len(t, r.Draft.Services, 1)
			requireDraftValidates(t, r.Draft, files)
			s := serviceNamed(t, r.Draft, "api")
			require.Equal(t, schema.ServiceWeb, s.Kind)
			require.Equal(t, 8123, s.Port)
			require.Empty(t, s.Command)
			require.Empty(t, s.Env)
			require.NotNil(t, s.Build)
			require.Equal(t, "Dockerfile.cloud", s.Build.Dockerfile)
			notes := strings.Join(r.CloudNotes, " ")
			require.Contains(t, notes, "The cloud file starts api with its own command. Add it to antifailure.yaml if the copy needs it too.")
			require.Contains(t, notes, "REGION_ID")
			if strings.Contains(body, "SIGNING_KEY") {
				require.Contains(t, notes, "SIGNING_KEY")
			}
			if strings.Contains(fmt.Sprint(r.Findings, notes, r.Draft.Services), "fixture-") {
				t.Fatal("deployment data escaped")
			}
		})
	}
}

func TestCloudImagePorts(t *testing.T) {
	for _, tc := range []struct {
		label, expose, other string
		port                 int
	}{
		{"exposed", "EXPOSE 8123", "", 8123},
		{"exposed beside another", "EXPOSE 7000", " ,{name: logs, image: repo/logs}", 7000},
	} {
		t.Run(tc.label, func(t *testing.T) {
			files := map[string]string{"Dockerfile.cloud": "FROM busybox\nCMD [\"local\"]\n" + tc.expose, "app.yaml": `type: Microsoft.App/containerApps
properties:
 configuration: {ingress: {targetPort: 8123}}
 template: {containers: [{name: api, image: repo/shop}` + tc.other + `]}`}
			r := run(t, "shop", files)
			s := serviceNamed(t, r.Draft, "api")
			require.Equal(t, tc.port, s.Port)
		})
	}
}

func TestCloudImageOnlyOnce(t *testing.T) {
	for _, df := range []string{"Dockerfile", "Dockerfile.cloud"} {
		t.Run(df, func(t *testing.T) {
			files := map[string]string{df: "FROM busybox\nEXPOSE 8000\nCMD [\"local\"]", "task.json": `{"containerDefinitions":[{"name":"api","image":"repo/shop"},{"name":"jobs","image":"repo/shop","command":["node","jobs.js"]}]}`, "jobs.js": ""}
			r := run(t, "shop", files)
			require.Len(t, r.Draft.Services, 1)
			require.Contains(t, fmt.Sprint(r.CloudNotes), "Not added: jobs")
		})
	}
}

func TestCloudIgnoresRunnableOverride(t *testing.T) {
	for _, df := range []string{"Dockerfile", "Dockerfile.cloud"} {
		t.Run(df, func(t *testing.T) {
			files := map[string]string{df: "FROM node:22\nEXPOSE 3000", "fixture-command": "", "task.json": cloudTask}
			r := run(t, "shop", files)
			if df == "Dockerfile.cloud" {
				require.Empty(t, r.Draft.Services)
			} else {
				require.Len(t, r.Draft.Services, 1)
			}
			for _, s := range r.Draft.Services {
				require.Empty(t, s.Command)
			}
			require.Contains(t, fmt.Sprint(r.CloudNotes), "The cloud file starts api with its own command.")
		})
	}
}
