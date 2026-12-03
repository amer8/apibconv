package openapi

import (
	"context"
	"fmt"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/amer8/apibconv/pkg/model"
)

// Swagger20 represents the root of a Swagger 2.0 document.
type Swagger20 struct {
	Swagger             string                    `yaml:"swagger" json:"swagger"`
	Info                Info                      `yaml:"info" json:"info"`
	Host                string                    `yaml:"host,omitempty" json:"host,omitempty"`
	BasePath            string                    `yaml:"basePath,omitempty" json:"basePath,omitempty"`
	Schemes             []string                  `yaml:"schemes,omitempty" json:"schemes,omitempty"`
	Consumes            []string                  `yaml:"consumes,omitempty" json:"consumes,omitempty"`
	Produces            []string                  `yaml:"produces,omitempty" json:"produces,omitempty"`
	Paths               map[string]PathItemV2     `yaml:"paths" json:"paths"`
	Definitions         map[string]*Schema        `yaml:"definitions,omitempty" json:"definitions,omitempty"`
	Parameters          map[string]Parameter      `yaml:"parameters,omitempty" json:"parameters,omitempty"`
	Responses           map[string]Response       `yaml:"responses,omitempty" json:"responses,omitempty"`
	SecurityDefinitions map[string]SecurityScheme `yaml:"securityDefinitions,omitempty" json:"securityDefinitions,omitempty"`
	Security            []map[string][]string     `yaml:"security,omitempty" json:"security,omitempty"`
	Tags                []Tag                     `yaml:"tags,omitempty" json:"tags,omitempty"`
	ExternalDocs        *ExternalDocs             `yaml:"externalDocs,omitempty" json:"externalDocs,omitempty"`
	Extensions          map[string]interface{}    `yaml:",inline" json:"-"`
	PathsExtensions     map[string]interface{}    `yaml:"-" json:"-"`
}

// PathItemV2 describes the operations available on a single path in Swagger 2.0.
type PathItemV2 struct {
	Ref        string                 `yaml:"$ref,omitempty" json:"$ref,omitempty"`
	Get        *Operation             `yaml:"get,omitempty" json:"get,omitempty"`
	Put        *Operation             `yaml:"put,omitempty" json:"put,omitempty"`
	Post       *Operation             `yaml:"post,omitempty" json:"post,omitempty"`
	Delete     *Operation             `yaml:"delete,omitempty" json:"delete,omitempty"`
	Options    *Operation             `yaml:"options,omitempty" json:"options,omitempty"`
	Head       *Operation             `yaml:"head,omitempty" json:"head,omitempty"`
	Patch      *Operation             `yaml:"patch,omitempty" json:"patch,omitempty"`
	Parameters []Parameter            `yaml:"parameters,omitempty" json:"parameters,omitempty"`
	Extensions map[string]interface{} `yaml:",inline" json:"-"`
}

// Charge every occurrence, including paths expanded from references. The fixed
// cost covers the server entry even when the URL itself is short.
type swaggerServerBudget int64

const (
	maxSwaggerServerBytes   swaggerServerBudget = 32 << 20
	swaggerServerEntryBytes                     = 128
)

func (b *swaggerServerBudget) reserve(urlBytes int64) error {
	if urlBytes > int64(*b)-swaggerServerEntryBytes {
		return fmt.Errorf("swagger server URL expansion limit exceeded")
	}
	*b -= swaggerServerBudget(urlBytes + swaggerServerEntryBytes)
	return nil
}

// For an implicit host the scheme alone is retained and emitted.
func (b *swaggerServerBudget) reserveSchemes(schemes []string, originBytes int64) error {
	for i, scheme := range schemes {
		if !validSwaggerScheme(scheme) {
			return fmt.Errorf("unsupported Swagger scheme at position %d", i+1)
		}
		// Swagger permits only four distinct schemes.
		if slices.Contains(schemes[:i], scheme) {
			return fmt.Errorf("duplicate Swagger scheme %q", scheme)
		}
		if err := b.reserve(originBytes + int64(len(scheme))); err != nil {
			return err
		}
	}
	return nil
}

