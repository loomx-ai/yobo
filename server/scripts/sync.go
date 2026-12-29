package main

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"yobo/server/internal/devicesync"
)

// Read the dispatch cases themselves. A second handwritten registry would
// allow the protocol and permission tests to miss the same new operation.
func generateSync(root string) {
	file, err := parser.ParseFile(token.NewFileSet(), "internal/devicesync/commands.go", nil, 0)
	if err != nil {
		panic(err)
	}
	var names []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "command" {
			continue
		}
		for _, stmt := range fn.Body.List {
			sw, ok := stmt.(*ast.SwitchStmt)
			if !ok {
				continue
			}
			tag, ok := sw.Tag.(*ast.SelectorExpr)
			if !ok || tag.Sel.Name != "Type" {
				continue
			}
			for _, item := range sw.Body.List {
				for _, expr := range item.(*ast.CaseClause).List {
					name, err := strconv.Unquote(expr.(*ast.BasicLit).Value)
					if err != nil || slices.Contains(names, name) {
						panic("invalid or duplicate sync command")
					}
					names = append(names, name)
				}
			}
		}
	}
	if len(names) == 0 {
		panic("missing sync dispatcher")
	}
	template, err := os.ReadFile("contracts/sync.openapi.json")
	if err != nil {
		panic(err)
	}
	var doc struct {
		Paths map[string]struct {
			Post struct{ Parameters []json.RawMessage }
		}
		Components struct {
			Schemas map[string]json.RawMessage
		}
	}
	if err = json.Unmarshal(template, &doc); err != nil {
		panic(err)
	}
	var command map[string]any
	old := doc.Components.Schemas["Command"]
	if err = json.Unmarshal(old, &command); err != nil {
		panic(err)
	}
	command["properties"].(map[string]any)["type"] = map[string]any{"enum": names}
	var payloads string
	command["allOf"], payloads = syncPayloads(names)
	template = replaceSyncSchema(template, old, command, "      ")
	found := false
	for _, parameter := range doc.Paths["/commands"].Post.Parameters {
		var param struct{ Name string }
		if json.Unmarshal(parameter, &param) == nil && param.Name == "sendMode" {
			template = replaceSyncSchema(template, parameter, map[string]any{
				"name": "sendMode", "in": "query", "schema": map[string]any{"type": "string", "enum": []string{"online"}},
				"description": "Use online for ordinary conversation messages, including outbox delivery after reconnect. After an uncertain result, look up the receipt first. Only retry on command_not_recorded, with the same command ID and data epoch. An ordinary message can refresh a stale workspaceRef and join the current run queue. Omit for explicit run, question, edit and handoff targets.",
			}, "          ")
			found = true
		}
	}
	if !found {
		panic("missing sync sendMode parameter")
	}
	if err = os.WriteFile(filepath.Join(root, "server/contracts/sync.openapi.json"), template, 0644); err != nil {
		panic(err)
	}
	ts := "// Generated from the host dispatcher and payload contracts. Run make contracts.\nexport type CommandType =\n  | \"" + strings.Join(names, "\"\n  | \"") + "\";\n\n" + payloads
	if err = os.WriteFile(filepath.Join(root, "apps/shared/sync-commands.ts"), []byte(ts), 0644); err != nil {
		panic(err)
	}
}

func replaceSyncSchema(doc, old []byte, value any, indent string) []byte {
	if len(old) == 0 || bytes.Count(doc, old) != 1 {
		panic("ambiguous sync schema")
	}
	data, err := json.MarshalIndent(value, indent, "  ")
	if err != nil {
		panic(err)
	}
	return bytes.Replace(doc, old, data, 1)
}

func syncPayloads(names []string) ([]any, string) {
	contracts := devicesync.PayloadContracts()
	var rules []any
	ts := "export type SyncPayloads = {\n"
	for _, name := range names {
		contract, ok := contracts[name]
		if !ok {
			continue
		}
		delete(contracts, name)
		var schemas []any
		var variants []string
		var keys []string
		for _, v := range contract.Variants {
			for _, key := range slices.Concat(v.Required, v.Optional) {
				if !slices.Contains(keys, key) {
					keys = append(keys, key)
				}
			}
		}
		for _, v := range contract.Variants {
			properties := map[string]any{}
			var fields []string
			for _, key := range keys {
				optional := ""
				if !slices.Contains(v.Required, key) {
					if !slices.Contains(v.Optional, key) {
						// Excess-property checks alone accept keys from other union members.
						fields = append(fields, key+"?: never")
						continue
					}
					optional = "?"
				}
				schema, typ := syncField(reflect.TypeOf(contract.Input), key, v)
				properties[key] = schema
				fields = append(fields, key+optional+": "+typ)
			}
			schemas = append(schemas, object(properties, v.Required...))
			variants = append(variants, "{ "+strings.Join(fields, "; ")+" }")
		}
		rules = append(rules, map[string]any{
			"if":   map[string]any{"properties": map[string]any{"type": map[string]any{"const": name}}},
			"then": map[string]any{"properties": map[string]any{"payload": map[string]any{"oneOf": schemas}}},
		})
		ts += "  " + strconv.Quote(name) + ":\n    | " + strings.Join(variants, "\n    | ") + ";\n"
	}
	if len(contracts) != 0 {
		panic("payload contract for unknown sync command")
	}
	return rules, ts + "};\n"
}

func syncField(input reflect.Type, key string, variant devicesync.PayloadVariant) (any, string) {
	for i := range input.NumField() {
		f := input.Field(i)
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != key {
			continue
		}
		switch key {
		case "quote":
			// The sync document has its own components, independent of the local API.
			q := f.Type.Elem()
			id, idType := syncField(q, "messageId", variant)
			text, textType := syncField(q, "text", variant)
			return object(map[string]any{"messageId": id, "text": text}, "messageId", "text"),
				"{ messageId: " + idType + "; text: " + textType + " }"
		case "action":
			actions := devicesync.RoutineActions()
			return map[string]any{"type": "string", "enum": actions}, "\"" + strings.Join(actions, "\" | \"") + "\""
		case "messageVersion", "tailVersion":
			return map[string]any{"type": "string", "minLength": 64, "maxLength": 64}, "string"
		case "expectedNameRevision", "expectedInstructionRevision", "executionRevision":
			minimum := 0
			if slices.Contains(variant.Required, key) {
				minimum = 1
			}
			return map[string]any{"type": "integer", "minimum": minimum}, "number"
		}
		if variant.NonEmpty(key) {
			return map[string]any{"type": "string", "minLength": 1}, "string"
		}
		return field(f.Type)
	}
	panic("missing sync payload field " + input.Name() + "." + key)
}
