package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// ListWarning identifies a foreign record that could not be inspected.
type ListWarning struct{ ObjectID, Reason, Code string }

func listEntries(raw []byte) ([]json.RawMessage, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("decoding object list: %w", err)
	}
	if entries == nil {
		return nil, errors.New("expected an object list, received null")
	}
	return entries, nil
}

func listIdentity(entry json.RawMessage, idField string) (map[string]json.RawMessage, string, *ListWarning) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(entry, &fields) != nil || fields == nil {
		return nil, "", &ListWarning{"", "entry is not an object", "foreign_entry_unreadable"}
	}
	var id string
	if json.Unmarshal(fields[idField], &id) != nil || strings.TrimSpace(id) == "" {
		// A numeric ID is malformed but can still identify the entry in a warning.
		var number json.Number
		_ = json.Unmarshal(fields[idField], &number)
		return fields, "", &ListWarning{number.String(), "entry has no readable string ID", "foreign_entry_unreadable"}
	}
	return fields, id, nil
}

// FindInList fully decodes neither the match nor foreign objects. An unreadable
// identity prevents the caller from treating a missing match as proof of absence.
func FindInList(raw []byte, idField, id string) (entry json.RawMessage, found, incomplete bool, warnings []ListWarning, err error) {
	entries, err := listEntries(raw)
	if err != nil {
		return nil, false, false, nil, err
	}
	for _, candidate := range entries {
		_, candidateID, warning := listIdentity(candidate, idField)
		if warning != nil {
			warnings = append(warnings, *warning)
		} else if candidateID == id {
			entry = candidate
		}
	}
	return entry, entry != nil, len(warnings) > 0, warnings, nil
}

// NATOwnership describes protected records without decoding their rule fields.
type NATOwnership struct {
	IsSystem        bool   `json:"is_system"`
	IsSystemDefault bool   `json:"is_system_default"`
	ManagedBy       string `json:"managed_by"`
}

func (o NATOwnership) Protected() bool {
	return o.IsSystem || o.IsSystemDefault || o.ManagedBy != ""
}

// FindIdentical compares the supplied input fields, omitting protected records.
func FindIdentical(raw []byte, idField string, want map[string]any) (string, bool, []ListWarning, error) {
	entries, err := listEntries(raw)
	if err != nil {
		return "", false, nil, err
	}
	// Use the JSON types for comparison (e.g. int and int64 are both numbers).
	encoded, err := json.Marshal(want)
	if err != nil {
		return "", false, nil, fmt.Errorf("encoding comparison input: %w", err)
	}
	var expected map[string]any
	if err := json.Unmarshal(encoded, &expected); err != nil {
		return "", false, nil, fmt.Errorf("decoding comparison input: %w", err)
	}
	var warnings []ListWarning
	for _, entry := range entries {
		fields, id, warning := listIdentity(entry, idField)
		if warning != nil {
			warnings = append(warnings, *warning)
			continue
		}
		var ownership NATOwnership
		if err := json.Unmarshal(entry, &ownership); err != nil {
			warnings = append(warnings, ListWarning{id, "entry has invalid ownership fields", "foreign_entry_unreadable"})
			continue
		}
		if ownership.Protected() {
			continue
		}
		identical := true
		for key, value := range expected {
			var actual any
			if raw, present := fields[key]; present {
				if err := json.Unmarshal(raw, &actual); err != nil ||
					(actual != nil && value != nil && reflect.TypeOf(actual) != reflect.TypeOf(value)) {
					warnings = append(warnings, ListWarning{id, "entry has an invalid comparison field", "foreign_entry_unreadable"})
					identical = false
					break
				}
			}
			identical = identical && reflect.DeepEqual(actual, value)
		}
		if identical {
			return id, true, warnings, nil
		}
	}
	return "", false, warnings, nil
}
