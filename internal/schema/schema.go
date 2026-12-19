// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

// Package schema validates one JSON document against a deliberately bounded
// subset of JSON Schema draft 2020-12.
//
// The bound is the point. A validator that silently ignores a keyword it does
// not implement reports success for a document the producer was told to meet a
// contract it never checked — a false pass, which is worse than no check. So
// this package REFUSES a schema that uses a constraint keyword outside the
// supported set, at parse time, naming the keyword. Annotation keywords
// (title, description, default, examples, $comment, readOnly, writeOnly,
// deprecated, format) are accepted and not enforced, because JSON Schema
// defines them as annotations.
//
// Supported constraints: type, enum, const, required, properties,
// additionalProperties, items, pattern, minLength, maxLength, minimum, maximum,
// minItems, maxItems, anyOf, oneOf.
//
// anyOf and oneOf are the one deliberate exception to the "one keyword, one
// check" shape: they compose SUBSCHEMAS, each parsed by this same bounded
// subset, so a nested unsupported keyword is still refused at parse time. They
// exist because a contract sometimes describes a document that is one of several
// alternatives -- a role-level envelope that carries route.archived or
// work.abandoned, never both -- and the alternative (declare every property,
// require none) accepts an empty document, which is the same false pass this
// bound exists to prevent.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
)

// ErrSchema classifies every refusal from this package.
var ErrSchema = errors.New("schema refused")

// MaxSchemaBytes bounds one schema document.
const MaxSchemaBytes = 1 << 20

// annotations are accepted and not enforced.
var annotations = map[string]bool{
	"$schema": true, "$id": true, "$comment": true,
	"title": true, "description": true, "default": true, "examples": true,
	"readOnly": true, "writeOnly": true, "deprecated": true, "format": true,
}

// constraints are accepted and enforced.
var constraints = map[string]bool{
	"type": true, "enum": true, "const": true,
	"required": true, "properties": true, "additionalProperties": true,
	"items":     true,
	"pattern":   true,
	"minLength": true, "maxLength": true,
	"minimum": true, "maximum": true,
	"minItems": true, "maxItems": true,
	"anyOf": true, "oneOf": true,
}

// Failure is one reason a document did not conform.
type Failure struct {
	// Path is the JSON pointer-ish path to the offending value ("$" for the
	// whole document, "$.delivery", "$.changedPaths[2]").
	Path string
	// Found renders what was actually there.
	Found string
	// Expected renders the shape the schema required.
	Expected string
}

func (f Failure) String() string {
	return fmt.Sprintf("at %s: expected %s, found %s", f.Path, f.Expected, f.Found)
}

// Schema is one parsed and bounded schema document.
type Schema struct {
	// Source is the path the schema was read from, carried so a diagnostic can
	// name the contract rather than only its complaint.
	Source string

	types      []string
	enum       []any
	constValue any
	hasConst   bool

	required   []string
	properties map[string]*Schema
	// additional is nil when the schema permits any additional property,
	// refuseAdditional is set when it permits none.
	additional       *Schema
	refuseAdditional bool

	items *Schema

	pattern   *regexp.Regexp
	minLength *int
	maxLength *int
	minimum   *float64
	maximum   *float64
	minItems  *int
	maxItems  *int

	anyOf []*Schema
	oneOf []*Schema
}

// Parse reads one schema document. It refuses malformed JSON, an unsupported
// constraint keyword, and a value of the wrong type for a supported keyword.
func Parse(source string, raw []byte) (*Schema, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, refuse(source, "schema is empty")
	}
	if len(raw) > MaxSchemaBytes {
		return nil, refuse(source, "schema exceeds %d bytes", MaxSchemaBytes)
	}
	s, err := parseNode(source, raw, "$")
	if err != nil {
		return nil, err
	}
	s.Source = source
	return s, nil
}

