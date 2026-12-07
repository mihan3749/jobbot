package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"jobbot/internal/app"
	"jobbot/internal/config"
	"jobbot/internal/llm"
	"jobbot/internal/store"
	"jobbot/internal/telegram"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return fmt.Errorf("invalid PostgreSQL configuration")
	}
	defer pool.Close()
	if len(os.Args) == 2 && os.Args[1] == "migrate" {
		if err := store.Migrate(ctx, pool); err != nil {
			return fmt.Errorf("apply PostgreSQL migrations: %w", err)
		}
		log.Print("PostgreSQL migrations applied")
		return nil
	}
	if len(os.Args) != 1 {
		return fmt.Errorf("usage: jobbot [migrate]")
	}
	path := os.Getenv("JOBBOT_CONFIG")
	if path == "" {
		path = "config/jobbot.json"
	}
	cfg, err := config.Load(path, os.Getenv("JOBBOT_MODE"))
	if err != nil {
		return err
	}

	token := os.Getenv("BOT_TOKEN")
	if token == "" {
		return fmt.Errorf("BOT_TOKEN is required")
	}
	client := telegram.Client{HTTP: &http.Client{Timeout: 40 * time.Second}, BaseURL: telegram.BaseURL, Token: token}
	var engine app.LanguageModel = llm.Demo{}
	if cfg.Mode != "demo-offline" {
		key, modelName := os.Getenv("OPENROUTER_API_KEY"), os.Getenv("MODEL")
		if key == "" || modelName == "" {
			return fmt.Errorf("OPENROUTER_API_KEY and MODEL are required")
		}
		engine = llm.Client{
			HTTP: &http.Client{Timeout: time.Duration(cfg.LLMTimeout) * time.Second},
			URL:  llm.Endpoint, Key: key, Model: modelName, MaxTokens: cfg.LLMMaxTokens,
			Temperature: cfg.LLMTemperature, JSONMode: cfg.LLMJSONMode,
		}
	}
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("PostgreSQL is unavailable")
	}
	user, err := client.Me(ctx)
	if err != nil {
		return err
	}
	log.Printf("Telegram bot @%s ready (%s)", user.Username, cfg.Mode)

	bot := app.New(cfg, store.Store{Pool: pool}, engine, client)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		bot.NotificationLoop(ctx)
	}()
	bot.Poll(ctx, user.Username)
	<-finished
	return nil
}
