package basispoints

import (
	"fmt"
	"net/url"
	"strings"
)

// Validate BPS attachment IDs and external HTTPS references.
func validateImage(part object) error {
	raw, ok := part["image_url"].(string)
	if id, exists := part["file_id"]; exists {
		if _, both := part["image_url"]; both || !validAttachmentID(text(id)) {
			return fmt.Errorf("input_image requires a single valid BPS attachment ID or HTTPS URL")
		}
		return validateImageDetail(part)
	}
	if !ok || raw == "" {
		return fmt.Errorf("basispoints input_image requires an HTTPS image_url")
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "data:") {
		return fmt.Errorf("basispoints does not accept data:image/base64 image input; provide an HTTPS image URL, or disable Basispoints and start a new conversation to send this image")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Opaque != "" || strings.TrimSpace(raw) != raw {
		return fmt.Errorf("basispoints input_image requires an absolute HTTPS image URL without embedded credentials")
	}
	return validateImageDetail(part)
}

func validateImageDetail(part object) error {
	if detail, exists := part["detail"]; exists && detail != nil {
		switch text(detail) {
		case "auto", "low", "high", "original":
		default:
			return fmt.Errorf("basispoints image detail must be auto, low, high or original")
		}
	}
	return nil
}