func parseNode(source string, raw json.RawMessage, path string) (*Schema, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var node map[string]json.RawMessage
	if err := decoder.Decode(&node); err != nil {
		return nil, refuse(source, "%s: schema node must be an object: %v", path, err)
	}
	if err := expectEnd(decoder); err != nil {
		return nil, refuse(source, "%s: %v", path, err)
	}
	s := &Schema{}
	for keyword := range node {
		if !annotations[keyword] && !constraints[keyword] {
			return nil, refuse(source, "%s: unsupported schema keyword %q; this validator refuses a constraint it does not enforce rather than silently passing a document that was never checked (supported: %s)",
				path, keyword, strings.Join(supportedKeywords(), ", "))
		}
	}
	// Deterministic order for stable error messages.
	keywords := make([]string, 0, len(node))
	for keyword := range node {
		keywords = append(keywords, keyword)
	}
	sort.Strings(keywords)
	for _, keyword := range keywords {
		if annotations[keyword] {
			continue
		}
		if err := s.apply(source, keyword, node[keyword], path); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Schema) apply(source, keyword string, raw json.RawMessage, path string) error {
	switch keyword {
	case "type":
		types, err := parseType(source, raw, path)
		if err != nil {
			return err
		}
		s.types = types
	case "enum":
		var values []any
		if err := decodeUseNumber(raw, &values); err != nil {
			return refuse(source, "%s.enum must be an array: %v", path, err)
		}
		if len(values) == 0 {
			return refuse(source, "%s.enum must not be empty", path)
		}
		s.enum = values
	case "const":
		var value any
		if err := decodeUseNumber(raw, &value); err != nil {
			return refuse(source, "%s.const is not valid JSON: %v", path, err)
		}
		s.constValue, s.hasConst = value, true
	case "required":
		var required []string
		if err := json.Unmarshal(raw, &required); err != nil {
			return refuse(source, "%s.required must be an array of strings: %v", path, err)
		}
		s.required = required
	case "properties":
		var properties map[string]json.RawMessage
		if err := json.Unmarshal(raw, &properties); err != nil {
			return refuse(source, "%s.properties must be an object: %v", path, err)
		}
		s.properties = map[string]*Schema{}
		for name, childRaw := range properties {
			child, err := parseNode(source, childRaw, path+".properties."+name)
			if err != nil {
				return err
			}
			s.properties[name] = child
		}
	case "additionalProperties":
		if bytes.Equal(bytes.TrimSpace(raw), []byte("true")) {
			return nil
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("false")) {
			s.refuseAdditional = true
			return nil
		}
		child, err := parseNode(source, raw, path+".additionalProperties")
		if err != nil {
			return err
		}
		s.additional = child
	case "items":
		child, err := parseNode(source, raw, path+".items")
		if err != nil {
			return err
		}
		s.items = child
	case "pattern":
		var pattern string
		if err := json.Unmarshal(raw, &pattern); err != nil {
			return refuse(source, "%s.pattern must be a string: %v", path, err)
		}
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			return refuse(source, "%s.pattern is not a valid regular expression: %v", path, err)
		}
		s.pattern = compiled
	case "minLength", "maxLength", "minItems", "maxItems":
		value, err := parseNonNegativeInt(source, raw, path+"."+keyword)
		if err != nil {
			return err
		}
		switch keyword {
		case "minLength":
			s.minLength = &value
		case "maxLength":
			s.maxLength = &value
		case "minItems":
			s.minItems = &value
		case "maxItems":
			s.maxItems = &value
		}
	case "anyOf", "oneOf":
		var branches []json.RawMessage
		if err := json.Unmarshal(raw, &branches); err != nil {
			return refuse(source, "%s.%s must be an array of schemas: %v", path, keyword, err)
		}
		if len(branches) == 0 {
			return refuse(source, "%s.%s must not be empty; a union with no alternative accepts nothing", path, keyword)
		}
		parsed := make([]*Schema, 0, len(branches))
		for index, branchRaw := range branches {
			child, err := parseNode(source, branchRaw, fmt.Sprintf("%s.%s[%d]", path, keyword, index))
			if err != nil {
				return err
			}
			parsed = append(parsed, child)
		}
		if keyword == "anyOf" {
			s.anyOf = parsed
		} else {
			s.oneOf = parsed
		}
	case "minimum", "maximum":
		value, err := parseNumber(source, raw, path+"."+keyword)
		if err != nil {
			return err
		}
		if keyword == "minimum" {
			s.minimum = &value
		} else {
			s.maximum = &value
		}
	}
	return nil
}

// Validate reports the first reason document does not conform, or nil.
func (s *Schema) Validate(document any) *Failure {
	if s == nil {
		return nil
	}
	return s.validate(document, "$")
}

