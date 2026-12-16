package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

// ConfigSchema is the deliberately small JSON Schema subset the host validates.
// AdditionalProperties defaults to false. Unsupported keywords are not advertised.
type ConfigSchema struct {
	Properties           map[string]ConfigProperty `json:"properties"`
	Required             []string                  `json:"required,omitempty"`
	AdditionalProperties bool                      `json:"additionalProperties,omitempty"`
}
type ConfigProperty struct {
	Titles       map[string]string `json:"titles,omitempty"`
	Description  string            `json:"description,omitempty"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
	Type         string            `json:"type"`
	Title        string            `json:"title,omitempty"`
	Default      json.RawMessage   `json:"default,omitempty"`
	Minimum      *float64          `json:"minimum,omitempty"`
	Maximum      *float64          `json:"maximum,omitempty"`
	Enum         []json.RawMessage `json:"enum,omitempty"`
}

func (p ConfigProperty) validate(v json.RawMessage) error {
	var decoded any
	if err := json.Unmarshal(v, &decoded); err != nil {
		return err
	}
	valid := false
	switch p.Type {
	case "string":
		_, valid = decoded.(string)
	case "boolean":
		_, valid = decoded.(bool)
	case "number", "integer":
		n, ok := decoded.(float64)
		valid = ok
		if ok {
			if p.Type == "integer" && n != math.Trunc(n) {
				valid = false
			}
			if p.Minimum != nil && n < *p.Minimum {
				valid = false
			}
			if p.Maximum != nil && n > *p.Maximum {
				valid = false
			}
		}
	default:
		return errors.New("unsupported configuration property type")
	}
	if !valid {
		return errors.New("configuration value has invalid type or range")
	}
	if len(p.Enum) > 0 {
		matched := false
		normalized, _ := json.Marshal(decoded)
		for _, option := range p.Enum {
			var obj any
			if json.Unmarshal(option, &obj) == nil {
				b, _ := json.Marshal(obj)
				matched = matched || bytes.Equal(b, normalized)
			}
		}
		if !matched {
			return errors.New("configuration value not in enum")
		}
	}
	return nil
}
func (m Manifest) ComposeConfig(raw json.RawMessage) (json.RawMessage, error) {
	values := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &values); err != nil || values == nil {
			return nil, errors.New("configuration must be an object")
		}
	}
	if m.ConfigSchema != nil {
		schema := m.ConfigSchema
		for k, p := range schema.Properties {
			if _, ok := values[k]; !ok && len(p.Default) > 0 {
				values[k] = p.Default
			}
		}
		for _, k := range schema.Required {
			if _, ok := values[k]; !ok {
				return nil, fmt.Errorf("missing configuration %s", k)
			}
		}
		for k, v := range values {
			p, ok := schema.Properties[k]
			if !ok {
				if !schema.AdditionalProperties {
					return nil, fmt.Errorf("unknown configuration %s", k)
				}
				continue
			}
			if err := p.validate(v); err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
		}
	}
	return json.Marshal(values)
}
