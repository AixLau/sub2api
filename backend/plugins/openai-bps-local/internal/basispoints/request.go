// Package basispoints adapts Responses clients to the ChatGPT Excel gateway.
package basispoints

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

//go:embed tool_protocol.txt
var clientToolProtocol string

const ResponsesURL = "https://bps.openai.com/basispoints/api/responses"

type object = map[string]any

type Bridge struct {
	Streaming        bool
	parallel         bool
	webSearch        *bool
	RequestedEffort  string
	Effort           string
	Warnings         []string
	tools            map[string]tool
	unsupportedTools map[string]bool
	structured       *structuredOutput
	replay           *ReplayCache
	scope            string
}

func decode(raw []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return fmt.Errorf("expected one JSON value")
	}
	return nil
}

func text(value any) string {
	s, _ := value.(string)
	return s
}

// NormalizeEffort caps unsupported high tiers explicitly instead of falling back to medium.
func NormalizeEffort(effort string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "medium":
		return "medium", nil
	case "low", "high":
		return strings.ToLower(strings.TrimSpace(effort)), nil
	case "xhigh", "x-high", "extra-high", "extra_high", "max", "ultra":
		return "xhigh", nil
	case "none", "minimal":
		return "low", nil
	default:
		return "", fmt.Errorf("basispoints reasoning effort %q is unsupported", effort)
	}
}

func modelEffort(model, effort string) (string, error) {
	if model == "gpt-6.2-astra" || model == "gpt-6.2-sol" {
		switch normalized := strings.ToLower(strings.TrimSpace(effort)); normalized {
		case "":
			return "medium", nil
		case "low", "medium", "high", "xhigh", "max":
			return normalized, nil
		default:
			return "", fmt.Errorf("unsupported reasoning effort %q for %s", effort, model)
		}
	}
	return NormalizeEffort(effort)
}

