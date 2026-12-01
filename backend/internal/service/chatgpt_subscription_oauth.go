package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/golang-jwt/jwt/v5"
)

const (
	OpenAIAuthModeChatGPTSubscription = "chatgpt_subscription"
	chatGPTSubscriptionSubjectKey     = "chatgpt_subscription_subject"
	chatGPTSubscriptionRefreshAtKey   = "chatgpt_subscription_refresh_at"
)

var chatGPTSubscriptionManagedCredentials = []string{
	openAIAuthModeCredentialKey, chatGPTSubscriptionSubjectKey, "client_id", "access_token", "refresh_token", "id_token",
	"expires_at", "scope", "token_type", "email", "_token_version", chatGPTSubscriptionRefreshAtKey,
}

type chatGPTSubscriptionCreateKey struct{}

func WithChatGPTSubscriptionAuthorization(ctx context.Context) context.Context {
	return context.WithValue(ctx, chatGPTSubscriptionCreateKey{}, true)
}

func hasChatGPTSubscriptionAuthorization(ctx context.Context) bool {
	allowed, _ := ctx.Value(chatGPTSubscriptionCreateKey{}).(bool)
	return allowed
}

type chatGPTSubscriptionOAuth struct {
	store      chatGPTSubscriptionSessionStore
	client     *openai.ChatGPTSubscriptionClient
	refreshAPI *OAuthRefreshAPI
}

type chatGPTSubscriptionSessionStore interface {
	HostID(context.Context) (string, error)
	Put(context.Context, string, openai.ChatGPTSubscriptionSession) error
	Get(context.Context, string) (openai.ChatGPTSubscriptionSession, []byte, error)
	Consume(context.Context, string, []byte) error
}

func (s *OpenAIOAuthService) ChatGPTSubscriptionEnabled() bool { return s.subscription != nil }

func chatGPTSubscriptionUnavailable() error {
	return infraerrors.New(http.StatusServiceUnavailable, "CHATGPT_SUBSCRIPTION_DISABLED", "Sign in with ChatGPT is not enabled on this installation")
}

func chatGPTSubscriptionUnsupported() error {
	return infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_UNSUPPORTED", "This action is not supported for a ChatGPT subscription account")
}

func chatGPTSubscriptionNeedsAuthorization() error {
	return infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_REAUTHORIZE", "The ChatGPT subscription account needs authorization")
}

func (a *Account) IsChatGPTSubscription() bool {
	return a != nil && a.Platform == PlatformOpenAI && a.Type == AccountTypeOAuth &&
		a.GetCredential(openAIAuthModeCredentialKey) == OpenAIAuthModeChatGPTSubscription
}

func (a *Account) HasChatGPTSubscriptionGrant() bool {
	return a.IsChatGPTSubscription() && openai.IsChatGPTSubscriptionClientID(a.GetCredential("client_id")) &&
		a.GetCredential(chatGPTSubscriptionSubjectKey) != "" && a.GetOpenAIAccessToken() != "" && a.GetOpenAIRefreshToken() != "" &&
		slices.Contains(strings.Fields(a.GetCredential("scope")), openai.ChatGPTSubscriptionScope)
}

// PreserveChatGPTSubscriptionCredentials is called with the durable, locked
// credentials so a concurrent edit cannot restore a revoked or rotated token.
func PreserveChatGPTSubscriptionCredentials(edited, durable map[string]any) map[string]any {
	credentials := shallowCopyMap(edited)
	if credentials == nil {
		credentials = make(map[string]any)
	}
	for _, key := range chatGPTSubscriptionManagedCredentials {
		delete(credentials, key)
		if value, ok := durable[key]; ok {
			credentials[key] = value
		}
	}
	return credentials
}

func (s *OpenAIOAuthService) chatGPTSubscriptionProxy(ctx context.Context, id *int64) (string, error) {
	if id == nil || *id == 0 {
		return "", nil
	}
	if s.proxyRepo == nil {
		return "", infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_PROXY", "The selected proxy is not available")
	}
	proxy, err := s.proxyRepo.GetByID(ctx, *id)
	if err != nil || proxy == nil || !proxy.IsActive() || proxy.IsExpired(time.Now()) {
		return "", infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_PROXY", "The selected proxy is not available")
	}
	return proxy.URL(), nil
}

