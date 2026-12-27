package iac

// VisitContainerResources reads the literal parts of container resources
// without consulting a workspace, variable files or a provider. The callback
// receives raw input, like the result of decoding JSON. It must select safe
// fields before reporting anything. A syntax error visits nothing.
func VisitContainerResources(file string, src []byte, visit func(string, map[string]any)) bool {
	tokens, err := lex(file, src)
	if err != nil {
		return false
	}
	body, err := parseFile(tokens)
	if err != nil {
		return false
	}
	for _, b := range body.blocks {
		if b.typ != "resource" || len(b.labels) != 2 {
			continue
		}
		switch b.labels[0] {
		case "aws_ecs_task_definition", "google_cloud_run_v2_service", "azurerm_container_app":
			if count, ok := b.body.attr("count"); ok && len(count.expr) == 1 && count.expr[0].text == "0" {
				continue
			}
			visit(b.labels[0], containerBody(b.body))
		}
	}
	return true
}

func containerBody(body hclBody) map[string]any {
	obj := map[string]any{}
	var ctx evalCtx
	for _, a := range body.attrs {
		switch a.name {
		case "command", "args":
			// Only that there is one. An empty list or null leaves the image's own.
			if v := ctx.eval(a.expr); v.st != Absent && (v.st != Known || v.kind != cvalList || len(v.list) > 0) {
				obj[a.name] = true
			}
		case "container_definitions", "family", "name", "image", "container_port", "target_port":
			expr := a.expr
			// jsonencode is a wrapper around the list, not a reason to run a function.
			if a.name == "container_definitions" && len(expr) > 3 && expr[0].text == "jsonencode" && isPunct(expr[1], "(") && matching(expr, 1) == len(expr)-1 {
				expr = expr[2 : len(expr)-1]
			}
			obj[a.name] = containerValue(ctx.eval(expr))
		}
	}
	for _, b := range body.blocks {
		switch b.typ {
		case "containers", "container", "env", "ports":
			items, _ := obj[b.typ].([]any)
			obj[b.typ] = append(items, containerBody(b.body))
		case "template", "ingress":
			obj[b.typ] = containerBody(b.body)
		}
	}
	return obj
}

// Preserve unknown fields without losing their literal siblings.
func containerValue(v cval) any {
	if v.st != Known {
		return nil
	}
	switch v.kind {
	case cvalList:
		items := make([]any, len(v.list))
		for i, item := range v.list {
			items[i] = containerValue(item)
		}
		return items
	case cvalObject:
		obj := map[string]any{}
		for k, val := range v.obj {
			obj[k] = containerValue(val)
		}
		return obj
	default:
		return v.s
	}
}
