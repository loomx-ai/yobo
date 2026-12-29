// Generate public schemas and TypeScript from the actual Go wire types.
package main

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
)

func main() {
	root := flag.String("root", "..", "repository root")
	flag.Parse()
	generateSync(*root)
	schemas, ts := generateModels()
	api := map[string]any{
		"openapi":  "3.1.0",
		"info":     map[string]string{"title": "Yobo local API", "version": "0.1.0"},
		"security": []any{map[string]any{"localBearer": []string{}}},
		"paths":    generatePaths(),
		"components": map[string]any{
			"schemas":         schemas,
			"securitySchemes": map[string]any{"localBearer": map[string]string{"type": "http", "scheme": "bearer"}},
		},
	}
	writeJSON(filepath.Join(*root, "server/contracts/openapi.json"), api)
	eventSchema := schemas["Event"].(map[string]any)
	eventSchema["properties"].(map[string]any)["objects"].(map[string]any)["items"] = map[string]any{"$ref": "#/definitions/EventObject"}
	writeJSON(filepath.Join(*root, "server/contracts/event.schema.json"), map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"title":   "Yobo event envelope", "$ref": "#/definitions/Event",
		"definitions": map[string]any{"Event": schemas["Event"], "EventObject": schemas["EventObject"]},
	})
	if err := os.WriteFile(filepath.Join(*root, "apps/shared/schema.ts"), []byte(ts), 0644); err != nil {
		panic(err)
	}
}

func writeJSON(path string, value any) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		panic(err)
	}
	if err = os.WriteFile(path, append(data, '\n'), 0644); err != nil {
		panic(err)
	}
}
