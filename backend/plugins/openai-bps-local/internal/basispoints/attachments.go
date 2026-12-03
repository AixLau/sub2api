package basispoints

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"strings"
)

// UploadImage returns a BPS attachment ID using the current request's identity.
type UploadImage func(mediaType string, data []byte) (string, error)

// ErrAttachmentUpload marks a network or upstream response error, including an invalid returned ID.
var ErrAttachmentUpload = errors.New("BPS attachment upload failed")

type inlineAttachment struct {
	localID     string
	mediaType   string
	data        []byte
	messages    []object
	screenshots []object
	original    string
}

func validAttachmentID(id string) bool {
	suffix, ok := strings.CutPrefix(id, "file-")
	if !ok || suffix == "" || len(id) > 256 {
		return false
	}
	for _, c := range suffix {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// Plan before network I/O. References point into the normalized input, which
// translateHistory preserves for message content and tool output parts.
func planInlineAttachments(source object) ([]*inlineAttachment, error) {
	input, _ := source["input"].([]any)
	seen := make(map[string]*inlineAttachment)
	var images []*inlineAttachment
	total, count := 0, 0
	for _, entry := range input {
		item, _ := entry.(object)
		field := "content"
		switch text(item["type"]) {
		case "function_call_output", "custom_tool_call_output":
			field = "output"
		case "message", "", "agent_message":
		default:
			continue
		}
		parts, _ := item[field].([]any)
		for _, value := range parts {
			part, _ := value.(object)
			raw := text(part["image_url"])
			if part["type"] != "input_image" || (len(raw) < 5 || !strings.EqualFold(raw[:5], "data:")) {
				continue
			}
			count++
			if count > imageRelayMaxRequestImages {
				return nil, fmt.Errorf("too many inline images in one request")
			}
			img := seen[raw]
			if img == nil {
				media, encoded, err := relayImagePayload(raw)
				if err != nil {
					return nil, err
				}
				data, err := base64.StdEncoding.DecodeString(encoded)
				if err != nil || len(data) == 0 || len(data) > imageRelayMaxImageBytes {
					return nil, fmt.Errorf("invalid or oversized inline image")
				}
				dims, format, err := image.DecodeConfig(bytes.NewReader(data))
				if err != nil || "image/"+format != media || dims.Width <= 0 || dims.Height <= 0 || int64(dims.Width) > imageRelayMaxPixels/int64(dims.Height) {
					return nil, fmt.Errorf("invalid image dimensions or mismatched media type")
				}
				img = &inlineAttachment{mediaType: media, data: data, original: raw, localID: fmt.Sprintf("file-%x", sha256.Sum256(data))}
				seen[raw] = img
				images = append(images, img)
			}
			total += len(img.data)
			if total > imageRelayMaxRequestBytes {
				return nil, fmt.Errorf("inline images exceed 32 MiB per request")
			}
			// Stable image identity for task/replay fingerprints across repeated uploads.
			delete(part, "image_url")
			part["file_id"] = img.localID
			if field == "output" {
				img.screenshots = append(img.screenshots, part)
			} else {
				img.messages = append(img.messages, part)
			}
		}
	}
	return images, nil
}

func (img *inlineAttachment) apply(upload UploadImage) error {
	if len(img.messages) > 0 {
		id, err := upload(img.mediaType, img.data)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrAttachmentUpload, err)
		}
		if !validAttachmentID(id) {
			return fmt.Errorf("%w: invalid attachment ID", ErrAttachmentUpload)
		}
		for _, part := range img.messages {
			part["file_id"] = id
		}
	}
	// BPS tool-result screenshots use validated inline image content.
	for _, part := range img.screenshots {
		delete(part, "file_id")
		part["image_url"] = img.original
	}
	return nil
}
