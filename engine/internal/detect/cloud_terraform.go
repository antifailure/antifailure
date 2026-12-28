package detect

import (
	"encoding/json"

	"github.com/antifailure/antifailure/engine/internal/iac"
)

func (d *cloudDetector) terraform(src []byte) {
	if !iac.VisitContainerResources(d.file, src, d.resource) {
		d.note("Could not read the Terraform file. Check the syntax.")
	}
}

func (d *cloudDetector) resource(kind string, body map[string]any) {
	obj := cloudObject(body)
	switch kind {
	case "aws_ecs_task_definition":
		defs := obj["container_definitions"]
		if s, ok := defs.(string); ok {
			var items []any
			if json.Unmarshal([]byte(s), &items) != nil {
				d.note("Could not read the ECS container list.")
				return
			}
			defs = items
		}
		d.containers(obj.str("family"), defs, 0, 0)
	case "google_cloud_run_v2_service":
		d.containers(obj.str("name"), obj.child("template")["containers"], 0, cloudRunPort)
	case "azurerm_container_app":
		d.containers(obj.str("name"), obj.child("template")["container"], obj.child("ingress").port("target_port"), 0)
	}
}
