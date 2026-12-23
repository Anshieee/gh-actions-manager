package runs

import (
	"strings"

	"go.yaml.in/yaml/v3"
)

// dispatchInput is an input of a workflow_dispatch trigger.
type dispatchInput struct {
	name, kind, description, value string // value is the default
	required                       bool
	options                        []string
}

// parseDispatch returns the inputs of a workflow file's workflow_dispatch trigger, in the file's order. ok is false
// if it has no such trigger, or isn't YAML.
func parseDispatch(content []byte) (inputs []dispatchInput, ok bool) {
	const trigger = "workflow_dispatch"
	var doc yaml.Node
	if yaml.Unmarshal(content, &doc) != nil {
		return nil, false
	}
	// A node keeps the key as it is written: on, which YAML 1.1 reads as true.
	on := yamlValue(yamlRoot(&doc), "on")
	if on == nil {
		return nil, false
	}
	switch on.Kind {
	case yaml.ScalarNode:
		return nil, on.Value == trigger
	case yaml.SequenceNode:
		for _, n := range on.Content {
			if resolveAlias(n).Value == trigger {
				return nil, true
			}
		}
		return nil, false
	}
	dispatch := yamlValue(on, trigger)
	if dispatch == nil {
		return nil, false
	}
	nodes := yamlValue(dispatch, "inputs")
	if nodes == nil || nodes.Kind != yaml.MappingNode {
		return nil, true
	}
	for i := 0; i+1 < len(nodes.Content); i += 2 {
		n := nodes.Content[i+1]
		in := dispatchInput{
			name:        nodes.Content[i].Value,
			kind:        yamlText(n, "type"),
			description: sanitizeLogText(firstLine(strings.TrimSpace(yamlText(n, "description")))),
			value:       yamlText(n, "default"),
			required:    strings.EqualFold(yamlText(n, "required"), "true"),
		}
		if options := yamlValue(n, "options"); options != nil {
			for _, o := range options.Content {
				in.options = append(in.options, resolveAlias(o).Value)
			}
		}
		inputs = append(inputs, in)
	}
	return inputs, true
}

// yamlText returns the text of a key's value, "" for none and for null.
func yamlText(n *yaml.Node, key string) string {
	value := yamlValue(n, key)
	if value == nil || value.Kind != yaml.ScalarNode || value.Tag == "!!null" {
		return ""
	}
	return value.Value
}