func (s *Schema) validate(document any, path string) *Failure {
	if s.hasConst && !equalJSON(s.constValue, document) {
		return &Failure{Path: path, Found: render(document), Expected: fmt.Sprintf("the constant %s", render(s.constValue))}
	}
	if len(s.enum) > 0 {
		matched := false
		for _, candidate := range s.enum {
			if equalJSON(candidate, document) {
				matched = true
				break
			}
		}
		if !matched {
			return &Failure{Path: path, Found: render(document), Expected: "one of " + renderList(s.enum)}
		}
	}
	if len(s.types) > 0 && !s.matchesAnyType(document) {
		return &Failure{Path: path, Found: render(document), Expected: "a JSON " + strings.Join(s.types, " or ")}
	}
	if len(s.anyOf) > 0 {
		matched := 0
		for _, branch := range s.anyOf {
			if branch.validate(document, path) == nil {
				matched++
			}
		}
		if matched == 0 {
			return &Failure{Path: path, Found: render(document), Expected: fmt.Sprintf("a document matching at least one of the %d anyOf alternatives", len(s.anyOf))}
		}
	}
	if len(s.oneOf) > 0 {
		matched := 0
		for _, branch := range s.oneOf {
			if branch.validate(document, path) == nil {
				matched++
			}
		}
		if matched != 1 {
			return &Failure{Path: path, Found: render(document), Expected: fmt.Sprintf("a document matching exactly one of the %d oneOf alternatives, not %d", len(s.oneOf), matched)}
		}
	}
	switch value := document.(type) {
	case map[string]any:
		return s.validateObject(value, path)
	case []any:
		return s.validateArray(value, path)
	case string:
		return s.validateString(value, path)
	case json.Number:
		return s.validateNumber(value, path)
	case float64:
		return s.validateNumber(json.Number(trimFloat(value)), path)
	}
	return nil
}

func (s *Schema) validateObject(value map[string]any, path string) *Failure {
	// Undeclared properties are reported before missing ones. A producer that
	// wrote a required field under the wrong key (a literal "a.b.c" property is
	// the measured case) learns the names the schema accepts, which is the fix;
	// "x is required" alone would not tell them their key was the problem.
	names := make([]string, 0, len(value))
	for name := range value {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		child, declared := s.properties[name]
		switch {
		case declared:
			if failure := child.validate(value[name], path+"."+name); failure != nil {
				return failure
			}
		case s.refuseAdditional:
			return &Failure{Path: path + "." + name, Found: render(value[name]), Expected: "no such property; the schema declares only " + declaredList(s.properties)}
		case s.additional != nil:
			if failure := s.additional.validate(value[name], path+"."+name); failure != nil {
				return failure
			}
		}
	}
	for _, name := range s.required {
		if _, ok := value[name]; !ok {
			return &Failure{Path: path, Found: "object without " + quote(name), Expected: "the required property " + quote(name)}
		}
	}
	return nil
}

func (s *Schema) validateArray(value []any, path string) *Failure {
	if s.minItems != nil && len(value) < *s.minItems {
		return &Failure{Path: path, Found: fmt.Sprintf("%d items", len(value)), Expected: fmt.Sprintf("at least %d items", *s.minItems)}
	}
	if s.maxItems != nil && len(value) > *s.maxItems {
		return &Failure{Path: path, Found: fmt.Sprintf("%d items", len(value)), Expected: fmt.Sprintf("at most %d items", *s.maxItems)}
	}
	if s.items != nil {
		for index, item := range value {
			if failure := s.items.validate(item, fmt.Sprintf("%s[%d]", path, index)); failure != nil {
				return failure
			}
		}
	}
	return nil
}

func (s *Schema) validateString(value string, path string) *Failure {
	length := len([]rune(value))
	if s.minLength != nil && length < *s.minLength {
		return &Failure{Path: path, Found: fmt.Sprintf("a string of %d characters", length), Expected: fmt.Sprintf("at least %d characters", *s.minLength)}
	}
	if s.maxLength != nil && length > *s.maxLength {
		return &Failure{Path: path, Found: fmt.Sprintf("a string of %d characters", length), Expected: fmt.Sprintf("at most %d characters", *s.maxLength)}
	}
	if s.pattern != nil && !s.pattern.MatchString(value) {
		return &Failure{Path: path, Found: render(value), Expected: "a string matching " + quote(s.pattern.String())}
	}
	return nil
}

