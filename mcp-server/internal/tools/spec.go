package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/mcp-server/internal/cache"
	"github.com/QuantumNous/new-api/mcp-server/internal/config"
	"github.com/QuantumNous/new-api/mcp-server/internal/guard"
	"github.com/QuantumNous/new-api/mcp-server/internal/newapi"
	"github.com/QuantumNous/new-api/mcp-server/internal/obs"
	"github.com/QuantumNous/new-api/mcp-server/internal/shape"
	"github.com/google/jsonschema-go/jsonschema"
)

type Spec struct {
	Name        string         `json:"name"`
	Toolset     string         `json:"toolset"`
	Level       config.Level   `json:"level"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Routes      []newapi.Route `json:"routes"`
	Idempotent  bool           `json:"idempotent"`
	Destructive bool           `json:"destructive"`
	Timeout     time.Duration  `json:"timeout,omitempty"`
}

type Deps struct {
	Client         newapi.Client
	Guard          *guard.Guard
	Cache          *cache.Store
	Config         config.Config
	ServerRevision string
	Metrics        *obs.Metrics
}

type Definition struct {
	Spec        Spec
	InputSchema *jsonschema.Schema
	Invoke      func(ctx context.Context, deps Deps, rawArgs json.RawMessage) (any, error)
}

type Handler[In, Out any] func(ctx context.Context, deps Deps, in In) (Out, error)

func Define[In, Out any](spec Spec, h Handler[In, Out]) Definition {
	inSchema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(fmt.Sprintf("tool %s input schema: %v", spec.Name, err))
	}
	resolved, err := inSchema.Resolve(nil)
	if err != nil {
		panic(fmt.Sprintf("tool %s resolve input schema: %v", spec.Name, err))
	}
	return Definition{
		Spec:        spec,
		InputSchema: inSchema,
		Invoke: func(ctx context.Context, deps Deps, rawArgs json.RawMessage) (any, error) {
			if len(rawArgs) == 0 {
				rawArgs = json.RawMessage("{}")
			}
			var generic map[string]any
			if err := json.Unmarshal(rawArgs, &generic); err != nil {
				return nil, fmt.Errorf("invalid JSON arguments: %w", err)
			}
			if err := resolved.Validate(generic); err != nil {
				return nil, fmt.Errorf("argument validation failed: %w", err)
			}
			var in In
			if err := json.Unmarshal(rawArgs, &in); err != nil {
				return nil, fmt.Errorf("decode arguments: %w", err)
			}
			if spec.Timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, spec.Timeout)
				defer cancel()
			}
			out, err := h(ctx, deps, in)
			if err != nil {
				return nil, err
			}
			if _, err := shape.CheckSize(out); err != nil {
				return nil, err
			}
			return out, nil
		},
	}
}
