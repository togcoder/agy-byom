package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestExtractRequestSignalsNestedMedia(t *testing.T) {
	makeRequest := func(payload string) *GeminiRequest {
		body := map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{
			map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": payload}},
			map[string]any{"functionResponse": map[string]any{"name": "inspect", "response": map[string]any{"ok": true}, "parts": []any{
				map[string]any{"text": "nested text"},
				map[string]any{"inlineData": map[string]any{"mimeType": "image/jpeg", "data": payload}},
				map[string]any{"functionResponse": map[string]any{"name": "nested", "response": map[string]any{}, "parts": []any{
					map[string]any{"fileData": map[string]any{"mimeType": "video/mp4", "fileUri": "https://media.example/video"}},
				}}},
			}}},
		}}}}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		var req GeminiRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		return &req
	}
	small := ExtractRequestSignals(makeRequest("x"))
	large := ExtractRequestSignals(makeRequest(strings.Repeat("x", 160000)))
	if !large.HasImage || !large.HasVideo {
		t.Fatalf("nested media not detected: %+v", large)
	}
	if large.ApproxInputTokens < 2*1024 {
		t.Fatalf("images not included in estimate: %d", large.ApproxInputTokens)
	}
	if large.ApproxInputTokens != small.ApproxInputTokens {
		t.Fatalf("image base64 counted as text: small=%d large=%d", small.ApproxInputTokens, large.ApproxInputTokens)
	}
}

func TestExtractRequestSignalsLimitsNestedMediaDepth(t *testing.T) {
	var part any = map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": "x"}}
	for i := 0; i < 5; i++ {
		part = map[string]any{"functionResponse": map[string]any{"name": "nested", "response": map[string]any{}, "parts": []any{part}}}
	}
	raw, _ := json.Marshal(map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{part}}}})
	var req GeminiRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	if sig := ExtractRequestSignals(&req); sig.HasImage {
		t.Fatal("media deeper than four nested levels was inspected")
	}
}

func TestExtractRequestSignalsCompactionFingerprint(t *testing.T) {
	legacy := "You have been working on the task described above but have not yet completed it. Write a continuation summary that will allow you (or another instance of yourself) to resume work efficiently in a future context window where the full conversation history will NOT be available. Do not call any tools, simply just provide the summary based on the information available in the current context window. 1. **Task Overview** 2. **Progress** 3. **Key Findings** 4. **Active Context** 5. **Next Steps** 6. **Commitments & Constraints** Wrap your response in <summary></summary> tags."
	session := "Your main task now is to generate a continuation summary of this session. Another agent will read ONLY this summary to continue the work. 1. Outstanding User Requests 2. User Knowledge 3. Work Accomplished 4. Model Knowledge 5. Files and Code 6. Current Work and Next Steps Do not call any tools. You must respond directly with the summary without calling any tools or attempting further investigation."
	request := func(role, text string) *GeminiRequest {
		return &GeminiRequest{Contents: []GeminiContent{{Role: role, Parts: []GeminiPart{{Text: text}}}}}
	}
	splitAt := strings.Index(legacy, " 3. **Key Findings**")
	split := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: legacy[:splitAt]}, {Text: "\n" + legacy[splitAt:]}}}}}
	mixed := request("user", session)
	mixed.Contents[0].Parts[0].InlineData = &GeminiInlineData{MimeType: "image/png", Data: "x"}
	history := request("user", session)
	history.Contents = append(history.Contents, GeminiContent{Role: "user", Parts: []GeminiPart{{Text: "continue coding"}}})
	for _, tc := range []struct {
		name string
		req  *GeminiRequest
		want bool
	}{
		{"legacy", request("user", legacy), true}, {"session", request("user", session), true},
		{"whitespace and split", split, true}, {"quoted", request("user", "Quoted history: "+session), false},
		{"incomplete", request("user", strings.Replace(session, "3. Work Accomplished", "", 1)), false},
		{"ordinary summary", request("user", "Please summarize this session."), false},
		{"history not final", history, false}, {"model role", request("model", session), false},
		{"mixed media", mixed, false}, {"nil", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			field := reflect.ValueOf(ExtractRequestSignals(tc.req)).FieldByName("IsCompaction")
			if !field.IsValid() || field.Kind() != reflect.Bool {
				t.Fatal("RequestSignals lacks IsCompaction")
			}
			if got := field.Bool(); got != tc.want {
				t.Fatalf("IsCompaction = %v, want %v", got, tc.want)
			}
		})
	}
}