func fingerprint(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

func message(role, content string) object {
	return object{"type": "message", "role": role, "content": []any{object{"type": "input_text", "text": content}}}
}

// Prepare preserves the requested model and uses a whitelist for the Excel wire body.
func Prepare(raw []byte, scope string, replay *ReplayCache) ([]byte, *Bridge, error) {
	return PrepareWithAttachments(raw, scope, replay, nil)
}

// PrepareWithAttachments validates the complete request before uploading any message images.
func PrepareWithAttachments(raw []byte, scope string, replay *ReplayCache, upload UploadImage) ([]byte, *Bridge, error) {
	var source object
	if err := decode(raw, &source); err != nil || source == nil {
		return nil, nil, fmt.Errorf("invalid Basispoints request JSON")
	}
	if err := normalizeContent(source); err != nil {
		return nil, nil, err
	}
	var images []*inlineAttachment
	if upload != nil {
		var err error
		images, err = planInlineAttachments(source)
		if err != nil {
			return nil, nil, err
		}
	}
	model := strings.TrimSpace(text(source["model"]))
	if model == "" {
		return nil, nil, fmt.Errorf("basispoints requires a model")
	}
	if source["previous_response_id"] != nil && source["previous_response_id"] != "" {
		return nil, nil, fmt.Errorf("basispoints requires expanded history instead of previous_response_id")
	}
	if source["background"] != nil && source["background"] != false || source["generate"] != nil && source["generate"] != true {
		return nil, nil, fmt.Errorf("BPS does not support background generation or prewarming")
	}
	streaming := true
	if value, exists := source["stream"]; exists {
		var ok bool
		streaming, ok = value.(bool)
		if !ok {
			return nil, nil, fmt.Errorf("stream must be boolean")
		}
	}
	parallel := false
	if value := source["parallel_tool_calls"]; value != nil {
		var ok bool
		parallel, ok = value.(bool)
		if !ok {
			return nil, nil, fmt.Errorf("parallel_tool_calls must be boolean")
		}
	}
	requested := text(source["reasoning_effort"])
	if reasoning, ok := source["reasoning"].(object); ok {
		if v, exists := reasoning["effort"]; exists {
			requested = text(v)
		}
		if mode := text(reasoning["mode"]); mode != "" && mode != "standard" {
			return nil, nil, fmt.Errorf("basispoints does not support reasoning mode %q", mode)
		}
	}
	// Historical configuration events are metadata. The current request's
	// explicit effort is authoritative; otherwise use the last history update.
	currentEffort := requested
	if input, ok := source["input"].([]any); ok {
		for _, raw := range input {
			item, _ := raw.(object)
			if text(item["type"]) != "configuration_update" {
				continue
			}
			updated, err := historyConfigurationEffort(item, model)
			if err != nil {
				return nil, nil, err
			}
			if currentEffort == "" {
				requested = updated
			}
		}
	}
	effort, err := modelEffort(model, requested)
	if err != nil {
		return nil, nil, err
	}
	structured, err := prepareStructuredOutput(source["text"])
	if err != nil {
		return nil, nil, err
	}
	b := &Bridge{Streaming: streaming, parallel: parallel, RequestedEffort: requested, Effort: effort, tools: make(map[string]tool), unsupportedTools: make(map[string]bool), structured: structured, replay: replay, scope: scope}
	choice := source["tool_choice"]
	if choice != nil && text(choice) != "auto" && text(choice) != "none" {
		return nil, nil, fmt.Errorf("basispoints supports tool_choice auto or none only")
	}
	var catalog []any
	if text(choice) != "none" {
		// Each declaration batch is internally consistent. Later history updates
		// replace matching definitions, without rewriting past tool calls.
		positions := make(map[string]int)
		merge := func(value any) error {
			batch := &Bridge{tools: make(map[string]tool), unsupportedTools: make(map[string]bool)}
			entries, err := batch.collectTools(value, "")
			if err != nil {
				return err
			}
			if batch.webSearch != nil {
				if err := b.setWebSearch(*batch.webSearch); err != nil {
					return err
				}
			}
			for kind := range batch.unsupportedTools {
				b.unsupportedTools[kind] = true
			}
			for _, raw := range entries {
				entry := raw.(object)
				key := text(entry["name"])
				next := batch.tools[key]
				if previous, exists := b.tools[key]; exists && (previous.Namespace != next.Namespace || previous.Name != next.Name) {
					return fmt.Errorf("ambiguous Basispoints client tool namespace")
				}
				b.tools[key] = next
				if index, exists := positions[key]; exists {
					catalog[index] = entry
				} else {
					positions[key] = len(catalog)
					catalog = append(catalog, entry)
				}
			}
			return nil
		}
		if err := merge(source["tools"]); err != nil {
			return nil, nil, err
		}
		if input, ok := source["input"].([]any); ok {
			for _, raw := range input {
				item, _ := raw.(object)
				if text(item["type"]) == "additional_tools" {
					if err := merge(item["tools"]); err != nil {
						return nil, nil, err
					}
				}
			}
		}
	}
	var input []any
	switch v := source["input"].(type) {
	case string:
		input = []any{message("user", v)}
	case []any:
		input = v
	default:
		return nil, nil, fmt.Errorf("basispoints input must be text or a Responses item array")
	}
	cacheKey := text(source["prompt_cache_key"])
	conversation := cacheKey
	if conversation == "" && len(input) > 0 {
		conversation = fingerprint(input[0])
	}
	b.scope = fingerprint([]string{scope, conversation})
	translated, err := b.translateHistory(input)
	if err != nil {
		return nil, nil, err
	}
	prologue := make([]any, 0, 2)
	if instructions := text(source["instructions"]); instructions != "" {
		prologue = append(prologue, message("developer", instructions))
	}
	protocol := "This request comes from an external Responses client. Return assistant text. Do not call Excel, Office, workbook or connector tools."
	if len(catalog) > 0 {
		protocol = clientToolProtocol
		if parallel {
			protocol += "\nIndependent client tools may be invoked in the same response with separate run_officejs calls."
		} else {
			protocol += "\nCall one client tool at a time."
		}
		protocol += "\nClient tool catalog:\n" + describeCatalog(catalog)
	}
	if b.webSearch != nil && *b.webSearch {
		protocol += "\nUse the native web_search tool for live text searches. Preserve source URLs and citations."
	} else {
		protocol += "\nNative web search is disabled for this request."
	}
	if len(b.unsupportedTools) > 0 {
		kinds := make([]string, 0, len(b.unsupportedTools))
		for kind := range b.unsupportedTools {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		warning := "Hosted tools unavailable through Basispoints: " + strings.Join(kinds, ", ")
		b.Warnings = append(b.Warnings, warning)
		protocol += "\n" + warning + ". These declarations were omitted. Do not claim to have used them. If the task requires one, explain the limitation or use a suitable declared client tool."
	}
	if structured != nil {
		protocol += "\n" + structured.instructions()
	}
	prologue = append(prologue, message("developer", protocol))
	turnEnd := 0
	if len(input) > 0 {
		turnEnd = 1
	}
	iteration := 1
	for i := len(input) - 1; i >= 0; i-- {
		item, _ := input[i].(object)
		if text(item["role"]) == "user" {
			turnEnd = i + 1
			break
		}
		if strings.HasSuffix(text(item["type"]), "_call_output") {
			iteration++
		}
	}
	output := object{
		"model": model, "model_selection": "explicit", "stream": true, "store": false,
		"input": append(prologue, translated...), "reasoning_effort": effort,
		"context_management": []any{object{"type": "compaction", "compact_threshold": 200000}},
		"metadata": object{
			"task_id": fingerprint([]any{scope, conversation}),
			"turn_id": fingerprint([]any{scope, input[:turnEnd]}), "agent_iteration": fmt.Sprint(iteration),
		},
	}
	if cacheKey != "" {
		output["prompt_cache_key"] = "bps-" + fingerprint([]any{scope, cacheKey})
	}
	if management, ok := source["context_management"].([]any); ok {
		output["context_management"] = management
	}
	for _, img := range images {
		if err := img.apply(upload); err != nil {
			return nil, nil, err
		}
	}
	body, err := json.Marshal(output)
	return body, b, err
}
