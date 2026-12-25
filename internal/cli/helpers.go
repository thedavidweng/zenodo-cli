package cli

import (
	"context"
	"errors"
	"sync"

	"github.com/spf13/cobra"

	"github.com/thedavidweng/zenodo-cli/internal/config"
	"github.com/thedavidweng/zenodo-cli/internal/model"
	"github.com/thedavidweng/zenodo-cli/internal/output"
	"github.com/thedavidweng/zenodo-cli/internal/zenodo"
)

func newRenderer(app *AppContext, cmd *cobra.Command) output.Renderer {
	return output.Renderer{
		Out:     cmd.OutOrStdout(),
		Err:     cmd.ErrOrStderr(),
		JSON:    app.JSON,
		Pretty:  app.Pretty,
		Compact: app.Compact,
		Full:    app.Full,
		Quiet:   app.Quiet,
	}
}

func metaInput(app *AppContext, command string) output.RuntimeMetaInput {
	return output.RuntimeMetaInput{
		Command:   command,
		Profile:   app.Profile,
		RequestID: app.RequestID,
		StartedAt: app.StartedAt,
	}
}

type CmdContext struct {
	App    *AppContext
	Cmd    *cobra.Command
	Args   []string
	Client zenodo.API
	R      output.Renderer
	Meta   output.RuntimeMetaInput
	Gate   *Gate
}

type CmdFunc func(ctx *CmdContext) error

func withAuth(command string, fn CmdFunc) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, args []string) error {
		app := GetAppContext(cmd.Context())
		r := newRenderer(app, cmd)
		meta := metaInput(app, command)

		client, err := getClientForContext(cmd.Context(), app, true)
		if err != nil {
			return r.Failure(meta, output.Errorf(model.ErrConfig, "%v", err))
		}
		if err := requireAuth(&r, meta, client); err != nil {
			return err
		}
		return fn(&CmdContext{App: app, Cmd: cmd, Args: args, Client: client, R: r, Meta: meta, Gate: newGate(app, &r, meta)})
	}
}

func withPublicClient(command string, fn CmdFunc) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, args []string) error {
		app := GetAppContext(cmd.Context())
		r := newRenderer(app, cmd)
		meta := metaInput(app, command)

		client, err := getClientForContext(cmd.Context(), app, false)
		if err != nil {
			return r.Failure(meta, output.Errorf(model.ErrConfig, "%v", err))
		}
		return fn(&CmdContext{App: app, Cmd: cmd, Args: args, Client: client, R: r, Meta: meta, Gate: newGate(app, &r, meta)})
	}
}

type invocationConfigKey struct{}

type invocationConfigResolver struct {
	configFile  string
	profileName string

	once    sync.Once
	cfg     *config.Config
	loadErr error
}

func withInvocationConfigResolver(ctx context.Context, app *AppContext) context.Context {
	return context.WithValue(ctx, invocationConfigKey{}, &invocationConfigResolver{
		configFile:  app.ConfigFile,
		profileName: app.Profile,
	})
}

func getInvocationConfigResolver(ctx context.Context, app *AppContext) *invocationConfigResolver {
	if resolver, ok := ctx.Value(invocationConfigKey{}).(*invocationConfigResolver); ok {
		return resolver
	}
	return &invocationConfigResolver{configFile: app.ConfigFile, profileName: app.Profile}
}

func (r *invocationConfigResolver) load() (*config.Config, error) {
	r.once.Do(func() {
		r.cfg, r.loadErr = config.Load(resolveConfigPath(r.configFile))
	})
	return r.cfg, r.loadErr
}

func (r *invocationConfigResolver) resolve(app *AppContext, requireProfile bool) (config.Credentials, error) {
	cfg, err := r.load()
	if err != nil {
		if requireProfile {
			return config.Credentials{}, errors.New("not configured. Run 'zenodo auth login' to get started")
		}
		if app.Sandbox {
			return config.Credentials{BaseURL: config.DefaultSandboxBaseURL, Sandbox: true}, nil
		}
		return config.Credentials{BaseURL: config.DefaultBaseURL}, nil
	}
	return config.ResolveClientConfigFromConfig(cfg, r.profileName, app.Sandbox, requireProfile)
}

func getClientForContext(ctx context.Context, app *AppContext, requireProfile bool) (*zenodo.Client, error) {
	creds, err := getInvocationConfigResolver(ctx, app).resolve(app, requireProfile)
	if err != nil {
		return nil, err
	}
	return newClientFromCredentials(app, creds), nil
}

func newClientFromCredentials(app *AppContext, creds config.Credentials) *zenodo.Client {
	client := zenodo.NewClient(creds.BaseURL, creds.Token)
	client.Retries = app.Retries
	client.HTTPClient.Timeout = app.Timeout
	return client
}

func getClient(app *AppContext) (*zenodo.Client, error) {
	creds, err := config.ResolveClientConfig(app.ConfigFile, app.Profile, app.Sandbox, true)
	if err != nil {
		return nil, err
	}
	return newClientFromCredentials(app, creds), nil
}

func requireAuth(r *output.Renderer, meta output.RuntimeMetaInput, client *zenodo.Client) error {
	if client.Token == "" {
		return r.Failure(meta, output.ErrorWithDetails(
			model.ErrAuthRequired,
			"Authentication required. Run 'zenodo auth login' to authenticate.",
			map[string]any{"profile": meta.Profile},
		))
	}
	return nil
}

