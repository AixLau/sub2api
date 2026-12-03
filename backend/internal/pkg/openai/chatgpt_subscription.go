package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	ChatGPTSubscriptionIssuer    = "https://auth.openai.com"
	ChatGPTSubscriptionAuthorize = ChatGPTSubscriptionIssuer + "/api/accounts/authorize"
	ChatGPTSubscriptionToken     = ChatGPTSubscriptionIssuer + "/api/accounts/oauth/token"
	ChatGPTSubscriptionRevoke    = ChatGPTSubscriptionIssuer + "/api/accounts/oauth/revoke"
	ChatGPTSubscriptionJWKS      = ChatGPTSubscriptionIssuer + "/.well-known/jwks.json"
	ChatGPTSubscriptionResource  = "https://api.openai.com/v1"
	ChatGPTSubscriptionRedirect  = "http://127.0.0.1:1455/auth/callback"
	ChatGPTSubscriptionScope     = "chatgpt.tokens.use.direct"
	ChatGPTSubscriptionApp       = "sub2api"
	chatGPTSubscriptionDynamic   = "dynamic_agent_client"
)

type ChatGPTSubscriptionSession struct {
	State, Nonce, Verifier string
	AccountID, AdminID     int64
	ProxyID                *int64
	ClientID, Subject      string
}

func (s ChatGPTSubscriptionSession) AuthorizeURL(hostID, idToken, email string) string {
	q := url.Values{
		"response_type": {"code"}, "redirect_uri": {ChatGPTSubscriptionRedirect},
		"resource": {ChatGPTSubscriptionResource}, "ext_agent_host_id": {hostID},
		"scope": {"openid profile email offline_access resource.invoke " + ChatGPTSubscriptionScope},
		"state": {s.State}, "nonce": {s.Nonce}, "code_challenge": {GenerateCodeChallenge(s.Verifier)},
		"code_challenge_method": {"S256"},
	}
	if s.ClientID == "" {
		q.Set("client_id", chatGPTSubscriptionDynamic)
		q.Set("agent_name_hint", ChatGPTSubscriptionApp)
	} else {
		q.Set("client_id", s.ClientID)
		if idToken != "" {
			q.Set("id_token_hint", idToken)
		}
		if email != "" {
			q.Set("login_hint", email)
		}
	}
	return ChatGPTSubscriptionAuthorize + "?" + q.Encode()
}

func NewChatGPTSubscriptionVerifier() (string, error) {
	b, err := GenerateRandomBytes(32)
	return base64.RawURLEncoding.EncodeToString(b), err
}

func IsChatGPTSubscriptionClientID(id string) bool {
	return len(id) > len("oaiapp_") && len(id) <= 256 && strings.HasPrefix(id, "oaiapp_") &&
		strings.IndexFunc(id, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
		}) == -1
}

var ErrChatGPTSubscriptionSessionNotFound = errors.New("ChatGPT OAuth session not found or expired")

type ChatGPTSubscriptionSessionStore struct{ redis *redis.Client }

func NewChatGPTSubscriptionSessionStore(client *redis.Client) *ChatGPTSubscriptionSessionStore {
	return &ChatGPTSubscriptionSessionStore{redis: client}
}

func (s *ChatGPTSubscriptionSessionStore) HostID(ctx context.Context) (string, error) {
	const key = "oauth:chatgpt-subscription:host"
	id := "urn:uuid:" + uuid.NewString()
	created, err := s.redis.SetNX(ctx, key, id, 0).Result()
	if err != nil || created {
		return id, err
	}
	return s.redis.Get(ctx, key).Result()
}

func (s *ChatGPTSubscriptionSessionStore) Put(ctx context.Context, id string, session ChatGPTSubscriptionSession) error {
	b, err := json.Marshal(session)
	if err != nil {
		return err
	}
	return s.redis.Set(ctx, "oauth:chatgpt-subscription:pending:"+id, b, 10*time.Minute).Err()
}

func (s *ChatGPTSubscriptionSessionStore) Get(ctx context.Context, id string) (ChatGPTSubscriptionSession, []byte, error) {
	var session ChatGPTSubscriptionSession
	b, err := s.redis.Get(ctx, "oauth:chatgpt-subscription:pending:"+id).Bytes()
	if errors.Is(err, redis.Nil) {
		return session, nil, ErrChatGPTSubscriptionSessionNotFound
	}
	if err != nil {
		return session, nil, err
	}
	return session, b, json.Unmarshal(b, &session)
}

var takeChatGPTSubscriptionSession = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end
return 0`)

func (s *ChatGPTSubscriptionSessionStore) Consume(ctx context.Context, id string, expected []byte) error {
	n, err := takeChatGPTSubscriptionSession.Run(ctx, s.redis, []string{"oauth:chatgpt-subscription:pending:" + id}, expected).Int()
	if err == nil && n != 1 {
		return ErrChatGPTSubscriptionSessionNotFound
	}
	return err
}
