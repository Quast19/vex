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

	"github.com/Quast19/vex/internal/broadcaster"
	"github.com/Quast19/vex/internal/engine"
	"github.com/Quast19/vex/internal/ordergateway"
	"github.com/Quast19/vex/internal/persister"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	// 1. Cancel root context automatically on Ctrl+C (SIGINT) or SIGTERM
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 2. Connect to PostgreSQL and verify connectivity immediately
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://pulsebook:pulsebook@localhost:5432/pulsebook?sslmode=disable"
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		log.Fatalf("pgxpool connect: %v", err)
	}
	defer pool.Close()

	pingCtx, pingCancel := context.WithTimeout(ctx, 3*time.Second)
	if err := pool.Ping(pingCtx); err != nil {
		pingCancel()
		log.Fatalf("postgres ping failed (is pulsebook-pg running?): %v", err)
	}
	pingCancel()

	// 3. Start the single-writer matching engine
	var lastSeq uint64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) FROM market_events`).Scan(&lastSeq); err != nil {
		log.Fatalf("query max seq: %v", err)
	}

	eng := engine.NewEngine(4096, 4096, lastSeq)
	eng.Start(ctx)

	// 4. Non-blocking fan-out: duplicate eng.Events() to both wsEvents and dbEvents
	wsEvents := make(chan engine.MarketEvent, 1024)
	dbEvents := make(chan engine.MarketEvent, 4096)

	go func() {
		defer close(wsEvents)
		defer close(dbEvents)
		for ev := range eng.Events() {
			select {
			case wsEvents <- ev:
			default:
			}
			select {
			case dbEvents <- ev:
			default:
				log.Println("warning: dbEvents buffer full, dropping event")
			}
		}
	}()

	// 5. Start WebSocket Hub (reading from wsEvents) and 4-worker DB Persister (reading from dbEvents)
	hub := broadcaster.NewHub(wsEvents)
	go hub.Run(ctx)

	dbPersister := persister.NewPostgresPersister(pool, dbEvents)
	persisterDone := make(chan struct{})
	go func() {
		defer close(persisterDone)
		dbPersister.Run(ctx, 4)
	}()

	// 6. Wire and start the HTTP order gateway
	srv := ordergateway.NewServer(eng, hub, pool)
	httpServer := &http.Server{
		Addr:         ":8080",
		Handler:      srv.Routes(),
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 5 * time.Second,
	}

	go func() {
		log.Println("PulseBook server listening on :8080")
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	// 7. Coordinated graceful shutdown
	<-ctx.Done()
	log.Println("Shutting down gracefully...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown error: %v", err)
	}

	// Wait for all 4 persister workers to flush remaining batches before defer pool.Close() runs
	<-persisterDone
	log.Println("All pending events flushed to PostgreSQL. Bye.")
}