func apiError(err error) model.ErrorBody {
	var apiErr *zenodo.APIError
	if errors.As(err, &apiErr) && err.Error() == apiErr.Error() {
		return output.Errorf(model.ErrZenodoAPI, "%s", apiErr.Message)
	}
	return output.Errorf(model.ErrZenodoAPI, "%v", err)
}

func resolveConfigPath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return config.DefaultConfigPath()
}

func runGatedAction(ctx *CmdContext, tier RiskTier, plan Plan, fn func() error) error {
	proceed, err := ctx.Gate.Allow(tier, plan)
	if err != nil {
		return err
	}
	if !proceed {
		return nil
	}
	return fn()
}

func runAPIRender[T any](ctx *CmdContext, call func(context.Context) (T, error), render func(T) (any, func())) error {
	result, err := call(ctx.Cmd.Context())
	if err != nil {
		return ctx.R.Failure(ctx.Meta, apiError(err))
	}
	data, human := render(result)
	return ctx.R.Render(ctx.Meta, data, human)
}

func runGatedAPIAction[T any](ctx *CmdContext, tier RiskTier, plan Plan, call func(context.Context) (T, error), render func(T) (any, func())) error {
	return runGatedAction(ctx, tier, plan, func() error {
		return runAPIRender(ctx, call, render)
	})
}

func humanf(ctx *CmdContext, format string, args ...any) func() {
	return func() { ctx.R.Human(format, args...) }
}

func runRecordIDAction[T any](ctx *CmdContext, tier RiskTier, action, message string, call func(context.Context, string) (T, error), render func(string, T) (any, func())) error {
	id := ctx.Args[0]
	return runGatedAPIAction(ctx, tier, Plan{
		Action:    action,
		HumanMsg:  message,
		HumanArgs: []any{id},
		Data:      map[string]any{"id": id},
	}, func(callCtx context.Context) (T, error) {
		return call(callCtx, id)
	}, func(result T) (any, func()) {
		return render(id, result)
	})
}

func runFilesBatch(ctx *CmdContext, risk RiskTier, humanMsg string, items []string, successVerb string, label func(string) string, op func(context.Context, string) error) error {
	id := ctx.Args[0]
	return runGatedAction(ctx, risk, Plan{
		HumanMsg:  humanMsg,
		HumanArgs: []any{items[0], id},
		Data:      map[string]any{"record_id": id, "files": items, "count": len(items)},
	}, func() error {
		if err := runFileBatch(ctx.Cmd.Context(), items, 4, op); err != nil {
			if errors.Is(err, context.Canceled) {
				return ctx.R.Failure(ctx.Meta, output.Errorf(model.ErrInterrupted, "interrupted"))
			}
			return ctx.R.Failure(ctx.Meta, apiError(err))
		}
		return ctx.R.Render(ctx.Meta, map[string]any{
			"record_id": id,
			"files":     items,
			"count":     len(items),
		}, func() {
			for _, item := range items {
				ctx.R.Human("%s %s\n", successVerb, label(item))
			}
		})
	})
}

func runRecordMutation(ctx *CmdContext, tier RiskTier, action, message string, call func(context.Context, string) (*zenodo.Record, error), human func(string, *zenodo.Record) string) error {
	return runRecordIDAction(ctx, tier, action, message, call, func(id string, rec *zenodo.Record) (any, func()) {
		return rec, humanf(ctx, "%s", human(id, rec))
	})
}

func runGatedErrorAction(ctx *CmdContext, tier RiskTier, plan Plan, call func(context.Context) error, data any, human func()) error {
	return runGatedAPIAction(ctx, tier, plan, func(callCtx context.Context) (struct{}, error) {
		return struct{}{}, call(callCtx)
	}, func(struct{}) (any, func()) {
		return data, human
	})
}

type readRaceResult[T any] struct {
	value T
	err   error
	draft bool
}

func isNotFound(err error) bool {
	var apiErr *zenodo.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == 404
}

// raceDraftPublishedRead races read-only draft and published endpoints. Draft
// wins when both reads succeed; a draft 404 falls back to the published read.
func raceDraftPublishedRead[T any](ctx context.Context, draftRead, publishedRead func(context.Context) (T, error)) (T, error) {
	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make(chan readRaceResult[T], 2)
	go func() {
		value, err := draftRead(raceCtx)
		results <- readRaceResult[T]{value: value, err: err, draft: true}
	}()
	go func() {
		value, err := publishedRead(raceCtx)
		results <- readRaceResult[T]{value: value, err: err}
	}()

	var zero T
	var published *readRaceResult[T]
	var draftNotFound bool
	var notFoundErr error

	for range 2 {
		result := <-results
		if result.err != nil && !isNotFound(result.err) {
			cancel()
			return zero, result.err
		}
		if result.err == nil {
			if result.draft {
				cancel()
				return result.value, nil
			}
			published = &result
		} else {
			if notFoundErr == nil {
				notFoundErr = result.err
			}
			if result.draft {
				draftNotFound = true
			}
		}
		if draftNotFound && published != nil {
			cancel()
			return published.value, nil
		}
	}

	if notFoundErr != nil {
		return zero, notFoundErr
	}
	return zero, errors.New("read race completed without a result")
}