func (s *OpenAIOAuthService) GenerateChatGPTSubscriptionURL(ctx context.Context, adminID int64, proxyID *int64, account *Account) (*OpenAIAuthURLResult, error) {
	if !s.ChatGPTSubscriptionEnabled() {
		return nil, chatGPTSubscriptionUnavailable()
	}
	if account != nil && !account.IsChatGPTSubscription() {
		return nil, chatGPTSubscriptionUnsupported()
	}
	id, err := openai.GenerateSessionID()
	if err != nil {
		return nil, err
	}
	state, err := openai.GenerateState()
	if err != nil {
		return nil, err
	}
	nonce, err := openai.GenerateState()
	if err != nil {
		return nil, err
	}
	verifier, err := openai.NewChatGPTSubscriptionVerifier()
	if err != nil {
		return nil, err
	}
	session := openai.ChatGPTSubscriptionSession{AdminID: adminID, ProxyID: proxyID, State: state, Nonce: nonce, Verifier: verifier}
	var hint, email string
	if account != nil {
		session.AccountID, session.ProxyID = account.ID, account.ProxyID
		session.ClientID, session.Subject = account.GetCredential("client_id"), account.GetCredential(chatGPTSubscriptionSubjectKey)
		if !openai.IsChatGPTSubscriptionClientID(session.ClientID) || session.Subject == "" {
			return nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_INVALID_REGISTRATION", "The stored ChatGPT registration is invalid; connect a new account")
		}
		email = account.GetCredential("email")
		raw := account.GetCredential("id_token")
		claims := jwt.RegisteredClaims{}
		// Only a previously verified, unexpired ID token is sent back as a hint.
		if _, _, err = jwt.NewParser().ParseUnverified(raw, &claims); err == nil && claims.ExpiresAt != nil && time.Now().Before(claims.ExpiresAt.Time) {
			hint = raw
		}
	}
	if _, err = s.chatGPTSubscriptionProxy(ctx, session.ProxyID); err != nil {
		return nil, err
	}
	host, err := s.subscription.store.HostID(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.subscription.store.Put(ctx, id, session); err != nil {
		return nil, err
	}
	return &OpenAIAuthURLResult{AuthURL: session.AuthorizeURL(host, hint, email), SessionID: id}, nil
}

// ExchangeChatGPTSubscription completes exactly the registration bound to the
// panel administrator, account and proxy. The callback is pasted from the
// browser's loopback address; the token exchange happens on the server.
func (s *OpenAIOAuthService) ExchangeChatGPTSubscription(ctx context.Context, adminID, accountID int64, sessionID, callback string) (*OpenAITokenInfo, *int64, error) {
	if !s.ChatGPTSubscriptionEnabled() {
		return nil, nil, chatGPTSubscriptionUnavailable()
	}
	u, parseErr := url.Parse(strings.TrimSpace(callback))
	if parseErr != nil || len(callback) > 8192 || u.Scheme != "http" || u.Host != "127.0.0.1:1455" || u.Path != "/auth/callback" || u.User != nil || u.Fragment != "" {
		return nil, nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_CALLBACK", "Paste the full http://127.0.0.1:1455/auth/callback URL from the browser")
	}
	q := u.Query()
	state := q.Get("state")
	if len(sessionID) != 32 || state == "" || len(q["state"]) != 1 || len(q["code"]) > 1 || len(q["client_id"]) > 1 {
		return nil, nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_CALLBACK", "Invalid ChatGPT OAuth callback")
	}
	session, rawSession, err := s.subscription.store.Get(ctx, sessionID)
	if errors.Is(err, openai.ErrChatGPTSubscriptionSessionNotFound) {
		return nil, nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_SESSION", "ChatGPT OAuth session expired; start authorization again")
	}
	if err != nil {
		return nil, nil, err
	}
	if session.AdminID != adminID || session.AccountID != accountID || subtle.ConstantTimeCompare([]byte(state), []byte(session.State)) != 1 {
		return nil, nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_STATE", "ChatGPT OAuth session or state does not match")
	}
	if err := s.subscription.store.Consume(ctx, sessionID, rawSession); err != nil {
		if errors.Is(err, openai.ErrChatGPTSubscriptionSessionNotFound) {
			return nil, nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_SESSION", "ChatGPT OAuth session expired; start authorization again")
		}
		return nil, nil, err
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		return nil, nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_DENIED", "ChatGPT authorization was not completed")
	}
	clientID := q.Get("client_id")
	if session.ClientID != "" {
		if clientID != "" && clientID != session.ClientID {
			return nil, nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_CLIENT", "ChatGPT OAuth callback returned a different client registration")
		}
		clientID = session.ClientID
	}
	if !openai.IsChatGPTSubscriptionClientID(clientID) {
		return nil, nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_CLIENT", "OpenAI did not issue a valid ChatGPT OAuth client ID")
	}
	proxy, err := s.chatGPTSubscriptionProxy(ctx, session.ProxyID)
	if err != nil {
		return nil, nil, err
	}
	grant, err := s.subscription.client.Exchange(ctx, proxy, clientID, q.Get("code"), session.Verifier)
	if err != nil {
		return nil, nil, chatGPTSubscriptionTokenError(err)
	}
	identity, err := s.subscription.client.VerifyIdentity(ctx, proxy, grant.IDToken, clientID, session.Nonce)
	if err != nil || (session.Subject != "" && identity.Subject != session.Subject) {
		return nil, nil, infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_IDENTITY", "The authorized ChatGPT account could not be verified or does not match the original account")
	}
	return chatGPTSubscriptionTokenInfo(grant, clientID, identity.Subject, identity.Email), session.ProxyID, nil
}

func chatGPTSubscriptionTokenInfo(grant openai.ChatGPTSubscriptionGrant, clientID, subject, email string) *OpenAITokenInfo {
	return &OpenAITokenInfo{
		AccessToken: grant.AccessToken, RefreshToken: grant.RefreshToken, IDToken: grant.IDToken,
		ExpiresIn: grant.ExpiresIn, ExpiresAt: time.Now().Unix() + grant.ExpiresIn,
		ClientID: clientID, Email: email, subscriptionSubject: subject, subscriptionScope: grant.Scope,
		subscriptionRefreshAt: grant.RefreshNotBefore(),
	}
}

func chatGPTSubscriptionTokenError(err error) error {
	var failure *openai.ChatGPTSubscriptionTokenError
	if errors.As(err, &failure) {
		switch failure.Code {
		case "invalid_grant", "invalid_client", "refresh_token_reused", "refresh_token_invalidated", "refresh_token_expired":
			return infraerrors.BadRequest("CHATGPT_SUBSCRIPTION_REAUTHORIZE", "OpenAI rejected the ChatGPT grant ("+failure.Code+"); authorize the account again").WithCause(err)
		}
	}
	return infraerrors.New(http.StatusBadGateway, "CHATGPT_SUBSCRIPTION_OAUTH", "ChatGPT OAuth request failed").WithCause(err)
}

func (s *OpenAIOAuthService) refreshChatGPTSubscription(ctx context.Context, account *Account) (*OpenAITokenInfo, error) {
	if !s.ChatGPTSubscriptionEnabled() {
		return nil, chatGPTSubscriptionUnavailable()
	}
	id, token := account.GetCredential("client_id"), account.GetCredential("refresh_token")
	subject, email := account.GetCredential(chatGPTSubscriptionSubjectKey), account.GetCredential("email")
	if !openai.IsChatGPTSubscriptionClientID(id) || token == "" || subject == "" {
		return nil, chatGPTSubscriptionNeedsAuthorization()
	}
	proxy, err := s.chatGPTSubscriptionProxy(ctx, account.ProxyID)
	if err != nil {
		return nil, err
	}
	grant, err := s.subscription.client.Refresh(ctx, proxy, id, token)
	if err != nil {
		return nil, chatGPTSubscriptionTokenError(err)
	}
	// Refresh only rotates the existing grant. Retain the verified sign-in ID
	// token rather than replacing it with an unverified, optional refresh hint.
	grant.IDToken = ""
	return chatGPTSubscriptionTokenInfo(grant, id, subject, email), nil
}

type forceChatGPTSubscriptionRefresh struct {
	*OpenAITokenRefresher
	refreshToken string
}

func (r forceChatGPTSubscriptionRefresh) CanRefresh(account *Account) bool {
	return account.IsChatGPTSubscription() && r.OpenAITokenRefresher.CanRefresh(account)
}

func (r forceChatGPTSubscriptionRefresh) NeedsRefresh(account *Account, _ time.Duration) bool {
	return r.refreshToken != "" && account.GetOpenAIRefreshToken() == r.refreshToken && canRefreshChatGPTSubscriptionNow(account)
}

func canRefreshChatGPTSubscriptionNow(account *Account) bool {
	earliest := account.GetCredentialAsTime(chatGPTSubscriptionRefreshAtKey)
	return earliest == nil || !time.Now().Before(*earliest)
}

func (s *OpenAIOAuthService) RefreshStoredChatGPTSubscription(ctx context.Context, account *Account) (*Account, error) {
	if !s.ChatGPTSubscriptionEnabled() || s.subscription.refreshAPI == nil {
		return nil, chatGPTSubscriptionUnavailable()
	}
	if !account.IsChatGPTSubscription() || account.GetOpenAIRefreshToken() == "" {
		return nil, chatGPTSubscriptionUnsupported()
	}
	if !canRefreshChatGPTSubscriptionNow(account) {
		return nil, infraerrors.New(http.StatusConflict, "CHATGPT_SUBSCRIPTION_REFRESH_TOO_EARLY", "This ChatGPT subscription token cannot be refreshed yet")
	}
	api := s.subscription.refreshAPI
	executor := forceChatGPTSubscriptionRefresh{NewOpenAITokenRefresher(s, api.accountRepo), account.GetOpenAIRefreshToken()}
	result, err := api.RefreshIfNeeded(ctx, account, executor, 0)
	if err != nil {
		return nil, err
	}
	if !result.Account.HasChatGPTSubscriptionGrant() || (!result.Refreshed && result.Account.GetOpenAIRefreshToken() == executor.refreshToken) {
		return nil, infraerrors.New(http.StatusConflict, "CHATGPT_SUBSCRIPTION_REFRESH_BUSY", "ChatGPT credentials could not be refreshed; try again or reauthorize the account")
	}
	return result.Account, nil
}

func (s *OpenAIOAuthService) withChatGPTSubscriptionLock(ctx context.Context, id int64, fn func(context.Context, *OAuthRefreshAPI, *Account) error) error {
	if !s.ChatGPTSubscriptionEnabled() || s.subscription.refreshAPI == nil {
		return chatGPTSubscriptionUnavailable()
	}
	api := s.subscription.refreshAPI
	local := api.getLocalLock(OpenAITokenCacheKey(&Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth}))
	if err := local.Lock(ctx); err != nil {
		return err
	}
	defer local.Unlock()
	release, ok := api.acquireCrossInstanceLock(ctx, id, true)
	if !ok {
		return infraerrors.New(http.StatusConflict, "CHATGPT_SUBSCRIPTION_REFRESH_BUSY", "ChatGPT credentials are being updated; try again")
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 65*time.Second)
	defer cancel()
	account, err := api.accountRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if !account.IsChatGPTSubscription() {
		return chatGPTSubscriptionUnsupported()
	}
	return fn(ctx, api, account)
}

