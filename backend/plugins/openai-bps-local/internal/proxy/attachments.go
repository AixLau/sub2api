package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/plugins/openai-bps-local/internal/retryafter"
)

func (s *Server) uploadImage(ctx context.Context, token, accountID, media string, data []byte) (string, error) {
	endpoint, err := url.Parse(s.cfg.Upstream)
	if err != nil {
		return "", err
	}
	switch endpoint.Scheme {
	case "wss":
		endpoint.Scheme = "https"
	case "ws":
		endpoint.Scheme = "http"
	}
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/")
	endpoint = endpoint.ResolveReference(&url.URL{Path: "attachments"})
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	h := make(textproto.MIMEHeader)
	ext := strings.TrimPrefix(media, "image/")
	if ext == "jpeg" {
		ext = "jpg"
	}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="image.%s"`, ext))
	h.Set("Content-Type", media)
	part, err := writer.CreatePart(h)
	if err != nil {
		return "", err
	}
	if _, err = part.Write(data); err != nil {
		return "", err
	}
	if err = writer.Close(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), &body)
	if err != nil {
		return "", err
	}
	applyUpstreamHeaders(req, token, accountID)
	s.applyCustomHeaders(req)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", errors.New("could not reach BPS attachments endpoint")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &upstreamRejection{status: resp.StatusCode, retry: retryafter.Seconds(resp.Header.Get("Retry-After"))}
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return "", errors.New("invalid BPS attachment response body")
	}
	var result struct {
		OpenAI string `json:"openai_file_id"`
		File   string `json:"file_id"`
		ID     string `json:"id"`
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		return "", errors.New("invalid BPS attachment response JSON")
	}
	for _, id := range []string{result.OpenAI, result.File, result.ID} {
		if id != "" {
			return id, nil
		}
	}
	return "", errors.New("BPS attachment response is missing a file ID")
}
