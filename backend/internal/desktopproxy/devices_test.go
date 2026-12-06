package desktopproxy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func testDeviceStore(t *testing.T) deviceStore {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return deviceStore{redis: client}
}

func TestDesktopProxyConcurrentEnrollmentAndRevocation(t *testing.T) {
	store := testDeviceStore(t)
	ctx := t.Context()
	var enrolled atomic.Int64
	var workers sync.WaitGroup
	for i := 0; i < 10; i++ {
		workers.Go(func() {
			d, token, err := store.enroll(ctx, 1, 42)
			if err == nil {
				id, ok := tokenID(token)
				if !ok || d.ID != id || token == id {
					t.Error("Redis must store the digest, with a distinct secret returned only at enrollment")
				}
				enrolled.Add(1)
			} else if !errors.Is(err, errDeviceLimit) {
				t.Error(err)
			}
		})
	}
	workers.Wait()
	if count := enrolled.Load(); count != maxDevices {
		t.Fatalf("enrolled %d devices, expected %d", count, maxDevices)
	}
	list, err := store.list(ctx, 1)
	if err != nil || len(list) != maxDevices {
		t.Fatalf("stored devices: %v, %v", list, err)
	}
	id := list[0].ID
	if _, err := store.get(ctx, 2, id); !errors.Is(err, redis.Nil) {
		t.Fatalf("device usable by another account: %v", err)
	}
	if err := store.redis.HDel(ctx, deviceKey(1), id).Err(); err != nil {
		t.Fatal(err)
	}
	if verdict, err := store.charge(ctx, 1, id); err != nil || verdict != -1 {
		t.Fatalf("revoked device accepted: %d, %v", verdict, err)
	}
	if _, _, err := store.enroll(ctx, 1, 42); err != nil {
		t.Fatal(err)
	}
	if err := store.redis.Set(ctx, blockedKey(1), "1", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.enroll(ctx, 1, 42); !errors.Is(err, errBlocked) {
		t.Fatalf("blocked user could enroll: %v", err)
	}
	if verdict, err := store.charge(ctx, 1, list[1].ID); err != nil || verdict != -1 {
		t.Fatalf("blocked user could connect: %d, %v", verdict, err)
	}
}

func TestDesktopProxyTunnelQuotaAndRenewal(t *testing.T) {
	store := testDeviceStore(t)
	ctx := t.Context()
	d, _, err := store.enroll(ctx, 7, 42)
	if err != nil {
		t.Fatal(err)
	}
	d.ExpiresAt = time.Now().Add(time.Hour).Unix()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.redis.HSet(ctx, deviceKey(7), d.ID, data).Err(); err != nil {
		t.Fatal(err)
	}
	if n, err := store.charge(ctx, 7, d.ID); n != 1 || err != nil {
		t.Fatalf("charge: %d, %v", n, err)
	}
	renewed, err := store.get(ctx, 7, d.ID)
	if err != nil || renewed.ExpiresAt <= d.ExpiresAt {
		t.Fatalf("not renewed: %+v, %v", renewed, err)
	}
	for attempt := range 20 {
		want := 1
		if attempt == 19 {
			want = 0
		}
		if n, err := store.charge(ctx, 7, d.ID); n != want || err != nil {
			t.Fatalf("attempt %d: %d, %v", attempt, n, err)
		}
	}
}

func TestDesktopProxyEligibility(t *testing.T) {
	key := &service.APIKey{Status: service.StatusAPIKeyActive, User: &service.User{Status: service.StatusActive}, Group: &service.Group{Status: service.StatusActive, Platform: service.PlatformOpenAI}}
	if !eligible(key) {
		t.Fatal("active key should qualify")
	}
	key.IPWhitelist = []string{"192.0.2.1"}
	if eligible(key) {
		t.Fatal("IP restricted key must not transfer its authority to the relay")
	}
	key.IPWhitelist = nil
	key.User.Status = "disabled"
	if eligible(key) {
		t.Fatal("disabled user should be rejected")
	}
	key.User.Status = service.StatusActive
	key.Status = service.StatusAPIKeyDisabled
	if eligible(key) {
		t.Fatal("disabled key should be rejected")
	}
}

type keyReaderFunc func(context.Context, int64) (*service.APIKey, error)

func (f keyReaderFunc) GetByID(ctx context.Context, id int64) (*service.APIKey, error) {
	return f(ctx, id)
}

func TestDesktopProxyAuthorizationTracksKeyAndDeviceRevocation(t *testing.T) {
	store := testDeviceStore(t)
	router := gin.New()
	key := &service.APIKey{ID: 42, UserID: 7, Status: service.StatusAPIKeyActive, User: &service.User{Status: service.StatusActive}, Group: &service.Group{Status: service.StatusActive, Platform: service.PlatformOpenAI}}
	h := routes{store: store, settings: config.DesktopProxyConfig{EdgeSecret: "integration-secret-not-real-or-published"}, keys: keyReaderFunc(func(_ context.Context, id int64) (*service.APIKey, error) {
		if id != key.ID {
			return nil, service.ErrAPIKeyNotFound
		}
		return key, nil
	})}
	router.POST("/authorize", h.authorize)
	router.DELETE("/enrollment", h.revokeEnrollment)
	_, token, err := store.enroll(t.Context(), key.UserID, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	check := func(method, path, secret, credential string, want int) {
		t.Helper()
		request := httptest.NewRequest(method, path, nil)
		request.SetBasicAuth("7", credential)
		request.Header.Set("X-Desktop-Proxy-Secret", secret)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != want {
			t.Errorf("%s returned %d, want %d", path, response.Code, want)
		}
	}
	check(http.MethodPost, "/authorize", "", token, http.StatusNotFound)
	check(http.MethodPost, "/authorize", h.settings.EdgeSecret, "model-api-key", http.StatusUnauthorized)
	check(http.MethodPost, "/authorize", h.settings.EdgeSecret, token, http.StatusNoContent)
	key.Status = service.StatusAPIKeyDisabled
	check(http.MethodPost, "/authorize", h.settings.EdgeSecret, token, http.StatusUnauthorized)
	key.Status = service.StatusAPIKeyActive
	check(http.MethodDelete, "/enrollment", "", token, http.StatusNoContent)
	check(http.MethodPost, "/authorize", h.settings.EdgeSecret, token, http.StatusUnauthorized)
}

func TestDesktopProxySetupCodeExpiresAndCanBeUsedOnlyOnce(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	store := deviceStore{redis: client}
	ctx := t.Context()
	code, err := store.issueSetup(ctx, 7, 42)
	if err != nil {
		t.Fatal(err)
	}
	if server.Exists(setupKeyPrefix + code) {
		t.Fatal("cleartext setup code stored")
	}
	var accepted atomic.Int64
	var attempts sync.WaitGroup
	for range 12 {
		attempts.Go(func() {
			grant, err := store.takeSetup(ctx, code)
			if err == nil {
				if grant.UserID != 7 || grant.KeyID != 42 {
					t.Errorf("wrong setup scope: %+v", grant)
				}
				accepted.Add(1)
			} else if !errors.Is(err, redis.Nil) {
				t.Error(err)
			}
		})
	}
	attempts.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("accepted %d attempts", accepted.Load())
	}
	code, err = store.issueSetup(ctx, 7, 42)
	if err != nil {
		t.Fatal(err)
	}
	server.FastForward(setupTTL + time.Second)
	if _, err := store.takeSetup(ctx, code); !errors.Is(err, redis.Nil) {
		t.Fatalf("expired code accepted: %v", err)
	}
}

func TestDesktopProxyEnrollmentRechecksKeyAndRejectsReplay(t *testing.T) {
	store := testDeviceStore(t)
	ctx := t.Context()
	key := &service.APIKey{ID: 42, UserID: 7, Status: service.StatusAPIKeyActive, User: &service.User{Status: service.StatusActive}, Group: &service.Group{Status: service.StatusActive, Platform: service.PlatformOpenAI}}
	h := routes{store: store, keys: keyReaderFunc(func(_ context.Context, id int64) (*service.APIKey, error) {
		if id != key.ID {
			return nil, service.ErrAPIKeyNotFound
		}
		return key, nil
	})}
	router := gin.New()
	router.POST("/enroll", h.enroll)
	request := func(code string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/enroll", nil)
		r.Header.Set("Authorization", "Bearer "+code)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("returned %d, want %d", w.Code, want)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Error("missing no-store on enrollment response")
		}
	}
	code, err := store.issueSetup(ctx, key.UserID, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	request("model-api-key", http.StatusUnauthorized)
	request(code, http.StatusOK)
	request(code, http.StatusUnauthorized)
	code, err = store.issueSetup(ctx, key.UserID, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	key.Status = service.StatusAPIKeyDisabled
	request(code, http.StatusForbidden)
	devices, err := store.list(ctx, key.UserID)
	if err != nil || len(devices) != 1 {
		t.Fatalf("expected exactly one device: %v, %v", devices, err)
	}
}
