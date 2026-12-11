package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/api"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/config"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/demo"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/store"
)

func main() {
	// `query demo [-days N]` builds the Demo project and exits (e.g. docker compose exec query /query demo).
	demoCmd := len(os.Args) > 1 && os.Args[1] == "demo"
	demoDays := demo.DefaultDays
	if demoCmd {
		fs := flag.NewFlagSet("demo", flag.ExitOnError)
		fs.IntVar(&demoDays, "days", demo.DefaultDays, "days of history to generate (1-365)")
		_ = fs.Parse(os.Args[2:])
	}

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

	seeder := &demo.Seeder{Conn: conn, Meta: store}
	if demoCmd {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		n, err := seeder.Create(ctx, demoDays, time.Now().UTC())
		if err != nil {
			log.Fatalf("demo: %v", err)
		}
		log.Printf("demo project %s ready: %d events; set DEMO_PROJECT_ID=%s to share it read-only", demo.ProjectID, n, demo.ProjectID)
		return
	}

	mux := http.NewServeMux()
	api.NewHandler(conn, store, cfg.ReadKeys, auth.New(password, cfg.AdminSecret)).WithDemoProject(cfg.DemoProject).WithSeeder(seeder).Register(mux)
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

	// When the built-in Demo project is the public demo, keep its data current: the simulation is continued
	// from the newest stored event every few minutes, so charts never end in the past.
	if cfg.DemoProject == demo.ProjectID {
		go func() {
			t := time.NewTicker(5 * time.Minute)
			defer t.Stop()
			for {
				tctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				if n, err := seeder.TopUp(tctx, time.Now().UTC()); err != nil {
					log.Printf("demo top-up: %v", err)
				} else if n > 0 {
					log.Printf("demo top-up: %d new events", n)
				}
				cancel()
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}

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