func (p *Parser) parseV2(ctx context.Context, root *yaml.Node, budget swaggerServerBudget) (*model.API, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var doc Swagger20
	if err := root.Decode(&doc); err != nil {
		return nil, fmt.Errorf("swagger 2.0 parse failed: %w", err)
	}

	api := model.NewAPI()
	copyExtensions(api.Extensions, doc.Extensions)
	api.PathsExtensions = clonedExtensions(doc.PathsExtensions)
	api.Tags = tagsToModel(doc.Tags)
	api.ExternalDocs = externalDocsToModel(doc.ExternalDocs)
	api.Version = doc.Swagger
	api.Security = securityRequirementsToModel(doc.Security)
	for name := range doc.SecurityDefinitions {
		scheme := doc.SecurityDefinitions[name]
		converted, err := securitySchemeV2ToModel(&scheme)
		if err != nil {
			return nil, fmt.Errorf("security definition %q: %w", name, err)
		}
		api.Components.SecuritySchemes[name] = converted
	}

	// Info
	api.Info = model.Info{
		Title:          doc.Info.Title,
		Description:    doc.Info.Description,
		Version:        doc.Info.Version,
		TermsOfService: doc.Info.TermsOfService,
		Extensions:     clonedExtensions(doc.Info.Extensions),
	}
	if doc.Info.Contact != nil {
		api.Info.Contact = &model.Contact{
			Name:       doc.Info.Contact.Name,
			URL:        doc.Info.Contact.URL,
			Email:      doc.Info.Contact.Email,
			Extensions: clonedExtensions(doc.Info.Contact.Extensions),
		}
	}
	if doc.Info.License != nil {
		api.Info.License = &model.License{
			Name:       doc.Info.License.Name,
			URL:        doc.Info.License.URL,
			Extensions: clonedExtensions(doc.Info.License.Extensions),
		}
	}

	// Servers (Host + BasePath + Schemes -> Servers)
	var originBytes int64
	schemes := doc.Schemes
	if doc.Host != "" {
		originBytes = int64(len(doc.Host)) + int64(len(doc.BasePath)) + int64(len("://"))
		if len(schemes) == 0 {
			schemes = []string{"https"} // Default
		}
	}
	if err := budget.reserveSchemes(schemes, originBytes); err != nil {
		return nil, err
	}
	if doc.Host != "" {
		for _, scheme := range schemes {
			url := scheme + "://" + doc.Host + doc.BasePath
			api.Servers = append(api.Servers, model.Server{
				URL: url,
			})
		}
	} else if doc.BasePath != "" || len(doc.Schemes) > 0 {
		api.Swagger2Origin = &model.Swagger2Origin{BasePath: doc.BasePath, Schemes: doc.Schemes}
	}

	// Definitions -> Components/Schemas
	if doc.Definitions != nil {
		for name, schema := range doc.Definitions {
			api.Components.AddSchema(name, p.convertSchema(schema))
		}
	}

	for name := range doc.Parameters {
		param := doc.Parameters[name]
		resolved, err := resolveParameter(&param, doc.Parameters, "#/parameters/", nil)
		if err != nil {
			return nil, fmt.Errorf("parameter %q: %w", name, err)
		}
		converted := p.convertV2Parameters([]Parameter{resolved})[0]
		if converted.In == "body" || converted.In == "formData" {
			if api.Components.Swagger2Parameters == nil {
				api.Components.Swagger2Parameters = make(map[string]model.Parameter)
			}
			api.Components.Swagger2Parameters[name] = converted
			if converted.In == "body" {
				consumes := doc.Consumes
				if len(consumes) == 0 {
					consumes = []string{"application/json"}
				}
				content := make(map[string]model.MediaType, len(consumes))
				for _, ct := range consumes {
					content[ct] = model.MediaType{Schema: converted.Schema}
				}
				api.Components.RequestBodies[name] = model.RequestBody{Description: converted.Description, Required: converted.Required, Content: content, Extensions: clonedExtensions(converted.Extensions)}
			}
		} else {
			api.Components.Parameters[name] = converted
		}
	}
	produces := doc.Produces
	if len(produces) == 0 {
		produces = []string{"application/json"}
	}
	for name, response := range doc.Responses {
		resolved, err := resolveResponse(response, doc.Responses, "#/responses/", nil)
		if err != nil {
			return nil, fmt.Errorf("response %q: %w", name, err)
		}
		api.Components.Responses[name] = p.convertV2Response(resolved, produces)
	}

	// Paths
	for path, item := range doc.Paths {
		item, err := resolvePathV2(&item, &doc)
		if err != nil {
			return nil, fmt.Errorf("path %q: %w", path, err)
		}
		if err := validateV2ParameterSerialization(item.Parameters); err != nil {
			return nil, fmt.Errorf("path %q: %w", path, err)
		}
		for _, op := range []*Operation{item.Get, item.Post, item.Put, item.Delete, item.Patch, item.Head, item.Options} {
			if op != nil {
				if err := budget.reserveSchemes(op.Schemes, originBytes); err != nil {
					return nil, fmt.Errorf("path %.128q: %w", path, err)
				}
				if err := validateV2ParameterSerialization(op.Parameters); err != nil {
					return nil, fmt.Errorf("path %q: %w", path, err)
				}
			}
		}
		var pathParams, pathBodies []Parameter
		for i := range item.Parameters {
			param := &item.Parameters[i]
			if param.In == "body" || param.In == "formData" {
				pathBodies = append(pathBodies, *param)
			} else {
				pathParams = append(pathParams, *param)
			}
		}
		pi := model.PathItem{Parameters: p.convertV2Parameters(pathParams), Extensions: clonedExtensions(item.Extensions)}

		convertOp := func(op *Operation) *model.Operation {
			if op == nil {
				return nil
			}
			copyOp := *op
			copyOp.Parameters = append([]Parameter(nil), op.Parameters...)
			for i := range pathBodies {
				inherited := &pathBodies[i]
				found := false
				for j := range op.Parameters {
					param := &op.Parameters[j]
					if param.Name == inherited.Name && param.In == inherited.In {
						found = true
						break
					}
				}
				if !found {
					copyOp.Parameters = append(copyOp.Parameters, *inherited)
				}
			}
			converted := p.convertV2Operation(&copyOp, doc.Consumes, doc.Produces)
			if doc.Host == "" {
				converted.Swagger2HostSchemes = op.Schemes
			} else {
				for _, scheme := range op.Schemes {
					converted.Servers = append(converted.Servers, model.Server{URL: scheme + "://" + doc.Host + doc.BasePath})
				}
			}
			return converted
		}

		pi.Get = convertOp(item.Get)
		pi.Post = convertOp(item.Post)
		pi.Put = convertOp(item.Put)
		pi.Delete = convertOp(item.Delete)
		pi.Patch = convertOp(item.Patch)
		pi.Head = convertOp(item.Head)
		pi.Options = convertOp(item.Options)

		api.AddPath(path, &pi)
	}

	return api, nil
}

