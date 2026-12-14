package store

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Options says where events are stored. One address on a single machine; on a cluster, every replica (the
// first that answers is used, the next takes over while it is down) and the cluster's name.
type Options struct {
	Addrs    []string // CLICKHOUSE_ADDR, comma-separated host:port (native protocol)
	Database string   // CLICKHOUSE_DB
	User     string   // CLICKHOUSE_USER
	Password string   // CLICKHOUSE_PASSWORD
	Secure   bool     // CLICKHOUSE_SECURE=1: TLS (hosted ClickHouse, usually port 9440)
	// Cluster (CLICKHOUSE_CLUSTER) is the cluster's name in the servers' remote_servers config. When set, the
	// database is a Replicated database on every replica and tables use replicated engines.
	Cluster string
}

// Connect opens a single-server connection (tests and tools).
func Connect(addr, database, username, password string) (driver.Conn, error) {
	return Open(Options{Addrs: []string{addr}, Database: database, User: username, Password: password})
}

// Open connects to ClickHouse. On a cluster it first makes sure the database exists on every replica as a
// Replicated database, so tables created later appear on all of them, including replicas added afterwards.
func Open(o Options) (driver.Conn, error) {
	if o.Cluster != "" {
		if err := ensureReplicatedDatabase(o); err != nil {
			return nil, err
		}
	}
	conn, err := open(o, o.Database)
	if err != nil {
		return nil, err
	}
	log.Printf("db connected on %s", strings.Join(o.Addrs, ","))
	return conn, nil
}

func open(o Options, database string) (driver.Conn, error) {
	opts := &clickhouse.Options{
		// In order: every service uses the first replica that answers, so what was just written or deleted is
		// what the next report reads. The next address takes over while one is down.
		Addr:             o.Addrs,
		ConnOpenStrategy: clickhouse.ConnOpenInOrder,
		Auth:             clickhouse.Auth{Database: database, Username: o.User, Password: o.Password},
		DialTimeout:      5 * time.Second,
		// A trends report runs its metrics in parallel (up to 5 metrics x 2 queries, x2 with comparison).
		MaxOpenConns: 32,
		MaxIdleConns: 8,
	}
	if o.Secure {
		opts.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if o.Cluster != "" {
		opts.Settings = clickhouse.Settings{
			// Schema changes wait for the replicas that are up, not for one that is down (it catches up later).
			"distributed_ddl_output_mode": "none_only_active",
			// Deleting identity links and person properties that no remaining event backs uses a subquery, which
			// each replica evaluates against its own copy; EraseEvents first waits until every replica that is up
			// has deleted the events.
			"allow_nondeterministic_mutations": 1,
		}
	}
	conn, err := clickhouse.Open(opts)
	if err != nil {
		return nil, err
	}
	if err := conn.Ping(context.Background()); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func ensureReplicatedDatabase(o Options) error {
	if !ValidName(o.Database) || !ValidName(o.Cluster) {
		return errors.New("CLICKHOUSE_DB and CLICKHOUSE_CLUSTER may only contain letters, digits and underscores")
	}
	conn, err := open(o, "system")
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var engine string
	err = conn.QueryRow(ctx, `SELECT engine FROM system.databases WHERE name = ?`, o.Database).Scan(&engine)
	switch {
	case err == nil && engine != "Replicated":
		return fmt.Errorf("CLICKHOUSE_CLUSTER is set but database %q is a %s database; use a new database name (CLICKHOUSE_DB) and it is created as a Replicated one", o.Database, engine)
	case err == nil:
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	// The path in Keeper is fixed per database name; {shard} and {replica} come from each server's macros.
	return conn.Exec(ctx, fmt.Sprintf(`CREATE DATABASE IF NOT EXISTS %s ON CLUSTER %s ENGINE = Replicated('/infooverload/databases/%s', '{shard}', '{replica}')`,
		o.Database, o.Cluster, o.Database))
}

// ValidName reports whether s is safe to put into SQL as a bare identifier.
func ValidName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
