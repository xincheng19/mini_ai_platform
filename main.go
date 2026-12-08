package main

import (
	"context"
	"database/sql"
	"embed"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/go-sql-driver/mysql"

	"mini_ai_platform/internal/httpapi"
	"mini_ai_platform/internal/platform"
)

//go:embed web
var webFiles embed.FS

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	flag.Parse()

	dsn := os.Getenv("MINI_AI_MYSQL_DSN")
	if dsn == "" {
		log.Fatal("MINI_AI_MYSQL_DSN is required")
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil {
		log.Fatalf("parse MySQL DSN: %v", err)
	}
	config.ParseTime = true
	config.Loc = time.UTC
	connector, err := mysql.NewConnector(config)
	if err != nil {
		log.Fatalf("configure MySQL: %v", err)
	}
	db := sql.OpenDB(connector)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = db.PingContext(ctx)
	cancel()
	if err != nil {
		log.Fatalf("connect to MySQL: %v", err)
	}

	mux := http.NewServeMux()
	httpapi.Register(mux, platform.NewMySQLService(db))
	mux.Handle("GET /web/", http.FileServerFS(webFiles))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, webFiles, "web/index.html")
	})

	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	server := http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("Mini AI Computing Platform: http://%s", listener.Addr())
	log.Fatal(server.Serve(listener))
}
