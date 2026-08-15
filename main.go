package main

import (
	"context"
	sqldb "database/sql"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	_ "github.com/mattn/go-sqlite3"

	sqle "github.com/dolthub/go-mysql-server"
	"github.com/dolthub/go-mysql-server/server"
	"github.com/dolthub/go-mysql-server/sql"
	"github.com/dolthub/go-mysql-server/sql/analyzer"
	"github.com/dolthub/vitess/go/mysql"

	"sqlite-mysql-server/sqlite_backend"
)

type config struct {
	dbPath   string
	user     string
	password string
	addr     string
	name     string
	writable bool
}

func parseFlags() (*config, error) {
	cfg := &config{}
	flag.StringVar(&cfg.dbPath, "db", "", "path to the SQLite database file (required)")
	flag.StringVar(&cfg.user, "user", "", "MySQL username (required)")
	flag.StringVar(&cfg.password, "password", "", "MySQL password (required)")
	flag.StringVar(&cfg.addr, "addr", ":3306", "listen address, e.g. 0.0.0.0:3306")
	flag.StringVar(&cfg.name, "name", "", "database name exposed to MySQL clients (default: SQLite file base name)")
	flag.BoolVar(&cfg.writable, "w", false, "enable write access (INSERT/UPDATE/DELETE/TRUNCATE); default is read-only")
	flag.Parse()

	if cfg.dbPath == "" || cfg.user == "" || cfg.password == "" {
		flag.Usage()
		return nil, fmt.Errorf("the flags -db, -user and -password are required")
	}
	if _, err := os.Stat(cfg.dbPath); err != nil {
		return nil, fmt.Errorf("cannot access database file %q: %w", cfg.dbPath, err)
	}
	if cfg.name == "" {
		cfg.name = strings.TrimSuffix(filepath.Base(cfg.dbPath), filepath.Ext(cfg.dbPath))
	}
	return cfg, nil
}

func main() {
	cfg, err := parseFlags()
	if err != nil {
		log.Fatalf("configuration error: %v", err)
	}

	db, err := sqldb.Open("sqlite3", sqliteDSN(cfg))
	if err != nil {
		log.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatalf("open sqlite: %v", err)
	}

	provider := sqlite_backend.NewDatabaseProvider(db, cfg.name, cfg.writable)
	engine := sqle.New(analyzer.NewDefault(provider), &sqle.Config{})

	if err := enableUserAccount(engine, cfg.user, cfg.password); err != nil {
		log.Fatalf("set up authentication: %v", err)
	}

	sessionBuilder := func(ctx context.Context, conn *mysql.Conn, addr string) (sql.Session, error) {
		host, user := "", ""
		if mu, ok := conn.UserData.(sql.MysqlConnectionUser); ok {
			host, user = mu.Host, mu.User
		}
		client := sql.Client{Address: host, User: user, Capabilities: conn.Capabilities}
		return sql.NewBaseSessionWithClientServer(addr, client, conn.ConnectionID), nil
	}

	srv, err := server.NewServer(server.Config{
		Protocol: "tcp",
		Address:  cfg.addr,
	}, engine, sql.NewContext, sessionBuilder, nil)
	if err != nil {
		log.Fatalf("create server: %v", err)
	}

	go func() {
		if err := srv.Start(); err != nil {
			log.Fatalf("server error: %v", err)
		}
	}()

	mode := "read-only"
	if cfg.writable {
		mode = "writable"
	}
	log.Printf("sqlite-mysql-server listening on %s (database %q, user %q, %s)",
		cfg.addr, cfg.name, cfg.user, mode)
	log.Printf("connect with: mysql -h%s -P%s -u%s -p%s %s",
		hostOnly(cfg.addr), portOnly(cfg.addr), cfg.user, cfg.password, cfg.name)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	log.Println("shutting down...")
	if err := srv.Close(); err != nil {
		log.Printf("server close: %v", err)
	}
}

// sqliteDSN builds the SQLite connection string. Unless writes are enabled, the
// database is opened in read-only mode so the file cannot be modified.
func sqliteDSN(cfg *config) string {
	dsn := "file:" + cfg.dbPath + "?_busy_timeout=5000"
	if !cfg.writable {
		dsn += "&mode=ro"
	}
	return dsn
}

// enableUserAccount turns on authentication and registers the given user as a
// superuser on both localhost and any host.
func enableUserAccount(engine *sqle.Engine, username, password string) error {
	mysqlDb := engine.Analyzer.Catalog.MySQLDb
	mysqlDb.SetEnabled(true)
	ed := mysqlDb.Editor()
	defer ed.Close()

	for _, host := range []string{"localhost", "%"} {
		mysqlDb.AddEphemeralSuperUser(ed, username, host, password)
	}
	return nil
}

func hostOnly(addr string) string {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if h == "" {
		return "127.0.0.1"
	}
	return h
}

func portOnly(addr string) string {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "3306"
	}
	return p
}
