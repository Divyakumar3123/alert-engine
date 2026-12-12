package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Divyakumar3123/alert-engine/app/alert"
	"github.com/Divyakumar3123/alert-engine/app/daily"
	"github.com/Divyakumar3123/alert-engine/app/describe"
	"github.com/Divyakumar3123/alert-engine/app/engine"
	"github.com/Divyakumar3123/alert-engine/app/eval"
	"github.com/Divyakumar3123/alert-engine/app/live"
	"github.com/Divyakumar3123/alert-engine/app/market/twelvedata"
	"github.com/Divyakumar3123/alert-engine/app/page"
	"github.com/Divyakumar3123/alert-engine/app/rule"
	"github.com/Divyakumar3123/alert-engine/app/status"
	"github.com/Divyakumar3123/alert-engine/app/symbols"
	"github.com/Divyakumar3123/alert-engine/platform/store"
	"github.com/Divyakumar3123/alert-engine/platform/web"
)

// settings come from the environment, which is where hosts put secrets.
type settings struct {
	port     string
	dataFile string
	key      string // of Twelve Data
	restURL  string // empty for the real one; tests use their own
	feedURL  string
}

func readSettings() settings {
	return settings{
		port:     cmp.Or(os.Getenv("PORT"), "8080"),
		dataFile: cmp.Or(os.Getenv("DATA_FILE"), "data/alerts.db"),
		key:      os.Getenv("TD_KEY"),
		restURL:  os.Getenv("TD_REST_URL"),
		feedURL:  os.Getenv("TD_FEED_URL"),
	}
}

func serveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the engine and its API",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(command.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return serve(ctx, readSettings(), slog.New(slog.NewJSONHandler(os.Stdout, nil)))
		},
	}
}

// serve builds the program from its parts and runs it until ctx ends or a part fails.
func serve(ctx context.Context, s settings, log *slog.Logger) (err error) {
	if s.key == "" {
		log.Warn("TD_KEY is empty: there will be no live prices and no daily data")
	}
	db, err := store.Open(s.dataFile)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()

	rules, err := rule.NewRepository(db)
	if err != nil {
		return err
	}
	alerts, err := alert.NewRepository(db)
	if err != nil {
		return err
	}
	alertEngine, err := engine.New(db, rules, alerts, log)
	if err != nil {
		return err
	}

	provider := twelvedata.Config{Key: s.key, RESTURL: s.restURL, WebSocketURL: s.feedURL}
	client := twelvedata.NewClient(provider, log)
	prices := live.NewWorker(ctx, provider, client, alertEngine, log)
	saved, err := rules.All()
	if err != nil {
		return err
	}
	dailyData := daily.NewData(client.Patient())
	dailyRules := daily.NewWorker(dailyData, alertEngine, saved, log)

	router := web.NewRouter(log)
	rule.NewController(rule.NewService(rules, alertEngine, dailyRules.Add), log).Register(router)
	daily.NewController(daily.NewService(dailyData), rules, log).Register(router)
	alert.NewController(alerts, log).Register(router)
	eval.NewController(alertEngine, log).Register(router)
	status.NewController(alertEngine, prices, log).Register(router)
	describe.NewController(log).Register(router)
	symbols.NewController(symbols.NewService(client), log).Register(router)
	page.Register(router)

	server := &http.Server{Handler: router, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	listener, err := net.Listen("tcp", ":"+s.port)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	log.Info("listening", "port", s.port, "data", s.dataFile)

	failed := make(chan error, 2)
	go func() { failed <- alertEngine.Run(ctx, prices) }()
	go func() { failed <- server.Serve(listener) }()
	if s.key != "" {
		go prices.Run(ctx)
		go dailyRules.Run(ctx)
	}
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return errors.Join(err, server.Shutdown(closing))
}
