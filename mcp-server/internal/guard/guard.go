package guard

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Change struct {
	Field  string `json:"field"`
	Before any    `json:"before,omitempty"`
	After  any    `json:"after,omitempty"`
	Note   string `json:"note,omitempty"`
}

type PlanResult[S any] struct {
	Next                  S
	Summary               string
	Changes               []Change
	Warnings              []string
	RequiresHumanApproval bool
}

type Mutation[S any] interface {
	Load(ctx context.Context) (S, error)
	Plan(current S) (PlanResult[S], error)
	Apply(ctx context.Context, current, next S) (any, error)
}

type Result struct {
	Status                string   `json:"status"`
	Summary               string   `json:"summary"`
	Changes               []Change `json:"changes,omitempty"`
	Warnings              []string `json:"warnings,omitempty"`
	RequiresHumanApproval bool     `json:"requires_human_approval,omitempty"`
	ConfirmToken          string   `json:"confirm_token,omitempty"`
	ExpiresAt             string   `json:"expires_at,omitempty"`
	Data                  any      `json:"data,omitempty"`
}

type tokenPayload struct {
	Tool      string `json:"t"`
	ArgsSHA   string `json:"a"`
	StateSHA  string `json:"s"`
	CallerRef string `json:"c"`
	Exp       int64  `json:"e"`
}

type Guard struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

func New(secret []byte, ttl time.Duration) *Guard {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &Guard{
		secret: secret,
		ttl:    ttl,
		now:    time.Now,
	}
}

func Run[S any](
	ctx context.Context,
	g *Guard,
	toolName string,
	callerRef string,
	argsForHash any,
	confirmToken string,
	m Mutation[S],
) (Result, error) {
	if callerRef == "" {
		return Result{}, errors.New("missing caller identity for confirmation guard")
	}
	argsSHA, err := digestJSON(argsForHash)
	if err != nil {
		return Result{}, fmt.Errorf("hash arguments: %w", err)
	}

	current, err := m.Load(ctx)
	if err != nil {
		return Result{}, err
	}
	stateSHA, err := digestJSON(current)
	if err != nil {
		return Result{}, fmt.Errorf("hash current state: %w", err)
	}

	plan, err := m.Plan(current)
	if err != nil {
		return Result{}, err
	}
	if len(plan.Changes) == 0 {
		summary := plan.Summary
		if summary == "" {
			summary = "No changes needed; target already matches requested state."
		}
		return Result{
			Status:   "no_changes",
			Summary:  summary,
			Warnings: plan.Warnings,
		}, nil
	}

	confirmToken = strings.TrimSpace(confirmToken)
	if confirmToken == "" {
		exp := g.now().Add(g.ttl)
		token, err := g.sign(tokenPayload{
			Tool:      toolName,
			ArgsSHA:   argsSHA,
			StateSHA:  stateSHA,
			CallerRef: callerRef,
			Exp:       exp.Unix(),
		})
		if err != nil {
			return Result{}, fmt.Errorf("sign confirm_token: %w", err)
		}
		summary := plan.Summary
		if summary == "" {
			summary = "Preview generated. Re-run this tool with the exact same arguments plus confirm_token to apply."
		}
		return Result{
			Status:                "preview",
			Summary:               summary,
			Changes:               plan.Changes,
			Warnings:              plan.Warnings,
			RequiresHumanApproval: plan.RequiresHumanApproval,
			ConfirmToken:          token,
			ExpiresAt:             exp.UTC().Format(time.RFC3339),
		}, nil
	}

	payload, err := g.verify(confirmToken)
	if err != nil {
		return Result{}, err
	}
	if payload.Tool != toolName {
		return Result{}, fmt.Errorf("confirm_token was issued for %q, not %q; generate a fresh preview", payload.Tool, toolName)
	}
	if payload.CallerRef != callerRef {
		return Result{}, errors.New("confirm_token belongs to a different access token caller; generate a fresh preview")
	}
	if payload.ArgsSHA != argsSHA {
		return Result{}, errors.New("arguments changed since preview; call again without confirm_token to preview the new diff")
	}
	if payload.StateSHA != stateSHA {
		return Result{}, errors.New("target state changed after preview (optimistic lock mismatch); call again without confirm_token to review updated state")
	}

	applied, err := m.Apply(ctx, current, plan.Next)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Status:   "applied",
		Summary:  plan.Summary,
		Changes:  plan.Changes,
		Warnings: plan.Warnings,
		Data:     applied,
	}, nil
}

func (g *Guard) sign(p tokenPayload) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, g.secret)
	mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig, nil
}

func (g *Guard) verify(token string) (tokenPayload, error) {
	encoded, sig, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || sig == "" {
		return tokenPayload{}, errors.New("invalid confirm_token format")
	}
	mac := hmac.New(sha256.New, g.secret)
	mac.Write([]byte(encoded))
	expected := mac.Sum(nil)
	actual, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(expected, actual) {
		return tokenPayload{}, errors.New("invalid confirm_token signature (server may have restarted or token was tampered)")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return tokenPayload{}, errors.New("malformed confirm_token payload")
	}
	var payload tokenPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return tokenPayload{}, errors.New("corrupted confirm_token payload")
	}
	if g.now().Unix() > payload.Exp {
		return tokenPayload{}, errors.New("confirm_token expired; call again without confirm_token to generate a new preview")
	}
	return payload, nil
}

func digestJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum), nil
}
