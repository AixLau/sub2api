package openai

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/golang-jwt/jwt/v5"
)

type ChatGPTSubscriptionClient struct {
	tokenURL, keysURL, revokeURL string
	userAgent                    string
}

func NewChatGPTSubscriptionClient(version string) *ChatGPTSubscriptionClient {
	version = strings.TrimSpace(version)
	if version == "" {
		version = "dev"
	}
	return &ChatGPTSubscriptionClient{ChatGPTSubscriptionToken, ChatGPTSubscriptionJWKS, ChatGPTSubscriptionRevoke, ChatGPTSubscriptionApp + "/" + version}
}

func (c *ChatGPTSubscriptionClient) UserAgent() string { return c.userAgent }

type ChatGPTSubscriptionGrant struct {
	AccessToken       string          `json:"access_token"`
	RefreshToken      string          `json:"refresh_token"`
	IDToken           string          `json:"id_token"`
	Scope             string          `json:"scope"`
	TokenType         string          `json:"token_type"`
	ExpiresIn         int64           `json:"expires_in"`
	EarliestRefreshAt json.RawMessage `json:"earliest_refresh_at"`
}

func (g ChatGPTSubscriptionGrant) RefreshNotBefore() *time.Time {
	var unix int64
	if json.Unmarshal(g.EarliestRefreshAt, &unix) == nil && unix > 0 {
		value := time.Unix(unix, 0)
		return &value
	}
	var raw string
	if json.Unmarshal(g.EarliestRefreshAt, &raw) == nil {
		if value, err := time.Parse(time.RFC3339, raw); err == nil {
			return &value
		}
	}
	return nil
}

type ChatGPTSubscriptionIdentity struct {
	jwt.RegisteredClaims
	Nonce string `json:"nonce"`
	Email string `json:"email"`
}

type ChatGPTSubscriptionTokenError struct {
	Status int
	Code   string
}

func (e *ChatGPTSubscriptionTokenError) Error() string {
	return fmt.Sprintf("ChatGPT OAuth endpoint returned HTTP %d (%s)", e.Status, e.Code)
}

func (c *ChatGPTSubscriptionClient) Exchange(ctx context.Context, proxyURL, id, code, verifier string) (ChatGPTSubscriptionGrant, error) {
	return c.token(ctx, proxyURL, url.Values{
		"grant_type": {"authorization_code"}, "client_id": {id}, "code": {code}, "code_verifier": {verifier},
		"redirect_uri": {ChatGPTSubscriptionRedirect}, "resource": {ChatGPTSubscriptionResource},
	})
}

func (c *ChatGPTSubscriptionClient) Refresh(ctx context.Context, proxyURL, id, token string) (ChatGPTSubscriptionGrant, error) {
	return c.token(ctx, proxyURL, url.Values{
		"grant_type": {"refresh_token"}, "client_id": {id}, "refresh_token": {token}, "resource": {ChatGPTSubscriptionResource},
	})
}

func (c *ChatGPTSubscriptionClient) Revoke(ctx context.Context, proxyURL, id, token string) error {
	_, err := c.request(ctx, proxyURL, http.MethodPost, c.revokeURL, url.Values{
		"client_id": {id}, "token": {token}, "token_type_hint": {"refresh_token"},
	})
	return err
}

func (c *ChatGPTSubscriptionClient) token(ctx context.Context, proxyURL string, form url.Values) (ChatGPTSubscriptionGrant, error) {
	var grant ChatGPTSubscriptionGrant
	body, err := c.request(ctx, proxyURL, http.MethodPost, c.tokenURL, form)
	if err != nil {
		return grant, err
	}
	if json.Unmarshal(body, &grant) != nil || grant.AccessToken == "" || grant.RefreshToken == "" ||
		!strings.EqualFold(grant.TokenType, "Bearer") || grant.ExpiresIn <= 0 || grant.ExpiresIn > 86400 ||
		!slices.Contains(strings.Fields(grant.Scope), ChatGPTSubscriptionScope) {
		return ChatGPTSubscriptionGrant{}, fmt.Errorf("OpenAI did not return a valid renewable ChatGPT subscription grant")
	}
	return grant, nil
}

func (c *ChatGPTSubscriptionClient) request(ctx context.Context, proxyURL, method, endpoint string, form url.Values) ([]byte, error) {
	shared, err := httpclient.GetClient(httpclient.Options{ProxyURL: proxyURL, Timeout: 25 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("cannot configure ChatGPT OAuth connection")
	}
	client := *shared
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ChatGPT OAuth connection failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 {
		return nil, fmt.Errorf("invalid ChatGPT OAuth response")
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &failure)
		switch failure.Error {
		case "invalid_grant", "invalid_client", "invalid_scope", "refresh_token_reused", "refresh_token_invalidated", "refresh_token_expired", "refresh_too_early":
		default:
			failure.Error = "upstream_error"
		}
		return nil, &ChatGPTSubscriptionTokenError{Status: resp.StatusCode, Code: failure.Error}
	}
	return body, nil
}

func (c *ChatGPTSubscriptionClient) VerifyIdentity(ctx context.Context, proxyURL, raw, clientID, nonce string) (*ChatGPTSubscriptionIdentity, error) {
	claims := &ChatGPTSubscriptionIdentity{}
	_, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)
		if kid == "" {
			return nil, fmt.Errorf("ID token is missing a key ID")
		}
		return c.signingKey(ctx, proxyURL, kid)
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(ChatGPTSubscriptionIssuer),
		jwt.WithAudience(clientID), jwt.WithExpirationRequired(), jwt.WithLeeway(30*time.Second))
	if err != nil || claims.Subject == "" || (nonce != "" && claims.Nonce != nonce) {
		return nil, fmt.Errorf("OpenAI ID token could not be verified")
	}
	return claims, nil
}

func (c *ChatGPTSubscriptionClient) signingKey(ctx context.Context, proxyURL, kid string) (*rsa.PublicKey, error) {
	body, err := c.request(ctx, proxyURL, http.MethodGet, c.keysURL, nil)
	if err != nil {
		return nil, err
	}
	var keys struct {
		Keys []struct{ Kid, Kty, Alg, Use, N, E string }
	}
	if err := json.Unmarshal(body, &keys); err != nil {
		return nil, err
	}
	for _, k := range keys.Keys {
		if k.Kid != kid || k.Kty != "RSA" || (k.Alg != "" && k.Alg != "RS256") || (k.Use != "" && k.Use != "sig") {
			continue
		}
		n, nErr := base64.RawURLEncoding.DecodeString(k.N)
		e, eErr := base64.RawURLEncoding.DecodeString(k.E)
		exp := new(big.Int).SetBytes(e)
		if nErr != nil || eErr != nil || len(n) < 256 || len(n) > 1024 || exp.BitLen() > 31 || exp.Int64() < 3 || exp.Bit(0) == 0 {
			continue
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(exp.Int64())}, nil
	}
	return nil, fmt.Errorf("OpenAI signing key not found")
}