func (s *OpenAIOAuthService) ReauthorizeChatGPTSubscription(ctx context.Context, adminID, id int64, sessionID, callback string) error {
	return s.withChatGPTSubscriptionLock(ctx, id, func(ctx context.Context, api *OAuthRefreshAPI, account *Account) error {
		token, proxyID, err := s.ExchangeChatGPTSubscription(ctx, adminID, id, sessionID, callback)
		if err != nil {
			return err
		}
		if token.ClientID != account.GetCredential("client_id") || token.subscriptionSubject != account.GetCredential(chatGPTSubscriptionSubjectKey) ||
			!sameChatGPTSubscriptionProxy(proxyID, account.ProxyID) {
			return infraerrors.New(http.StatusConflict, "CHATGPT_SUBSCRIPTION_CHANGED", "The ChatGPT registration or proxy has changed; start authorization again")
		}
		credentials := MergeCredentials(account.Credentials, s.BuildAccountCredentials(token))
		if token.subscriptionRefreshAt == nil {
			delete(credentials, chatGPTSubscriptionRefreshAtKey)
		}
		if err := saveChatGPTSubscriptionCredentials(ctx, api, account, credentials); err != nil {
			return err
		}
		if account.Status == StatusError {
			return api.accountRepo.ClearError(ctx, account.ID)
		}
		return nil
	})
}

