// Package settings describes the active settings of a program, without its secrets.
package settings

import "strings"

// Definition is a setting that a program reads from its environment.
type Definition struct {
	Name, Default, Description string
	// Secret values are never told, only whether there is one.
	Secret bool
}

// Setting is the active value of a definition.
type Setting struct {
	Name string `json:"name"`
	// Description is in English. The control plane adds the ones of the gateways.
	Description string `json:"description,omitempty"`
	// Value is empty when the setting has none, or when it is hidden.
	Value   string `json:"value,omitempty"`
	Default string `json:"default,omitempty"`
	// Changed is true when the value is not the default one.
	Changed bool `json:"changed"`
	Hidden  bool `json:"hidden"`
}

// Read returns the active value of each definition, in the same order.
func Read(definitions []Definition, getenv func(string) string) []Setting {
	list := make([]Setting, 0, len(definitions))
	for _, d := range definitions {
		value := getenv(d.Name)
		if value == "" {
			value = d.Default
		}
		s := Setting{
			Name: d.Name, Description: d.Description, Value: value, Default: d.Default,
			Changed: value != d.Default, Hidden: d.Secret || holdsSecret(value),
		}
		if s.Hidden {
			s.Value = ""
		}
		list = append(list, s)
	}
	return list
}

// holdsSecret finds an address with an account or parameters, such as
// https://user:password@example.com. It does not parse it: an address that is not valid
// may hold a password too.
func holdsSecret(value string) bool {
	_, address, isAddress := strings.Cut(value, "://")
	return isAddress && strings.ContainsAny(address, "@?")
}

// Describe adds the descriptions that the settings of a gateway come without. A newer
// gateway may have settings that are not known here.
func Describe(list []Setting, definitions []Definition) []Setting {
	descriptions := map[string]string{}
	for _, d := range definitions {
		descriptions[d.Name] = d.Description
	}
	described := make([]Setting, len(list))
	for i, s := range list {
		s.Description = descriptions[s.Name]
		described[i] = s
	}
	return described
}
