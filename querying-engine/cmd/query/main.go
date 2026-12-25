package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // project time zones work in minimal images without zoneinfo

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/alerts"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/api"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/config"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/demo"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/pg"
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

	conn, err := store.Open(cfg.ClickHouse)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	initCtx, cancelInit := context.WithTimeout(context.Background(), 2*time.Minute)
	db, err := pg.Connect(initCtx, cfg.PostgresURL, 60*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if err := pg.Migrate(initCtx, db); err != nil {
		log.Fatalf("postgres migrations: %v", err)
	}
	store := meta.New(db, conn).WithCluster(cfg.ClickHouse.Cluster, cfg.ClickHouse.Database)
	// Stored AI API keys are encrypted with SECRETS_KEY, or ADMIN_SECRET; the dev stack falls back to the setup code.
	switch {
	case cfg.SecretsKey != "":
		store.WithSecret(cfg.SecretsKey)
	case cfg.AdminSecret != "":
		store.WithSecret(cfg.AdminSecret)
	case cfg.AdminPassword != "":
		log.Print("AI keys are encrypted with ADMIN_PASSWORD because neither SECRETS_KEY nor ADMIN_SECRET is set; set one in production")
		store.WithSecret(cfg.AdminPassword)
	}
	if err := store.EnsureClickHouse(initCtx); err != nil {
		log.Fatalf("clickhouse schema: %v", err)
	}

	setupCode := cfg.AdminPassword
	if setupCode == "" {
		b := make([]byte, 9)
		_, _ = rand.Read(b)
		setupCode = hex.EncodeToString(b)
	}
	// Several replicas may start at once: one at a time does the first-start setup, the rest then find it done.
	if err := pg.WithLock(initCtx, db, pg.StartupLock, func() error {
		// Installs from before Postgres kept projects, keys, dashboards and cohorts in ClickHouse: move them over once.
		if err := store.ImportFromClickHouse(initCtx); err != nil {
			return fmt.Errorf("moving app data from ClickHouse to Postgres: %w", err)
		}
		if created, p, _, _, err := store.Bootstrap(initCtx); err != nil {
			return fmt.Errorf("bootstrap: %w", err)
		} else if created {
			// Keys stay out of the logs (log shippers, shared terminals); they are shown in Settings.
			log.Printf("created default project %s (%s) with a write key and a read key; see Settings → API keys", p.ID, p.Name)
		}
		switch n, err := store.CountUsers(initCtx); {
		case err != nil:
			return fmt.Errorf("users: %w", err)
		case n == 0 && cfg.AdminEmail != "" && cfg.AdminPassword != "":
			hash, err := auth.HashPassword(cfg.AdminPassword)
			if err != nil {
				return err
			}
			if _, err := store.CreateFirstOwner(initCtx, auth.NewID("u_"), cfg.AdminEmail, "", hash); err != nil && !errors.Is(err, meta.ErrConflict) {
				return fmt.Errorf("creating the owner from ADMIN_EMAIL: %w", err)
			}
			log.Printf("created the owner account %s (password: ADMIN_PASSWORD; change it after signing in)", cfg.AdminEmail)
		case n == 0:
			if cfg.AdminPassword == "" {
				log.Printf("no accounts yet: open the dashboard and create the owner with setup code %s (set ADMIN_PASSWORD to choose it)", setupCode)
			} else {
				log.Print("no accounts yet: open the dashboard and create the owner account; the setup code is ADMIN_PASSWORD")
			}
		}
		return nil
	}); err != nil {
		log.Fatal(err)
	}
	cancelInit()

	// Older installs partition events by day; move them to monthly partitions once. Under the startup lock and
	// before serving, so nothing in this service writes or deletes events meanwhile (workers keep inserting; the
	// migration catches up with them). On failure the old layout stays and reports work as before.
	migrateCtx, cancelMigrate := context.WithTimeout(context.Background(), 30*time.Minute)
	if err := pg.WithLock(migrateCtx, db, pg.StartupLock, func() error {
		return store.MigrateEventPartitions(migrateCtx)
	}); err != nil {
		log.Printf("events: moving to monthly partitions failed (keeping the current layout): %v", err)
	}
	cancelMigrate()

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

	handler := api.NewHandler(conn, store, cfg.ReadKeys, auth.NewSigner(cfg.AdminSecret), setupCode).
		WithDemoProject(cfg.DemoProject).WithSeeder(seeder).WithCookieSecure(cfg.CookieSecure).WithQueryMemory(cfg.QueryMaxMemory).WithAI(cfg.AIAllowPrivate).WithMail(cfg.Mail, cfg.AppURL)
	if cfg.DemoProject != "" {
		log.Printf("public read-only demo enabled for project %s", cfg.DemoProject)
	}
	runner := &alerts.Runner{Store: store, NewQ: handler.NewQ, Notifier: alerts.NewNotifier(cfg.AlertsAllowPrivate),
		QueryCtx: handler.ReportContext, AppURL: cfg.AppURL, Mail: cfg.Mail.Enabled(), Enabled: func() bool { return handler.Tuning().AlertsEnabled }}
	handler.WithAlerts(runner)
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.CORS(cfg.CORSOrigins, handler.Routes()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      3 * time.Minute, // deleting a big project's events can take up to 2 minutes
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go runner.Run(ctx)
	go store.ResumeDeletions(ctx) // bulk deletions a restart interrupted
	go store.RunRetention(ctx)    // projects' "keep data for N days"
	go handler.RunDigests(ctx)    // dashboards posted to Slack on a schedule
	go handler.RunMail(ctx)       // the email outbox (invites, resets, alerts, digests)

	// When the built-in Demo project is the public demo, keep its data current: the simulation is continued
	// from the newest stored event every few minutes, so charts never end in the past. With several replicas,
	// one at a time does it (each continues from what the previous one stored).
	if cfg.DemoProject == demo.ProjectID {
		go func() {
			t := time.NewTicker(5 * time.Minute)
			defer t.Stop()
			for {
				tctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				var n int
				_, err := pg.TryLock(tctx, db, pg.DemoLock, func() (err error) {
					n, err = seeder.TopUp(tctx, time.Now().UTC())
					return err
				})
				if err != nil {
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

	// Expired sessions and old links are cleaned up hourly.
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := store.PruneSessions(pctx); err != nil {
				log.Printf("prune sessions: %v", err)
			}
			if err := store.PruneEmails(pctx); err != nil {
				log.Printf("prune emails: %v", err)
			}
			cancel()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()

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
