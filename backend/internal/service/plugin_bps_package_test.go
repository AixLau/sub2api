package service

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/Wei-Shaw/sub2api/pkg/pluginapi/v1"
	"github.com/stretchr/testify/require"
)

// Run against a signed package containing a runtime for the test machine.
func TestBPSPackageRuntime(t *testing.T) {
	path := os.Getenv("SUB2API_BPS_TEST_PACKAGE")
	if path == "" {
		t.Skip("set SUB2API_BPS_TEST_PACKAGE to the signed BPS package")
	}
	cfg := testPluginConfig(t.TempDir(), false)
	cfg.Plugins.TrustedPublishers["local-bps-transport"] = os.Getenv("SUB2API_BPS_TEST_PUBLIC_KEY")
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	installer := NewPluginPackageInstaller(cfg, PluginHostInfo{Version: "0.2.25", BuildType: "release"})
	installation, err := installer.Install(context.Background(), f, nil)
	require.NoError(t, err)
	require.Equal(t, PluginSignatureTrusted, installation.SignatureStatus)
	// macOS limits Unix socket paths to 104 bytes.
	sockets, err := os.MkdirTemp("/tmp", "bps-grpc-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(sockets) })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rt, err := startPluginRuntime(ctx, installation, 5*time.Second, sockets, nil)
	require.NoError(t, err)
	defer rt.kill()
	require.NoError(t, rt.validateAndApplyConfig(ctx, []byte(`{"upstream_transport":"ws"}`)))
	ctx, err = pluginv1.WithRequestBodyLimit(ctx, 1<<20)
	require.NoError(t, err)
	// Exercise normal Forward and host framing, using a request rejected locally before network I/O.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://chatgpt.com/backend-api/codex/responses", strings.NewReader(`{"model":"gpt-6.2-astra","reasoning":{"effort":"ultra"},"input":"hello"}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer fixture")
	req.Header.Set("Chatgpt-Account-Id", "fixture-account")
	require.True(t, rt.beginRequest())
	response, err := rt.roundTrip(ctx, req, "", &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth})
	require.NoError(t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, response.StatusCode)
	require.Contains(t, string(body), "unsupported reasoning effort")
	require.NoError(t, rt.checkHealth(ctx))
}
