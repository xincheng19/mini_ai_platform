package main

import (
	"embed"
	"flag"
	"log"
	"net"
	"net/http"
	"time"

	"mini_ai_platform/internal/httpapi"
	"mini_ai_platform/internal/platform"
)

//go:embed web
var webFiles embed.FS

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	flag.Parse()

	mux := http.NewServeMux()
	httpapi.Register(mux, platform.NewService())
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
