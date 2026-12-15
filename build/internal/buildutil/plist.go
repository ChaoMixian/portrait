package buildutil

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
)

// Plist marshals the metadata types used by native Apple build resources.
// Dictionary ordering is stable so repeated generation is reproducible.
func Plist(value map[string]any) ([]byte, error) {
	var output bytes.Buffer
	output.WriteString(xml.Header)
	output.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n<plist version=\"1.0\">\n")
	encoder := xml.NewEncoder(&output)
	encoder.Indent("", "  ")
	if err := encodePlist(encoder, value); err != nil {
		return nil, err
	}
	if err := encoder.Flush(); err != nil {
		return nil, err
	}
	output.WriteString("\n</plist>\n")
	return output.Bytes(), nil
}

func encodePlist(encoder *xml.Encoder, value any) error {
	element := func(name string, body func() error) error {
		start := xml.StartElement{Name: xml.Name{Local: name}}
		if err := encoder.EncodeToken(start); err != nil {
			return err
		}
		if err := body(); err != nil {
			return err
		}
		return encoder.EncodeToken(start.End())
	}
	text := func(name, value string) error {
		return element(name, func() error { return encoder.EncodeToken(xml.CharData(value)) })
	}
	switch value := value.(type) {
	case map[string]any:
		return element("dict", func() error {
			keys := make([]string, 0, len(value))
			for key := range value {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				if err := text("key", key); err != nil {
					return err
				}
				if err := encodePlist(encoder, value[key]); err != nil {
					return err
				}
			}
			return nil
		})
	case []string:
		values := make([]any, len(value))
		for i, item := range value {
			values[i] = item
		}
		return encodePlist(encoder, values)
	case []any:
		return element("array", func() error {
			for _, item := range value {
				if err := encodePlist(encoder, item); err != nil {
					return err
				}
			}
			return nil
		})
	case string:
		return text("string", value)
	case int:
		return text("integer", strconv.Itoa(value))
	case bool:
		name := "false"
		if value {
			name = "true"
		}
		return element(name, func() error { return nil })
	default:
		return fmt.Errorf("unsupported plist value %T", value)
	}
}

func WritePlist(path string, value map[string]any) error {
	data, err := Plist(value)
	if err != nil {
		return err
	}
	return WriteFile(path, data, 0644)
}