func (s *Schema) validateNumber(value json.Number, path string) *Failure {
	number, err := value.Float64()
	if err != nil {
		return &Failure{Path: path, Found: string(value), Expected: "a JSON number"}
	}
	if s.minimum != nil && number < *s.minimum {
		return &Failure{Path: path, Found: string(value), Expected: fmt.Sprintf("a number >= %v", *s.minimum)}
	}
	if s.maximum != nil && number > *s.maximum {
		return &Failure{Path: path, Found: string(value), Expected: fmt.Sprintf("a number <= %v", *s.maximum)}
	}
	return nil
}

func (s *Schema) matchesAnyType(document any) bool {
	for _, declared := range s.types {
		if matchesType(declared, document) {
			return true
		}
	}
	return false
}

func matchesType(declared string, document any) bool {
	switch declared {
	case "null":
		return document == nil
	case "boolean":
		_, ok := document.(bool)
		return ok
	case "string":
		_, ok := document.(string)
		return ok
	case "array":
		_, ok := document.([]any)
		return ok
	case "object":
		_, ok := document.(map[string]any)
		return ok
	case "number":
		switch document.(type) {
		case json.Number, float64:
			return true
		}
		return false
	case "integer":
		switch value := document.(type) {
		case json.Number:
			parsed, err := value.Float64()
			return err == nil && parsed == math.Trunc(parsed)
		case float64:
			return value == math.Trunc(value)
		}
		return false
	}
	return false
}

func parseType(source string, raw json.RawMessage, path string) ([]string, error) {
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		if !validTypeName(one) {
			return nil, refuse(source, "%s.type: unknown JSON type %q", path, one)
		}
		return []string{one}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil, refuse(source, "%s.type must be a string or an array of strings", path)
	}
	if len(many) == 0 {
		return nil, refuse(source, "%s.type array must not be empty", path)
	}
	for _, name := range many {
		if !validTypeName(name) {
			return nil, refuse(source, "%s.type: unknown JSON type %q", path, name)
		}
	}
	return many, nil
}

func validTypeName(name string) bool {
	switch name {
	case "null", "boolean", "string", "array", "object", "number", "integer":
		return true
	}
	return false
}

func parseNonNegativeInt(source string, raw json.RawMessage, path string) (int, error) {
	var value int
	if err := json.Unmarshal(raw, &value); err != nil || value < 0 {
		return 0, refuse(source, "%s must be a non-negative integer", path)
	}
	return value, nil
}

func parseNumber(source string, raw json.RawMessage, path string) (float64, error) {
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, refuse(source, "%s must be a number", path)
	}
	return value, nil
}

func decodeUseNumber(raw json.RawMessage, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return decoder.Decode(target)
}

func expectEnd(decoder *json.Decoder) error {
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("schema node has trailing content")
	}
	return nil
}

// equalJSON compares two decoded JSON values by their canonical form, so a
// json.Number and a float64 that denote the same number are equal.
func equalJSON(left, right any) bool {
	return canonical(left) == canonical(right)
}

func canonical(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(encoded)
}

func render(value any) string { return canonical(value) }

func renderList(values []any) string {
	rendered := make([]string, 0, len(values))
	for _, value := range values {
		rendered = append(rendered, canonical(value))
	}
	return strings.Join(rendered, " | ")
}

func declaredList(properties map[string]*Schema) string {
	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "no properties"
	}
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, quote(name))
	}
	return strings.Join(quoted, ", ")
}

func quote(value string) string { return fmt.Sprintf("%q", value) }

func trimFloat(value float64) string {
	if value == math.Trunc(value) && math.Abs(value) < 1e15 {
		return fmt.Sprintf("%d", int64(value))
	}
	return fmt.Sprintf("%v", value)
}

func supportedKeywords() []string {
	supported := make([]string, 0, len(constraints)+len(annotations))
	for keyword := range constraints {
		supported = append(supported, keyword)
	}
	for keyword := range annotations {
		supported = append(supported, keyword)
	}
	sort.Strings(supported)
	return supported
}

func refuse(source, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrSchema, source, fmt.Sprintf(format, args...))
}
