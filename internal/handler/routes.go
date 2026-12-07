package handler

import (
	"net/http"

	"inventory-management-system/internal/auth"
	"inventory-management-system/internal/bills"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"gorm.io/gorm"
)

// Options are settings that change between your laptop and production.
type Options struct {
	// AllowedOrigins are the websites whose JavaScript may call this API from
	// a browser, e.g. "http://localhost:5173" or "https://my-app.vercel.app".
	AllowedOrigins []string
	// AllowRegistration lets anyone create an account. Turn it off in
	// production once your own accounts exist.
	AllowRegistration bool
	// BillReader reads uploaded bills. Nil turns bill scanning off.
	BillReader bills.Reader
}

// NewRouter wires every endpoint to its handler.
func NewRouter(db *gorm.DB, tokens *auth.Tokens, opts Options) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer) // a panic returns 500 instead of crashing the server

	// CORS: browsers block a page on one origin (like localhost:5173) from
	// calling an API on another unless the API says that origin is allowed.
	// This also answers the browser's OPTIONS "preflight" check, which it
	// sends before any request carrying an Authorization header.
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: opts.AllowedOrigins,
		AllowedMethods: []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders: []string{"Authorization", "Content-Type"},
		MaxAge:         300, // browsers may cache the preflight answer for 5 minutes
	}))

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "route not found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	})

	// Public routes: no token needed.
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	authHandler := AuthHandler{DB: db, Tokens: tokens, AllowRegistration: opts.AllowRegistration}
	r.Post("/auth/register", authHandler.Register)
	r.Post("/auth/login", authHandler.Login)

	// Everything in this group needs "Authorization: Bearer <token>".
	r.Group(func(r chi.Router) {
		r.Use(RequireAuth(tokens))

		r.Get("/auth/me", authHandler.Me)

		products := ProductHandler{DB: db}
		r.Route("/products", func(r chi.Router) {
			r.Get("/", products.List)
			r.Post("/", products.Create)
			r.Get("/{id}", products.Get)
			r.Put("/{id}", products.Update)
			r.Delete("/{id}", products.Delete)
		})

		stock := StockHandler{DB: db}
		r.Route("/stock", func(r chi.Router) {
			r.Post("/in", stock.In)
			r.Post("/out", stock.Out)
			r.Get("/history", stock.History)
			r.Get("/low", stock.Low)
		})
		r.Get("/inventory/summary", stock.Summary)

		billHandler := BillHandler{DB: db, Reader: opts.BillReader}
		r.Post("/bills/scan", billHandler.Scan)
		r.Post("/bills/import", billHandler.Import)

		categories := CategoryHandler{DB: db}
		r.Route("/categories", func(r chi.Router) {
			r.Get("/", categories.List)
			r.Post("/", categories.Create)
			r.Delete("/{id}", categories.Delete)
		})

		suppliers := SupplierHandler{DB: db}
		r.Route("/suppliers", func(r chi.Router) {
			r.Get("/", suppliers.List)
			r.Post("/", suppliers.Create)
			r.Delete("/{id}", suppliers.Delete)
		})
	})

	return r
}
