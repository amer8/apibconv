package openapi

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/amer8/apibconv/internal/yamlguard"
	"github.com/amer8/apibconv/pkg/model"
	"go.yaml.in/yaml/v3"
)

// Read scalars from the YAML syntax tree before decoding them to float64.
// Decoding a struct of nodes also honors YAML merge keys on Swagger parameters.
func readNumericLiterals(node *yaml.Node) (model.NumericLiterals, error) {
	var raw struct {
		Minimum          yaml.Node `yaml:"minimum"`
		Maximum          yaml.Node `yaml:"maximum"`
		MultipleOf       yaml.Node `yaml:"multipleOf"`
		ExclusiveMinimum yaml.Node `yaml:"exclusiveMinimum"`
		ExclusiveMaximum yaml.Node `yaml:"exclusiveMaximum"`
	}
	if err := node.Decode(&raw); err != nil {
		return nil, err
	}
	var literals model.NumericLiterals
	for _, field := range []struct {
		key  string
		node *yaml.Node
	}{{"minimum", &raw.Minimum}, {"maximum", &raw.Maximum}, {"multipleOf", &raw.MultipleOf}, {"exclusiveMinimum", &raw.ExclusiveMinimum}, {"exclusiveMaximum", &raw.ExclusiveMaximum}} {
		n := field.node
		for n.Kind == yaml.AliasNode {
			n = n.Alias
		}
		tag := n.ShortTag()
		if tag != "!!int" && tag != "!!float" {
			continue // OpenAPI 3.0 exclusive bounds are booleans.
		}
		literal := strings.ReplaceAll(n.Value, "_", "")
		if !json.Valid([]byte(literal)) {
			if tag == "!!int" {
				var value any
				if err := n.Decode(&value); err != nil {
					return nil, err
				}
				literal = fmt.Sprint(value) // YAML hex, octal or explicitly signed integer.
			} else {
				literal = yamlDecimal(literal)
			}
		}
		f, err := strconv.ParseFloat(literal, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || !json.Valid([]byte(literal)) {
			return nil, fmt.Errorf("%s must be a finite number", field.key)
		}
		if literal != strconv.FormatFloat(f, 'g', -1, 64) {
			if literals == nil {
				literals = make(model.NumericLiterals)
			}
			literals[field.key] = model.JSONNumber(literal)
		}
	}
	return literals, nil
}

// YAML also accepts a leading plus, extra integer zeros, and an omitted zero
// on either side of the decimal point. Normalize without rounding any digits.
func yamlDecimal(value string) string {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(value), "e")
	unsigned := strings.TrimLeft(mantissa, "+-")
	whole, fraction, dot := strings.Cut(unsigned, ".")
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	if strings.HasPrefix(mantissa, "-") {
		whole = "-" + whole
	}
	if dot && fraction != "" {
		whole += "." + fraction
	}
	if exponent != "" {
		whole += "e" + exponent
	}
	return whole
}

// UnmarshalYAML retains exact constraints on flat Swagger parameters.
func (p *Parameter) UnmarshalYAML(node *yaml.Node) error {
	if err := yamlguard.Check(node); err != nil {
		return err
	}
	type plain Parameter
	if err := node.Decode((*plain)(p)); err != nil {
		return err
	}
	var err error
	p.numericLiterals, err = readNumericLiterals(node)
	return err
}

func exactScalars(literals model.NumericLiterals, minimum, maximum, multipleOf *float64) map[string]any {
	if len(literals) == 0 {
		return nil
	}
	fields := make(map[string]any)
	for key, value := range map[string]*float64{"minimum": minimum, "maximum": maximum, "multipleOf": multipleOf} {
		if literal := literals.Retained(key, value); literal != "" {
			fields[key] = literal
		}
	}
	return fields
}

func (s *Schema) exactScalars() map[string]any {
	return exactScalars(s.numericLiterals, s.Minimum, s.Maximum, s.MultipleOf)
}

func (p *Parameter) exactScalars() map[string]any {
	return exactScalars(p.numericLiterals, p.Minimum, p.Maximum, p.MultipleOf)
}

// MarshalYAML emits exact schema constraints.
//
//nolint:gocritic // A value receiver preserves marshaling of map values.
func (s Schema) MarshalYAML() (any, error) {
	type plain Schema
	return marshalScalarsYAML(plain(s), s.exactScalars())
}

// MarshalYAML emits exact Swagger parameter constraints.
//
//nolint:gocritic // A value receiver preserves marshaling of map values.
func (p Parameter) MarshalYAML() (any, error) {
	type plain Parameter
	return marshalScalarsYAML(plain(p), p.exactScalars())
}
