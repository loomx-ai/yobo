package execution

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"yobo/server/internal/engine"
)

const maxBatchReads = 4

func readBatchTool() engine.ToolSpec {
	item := schema(object{
		"tool": object{"type": "string", "enum": []string{"read_file", "list_files"}},
		"path": field("Relative path within the working directory, or attachment:ID for read_file"),
	}, "tool", "path")
	return engine.ToolSpec{
		Name:        "read_batch",
		Description: "When several independent file reads or directory listings have known paths, submit them together. Returns one output or error per call in request order.",
		Schema:      schema(object{"calls": object{"type": "array", "items": item, "minItems": 1, "maxItems": maxBatchReads}}, "calls"),
	}
}

func readBatch(ctx context.Context, raw json.RawMessage, read func(tool, path string) (string, error)) (string, error) {
	var request struct {
		Calls []struct{ Tool, Path string }
	}
	if len(raw) > 128<<10 || json.Unmarshal(raw, &request) != nil || len(request.Calls) == 0 || len(request.Calls) > maxBatchReads {
		return "", errors.New("Expected one to four read calls.")
	}
	for _, call := range request.Calls {
		if (call.Tool != "read_file" && call.Tool != "list_files") || call.Path == "" {
			return "", errors.New("Each call must specify read_file or list_files and a path.")
		}
	}
	results := make([]map[string]string, len(request.Calls))
	var reads sync.WaitGroup
	for i, call := range request.Calls {
		reads.Go(func() {
			value, err := read(call.Tool, call.Path)
			if err != nil {
				results[i] = map[string]string{"error": err.Error()}
			} else {
				results[i] = map[string]string{"output": value}
			}
		})
	}
	reads.Wait()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return marshal(results), nil
}
