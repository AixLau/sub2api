package basispoints

import (
	"errors"
	"strings"
)

func (b *Bridge) setWebSearch(live bool) error {
	if b.webSearch != nil && *b.webSearch != live {
		return errors.New("conflicting BPS web_search declarations")
	}
	b.webSearch = &live
	return nil
}

// The native BPS tool only supports default live text search. Reject filters
// the server could otherwise silently ignore.
func webSearchMode(tool object) (bool, error) {
	invalid := errors.New("BPS only supports default text web_search without custom constraints")
	live := true
	for field, v := range tool {
		if v == nil {
			continue
		}
		switch field {
		case "type":
			if v != "web_search" {
				return false, invalid
			}
		case "external_web_access":
			var ok bool
			live, ok = v.(bool)
			if !ok {
				return false, invalid
			}
		case "search_context_size":
			if v != "" && v != "medium" {
				return false, invalid
			}
		case "search_content_types":
			kinds, ok := v.([]any)
			if !ok || len(kinds) != 1 || kinds[0] != "text" {
				return false, invalid
			}
		default:
			return false, invalid
		}
	}
	return live, nil
}

func hasWebSearchEvent(kind string, payload object) bool {
	item, _ := payload["item"].(object)
	if strings.HasPrefix(kind, "response.web_search_call.") || item["type"] == "web_search_call" {
		return true
	}
	response, _ := payload["response"].(object)
	output, _ := response["output"].([]any)
	for _, raw := range output {
		item, _ := raw.(object)
		if item["type"] == "web_search_call" {
			return true
		}
	}
	return false
}
