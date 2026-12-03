package securityaudit

import (
	"context"
	"errors"
	"net/http"
	"sync"
)

type LegacyEngine interface {
	Check(ctx context.Context, req Request) (*LegacyDecision, error)
}

type PromptEngine interface {
	EffectiveMode() Mode
	// Enqueue borrows req read-only for this call; implementations must copy
	// any request memory retained after returning.
	Enqueue(ctx context.Context, req Request) error
	Evaluate(ctx context.Context, req Request) (*PromptDecision, error)
}

type Coordinator struct {
	legacy LegacyEngine
	prompt PromptEngine
}

func NewCoordinator(legacy LegacyEngine, prompt PromptEngine) *Coordinator {
	return &Coordinator{legacy: legacy, prompt: prompt}
}

func (c *Coordinator) Check(ctx context.Context, req Request) Decision {
	return c.check(ctx, req, nil, false)
}

// CheckWithLegacy reuses a legacy moderation result already produced by an
// earlier stage of the same gateway request. A nil result deliberately means
// the legacy pass was deferred, while prompt auditing still runs normally.
func (c *Coordinator) CheckWithLegacy(ctx context.Context, req Request, legacy *LegacyDecision) Decision {
	return c.check(ctx, req, legacy, true)
}

func (c *Coordinator) check(ctx context.Context, req Request, legacy *LegacyDecision, legacyProvided bool) Decision {
	if c == nil {
		return allowDecision(legacy, nil)
	}
	if isPromptAuditExcludedModel(req.Model) {
		if !legacyProvided {
			legacy, _ = c.checkLegacy(ctx, req)
		}
		return prioritize(legacy, nil)
	}
	mode := ModeOff
	if c.prompt != nil {
		mode = c.prompt.EffectiveMode()
	}
	switch mode {
	case ModeAsync:
		// Enqueue is deliberately best-effort. The implementation owns a bounded
		// context and copies request memory before it can outlive the Handler.
		_ = c.prompt.Enqueue(ctx, req)
		if !legacyProvided {
			legacy, _ = c.checkLegacy(ctx, req)
		}
		return prioritize(legacy, nil)
	case ModeBlocking:
		return c.checkBlocking(ctx, req, legacy, legacyProvided)
	default:
		if capture, ok := c.prompt.(interface{ CapturesSelectedUser(Request) bool }); ok && capture.CapturesSelectedUser(req) {
			_ = c.prompt.Enqueue(ctx, req)
		}
		if !legacyProvided {
			legacy, _ = c.checkLegacy(ctx, req)
		}
		return prioritize(legacy, nil)
	}
}

func (c *Coordinator) checkBlocking(ctx context.Context, req Request, legacy *LegacyDecision, legacyProvided bool) Decision {
	var wg sync.WaitGroup
	wg.Add(1)
	if !legacyProvided {
		wg.Add(1)
	}
	var prompt *PromptDecision
	if !legacyProvided {
		go func() {
			defer wg.Done()
			legacy, _ = c.checkLegacy(ctx, req)
		}()
	}
	go func() {
		defer wg.Done()
		if c.prompt == nil {
			prompt = unavailablePromptDecision(ErrorCodeUnavailable)
			return
		}
		result, err := c.prompt.Evaluate(ctx, req.Clone())
		if err != nil {
			var guardErr *GuardError
			if errors.As(err, &guardErr) && guardErr.Code == ErrorCodeInvalidResponse {
				prompt = unavailablePromptDecision(ErrorCodeInvalidResponse)
				return
			}
			prompt = unavailablePromptDecision(ErrorCodeUnavailable)
			return
		}
		if result == nil {
			prompt = unavailablePromptDecision(ErrorCodeUnavailable)
			return
		}
		prompt = result
	}()
	wg.Wait()
	return prioritize(legacy, prompt)
}

