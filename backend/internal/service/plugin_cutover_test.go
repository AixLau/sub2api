package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPluginReplacementWaitsForLastRequest(t *testing.T) {
	for _, hook := range []bool{false, true} {
		name := "transport"
		if hook {
			name = "hook"
		}
		t.Run(name, func(t *testing.T) {
			m, repo, old := newAccountBindingsManager()
			next := &pluginRuntime{done: make(chan struct{})}
			require.True(t, old.beginRequest())
			require.True(t, old.beginRequest())
			m.mu.Lock()
			if hook {
				m.hookRuntimes = map[int64]*pluginRuntime{7: old}
				m.publishHookRuntimeLocked(repo.installation, next)
			} else {
				m.publishRuntimeLocked(repo.installation, next)
			}
			m.mu.Unlock()
			require.False(t, old.beginRequest())
			require.True(t, next.beginRequest())
			next.finishRequest()
			old.finishRequest()
			select {
			case <-old.done:
				t.Fatal("retired before last request finished")
			default:
			}
			old.finishRequest()
			require.Eventually(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.retiring) == 0 }, time.Second, time.Millisecond)
		})
	}
}

type cutoverRepository struct{ *accountBindingsRepository }

func (r cutoverRepository) BeginEnable(_ context.Context, id int64, sha, state string) error {
	if r.installation.ID != id || r.installation.BinarySHA256 != sha || r.installation.State != state {
		return ErrPluginStateChanged
	}
	r.installation.State = PluginStateStarting
	return nil
}

// Exercise real signed plugin processes and both public switch operations while
// the original upstream holds an SSE response open beyond the old drain limit.
func TestPluginToggleWithOpenStream(t *testing.T) {
	path := os.Getenv("SUB2API_BPS_TEST_PACKAGE")
	if path == "" {
		t.Skip("set SUB2API_BPS_TEST_PACKAGE to run the signed-package cutover test")
	}
	root, err := os.MkdirTemp("/tmp", "bps-cutover-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	cfg := testPluginConfig(root, false)
	cfg.Gateway.MaxBodySize = 1 << 20
	cfg.Plugins.TrustedPublishers["local-bps-transport"] = os.Getenv("SUB2API_BPS_TEST_PUBLIC_KEY")
	host := PluginHostInfo{Version: "0.2.25", BuildType: "release"}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	inst, err := NewPluginPackageInstaller(cfg, host).Install(ctx, f, nil)
	require.NoError(t, err)
	inst.ID = 7
	inst.Bindings = []PluginBinding{{PluginID: 7, Capability: PluginCapabilityOpenAIOAuthOutbound, Platform: PlatformOpenAI, AccountType: AccountTypeOAuth}}
	m := NewPluginManager(cutoverRepository{&accountBindingsRepository{installation: inst}}, nil, cfg, host, nil)
	defer m.Stop()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "runtime"), 0700))
	_, err = m.Enable(ctx, 7, true, []int64{10})
	require.NoError(t, err)
	old := m.route.Load().runtime
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/new" {
			io.WriteString(w, "new-generation")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-release:
			io.WriteString(w, "data: last\n\n")
		}
	}))
	defer up.Close()
	finishStream := sync.OnceFunc(func() { close(release) })
	defer finishStream()
	account := &Account{ID: 10, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	send := func(path string) (*http.Response, bool, error) {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, up.URL+path, nil)
		require.NoError(t, e)
		return m.RoundTripOpenAIOAuth(ctx, req, "", account)
	}
	resp, used, err := send("/stream")
	require.NoError(t, err)
	require.True(t, used)
	defer resp.Body.Close()
	first := make([]byte, len("data: first\n\n"))
	_, err = io.ReadFull(resp.Body, first)
	require.NoError(t, err)
	require.Equal(t, "data: first\n\n", string(first))
	started := time.Now()
	_, err = m.Disable(ctx, 7)
	require.NoError(t, err)
	require.Less(t, time.Since(started), 5*time.Second)
	_, used, err = send("/new")
	require.NoError(t, err)
	require.False(t, used)
	_, err = m.Enable(ctx, 7, true, []int64{10})
	require.NoError(t, err)
	require.NotSame(t, old, m.route.Load().runtime)
	fresh, used, err := send("/new")
	require.NoError(t, err)
	require.True(t, used)
	body, err := io.ReadAll(fresh.Body)
	require.NoError(t, err)
	require.NoError(t, fresh.Body.Close())
	require.Equal(t, "new-generation", string(body))
	time.Sleep(time.Until(started.Add(11 * time.Second)))
	require.False(t, old.client.Exited())
	finishStream()
	tail, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "data: last\n\n", string(tail))
	require.NoError(t, resp.Body.Close())
	require.Eventually(t, old.client.Exited, 3*time.Second, 10*time.Millisecond)
	require.False(t, m.route.Load().runtime.client.Exited())
}