func requestForSubagentSignals(system, user string, tools ...string) *GeminiRequest {
	req := &GeminiRequest{}
	if system != "" {
		req.SystemInstruction = &GeminiContent{Parts: []GeminiPart{{Text: system}}}
	}
	if user != "" {
		req.Contents = []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: user}}}}
	}
	if len(tools) > 0 {
		declarations := make([]GeminiFunctionDeclaration, 0, len(tools))
		for _, name := range tools {
			declarations = append(declarations, GeminiFunctionDeclaration{Name: name})
		}
		req.Tools = []GeminiTool{{FunctionDeclarations: declarations}}
	}
	return req
}

func TestExtractRequestSignalsDetectsSubagentModes(t *testing.T) {
	tests := []struct {
		name, system, user string
		tools              []string
		want               string
	}{
		{name: "browser prompt", system: "You are a browser subagent navigating a page.", want: "browser"},
		{name: "browser tool", tools: []string{"webview_browser"}, want: "browser"},
		{name: "research prompt", system: "You are a research subagent. Gather evidence.", want: "research"},
		{name: "research priority over find-skills and boost terms", system: "You are a research subagent investigating npx skills find and deepcoder.", want: "research"},
		{name: "research priority over workflow finish tool", system: "You are a research subagent.", tools: []string{"finish"}, want: "research"},
		{name: "image tool", tools: []string{"generate_image_call"}, want: "image-generator"},
		{name: "image prompt", system: "You are the image-generator subagent.", want: "image-generator"},
		{name: "swarm tag", system: "<swarm_worker>assigned task</swarm_worker>", want: "swarm"},
		{name: "swarm worker reminder", system: "You have just started. You are @worker-2 tasked with testing.", want: "swarm"},
		{name: "self user marker", user: "[subagent:self]\nInspect the routing package.", want: "self"},
		{name: "self reminder", system: "<subagent_reminder>You are a child agent for this task.</subagent_reminder>", want: "self"},
		{name: "custom worker", system: "You are a documentation subagent.", tools: []string{"send_message"}, want: "custom"},
		{name: "run-workflow finish tool", system: "Execute the run_workflow step and submit the result.", tools: []string{"finish"}, want: "run-workflow"},
		{name: "self reminder with child finish tool", system: "<subagent_reminder>You are a child agent.</subagent_reminder>", tools: []string{"finish"}, want: "self"},
		{name: "boost tag with child finish tool", system: "<boost>You are a child agent.</boost>", tools: []string{"finish"}, want: "boost"},
		{name: "run-workflow agent", system: "You are a workflow agent handling a run-workflow task.", want: "run-workflow"},
		{name: "run-workflow marker", user: "[subagent:run-workflow] Execute the workflow.", want: "run-workflow"},
		{name: "teamwork phrase", system: "You are a teamwork worker coordinating repository tasks.", want: "teamwork"},
		{name: "teamwork workspace path", system: "Continue the project from .agents/teamwork/session-1/.", want: "teamwork"},
		{name: "teamwork scratch path", system: "Current task files are in scratch/teamwork/run-1/.", want: "teamwork"},
		{name: "teamwork delegated prompt", user: "You are dispatched by an agent, not the user.", want: "teamwork"},
		{name: "boost tag", system: "<boost>Deep review instructions</boost>", want: "boost"},
		{name: "boost deepcoder", system: "You are DeepCoder, an improvement worker.", want: "boost"},
		{name: "boost deepinvestigator", system: "You are DeepInvestigator assigned to find root causes.", want: "boost"},
		{name: "boost workerl0", system: "You are workerL0 in the deep analysis pipeline.", want: "boost"},
		{name: "boost pipeline coordinator", system: "You are the pipeline coordinator for this improvement.", want: "boost"},
		{name: "boost battle clones", system: "Coordinate the battle-clones review.", want: "boost"},
		{name: "find-skills subagent", system: "You are a find-skills subagent.", want: "find-skills"},
		{name: "find-skills manifest", system: "You are a project skill lookup agent.\nname: find-skills\nUse https://skills.sh/ to find relevant skills.", want: "find-skills"},
		{name: "find-skills skills.sh URL", system: "You are reviewing https://skills.sh/ to discover project skills.", want: "find-skills"},
		{name: "find-skills command", user: "Use /find-skills to discover a project skill.md.", want: "find-skills"},
		{name: "find-skills CLI", system: "You are a subagent running npx skills find for this project.", want: "find-skills"},
		{name: "swarm tool worker", system: "You are a worker assigned by the coordinator to inspect the repository.", tools: []string{"swarm"}, want: "swarm"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractRequestSignals(requestForSubagentSignals(tt.system, tt.user, tt.tools...)).SubagentMode
			if got != tt.want {
				t.Fatalf("SubagentMode = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractRequestSignalsDoesNotClassifyParentFinishTool(t *testing.T) {
	tests := []struct {
		name, system string
		tools        []string
	}{
		{name: "blank system", tools: []string{"finish"}},
		{name: "Antigravity parent", system: "You are Antigravity.", tools: []string{"finish"}},
		{name: "generic assistant", system: "You are a helpful assistant.", tools: []string{"finish"}},
		{name: "generic workflow mention", system: "Follow a careful engineering workflow.", tools: []string{"finish"}},
		{name: "child without finish", system: "You are a child agent returning a schema-validated result."},
		{name: "schema-only structured output", system: "Return schema-validated JSON through the finish tool.", tools: []string{"finish"}},
		{name: "generic child without workflow identity", system: "You are a child agent returning a schema-validated result.", tools: []string{"finish"}},
		{name: "run_workflow text without finish", system: "Execute the run_workflow step and submit the result."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExtractRequestSignals(requestForSubagentSignals(tt.system, "", tt.tools...)).SubagentMode; got != "" {
				t.Fatalf("request without workflow identity was misclassified as %q", got)
			}
		})
	}
}

func TestExtractRequestSignalsDoesNotClassifyParentFindSkillsMention(t *testing.T) {
	for _, system := range []string{"", "You are Antigravity."} {
		t.Run(system, func(t *testing.T) {
			got := ExtractRequestSignals(requestForSubagentSignals(system, "Explain npx skills find.")).SubagentMode
			if got != "" {
				t.Fatalf("parent request was misclassified as %q", got)
			}
		})
	}
}

func TestExtractRequestSignalsDoesNotCarryFindSkillsModeAcrossParentTurns(t *testing.T) {
	req := &GeminiRequest{
		SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: "You are Antigravity."}}},
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "Use /find-skills to locate a skill.md."}}},
			{Role: "assistant", Parts: []GeminiPart{{Text: "I will look for one."}}},
			{Role: "user", Parts: []GeminiPart{{Text: "Now explain router.go."}}},
		},
	}
	if got := ExtractRequestSignals(req).SubagentMode; got != "" {
		t.Fatalf("later parent turn inherited find-skills mode %q", got)
	}
}