func (c *Coordinator) checkLegacy(ctx context.Context, req Request) (*LegacyDecision, error) {
	if c.legacy == nil || req.SkipLegacy {
		return nil, nil
	}
	return c.legacy.Check(ctx, req)
}

func prioritize(legacy *LegacyDecision, prompt *PromptDecision) Decision {
	if legacy != nil && legacy.Blocked {
		status := legacy.StatusCode
		if status < 400 || status > 599 {
			status = http.StatusForbidden
		}
		code := legacy.ErrorCode
		if code == "" {
			code = "content_policy_violation"
		}
		return Decision{
			Kind: DecisionBlock, HTTPStatus: status, ErrorCode: code, ClientMessage: legacy.Message,
			Legacy: legacy, Prompt: prompt, AllowNextStage: false,
		}
	}
	if prompt == nil {
		return allowDecision(legacy, nil)
	}
	switch prompt.Kind {
	case DecisionBlock:
		return Decision{Kind: DecisionBlock, HTTPStatus: http.StatusForbidden, ErrorCode: ErrorCodeBlocked,
			ClientMessage: "此内容因可能存在网络安全风险而被标记。", Legacy: legacy, Prompt: prompt}
	case DecisionInvalid:
		return Decision{Kind: DecisionInvalid, HTTPStatus: http.StatusServiceUnavailable, ErrorCode: ErrorCodeInvalidResponse,
			ClientMessage: "此内容因可能存在网络安全风险而被标记。", Legacy: legacy, Prompt: prompt}
	case DecisionUnavailable:
		return Decision{Kind: DecisionUnavailable, HTTPStatus: http.StatusServiceUnavailable, ErrorCode: ErrorCodeUnavailable,
			ClientMessage: "此内容因可能存在网络安全风险而被标记。", Legacy: legacy, Prompt: prompt}
	case DecisionFlag:
		decision := Decision{Kind: DecisionFlag, HTTPStatus: http.StatusOK, Legacy: legacy, Prompt: prompt, AllowNextStage: prompt.AllowNextStage}
		if !prompt.AllowNextStage {
			decision.HTTPStatus = http.StatusForbidden
			decision.ErrorCode = ErrorCodeBlocked
			decision.ClientMessage = "此内容因可能存在网络安全风险而被标记。"
		}
		return decision
	default:
		return allowDecision(legacy, prompt)
	}
}

func allowDecision(legacy *LegacyDecision, prompt *PromptDecision) Decision {
	return Decision{Kind: DecisionAllow, HTTPStatus: http.StatusOK, Legacy: legacy, Prompt: prompt, AllowNextStage: true}
}

func unavailablePromptDecision(code string) *PromptDecision {
	kind := DecisionUnavailable
	if code == ErrorCodeInvalidResponse {
		kind = DecisionInvalid
	}
	return &PromptDecision{Kind: kind, ErrorCode: code, AllowNextStage: false}
}

// CheckSelectedAccount runs only the deferred prompt audit. Legacy moderation
// has its own selected-account gate and must not be executed twice here.
func (c *Coordinator) CheckSelectedAccount(ctx context.Context, req Request) *Decision {
	if !c.SelectedAccountAuditApplies(req) {
		return nil
	}
	decision := c.CheckWithLegacy(ctx, req, nil)
	return &decision
}

// SelectedAccountAuditApplies reports whether CheckSelectedAccount would run
// the prompt audit for req. Requests whose account falls outside the selected
// account scope are a no-op, so callers can skip (and must not cache) them.
func (c *Coordinator) SelectedAccountAuditApplies(req Request) bool {
	if c == nil || c.prompt == nil || isPromptAuditExcludedModel(req.Model) {
		return false
	}
	scoped, ok := c.prompt.(interface{ RequiresSelectedAccount() bool })
	if !ok || !scoped.RequiresSelectedAccount() {
		return false
	}
	if covered, ok := c.prompt.(interface{ AuditsSelectedAccount(Request) bool }); ok {
		return covered.AuditsSelectedAccount(req)
	}
	return true
}