func (p *Parser) convertV2Operation(op *Operation, globalConsumes, globalProduces []string) *model.Operation {
	if op == nil {
		return nil
	}

	// Determine effective media types
	consumes := globalConsumes
	if len(op.Consumes) > 0 {
		consumes = op.Consumes
	}
	if len(consumes) == 0 {
		consumes = []string{"application/json"} // Default
	}

	produces := globalProduces
	if len(op.Produces) > 0 {
		produces = op.Produces
	}
	if len(produces) == 0 {
		produces = []string{"application/json"} // Default
	}

	res := &model.Operation{
		Tags:                op.Tags,
		Summary:             op.Summary,
		Description:         op.Description,
		OperationID:         op.OperationID,
		ExternalDocs:        externalDocsToModel(op.ExternalDocs),
		Deprecated:          op.Deprecated,
		Parameters:          p.convertV2Parameters(op.Parameters),
		Security:            securityRequirementsToModel(op.Security),
		Extensions:          clonedExtensions(op.Extensions),
		ResponsesExtensions: clonedExtensions(op.ResponsesExtensions),
	}

	// Swagger body parameters become request bodies in the shared model.
	var parameters []model.Parameter
	formSchema := &model.Schema{Type: model.TypeObject, Properties: make(map[string]*model.Schema)}
	for i := range res.Parameters {
		param := &res.Parameters[i]
		switch param.In {
		case "body":
			content := make(map[string]model.MediaType)
			for _, ct := range consumes {
				content[ct] = model.MediaType{
					Schema: param.Schema,
				}
			}

			res.RequestBody = &model.RequestBody{
				Ref: param.Ref, RefExtensions: clonedExtensions(param.RefExtensions),
				Description: param.Description,
				Required:    param.Required,
				Content:     content,
				Extensions:  clonedExtensions(param.Extensions),
			}
			res.RequestBody.CaptureReference()
		case "formData":
			schema := param.Schema
			if schema == nil {
				schema = &model.Schema{Type: model.TypeString}
			} else {
				copySchema := *schema
				schema = &copySchema
			}
			schema.Extensions = mergeReferenceExtensions(schema.Extensions, []map[string]interface{}{param.Extensions})
			if schema.Type == "file" {
				schema.Type = model.TypeString
				schema.Format = "binary"
			}
			formSchema.Properties[param.Name] = schema
			if param.Required {
				formSchema.Required = append(formSchema.Required, param.Name)
			}
		default:
			parameters = append(parameters, *param)
		}
	}
	if len(formSchema.Properties) > 0 {
		content := make(map[string]model.MediaType)
		for _, ct := range consumes {
			content[ct] = model.MediaType{Schema: formSchema}
		}
		res.RequestBody = &model.RequestBody{Content: content, Required: len(formSchema.Required) > 0}
	}
	res.Parameters = parameters

	if op.Responses != nil {
		res.Responses = make(model.Responses)
		for status, resp := range op.Responses {
			res.Responses[status] = p.convertV2Response(resp, produces)
		}
	}

	return res
}

