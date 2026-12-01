package openai

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestChatGPTSubscriptionAuthorizationURL(t *testing.T) {
	verifier, err := NewChatGPTSubscriptionVerifier()
	require.NoError(t, err)
	require.Len(t, verifier, 43)
	s := ChatGPTSubscriptionSession{State: "state", Nonce: "nonce", Verifier: verifier}
	const host = "urn:uuid:8ca09112-2404-4fc8-a411-d86356736534"
	u, err := url.Parse(s.AuthorizeURL(host, "", ""))
	require.NoError(t, err)
	require.Equal(t, "auth.openai.com", u.Host)
	require.Equal(t, "/api/accounts/authorize", u.Path)
	q := u.Query()
	require.Equal(t, "sub2api", q.Get("agent_name_hint"))
	require.Equal(t, "dynamic_agent_client", q.Get("client_id"))
	require.Equal(t, ChatGPTSubscriptionRedirect, q.Get("redirect_uri"))
	require.Equal(t, ChatGPTSubscriptionResource, q.Get("resource"))
	require.Equal(t, host, q.Get("ext_agent_host_id"))
	require.Equal(t, "nonce", q.Get("nonce"))
	require.Equal(t, GenerateCodeChallenge(verifier), q.Get("code_challenge"))
	require.Contains(t, strings.Fields(q.Get("scope")), ChatGPTSubscriptionScope)
	require.False(t, q.Has("codex_cli_simplified_flow"))
	s.ClientID = "oaiapp_saved"
	u, err = url.Parse(s.AuthorizeURL(host, "saved-id-token", "me@example.com"))
	require.NoError(t, err)
	q = u.Query()
	require.Equal(t, s.ClientID, q.Get("client_id"))
	require.Equal(t, "saved-id-token", q.Get("id_token_hint"))
	require.False(t, q.Has("agent_name_hint"))
}

func TestChatGPTSubscriptionSharedSessionOneUse(t *testing.T) {
	ctx := context.Background()
	server := miniredis.RunT(t)
	a := redis.NewClient(&redis.Options{Addr: server.Addr()})
	b := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	s1, s2 := NewChatGPTSubscriptionSessionStore(a), NewChatGPTSubscriptionSessionStore(b)
	host1, err := s1.HostID(ctx)
	require.NoError(t, err)
	host2, err := s2.HostID(ctx)
	require.NoError(t, err)
	require.Equal(t, host1, host2)
	require.True(t, strings.HasPrefix(host1, "urn:uuid:"))
	session := ChatGPTSubscriptionSession{State: "state", Nonce: "nonce", AdminID: 4}
	require.NoError(t, s1.Put(ctx, "shared", session))
	got, raw, err := s2.Get(ctx, "shared")
	require.NoError(t, err)
	require.Equal(t, session, got)
	require.ErrorIs(t, s2.Consume(ctx, "shared", []byte("other")), ErrChatGPTSubscriptionSessionNotFound)
	var successes atomic.Int32
	var wg sync.WaitGroup
	for _, store := range []*ChatGPTSubscriptionSessionStore{s1, s2} {
		wg.Go(func() {
			if store.Consume(ctx, "shared", raw) == nil {
				successes.Add(1)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, successes.Load())
	require.NoError(t, s2.Put(ctx, "expiring", session))
	server.FastForward(11 * time.Minute)
	_, _, err = s1.Get(ctx, "expiring")
	require.ErrorIs(t, err, ErrChatGPTSubscriptionSessionNotFound)
}

func TestChatGPTSubscriptionTokenRotationAndRevocation(t *testing.T) {
	requests := make(chan url.Values, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := req.ParseForm(); err != nil {
			t.Error(err)
		}
		requests <- req.PostForm
		if req.UserAgent() != "sub2api/test" || req.Header.Get("originator") != "" {
			t.Errorf("unexpected OAuth client identity")
		}
		if req.URL.Path == "/token" {
			_ = json.NewEncoder(w).Encode(ChatGPTSubscriptionGrant{
				AccessToken: "new-access", RefreshToken: "new-refresh", Scope: ChatGPTSubscriptionScope, TokenType: "Bearer", ExpiresIn: 3600,
				EarliestRefreshAt: json.RawMessage(`1900000000`),
			})
		}
	}))
	t.Cleanup(server.Close)
	client := NewChatGPTSubscriptionClient("test")
	client.tokenURL, client.revokeURL = server.URL+"/token", server.URL+"/revoke"
	ctx := context.Background()
	_, err := client.Exchange(ctx, "", "oaiapp_example", "authorization-code", "verifier")
	require.NoError(t, err)
	form := <-requests
	require.Equal(t, "authorization_code", form.Get("grant_type"))
	require.Equal(t, ChatGPTSubscriptionRedirect, form.Get("redirect_uri"))
	require.Equal(t, "verifier", form.Get("code_verifier"))
	require.Equal(t, ChatGPTSubscriptionResource, form.Get("resource"))
	grant, err := client.Refresh(ctx, "", "oaiapp_example", "old-refresh")
	require.NoError(t, err)
	require.Equal(t, "new-refresh", grant.RefreshToken)
	require.Equal(t, int64(1900000000), grant.RefreshNotBefore().Unix())
	form = <-requests
	require.Equal(t, "oaiapp_example", form.Get("client_id"))
	require.Equal(t, "old-refresh", form.Get("refresh_token"))
	require.Equal(t, ChatGPTSubscriptionResource, form.Get("resource"))
	require.False(t, form.Has("scope"))
	require.NoError(t, client.Revoke(ctx, "", "oaiapp_example", grant.RefreshToken))
	form = <-requests
	require.Equal(t, "refresh_token", form.Get("token_type_hint"))
	require.Equal(t, "new-refresh", form.Get("token"))
}

func TestChatGPTSubscriptionIdentityRequiresSignatureAudienceAndNonce(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	wrongKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kid": "signing-key", "kty": "RSA", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(server.Close)
	client := NewChatGPTSubscriptionClient("test")
	client.keysURL = server.URL
	signed := func(key *rsa.PrivateKey, audience, nonce string, expiry time.Time) string {
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, ChatGPTSubscriptionIdentity{
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer: ChatGPTSubscriptionIssuer, Audience: jwt.ClaimStrings{audience}, Subject: "account-subject", ExpiresAt: jwt.NewNumericDate(expiry),
			}, Nonce: nonce, Email: "me@example.com",
		})
		tok.Header["kid"] = "signing-key"
		result, err := tok.SignedString(key)
		require.NoError(t, err)
		return result
	}
	ctx := context.Background()
	future := time.Now().Add(time.Hour)
	got, err := client.VerifyIdentity(ctx, "", signed(key, "oaiapp_example", "nonce", future), "oaiapp_example", "nonce")
	require.NoError(t, err)
	require.Equal(t, "account-subject", got.Subject)
	for _, invalid := range []string{
		signed(key, "oaiapp_different", "nonce", future),
		signed(key, "oaiapp_example", "different", future),
		signed(wrongKey, "oaiapp_example", "nonce", future),
		signed(key, "oaiapp_example", "nonce", time.Now().Add(-time.Hour)),
	} {
		_, err = client.VerifyIdentity(ctx, "", invalid, "oaiapp_example", "nonce")
		require.Error(t, err)
	}
}
