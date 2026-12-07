package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"inventory-management-system/internal/auth"
	"inventory-management-system/internal/bills"
	"inventory-management-system/internal/database"
	"inventory-management-system/internal/handler"

	"github.com/joho/godotenv"
)

func main() {
	if err := godotenv.Load(); err != nil {
		log.Println("no .env file found, using system environment")
	}

	dsn := getenv("DATABASE_URL", "postgres://localhost:5432/inventory?sslmode=disable")
	port := getenv("PORT", "8080")

	// The secret signs login tokens. Anyone who knows it can create tokens,
	// so it must be long, random and kept out of git.
	secret := os.Getenv("JWT_SECRET")
	if len(secret) < 32 {
		log.Fatal("JWT_SECRET must be at least 32 characters. Generate one with: openssl rand -hex 32")
	}
	tokens := auth.NewTokens(secret, 24*time.Hour)

	allowRegistration, err := strconv.ParseBool(getenv("ALLOW_REGISTRATION", "true"))
	if err != nil {
		log.Fatal("ALLOW_REGISTRATION must be true or false")
	}
	// The React dev servers (Vite uses 5173, Create React App uses 3000) are
	// allowed by default. In production, set this to your frontend's URL.
	origins := splitList(getenv("CORS_ALLOWED_ORIGINS", "http://localhost:5173,http://localhost:3000"))

	// Bill scanning reads uploaded bills with an AI model: Claude if
	// ANTHROPIC_API_KEY is set, otherwise Gemini (free tier) if GEMINI_API_KEY
	// is set. Without either, the rest of the API works and /bills/scan answers 503.
	var billReader bills.Reader
	switch {
	case os.Getenv("ANTHROPIC_API_KEY") != "":
		billReader = bills.NewClaudeReader(os.Getenv("ANTHROPIC_API_KEY"), getenv("BILL_MODEL", "claude-opus-5-5"))
		log.Println("bill scanning: Claude")
	case os.Getenv("GEMINI_API_KEY") != "":
		billReader = bills.NewGeminiReader(os.Getenv("GEMINI_API_KEY"), getenv("BILL_MODEL", "gemini-3.5-flash-lite"))
		log.Println("bill scanning: Gemini")
	default:
		log.Println("no ANTHROPIC_API_KEY or GEMINI_API_KEY: bill scanning is off")
	}

	db, err := database.Connect(dsn)
	if err != nil {
		log.Fatalf("cannot connect to database: %v", err)
	}
	if err := database.Migrate(db); err != nil {
		log.Fatalf("cannot migrate database: %v", err)
	}
	log.Println("connected to database")

	server := &http.Server{
		Addr: ":" + port,
		Handler: handler.NewRouter(db, tokens, handler.Options{
			AllowedOrigins:    origins,
			AllowRegistration: allowRegistration,
			BillReader:        billReader,
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("listening on :%s (allowed origins: %s, registration open: %t)",
			port, strings.Join(origins, ", "), allowRegistration)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	// Wait for Ctrl+C or for the hosting platform to stop us (it sends
	// SIGTERM on every redeploy). Then stop accepting new requests and give
	// the ones in progress up to 10 seconds to finish.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	log.Println("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	database.Close(db)
	log.Println("stopped")
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// splitList turns "a, b/,c" into ["a", "b", "c"]. A trailing slash is removed
// because browsers send origins without one.
func splitList(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if part = strings.TrimRight(strings.TrimSpace(part), "/"); part != "" {
			out = append(out, part)
		}
	}
	return out
}
