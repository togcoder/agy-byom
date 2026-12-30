package protocol

import (
	"encoding/json"
	"reflect"
	"testing"
)

func toolCtxReq(decls ...GeminiFunctionDeclaration) *GeminiRequest {
	return &GeminiRequest{
		Tools: []GeminiTool{{FunctionDeclarations: decls}},
	}
}

func objSchema(props map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": props}
}

func TestNormalizeOutgoingToolCallStringifiedObjects(t *testing.T) {
	req := toolCtxReq(
		GeminiFunctionDeclaration{
			Name: "call_mcp_tool",
			Parameters: objSchema(map[string]any{
				"ServerName": map[string]any{"type": "string"},
				"Arguments":  map[string]any{"description": "untyped on purpose"},
			}),
		},
		GeminiFunctionDeclaration{
			Name: "run_workflow",
			ParametersJsonSchema: objSchema(map[string]any{
				"Args":   map[string]any{"type": "OBJECT"},
				"Script": map[string]any{"type": "string"},
			}),
		},
		GeminiFunctionDeclaration{
			Name: "configure",
			Parameters: objSchema(map[string]any{
				"settings": map[string]any{"type": []any{"object", "null"}},
				"either":   map[string]any{"anyOf": []any{map[string]any{"type": "object"}, map[string]any{"type": "null"}}},
				"flexible": map[string]any{"anyOf": []any{map[string]any{"type": "object"}, map[string]any{"type": "string"}}},
				"union":    map[string]any{"type": []any{"object", "string"}},
			}),
		},
	)
	ctx := NewToolResponseContext(req)

	cases := []struct {
		name string
		tool string
		args map[string]any
		want map[string]any
	}{
		{
			name: "mcp untyped Arguments parses",
			tool: "call_mcp_tool",
			args: map[string]any{"ServerName": "srv", "Arguments": `{"Uri":"file:///x"}`},
			want: map[string]any{"ServerName": "srv", "Arguments": map[string]any{"Uri": "file:///x"}},
		},
		{
			name: "uppercase OBJECT schema parses",
			tool: "run_workflow",
			args: map[string]any{"Args": ` {"a":1} `, "Script": `{"not":"parsed"}`},
			want: map[string]any{"Args": map[string]any{"a": float64(1)}, "Script": `{"not":"parsed"}`},
		},
		{
			name: "union with null parses, string unions stay",
			tool: "configure",
			args: map[string]any{
				"settings": `{"k":true}`,
				"either":   `{"k":1}`,
				"flexible": `{"k":1}`,
				"union":    `{"k":1}`,
			},
			want: map[string]any{
				"settings": map[string]any{"k": true},
				"either":   map[string]any{"k": float64(1)},
				"flexible": `{"k":1}`,
				"union":    `{"k":1}`,
			},
		},
		{
			name: "malformed JSON stays untouched",
			tool: "run_workflow",
			args: map[string]any{"Args": `{"a":1`},
			want: map[string]any{"Args": `{"a":1`},
		},
		{
			name: "non-object strings stay untouched",
			tool: "run_workflow",
			args: map[string]any{"Args": `[1,2]`},
			want: map[string]any{"Args": `[1,2]`},
		},
		{
			name: "undeclared tool keeps args as-is",
			tool: "unknown_tool",
			args: map[string]any{"whatever": `{"a":1}`},
			want: map[string]any{"whatever": `{"a":1}`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeOutgoingToolCall(tc.tool, tc.args, ctx)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestNormalizeOutgoingToolCallNeverParsesExplicitStrings(t *testing.T) {
	req := toolCtxReq(GeminiFunctionDeclaration{
		Name: "write_file",
		Parameters: objSchema(map[string]any{
			"Path":    map[string]any{"type": "string"},
			"Content": map[string]any{"type": "STRING"},
		}),
	})
	ctx := NewToolResponseContext(req)
	args := map[string]any{
		"Path":    "/repo/main.go",
		"Content": `{"a":1}`,
	}
	got := NormalizeOutgoingToolCall("write_file", args, ctx)
	if s, ok := got["Content"].(string); !ok || s != `{"a":1}` {
		t.Fatalf("explicit string Content was coerced: %#v", got["Content"])
	}
	if got["Path"] != "/repo/main.go" {
		t.Fatalf("Path mangled: %#v", got["Path"])
	}
}

func TestNormalizeOutgoingToolCallNestedObjectRecursion(t *testing.T) {
	req := toolCtxReq(GeminiFunctionDeclaration{
		Name: "outer",
		Parameters: objSchema(map[string]any{
			"config": objSchema(map[string]any{
				"inner": map[string]any{"type": "object"},
				"label": map[string]any{"type": "string"},
			}),
		}),
	})
	ctx := NewToolResponseContext(req)
	args := map[string]any{
		"config": `{"inner":"{\"deep\":true}","label":"{\"stay\":1}"}`,
	}
	got := NormalizeOutgoingToolCall("outer", args, ctx)
	cfg, ok := got["config"].(map[string]any)
	if !ok {
		t.Fatalf("outer object not coerced: %#v", got["config"])
	}
	inner, ok := cfg["inner"].(map[string]any)
	if !ok || inner["deep"] != true {
		t.Fatalf("nested object not coerced: %#v", cfg["inner"])
	}
	if cfg["label"] != `{"stay":1}` {
		t.Fatalf("nested string param coerced: %#v", cfg["label"])
	}
}

func TestNormalizeOutgoingToolCallDoesNotMutateInput(t *testing.T) {
	req := toolCtxReq(GeminiFunctionDeclaration{
		Name:       "run_workflow",
		Parameters: objSchema(map[string]any{"Args": map[string]any{"type": "object"}}),
	})
	ctx := NewToolResponseContext(req)
	args := map[string]any{"Args": `{"a":1}`}
	_ = NormalizeOutgoingToolCall("run_workflow", args, ctx)
	if args["Args"] != `{"a":1}` {
		t.Fatalf("input map mutated: %#v", args)
	}
}

func TestNormalizeOutgoingToolCallNilContextAndNilArgs(t *testing.T) {
	args := map[string]any{"a": `{"b":1}`}
	if got := NormalizeOutgoingToolCall("x", args, nil); !reflect.DeepEqual(got, args) {
		t.Fatalf("nil context must pass args through: %#v", got)
	}
	if got := NormalizeOutgoingToolCall("x", nil, NewToolResponseContext(nil)); got == nil || len(got) != 0 {
		t.Fatalf("nil args must yield a non-nil empty map: %#v", got)
	}
}

func TestArtifactMetadataStripping(t *testing.T) {
	artifactDir := "/home/dev/.gemini/antigravity/brain/conv-123"
	req := &GeminiRequest{
		SystemInstruction: &GeminiContent{Parts: []GeminiPart{{
			Text: "App Data Directory: /home/dev/.gemini/antigravity\nArtifact Directory Path: " + artifactDir + "\nMore text.",
		}}},
		Tools: []GeminiTool{{FunctionDeclarations: []GeminiFunctionDeclaration{
			{Name: "write_file"}, {Name: "edit_file"}, {Name: "write_to_file"},
			{Name: "replace_file_content"}, {Name: "multi_replace_file_content"},
		}}},
	}
	ctx := NewToolResponseContext(req)
	if ctx.ArtifactDir != artifactDir {
		t.Fatalf("artifact dir not detected: %q", ctx.ArtifactDir)
	}

	meta := map[string]any{"Summary": "s", "UserFacing": true}
	cases := []struct {
		name     string
		tool     string
		path     any // nil = omit path
		pathKey  string
		metaKey  string
		wantMeta bool
	}{
		{"workspace write_file strips", "write_file", "/repo/notes.md", "Path", "ArtifactMetadata", false},
		{"workspace edit_file strips", "edit_file", "/repo/main.go", "Path", "ArtifactMetadata", false},
		{"write_to_file TargetFile strips", "write_to_file", "/repo/out.txt", "TargetFile", "artifactMetadata", false},
		{"replace_file_content strips", "replace_file_content", "/repo/a.go", "TargetFile", "ArtifactMetadata", false},
		{"multi_replace strips", "multi_replace_file_content", "/repo/b.go", "TargetFile", "ArtifactMetadata", false},
		{"lowercase path key strips", "write_file", "/repo/c.md", "path", "ArtifactMetadata", false},
		{"genuine artifact keeps", "write_file", artifactDir + "/report.md", "Path", "ArtifactMetadata", true},
		{"artifact dir itself keeps", "write_file", artifactDir, "Path", "ArtifactMetadata", true},
		{"system_generated strips", "write_file", artifactDir + "/.system_generated/logs/t.jsonl", "Path", "ArtifactMetadata", false},
		{"scratch strips", "write_file", artifactDir + "/scratch/tmp.py", "Path", "ArtifactMetadata", false},
		{"other conversation artifact keeps", "write_file", "/home/dev/.gemini/antigravity/brain/other-conv/x.md", "Path", "ArtifactMetadata", true},
		{"missing path fails closed", "write_file", nil, "Path", "ArtifactMetadata", true},
		{"empty path fails closed", "write_file", "  ", "Path", "ArtifactMetadata", true},
		{"windows workspace strips", "write_file", `C:\Users\dev\repo\main.go`, "Path", "ArtifactMetadata", false},
		{"windows artifact keeps", "write_file", `C:\Users\dev\.gemini\antigravity\brain\conv-9\plan.md`, "Path", "ArtifactMetadata", true},
		{"windows scratch strips", "write_file", `C:\Users\dev\.gemini\antigravity\brain\conv-9\scratch\x.py`, "Path", "ArtifactMetadata", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{
				"Content":  "body",
				"Edits":    []any{map[string]any{"Target": "a", "Replacement": "b"}},
				tc.metaKey: meta,
			}
			if tc.path != nil {
				args[tc.pathKey] = tc.path
			}
			got := NormalizeOutgoingToolCall(tc.tool, args, ctx)
			_, hasUpper := got["ArtifactMetadata"]
			_, hasLower := got["artifactMetadata"]
			if hasMeta := hasUpper || hasLower; hasMeta != tc.wantMeta {
				t.Fatalf("metadata present=%v, want %v (args=%#v)", hasMeta, tc.wantMeta, got)
			}
			if got["Content"] != "body" {
				t.Fatalf("Content lost: %#v", got)
			}
			if !reflect.DeepEqual(got["Edits"], args["Edits"]) {
				t.Fatalf("Edits lost: %#v", got["Edits"])
			}
			if tc.path != nil && got[tc.pathKey] != tc.path {
				t.Fatalf("path lost: %#v", got[tc.pathKey])
			}
		})
	}
}

func TestArtifactMetadataKeptForNonFileTools(t *testing.T) {
	ctx := NewToolResponseContext(&GeminiRequest{})
	args := map[string]any{"ArtifactMetadata": map[string]any{"Summary": "s"}}
	got := NormalizeOutgoingToolCall("some_other_tool", args, ctx)
	if _, ok := got["ArtifactMetadata"]; !ok {
		t.Fatal("non-file tools must keep ArtifactMetadata")
	}
}

func TestArtifactDirDetectedFromUserText(t *testing.T) {
	req := &GeminiRequest{
		Contents: []GeminiContent{
			{Role: "model", Parts: []GeminiPart{{Text: "Artifact Directory Path: /wrong/dir"}}},
			{Role: "user", Parts: []GeminiPart{{Text: "prefix\nArtifact Directory Path: `/right/dir`\nsuffix"}}},
		},
	}
	ctx := NewToolResponseContext(req)
	if ctx.ArtifactDir != "/right/dir" {
		t.Fatalf("user-text artifact dir not detected: %q", ctx.ArtifactDir)
	}
	args := map[string]any{"Path": "/right/dir/a.md", "ArtifactMetadata": map[string]any{}}
	if got := NormalizeOutgoingToolCall("write_file", args, ctx); got["ArtifactMetadata"] == nil {
		t.Fatal("artifact write inside detected user-text dir must keep metadata")
	}
}

func TestNormalizeOutgoingToolCallJSONRoundTrip(t *testing.T) {
	req := toolCtxReq(GeminiFunctionDeclaration{
		Name:       "call_mcp_tool",
		Parameters: objSchema(map[string]any{"Arguments": map[string]any{}}),
	})
	ctx := NewToolResponseContext(req)
	got := NormalizeOutgoingToolCall("call_mcp_tool", map[string]any{"Arguments": `{"n":2}`}, ctx)
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if _, ok := back["Arguments"].(map[string]any); !ok {
		t.Fatalf("normalized args do not round-trip as an object: %s", b)
	}
}

func TestNormalizeJSONSchemaPreservesNestedFreeFormObject(t *testing.T) {
	// Root object with no properties still synthesizes an empty properties map.
	rootEmpty := normalizeJSONSchema(map[string]any{"type": "OBJECT"})
	if props, ok := rootEmpty["properties"].(map[string]any); !ok || len(props) != 0 {
		t.Fatalf("expected root empty object to get properties:{}, got %#v", rootEmpty)
	}

	// Nested object with no properties (e.g. call_mcp_tool.Arguments) must stay
	// open-ended so OpenAI/Codex backends do not strip keys to {}.
	in := map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"ServerName": map[string]any{"type": "STRING"},
			"ToolName":   map[string]any{"type": "STRING"},
			"Arguments":  map[string]any{"type": "OBJECT", "description": "Arguments to pass to the tool."},
		},
		"required": []any{"ServerName", "ToolName", "Arguments"},
	}
	got := normalizeJSONSchema(in)
	props := got["properties"].(map[string]any)
	argSchema := props["Arguments"].(map[string]any)
	if argSchema["type"] != "object" {
		t.Fatalf("expected lowercase type object, got %#v", argSchema["type"])
	}
	if _, hasProps := argSchema["properties"]; hasProps {
		t.Fatalf("nested free-form object must not get synthesized empty properties, got %#v", argSchema)
	}
}
