package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"qamem/internal/api"
	"qamem/internal/config"
	"qamem/internal/embed"
	"qamem/internal/llm"
	"qamem/internal/service"
	"qamem/internal/store"
)

func main() {
	cfg := config.Load()
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		log.Fatal(err)
	}
	var emb embed.Embedder = embed.Hash{Dim: cfg.HashDim}
	if cfg.EmbedBaseURL != "" {
		emb = &embed.HTTP{BaseURL: cfg.EmbedBaseURL, APIKey: cfg.EmbedAPIKey, Model: cfg.EmbedModel}
	}
	var sum llm.Summarizer
	if cfg.LLMBaseURL != "" {
		sum = &llm.HTTP{BaseURL: cfg.LLMBaseURL, APIKey: cfg.LLMAPIKey, Model: cfg.LLMModel}
	}
	svc := service.New(cfg, st, emb, sum)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	svc.Start(ctx)

	srv := &http.Server{Addr: cfg.Addr, Handler: api.New(svc, cfg.AuthToken).Handler(), ReadHeaderTimeout: 10 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Printf("listening on %s", cfg.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-done
	svc.Wait()
	if err := st.Close(); err != nil {
		log.Print(err)
	}
}