func (p *Parser) convertV2Parameters(params []Parameter) []model.Parameter {
	result := make([]model.Parameter, 0, len(params))
	for i := range params {
		param := &params[i]
		mp := model.Parameter{
			Ref: param.sourceRef, RefExtensions: clonedExtensions(param.sourceRefExtensions),
			Name:            param.Name,
			In:              model.ParameterLocation(param.In),
			Description:     param.Description,
			Required:        param.Required,
			Deprecated:      param.Deprecated,
			AllowEmptyValue: param.AllowEmptyValue,
			Style:           param.Style,
			Example:         param.Example,
			Extensions:      clonedExtensions(param.Extensions),
		}
		if param.Explode != nil {
			mp.Explode, mp.ExplodeSet = *param.Explode, true
		}

		// Handle V2 body parameter specifically
		if param.In == "body" {
			if param.Schema != nil {
				mp.Schema = p.convertSchema(param.Schema)
			}
		} else {
			// Non-body Swagger parameters store type information directly; the model uses a schema.
			if param.Type != "" {
				mp.Schema = p.convertSchema(&Schema{
					Type: param.Type, Format: param.Format, Items: param.Items,
					numericLiterals: param.numericLiterals,
					Default:         param.Default, Enum: param.Enum,
					Minimum: param.Minimum, Maximum: param.Maximum, MultipleOf: param.MultipleOf,
					ExclusiveMinimum: param.ExclusiveMinimum, ExclusiveMaximum: param.ExclusiveMaximum,
					MinLength: param.MinLength, MaxLength: param.MaxLength, Pattern: param.Pattern,
					MinItems: param.MinItems, MaxItems: param.MaxItems, UniqueItems: param.UniqueItems,
				})
				if param.Type == "array" {
					applyV2CollectionFormat(&mp, param.CollectionFormat)
				}
			} else if param.Schema != nil {
				// Fallback if schema is somehow used
				mp.Schema = p.convertSchema(param.Schema)
			}
		}

		mp.CaptureReference()
		result = append(result, mp)
	}
	return result
}

//nolint:gocritic // Responses are copied deliberately when converting or resolving them.
func (p *Parser) convertV2Response(resp Response, produces []string) model.Response {
	res := model.Response{
		Ref: resp.sourceRef, RefExtensions: clonedExtensions(resp.sourceRefExtensions),
		Description: resp.Description,
		Content:     make(map[string]model.MediaType),
		Headers:     make(map[string]model.Header),
		Extensions:  clonedExtensions(resp.Extensions),
	}

	// Swagger response schemas apply to each produced media type.
	if resp.Schema != nil {
		for _, ct := range produces {
			res.Content[ct] = model.MediaType{
				Schema: p.convertSchema(resp.Schema),
			}
		}
	}

	for ct, example := range resp.Examples {
		media := res.Content[ct]
		media.Example = example
		res.Content[ct] = media
	}

	for name, h := range resp.Headers {
		header := model.Header{
			Description: h.Description,
			Required:    h.Required,
			Deprecated:  h.Deprecated,
			Extensions:  clonedExtensions(h.Extensions),
		}
		if h.Schema != nil {
			header.Schema = p.convertSchema(h.Schema)
		} else if h.Type != "" {
			header.Schema = p.convertV2SchemaFields(h.Type, h.Format, h.Items)
		}
		res.Headers[name] = header
	}

	res.CaptureReference()
	return res
}

func (p *Parser) convertV2SchemaFields(schemaType, format string, items *Schema) *model.Schema {
	schema := &model.Schema{
		Type:   model.SchemaType(schemaType),
		Format: format,
	}
	if items != nil {
		schema.Items = p.convertSchema(items)
	}
	return schema
}

// validateV2ParameterSerialization rejects Swagger array encodings for which the
// unified model and OpenAPI 3 output cannot express the original wire format.
func validateV2ParameterSerialization(params []Parameter) error {
	for i := range params {
		p := &params[i]
		if p.Type != "array" || p.In == "body" {
			continue
		}
		cf := p.CollectionFormat
		if cf == "" {
			cf = "csv"
		}
		supported := (p.In == "query" && (cf == "csv" || cf == "multi" || cf == "ssv" || cf == "pipes")) ||
			((p.In == "path" || p.In == "header") && cf == "csv")
		if !supported {
			return fmt.Errorf("parameter %q in %q: Swagger collectionFormat %q cannot be represented without loss", p.Name, p.In, cf)
		}
	}
	return nil
}

func applyV2CollectionFormat(param *model.Parameter, cf string) {
	param.ExplodeSet = true
	switch cf {
	case "multi":
		param.Style, param.Explode = "form", true
	case "ssv":
		param.Style = "spaceDelimited"
	case "pipes":
		param.Style = "pipeDelimited"
	default: // Swagger defaults to csv; OpenAPI 3 query defaults to explode=true.
		if param.In == model.ParameterInQuery {
			param.Style = "form"
		} else {
			param.Style = "simple"
		}
	}
}
