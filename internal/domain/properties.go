package domain

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const MaxProperties = 64

var propertyKey = regexp.MustCompile("^[A-Za-z0-9._-]{1,128}$")

type PropertyEntry struct {
	Key, Value string
}

func ValidatePropertyKey(key string) error {
	if !propertyKey.MatchString(key) {
		return InvalidInput("property key must match [A-Za-z0-9._-]{1,128}")
	}
	return nil
}

func ValidateProperties(entries []PropertyEntry) error {
	if len(entries) > MaxProperties {
		return InvalidInput("at most 64 properties are allowed")
	}
	keys := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if err := ValidatePropertyKey(entry.Key); err != nil {
			return err
		}
		if !utf8.ValidString(entry.Value) || utf8.RuneCountInString(entry.Value) > 1024 || strings.ContainsRune(entry.Value, 0) {
			return InvalidInput("property value must contain at most 1024 characters and no NUL")
		}
		if keys[entry.Key] {
			return InvalidInput("duplicate property key")
		}
		keys[entry.Key] = true
	}
	return nil
}

func ParsePropertyFilters(values []string) ([]PropertyEntry, error) {
	entries := make([]PropertyEntry, 0, len(values))
	for _, value := range values {
		key, val, found := strings.Cut(value, "=")
		if !found {
			return nil, InvalidInput("property filters must use key=value")
		}
		entries = append(entries, PropertyEntry{Key: key, Value: val})
	}
	if err := ValidateProperties(entries); err != nil {
		return nil, err
	}
	slices.SortFunc(entries, func(a, b PropertyEntry) int { return strings.Compare(a.Key, b.Key) })
	return entries, nil
}
