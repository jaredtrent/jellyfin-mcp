package jellyfin

import (
	"log"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
)

// SchemaFor generates a cleaned JSON schema for T with unnecessary "null" union
// types stripped from optional properties.
func SchemaFor[T any]() *jsonschema.Schema {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		log.Fatalf("schema generation failed: %v", err)
	}
	cleanSchema(schema)
	return schema
}

// WithEnums generates a cleaned JSON schema for T and applies enum constraints
// to the specified fields.
func WithEnums[T any](enums map[string][]any) *jsonschema.Schema {
	return WithEnumsFiltered[T](enums, nil)
}

// WithEnumsFiltered generates a cleaned JSON schema for T, optionally keeping
// only the JSON property names in keepProps (when non-nil), and applies enum
// constraints to the specified fields.
func WithEnumsFiltered[T any](enums map[string][]any, keepProps []string) *jsonschema.Schema {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		log.Fatalf("schema generation failed: %v", err)
	}
	if keepProps != nil && schema.Properties != nil {
		keep := make(map[string]bool, len(keepProps))
		for _, k := range keepProps {
			keep[k] = true
		}
		for k := range schema.Properties {
			if !keep[k] {
				delete(schema.Properties, k)
			}
		}
		if len(schema.Required) > 0 {
			filtered := schema.Required[:0]
			for _, r := range schema.Required {
				if keep[r] {
					filtered = append(filtered, r)
				}
			}
			schema.Required = filtered
		}
	}
	for field, values := range enums {
		if prop, ok := schema.Properties[field]; ok {
			prop.Enum = slices.Clone(values)
		}
	}
	cleanSchema(schema)
	return schema
}

// WithPropBounds sets Minimum and/or Maximum on a named property of schema when
// that property exists, leaving nil bounds unset.
func WithPropBounds(schema *jsonschema.Schema, prop string, minVal, maxVal *float64) {
	if schema == nil || schema.Properties == nil {
		return
	}
	p, ok := schema.Properties[prop]
	if !ok || p == nil {
		return
	}
	if minVal != nil {
		p.Minimum = minVal
	}
	if maxVal != nil {
		p.Maximum = maxVal
	}
}

// isEmptyValueSchema reports whether ap is an unconstrained `{}` schema
// emitted for `any` map values (`map[string]any`). Omitting additionalProperties
// on a freeform `{"type":"object"}` has identical JSON Schema semantics while
// keeping MCP tool definitions compact.
func isEmptyValueSchema(ap *jsonschema.Schema) bool {
	return ap != nil &&
		ap.Type == "" &&
		len(ap.Types) == 0 &&
		len(ap.Properties) == 0 &&
		ap.Items == nil &&
		ap.AdditionalProperties == nil &&
		ap.Ref == "" &&
		len(ap.Enum) == 0
}

func stripNullUnion(s *jsonschema.Schema) {
	if s != nil && len(s.Types) == 2 && slices.Contains(s.Types, "null") {
		for _, t := range s.Types {
			if t != "null" {
				s.Type = t
				s.Types = nil
				break
			}
		}
	}
}

// cleanSchema recursively removes redundant "null" union types on optional
// object properties (those not listed in Required). Optional fields carry
// omitempty and are omitted rather than serialized as null, while required
// slices/maps keep their nullable union so zero-value validation succeeds.
func cleanSchema(s *jsonschema.Schema) {
	if s == nil {
		return
	}
	for _, def := range s.Defs {
		cleanSchema(def)
	}
	if s.Items != nil {
		stripNullUnion(s.Items)
		cleanSchema(s.Items)
	}
	if s.AdditionalProperties != nil {
		cleanSchema(s.AdditionalProperties)
	}
	if (s.Type == "object" || slices.Contains(s.Types, "object")) && len(s.Properties) == 0 && isEmptyValueSchema(s.AdditionalProperties) {
		s.AdditionalProperties = nil
	}
	if len(s.Properties) == 0 {
		return
	}
	req := make(map[string]bool, len(s.Required))
	for _, r := range s.Required {
		req[r] = true
	}
	for name, prop := range s.Properties {
		if prop == nil {
			continue
		}
		if !req[name] {
			stripNullUnion(prop)
		}
		cleanSchema(prop)
	}
}
