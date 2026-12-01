package service

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
)

type subscriptionSessionStub map[string]openai.ChatGPTSubscriptionSession

func (s subscriptionSessionStub) HostID(context.Context) (string, error) {
	return "urn:uuid:8ca09112-2404-4fc8-a411-d86356736534", nil
}

func (s subscriptionSessionStub) Put(_ context.Context, id string, session openai.ChatGPTSubscriptionSession) error {
	s[id] = session
	return nil
}

func (s subscriptionSessionStub) Get(_ context.Context, id string) (openai.ChatGPTSubscriptionSession, []byte, error) {
	session, ok := s[id]
	if !ok {
		return session, nil, openai.ErrChatGPTSubscriptionSessionNotFound
	}
	raw, err := json.Marshal(session)
	return session, raw, err
}

func (s subscriptionSessionStub) Consume(_ context.Context, id string, _ []byte) error {
	if _, ok := s[id]; !ok {
		return openai.ErrChatGPTSubscriptionSessionNotFound
	}
	delete(s, id)
	return nil
}

func TestChatGPTSubscriptionCallbackIsBoundToAdminAndAccount(t *testing.T) {
	ctx := context.Background()
	sub := &chatGPTSubscriptionOAuth{store: make(subscriptionSessionStub)}
	first, second := &OpenAIOAuthService{subscription: sub}, &OpenAIOAuthService{subscription: sub}
	account := subscriptionTestAccount()
	result, err := first.GenerateChatGPTSubscriptionURL(ctx, 44, nil, account)
	require.NoError(t, err)
	uri, err := url.Parse(result.AuthURL)
	require.NoError(t, err)
	state := uri.Query().Get("state")
	require.NotEmpty(t, state)
	callback := openai.ChatGPTSubscriptionRedirect + "?state=" + url.QueryEscape(state) + "&error=access_denied"
	for _, invalid := range []struct {
		admin, account int64
		url, reason    string
	}{
		{45, account.ID, callback, "CHATGPT_SUBSCRIPTION_STATE"},
		{44, account.ID + 1, callback, "CHATGPT_SUBSCRIPTION_STATE"},
		{44, account.ID, openai.ChatGPTSubscriptionRedirect + "?state=wrong&code=test", "CHATGPT_SUBSCRIPTION_STATE"},
		{44, account.ID, "http://localhost:1455/auth/callback?state=wrong&code=test", "CHATGPT_SUBSCRIPTION_CALLBACK"},
	} {
		_, _, err := second.ExchangeChatGPTSubscription(ctx, invalid.admin, invalid.account, result.SessionID, invalid.url)
		require.Equal(t, invalid.reason, infraerrors.Reason(err))
	}
	_, _, err = second.ExchangeChatGPTSubscription(ctx, 44, account.ID, result.SessionID, callback)
	require.Equal(t, "CHATGPT_SUBSCRIPTION_DENIED", infraerrors.Reason(err))
	_, _, err = second.ExchangeChatGPTSubscription(ctx, 44, account.ID, result.SessionID, callback)
	require.Equal(t, "CHATGPT_SUBSCRIPTION_SESSION", infraerrors.Reason(err))
}

func TestChatGPTSubscriptionSettingsEditPreservesDurableGrant(t *testing.T) {
	edited := map[string]any{"access_token": "stale", "refresh_token": "stale", "model_mapping": map[string]any{"alias": "gpt-5.5"}}
	durable := map[string]any{"auth_mode": OpenAIAuthModeChatGPTSubscription, "refresh_token": "rotated"}
	got := PreserveChatGPTSubscriptionCredentials(edited, durable)
	require.NotContains(t, got, "access_token")
	require.Equal(t, "rotated", got["refresh_token"])
	require.Equal(t, OpenAIAuthModeChatGPTSubscription, got["auth_mode"])
	require.Equal(t, edited["model_mapping"], got["model_mapping"])
}
