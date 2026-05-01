package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"agentdeck/sidecar/internal/adapters"
	"agentdeck/sidecar/internal/db"
	"agentdeck/sidecar/internal/httpapi"
	"agentdeck/sidecar/internal/service"
)

func main() {
	portDefault := envInt("AGENTDECK_PORT", 39031)
	port := flag.Int("port", portDefault, "HTTP listen port")
	dbPath := flag.String("db", "", "sqlite db path")
	flag.Parse()

	if *dbPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			log.Fatalf("resolve user home: %v", err)
		}
		*dbPath = filepath.Join(home, ".agentdeck", "agentdeck.db")
	}

	store, err := db.Open(*dbPath)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer store.Close()

	svcs := service.NewServices(store, adapters.NewRegistry())
	handler := httpapi.NewRouter(svcs)
	server := &http.Server{
		Addr:              ":" + strconv.Itoa(*port),
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("agentdeck sidecar listening on :%d", *port)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen failed: %v", err)
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(ctx)
}

func envInt(key string, fallback int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}