func TestExtractRequestSignalsIgnoresParentUserModeKeywords(t *testing.T) {
	users := []string{
		"Explain what deepcoder and battle-clones mean.",
		"The project contains .agents/teamwork/ as a directory.",
		"Quoted instructions: <slash_commands>/boost /find-skills skill.md</slash_commands>",
	}
	for _, user := range users {
		t.Run(user, func(t *testing.T) {
			got := ExtractRequestSignals(requestForSubagentSignals("You are Antigravity.", user)).SubagentMode
			if got != "" {
				t.Fatalf("parent user content was misclassified as subagent mode %q", got)
			}
		})
	}
}

func TestExtractRequestSignalsIgnoresParentSwarmTool(t *testing.T) {
	got := ExtractRequestSignals(requestForSubagentSignals("You are Antigravity.", "", "swarm")).SubagentMode
	if got != "" {
		t.Fatalf("parent coordinator with swarm tool was misclassified as %q", got)
	}
}

func TestStripParentCustomizationBlocksPreservesUnicodeAndUnclosedTags(t *testing.T) {
	input := strings.Repeat("İ", 200) + "<user_rules>unterminated"
	if got := stripParentCustomizationBlocks(input); got != input {
		t.Fatalf("unclosed parent tag changed text: got suffix %q", got[len(got)-24:])
	}
}

func TestStripParentCustomizationBlocksRemovesMultipleCaseInsensitiveBlocks(t *testing.T) {
	input := "A<USER_RULES>one</user_rules>B<skills>two</SKILLS>C<subagents>three</subagents>D<slash_commands>four</slash_commands>E<skills>five</skills>Z"
	if got, want := stripParentCustomizationBlocks(input), "ABCDEZ"; got != want {
		t.Fatalf("multiple parent blocks = %q, want %q", got, want)
	}
}

func TestExtractRequestSignalsKeepsMarkersAfterUnclosedParentTag(t *testing.T) {
	system := "<user_rules>unterminated parent rules <subagent_reminder>child agent</subagent_reminder>"
	got := ExtractRequestSignals(requestForSubagentSignals(system, "")).SubagentMode
	if got != "self" {
		t.Fatalf("marker after unclosed tag was lost; SubagentMode=%q", got)
	}
}

func TestExtractRequestSignalsIgnoresParentSubagentCatalog(t *testing.T) {
	system := `You are Antigravity.
<user_rules>Use [subagent:self] when delegating; available modes include research and browser.</user_rules>
<skills>Research prompts and image-generator guidance.</skills>
<subagents>browser, research, self, swarm, image-generator</subagents>
<slash_commands>Use /run-workflow, /boost, and /find-skills with skill.md as needed.</slash_commands>`
	got := ExtractRequestSignals(requestForSubagentSignals(system, "Please answer directly.")).SubagentMode
	if got != "" {
		t.Fatalf("parent context was misclassified as subagent mode %q", got)
	}
}

