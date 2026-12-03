package proxy

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fixtureImage(t *testing.T) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	return b.Bytes(), "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestAttachmentsUseSelectedIdentityAndRewriteOnlyMessages(t *testing.T) {
	data, url := fixtureImage(t)
	var uploads, generations atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer selected-token", r.Header.Get("Authorization"))
		assert.Equal(t, "selected-account", r.Header.Get("Chatgpt-Account-Id"))
		switch r.URL.Path {
		case "/basispoints/api/attachments":
			uploads.Add(1)
			file, h, err := r.FormFile("file")
			if !assert.NoError(t, err) {
				return
			}
			defer file.Close()
			content, err := io.ReadAll(file)
			assert.NoError(t, err)
			assert.Equal(t, data, content)
			assert.Equal(t, "image/png", h.Header.Get("Content-Type"))
			io.WriteString(w, `{"openai_file_id":"file-native"}`)
		case "/basispoints/api/responses":
			generations.Add(1)
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.Equal(t, 2, strings.Count(string(body), `"file_id":"file-native"`))
			assert.Equal(t, 1, strings.Count(string(body), url))
			io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"output\":[]}}\n\n")
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer up.Close()
	s, err := New(Config{Upstream: up.URL + "/basispoints/api/responses", UpstreamTransport: "sse"}, StaticCredentials{Token: "selected-token", AccountID: "selected-account"})
	require.NoError(t, err)
	part := `{"type":"input_image","image_url":"` + url + `"}`
	body := `{"model":"gpt-6.2-sol","input":[{"role":"user","content":[` + part + `,` + part + `]},{"type":"function_call","call_id":"call_a","name":"foo","arguments":"{}"},{"type":"function_call_output","call_id":"call_a","output":[` + part + `]}]}`
	rec := postResponses(t, s.Handler(), body)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.EqualValues(t, 1, uploads.Load())
	require.EqualValues(t, 1, generations.Load())
	for _, bad := range []string{strings.Replace(body, `"model":"gpt-6.2-sol"`, `"model":"gpt-6.2-sol","reasoning":{"effort":"ultra"}`, 1), strings.Replace(body, part+`,`+part, part+`,{"type":"input_image","image_url":"data:image/png;base64,bad"}`, 1), strings.Replace(body, part, `{"type":"input_image","file_id":"file-other"}`, 1)} {
		rec = postResponses(t, s.Handler(), bad)
		require.Equal(t, 400, rec.Code, rec.Body.String())
	}
	require.EqualValues(t, 1, uploads.Load())
	require.EqualValues(t, 1, generations.Load())
}

func TestAttachmentFailureStopsGeneration(t *testing.T) {
	_, url := fixtureImage(t)
	for _, tc := range []struct {
		upload, status int
		reply          string
	}{{429, 429, "private error detail"}, {302, 502, "redirect"}, {200, 502, `{"id":"bad/id"}`}, {200, 502, `{}`}} {
		var calls atomic.Int32
		s, _ := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			assert.Equal(t, "/attachments", r.URL.Path)
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(tc.upload)
			io.WriteString(w, tc.reply)
		})
		rec := postResponses(t, s.Handler(), `{"model":"m","input":[{"role":"user","content":[{"type":"input_image","image_url":"`+url+`"}]}]}`)
		require.Equal(t, tc.status, rec.Code)
		require.NotContains(t, rec.Body.String(), "private error detail")
		require.Contains(t, rec.Body.String(), "basispoints_attachment_upload_failed")
		require.EqualValues(t, 1, calls.Load())
		if tc.status == 429 {
			require.Equal(t, "7", rec.Header().Get("Retry-After"))
		}
	}
}