// DisconnectChatGPTSubscription stops local use even when remote revocation
// cannot be confirmed, but keeps the non-secret registration for reauthorization.
func (s *OpenAIOAuthService) DisconnectChatGPTSubscription(ctx context.Context, id int64) (bool, error) {
	var revoked bool
	err := s.withChatGPTSubscriptionLock(ctx, id, func(ctx context.Context, api *OAuthRefreshAPI, account *Account) error {
		credentials := shallowCopyMap(account.Credentials)
		for _, key := range []string{"access_token", "refresh_token", "id_token", "expires_at", "scope", "token_type", chatGPTSubscriptionRefreshAtKey} {
			delete(credentials, key)
		}
		if err := saveChatGPTSubscriptionCredentials(ctx, api, account, credentials); err != nil {
			return err
		}
		refresh := account.GetOpenAIRefreshToken()
		if refresh == "" {
			revoked = true
			return nil
		}
		proxy, err := s.chatGPTSubscriptionProxy(ctx, account.ProxyID)
		if err == nil && openai.IsChatGPTSubscriptionClientID(account.GetCredential("client_id")) {
			for attempt := 0; attempt < 2; attempt++ {
				err = s.subscription.client.Revoke(ctx, proxy, account.GetCredential("client_id"), refresh)
				if err == nil {
					revoked = true
					break
				}
				var failure *openai.ChatGPTSubscriptionTokenError
				if (errors.As(err, &failure) && failure.Status < 500) || ctx.Err() != nil {
					break
				}
				if attempt == 0 {
					select {
					case <-ctx.Done():
						return nil
					case <-time.After(500 * time.Millisecond):
					}
				}
			}
		}
		return nil
	})
	return revoked, err
}

func sameChatGPTSubscriptionProxy(a, b *int64) bool {
	if a == nil || *a == 0 {
		return b == nil || *b == 0
	}
	return b != nil && *a == *b
}

func saveChatGPTSubscriptionCredentials(ctx context.Context, api *OAuthRefreshAPI, account *Account, credentials map[string]any) error {
	repo, ok := api.accountRepo.(OpenAIOAuthRefreshSuccessRepository)
	if !ok {
		return chatGPTSubscriptionUnavailable()
	}
	credentials["_token_version"] = time.Now().UnixMilli()
	applied, err := repo.UpdateOpenAIOAuthCredentialsIfUnchanged(ctx, account.ID, account.Credentials, account.ProxyID, credentials)
	if err != nil {
		return err
	}
	if !applied {
		return infraerrors.New(http.StatusConflict, "CHATGPT_SUBSCRIPTION_CHANGED", "The ChatGPT account was changed; try again")
	}
	if api.tokenCache != nil {
		_ = api.tokenCache.DeleteAccessToken(ctx, OpenAITokenCacheKey(account))
	}
	return nil
}
