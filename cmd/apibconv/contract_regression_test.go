package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
)

// Check the serialized contract without going back through apibconv's model.
func convertContract(t *testing.T, input, encoding string) map[string]any {
	t.Helper()
	output, stderr, code := invokeCLI(t, "--to", "openapi", "-e", encoding, "--api-version", "1", writeSpec(t, input))
	if code != 0 {
		t.Fatalf("conversion exited with %d: %s", code, stderr)
	}
	var doc map[string]any
	if encoding == "yaml" {
		if err := yaml.Unmarshal([]byte(output), &doc); err != nil {
			t.Fatal(err)
		}
	} else {
		decoder := json.NewDecoder(strings.NewReader(output))
		decoder.UseNumber()
		if err := decoder.Decode(&doc); err != nil {
			t.Fatal(err)
		}
	}
	return doc
}

func contractObject(t *testing.T, doc map[string]any, keys ...string) map[string]any {
	t.Helper()
	for _, key := range keys {
		child, ok := doc[key].(map[string]any)
		if !ok {
			t.Fatalf("expected object %q in %v", key, doc)
		}
		doc = child
	}
	return doc
}

func contractSchema(t *testing.T, doc map[string]any, pointer string) *jsonschema.Schema {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("contract.json", doc); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile("contract.json#" + pointer)
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

func TestContractBlueprintMethodHeading(t *testing.T) {
	const input = "FORMAT: 1A\n\n# Shop\n\n## GET /health\n\n+ Response 204\n\n# GET /orders\n\n+ Response 200\n"
	doc := convertContract(t, input, "json")
	first := convertContract(t, "# GET /orders\n\n+ Response 200\n", "json")
	contractObject(t, first, "paths", "/orders", "get", "responses", "200")

	for path, status := range map[string]string{"/health": "204", "/orders": "200"} {
		responses := contractObject(t, doc, "paths", path, "get", "responses")
		if _, ok := responses[status]; !ok || len(responses) != 1 {
			t.Errorf("GET %s responses = %v, want only %s", path, responses, status)
		}
	}
}

func TestContractSwaggerRequiredFormBody(t *testing.T) {
	const input = `swagger: '2.0'
info: {title: Shop, version: '1'}
consumes: [application/x-www-form-urlencoded]
paths:
  /orders:
    parameters: [{name: id, in: formData, type: string, required: true}]
    post:
      parameters: [{name: note, in: formData, type: string}]
      responses: {'200': {description: OK}}
    put:
      parameters: [{name: id, in: formData, type: string, required: false}]
      responses: {'200': {description: OK}}
`
	doc := convertContract(t, input, "json")
	for op, required := range map[string]bool{"post": true, "put": false} {
		body := contractObject(t, doc, "paths", "/orders", op, "requestBody")
		if got, _ := body["required"].(bool); got != required {
			t.Errorf("%s requestBody.required = %t, want %t", op, got, required)
		}
		schema := contractObject(t, body, "content", "application/x-www-form-urlencoded", "schema")
		contractObject(t, schema, "properties", "id")
		var wantFields any
		if required {
			wantFields = []any{"id"}
		}
		if !reflect.DeepEqual(schema["required"], wantFields) {
			t.Errorf("%s required fields = %v, want %v", op, schema["required"], wantFields)
		}
	}
}

func TestContractFormEncodingExplode(t *testing.T) {
	const input = `openapi: 3.1.0
info: {title: Shop, version: '1'}
paths:
  /orders:
    post:
      requestBody:
        content:
          application/x-www-form-urlencoded:
            schema:
              type: object
              properties:
                tags: &array {type: array, items: {type: string}}
                names: *array
                ids: *array
            encoding:
              tags: {style: form, explode: false}
              names: {style: form, explode: true}
              ids: {style: form}
      responses: {'200': {description: OK}}
`
	for _, encoding := range []string{"json", "yaml"} {
		doc := convertContract(t, input, encoding)
		fields := contractObject(t, doc, "paths", "/orders", "post", "requestBody", "content", "application/x-www-form-urlencoded", "encoding")
		for name, want := range map[string]any{"tags": false, "names": true, "ids": nil} {
			field := contractObject(t, fields, name)
			if field["style"] != "form" || field["explode"] != want {
				t.Errorf("%s: encoding.%s = %v, want form with explode %v", encoding, name, field, want)
			}
		}
	}
}

func TestContractExactIntegerBounds(t *testing.T) {
	const input = `openapi: 3.1.0
info: {title: Shop, version: '1'}
paths:
  /orders:
    get:
      parameters:
        - name: id
          in: query
          schema: {type: integer, minimum: 9007199254740993, maximum: 9007199254740995}
      responses: {'200': {description: OK}}
components:
  schemas:
    Limits: {minimum: 9007199254740993, exclusiveMinimum: 9007199254740992, maximum: 9007199254740996, exclusiveMaximum: 9007199254740995}
`
	for _, encoding := range []string{"json", "yaml"} {
		doc := convertContract(t, input, encoding)
		schema := contractSchema(t, doc, "/paths/~1orders/get/parameters/0/schema")
		for value, valid := range map[json.Number]bool{"9007199254740992": false, "9007199254740993": true, "9007199254740995": true, "9007199254740996": false} {
			if err := schema.Validate(value); (err == nil) != valid {
				t.Errorf("%s: id %s should be valid=%t, got %v", encoding, value, valid, err)
			}
		}
		// Adjacent bounds have the same float64 approximation. Check both the
		// selected bound and whether its endpoint belongs to the interval.
		limits := contractSchema(t, doc, "/components/schemas/Limits")
		for value, valid := range map[json.Number]bool{"9007199254740992.5": false, "9007199254740993": true, "9007199254740994.5": true, "9007199254740995": false} {
			if err := limits.Validate(value); (err == nil) != valid {
				t.Errorf("%s: Limits %s should be valid=%t, got %v", encoding, value, valid, err)
			}
		}
	}
}

func TestContractOpenAPI30Nullable(t *testing.T) {
	const input = `openapi: 3.0.3
info: {title: Shop, version: '1'}
paths: {}
components:
  schemas:
    Untyped: {enum: [a], nullable: true}
    Typed: {type: string, nullable: true}
    TypedEnum: {type: string, enum: [a], nullable: true}
`
	doc := convertContract(t, input, "json")
	for name, allowsNull := range map[string]bool{"Untyped": false, "Typed": true, "TypedEnum": false} {
		schema := contractSchema(t, doc, "/components/schemas/"+name)
		if err := schema.Validate(nil); (err == nil) != allowsNull {
			t.Errorf("%s should accept null=%t, got %v", name, allowsNull, err)
		}
		if err := schema.Validate("a"); err != nil {
			t.Errorf("%s rejected a: %v", name, err)
		}
	}
}
