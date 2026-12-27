package config

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
)

// Action is what happens to an entity in a change.
type Action string

// Actions of a change.
const (
	ActionCreate Action = "create"
	ActionUpdate Action = "update"
	ActionDelete Action = "delete"
)

// Change is one difference between two configurations.
type Change struct {
	Action Action `json:"action"`
	Kind   Kind   `json:"kind"`
	Name   string `json:"name"`
	Entity Entity `json:"-"`
}

// Diff lists the changes that bring a workspace to the declared state, given
// its current entities. Existing entities keep their identifier.
func (d *Declaration) Diff(current []Entity) []Change {
	var changes []Change
	for _, kind := range Kinds {
		wanted, declared := d.Entities[kind]
		if !declared {
			continue
		}
		existing := map[string]Entity{}
		for _, e := range current {
			if e.Workspace == d.Workspace && e.Kind == kind && !d.keeps(e) {
				existing[e.Name] = e
			}
		}
		changes = append(changes, diffKind(kind, wanted, existing)...)
	}
	return changes
}

// diffKind compares the entities of one kind. It empties existing.
func diffKind(kind Kind, wanted []Entity, existing map[string]Entity) []Change {
	var changes []Change
	for _, e := range wanted {
		old, exists := existing[e.Name]
		delete(existing, e.Name)
		switch {
		case !exists:
			changes = append(changes, Change{ActionCreate, kind, e.Name, e})
		case !sameDocument(old.Spec, e.Spec):
			old.Spec = e.Spec
			changes = append(changes, Change{ActionUpdate, kind, e.Name, old})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(existing)) {
		changes = append(changes, Change{ActionDelete, kind, name, existing[name]})
	}
	return changes
}

// ApplyChanges returns the entities after the changes.
func ApplyChanges(entities []Entity, changes []Change) []Entity {
	touched := map[string]Change{}
	for _, change := range changes {
		touched[change.Entity.ID] = change
	}
	result := make([]Entity, 0, len(entities)+len(changes))
	for _, e := range entities {
		change, changed := touched[e.ID]
		switch {
		case !changed:
			result = append(result, e)
		case change.Action == ActionUpdate:
			result = append(result, change.Entity)
		}
	}
	for _, change := range changes {
		if change.Action == ActionCreate {
			result = append(result, change.Entity)
		}
	}
	return result
}

// sameDocument compares JSON documents without regard to formatting, since the
// database reorders keys.
func sameDocument(a, b json.RawMessage) bool {
	var left, right any
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil {
		return false
	}
	return reflect.DeepEqual(left, right)
}
