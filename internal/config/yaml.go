package config

import "go.yaml.in/yaml/v3"

// DecodeYAML reads the first document of a YAML or JSON text. A date stays the text that
// was written, as in YAML 1.2 and in the portal: "2023-06-01" can be the version of an
// API, and the library would turn it into "2023-06-01T00:00:00Z".
func DecodeYAML(content []byte, value any) error {
	var document yaml.Node
	if err := yaml.Unmarshal(content, &document); err != nil {
		return err
	}
	keepDates(&document)
	return document.Decode(value)
}

func keepDates(node *yaml.Node) {
	if node.ShortTag() == "!!timestamp" {
		node.SetString(node.Value)
	}
	for _, child := range node.Content {
		keepDates(child)
	}
}
