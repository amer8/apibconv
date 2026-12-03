package openapi

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/amer8/apibconv/internal/yamlguard"
	"go.yaml.in/yaml/v3"
)

// Marshal the ordinary struct fields first, then replace scalars whose native
// Go representations cannot distinguish the original values.
func marshalScalarsJSON(value any, extensions, scalars map[string]any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil || len(scalars) == 0 && len(extensions) == 0 {
		return data, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		fields = make(map[string]json.RawMessage)
	}
	for key, extension := range extensions {
		if strings.HasPrefix(key, "x-") {
			fields[key], err = json.Marshal(extension)
			if err != nil {
				return nil, fmt.Errorf("extension %q: %w", key, err)
			}
		}
	}
	for key, scalar := range scalars {
		fields[key], err = json.Marshal(scalar)
		if err != nil {
			return nil, err
		}
	}
	return json.Marshal(fields)
}

func marshalScalarsYAML(value any, scalars map[string]any) (any, error) {
	if len(scalars) == 0 {
		return value, nil
	}
	var node yaml.Node
	if err := node.Encode(value); err != nil {
		return nil, err
	}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if scalar, found := scalars[key]; found {
			if err := node.Content[i+1].Encode(scalar); err != nil {
				return nil, err
			}
			delete(scalars, key)
		}
	}
	for key, scalar := range scalars {
		var n yaml.Node
		if err := n.Encode(scalar); err != nil {
			return nil, err
		}
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &n)
	}
	return &node, nil
}

func (e *Encoding) explicitScalars() map[string]any {
	if e.ExplodeSet && !e.Explode {
		return map[string]any{"explode": false}
	}
	return nil
}

// UnmarshalYAML retains an explicit false, including when a YAML merge supplies it.
func (e *Encoding) UnmarshalYAML(node *yaml.Node) error {
	if err := yamlguard.Check(node); err != nil {
		return err
	}
	type plain Encoding
	var fields struct {
		Explode *bool `yaml:"explode"`
	}
	if err := node.Decode(&fields); err != nil {
		return err
	}
	if err := node.Decode((*plain)(e)); err != nil {
		return err
	}
	e.ExplodeSet = fields.Explode != nil
	return nil
}

// MarshalYAML emits an explicitly disabled explode flag.
func (e Encoding) MarshalYAML() (any, error) {
	type plain Encoding
	return marshalScalarsYAML(plain(e), e.explicitScalars())
}
