package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/api"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/config"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	conn, err := store.Connect(cfg.ClickHouseAddr, cfg.ClickHouseDB, cfg.ClickHouseUser, cfg.ClickHousePassword)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	store := meta.New(conn)
	initCtx, cancelInit := context.WithTimeout(context.Background(), 30*time.Second)
	if err := store.EnsureSchema(initCtx); err != nil {
		log.Fatalf("meta schema: %v", err)
	}
	if created, p, wk, rk, err := store.Bootstrap(initCtx); err != nil {
		log.Fatalf("bootstrap: %v", err)
	} else if created {
		log.Printf("created default project %s (%s)", p.ID, p.Name)
		log.Printf("  write key: %s", wk.Key)
		log.Printf("  read key:  %s", rk.Key)
	}
	cancelInit()

	password := cfg.AdminPassword
	if password == "" {
		b := make([]byte, 9)
		_, _ = rand.Read(b)
		password = hex.EncodeToString(b)
		log.Printf("WARNING: ADMIN_PASSWORD is not set; generated a temporary dashboard password: %s", password)
		log.Print("         set ADMIN_PASSWORD so it is stable across restarts and replicas")
	}

	mux := http.NewServeMux()
	api.NewHandler(conn, store, cfg.ReadKeys, auth.New(password, cfg.AdminSecret)).WithDemoProject(cfg.DemoProject).Register(mux)
	if cfg.DemoProject != "" {
		log.Printf("public read-only demo enabled for project %s", cfg.DemoProject)
	}
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.CORS(cfg.CORSOrigins, mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("query API listening on %s", cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
	log.Print("shutting down query API")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown: %v", err)
	}
}
