package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGeneratedContractsResolveAllPublicTypes(t *testing.T) {
	schemas, ts := generateModels()
	// Go names need not match public names (File -> FileRecord, PublicState ->
	// State, RuntimeInfo -> Runtime), including types moved into another package.
	var walk func(any)
	walk = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			if ref, ok := value["$ref"].(string); ok {
				name := strings.TrimPrefix(ref, "#/components/schemas/")
				if _, exists := schemas[name]; !exists {
					t.Errorf("unresolved contract reference: %s", ref)
				}
			}
			for _, child := range value {
				walk(child)
			}
		case []any:
			for _, child := range value {
				walk(child)
			}
		}
	}
	encoded, err := json.Marshal(map[string]any{"schemas": schemas, "paths": generatePaths()})
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	walk(decoded)
	for _, expected := range []string{"state: State;", "files: Array<FileRecord>;", "runtimes: Array<Runtime>;", "streams: Record<string, string>;", "targetBotIds?: Array<string>;"} {
		if !strings.Contains(ts, expected) {
			t.Errorf("client contract missing %q", expected)
		}
	}
	if strings.Contains(ts, "localPath") || strings.Contains(ts, "StoredFile") {
		t.Fatal("storage implementation leaked into generated client types")
	}
}

func TestDingTalkRetryContractDeclaresDeliveryPathParameter(t *testing.T) {
	path := generatePaths()["/v1/channels/dingtalk/deliveries/{delivery}/retry"].(map[string]any)
	op := path["post"].(map[string]any)
	parameters, _ := op["parameters"].([]any)
	if len(parameters) != 1 {
		t.Fatalf("expected a delivery path parameter, got %v", parameters)
	}
	parameter := parameters[0].(map[string]any)
	if parameter["name"] != "delivery" || parameter["in"] != "path" || parameter["required"] != true {
		t.Fatalf("unexpected retry path parameter: %v", parameter)
	}
}
