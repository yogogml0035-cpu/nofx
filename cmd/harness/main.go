package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"nofx/harness"
	"nofx/mcp"
)

func main() {
	cfg, err := harness.ConfigFromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg harness.Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	st, err := harness.OpenStore(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()

	serverTLS, err := cfg.TLS.ServerTLSConfig()
	if err != nil {
		return err
	}
	clientTLS, err := cfg.TLS.ClientTLSConfig()
	if err != nil {
		return err
	}
	backend := harness.NewClient(cfg.BackendURL, clientTLS)
	srv, svc, err := buildServer(cfg, st, backend, nil)
	if err != nil {
		return err
	}
	// All model loops run here, not in the API process, so an API replacement
	// keeps the same upstream connection and its tail.
	harness.NewTraderTaskRunner(svc, st, 500*time.Millisecond).Start(ctx)
	harness.NewGridTaskRunner(svc, st, 500*time.Millisecond).Start(ctx)
	harness.NewAssistantTaskRunner(svc, st, 500*time.Millisecond).Start(ctx)

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start(cfg.ListenAddr, serverTLS) }()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}

func buildServer(
	cfg harness.Config,
	st *harness.Store,
	backend harness.BackendClient,
	identity func(*http.Request) (harness.Identity, error),
) (*harness.Server, *harness.Service, error) {
	maxAttempts := cfg.MaxStepAttempts
	if maxAttempts <= 0 {
		maxAttempts = 2
	}
	credentials := harness.CredentialProvider(backend)
	if iso := isoCredentialProviderFromEnv(); iso != nil {
		credentials = iso
	}
	svc, err := harness.NewService(harness.ServiceConfig{
		Store:           st,
		Backend:         backend,
		Credentials:     credentials,
		MaxStepAttempts: maxAttempts,
		BudgetPolicy: harness.AssistantBudgetPolicy{Base: harness.GridBudgetPolicy{Base: harness.TraderBudgetPolicy{}}},
		NewCaller: func(cred harness.Credential, budget harness.Budget) (harness.ModelCaller, error) {
			output := budget.MaxTotalTokens
			if budget.OutputBudget > 0 {
				output = budget.OutputBudget
			}
			opts := []mcp.ClientOption{mcp.WithMaxTokens(output)}
			if client := isoHTTPClient(); client != nil {
				opts = append(opts, mcp.WithHTTPClient(client))
			}
			return harness.NewMCPModelCaller(cred, opts...)
		},
	})
	if err != nil {
		return nil, nil, err
	}
	return harness.NewServer(svc, srvOptions(cfg, identity)), svc, nil
}

func srvOptions(cfg harness.Config, identity func(*http.Request) (harness.Identity, error)) harness.ServerOptions {
	return harness.ServerOptions{ProtocolVersion: cfg.ProtocolVersion, Identity: identity}
}