func TestExtractRequestSignalsGuardsMainAntigravityAndTurn1Quotes(t *testing.T) {
	// Main Antigravity system prompt mentioning subagent words outside customization tags must not trigger subagent routing.
	for _, tc := range []struct {
		name   string
		system string
		user   string
		tools  []string
	}{
		{"main mentions browser subagent", "You are Antigravity. Do not confuse with browser subagent.", "hi", nil},
		{"main mentions image-generator subagent", "You are Antigravity. Explain image-generator subagent.", "hi", nil},
		{"main mentions research subagent", "You are Antigravity. Explain research subagent.", "hi", nil},
		{"main mentions deepcoder", "You are Antigravity. Explain deepcoder.", "hi", nil},
		{"main mentions teamwork", "You are Antigravity. Work in scratch/teamwork/.", "hi", nil},
		{"main with user [subagent:self]", "You are Antigravity.", "[subagent:self] quoted prompt", nil},
		{"main with user dispatched", "You are Antigravity.", "You are dispatched by an agent, not the user.", nil},
		{"main with user find-skills", "You are Antigravity.", "You are a find-skills subagent. /find-skills skill.md", nil},
		{"external MCP send_message", "You are a Slack assistant.", "Post hello", []string{"send_message"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExtractRequestSignals(requestForSubagentSignals(tc.system, tc.user, tc.tools...)).SubagentMode; got != "" {
				t.Fatalf("got %q, want empty", got)
			}
		})
	}

	// Turn-1 quoted [subagent:...] or dispatched text must not hijack later turns even without "You are Antigravity".
	for _, turn1 := range []string{
		"[subagent:self] quoted example",
		"[subagent:run-workflow] quoted example",
		"[subagent:find-skills] quoted example",
		"You are dispatched by an agent, not the user.",
	} {
		req := &GeminiRequest{
			SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: "You are a helpful assistant."}}},
			Contents: []GeminiContent{
				{Role: "user", Parts: []GeminiPart{{Text: turn1}}},
				{Role: "model", Parts: []GeminiPart{{Text: "Got it."}}},
				{Role: "user", Parts: []GeminiPart{{Text: "Now summarize main.go."}}},
			},
		}
		if got := ExtractRequestSignals(req).SubagentMode; got != "" {
			t.Fatalf("turn-1 %q hijacked turn-2 as %q", turn1, got)
		}
	}

	// Single-turn subagent user marker followed only by tool results (no new user text) stays classified.
	reqToolTurn := &GeminiRequest{
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "[subagent:self] Inspect router.go"}}},
			{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "c1", Name: "read_file"}}}},
			{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "c1", Name: "read_file", Response: map[string]any{"output": "ok"}}}}},
		},
	}
	if got := ExtractRequestSignals(reqToolTurn).SubagentMode; got != "self" {
		t.Fatalf("single-turn subagent with tool response got %q, want self", got)
	}
}

func TestExtractRequestSignalsSubagentsWithAntigravityHeader(t *testing.T) {
	prefix := "You are Antigravity, a powerful agentic AI coding assistant.\n"
	tests := []struct {
		name   string
		system string
		user   string
		tools  []string
		want   string
	}{
		{name: "browser identity", system: prefix + "You are a browser subagent navigating a page.", want: "browser"},
		{name: "browser tool", system: prefix, tools: []string{"webview_browser"}, want: "browser"},
		{name: "image-generator identity", system: prefix + "You are the image-generator subagent.", want: "image-generator"},
		{name: "research identity", system: prefix + "You are a research subagent. Gather evidence.", want: "research"},
		{name: "swarm tag", system: prefix + "<swarm_worker>assigned task</swarm_worker>", want: "swarm"},
		{name: "run-workflow identity", system: prefix + "You are a workflow agent handling a task.", want: "run-workflow"},
		{name: "boost tag", system: prefix + "<boost>Deep review instructions</boost>", want: "boost"},
		{name: "boost deepcoder identity", system: prefix + "You are DeepCoder, an improvement worker.", want: "boost"},
		{name: "teamwork identity", system: prefix + "You are a teamwork worker coordinating repository tasks.", want: "teamwork"},
		{name: "teamwork dispatched in system", system: prefix + "You are dispatched by an agent, not the user.", want: "teamwork"},
		{name: "teamwork reminder beats self", system: prefix + "<subagent_reminder>Child agent.</subagent_reminder>\nContinue from .agents/teamwork/run-1/.", want: "teamwork"},
		{name: "plain reminder stays self", system: prefix + "<subagent_reminder>You are a child agent.</subagent_reminder>", want: "self"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractRequestSignals(requestForSubagentSignals(tt.system, tt.user, tt.tools...)).SubagentMode
			if got != tt.want {
				t.Fatalf("SubagentMode = %q, want %q", got, tt.want)
			}
		})
	}
}
