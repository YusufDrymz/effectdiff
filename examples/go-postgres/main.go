// A small service with a database to try effectdiff with.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type order struct {
	ID    int      `json:"id"`
	Items []string `json:"items"`
}

func main() {
	db, err := pgxpool.New(context.Background(), os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		}
	})
	http.HandleFunc("GET /orders", func(w http.ResponseWriter, r *http.Request) {
		orders, err := list(r.Context(), db)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		reply(w, http.StatusOK, orders)
	})
	http.HandleFunc("POST /login", func(w http.ResponseWriter, _ *http.Request) {
		token := rand.Text()
		tokens.Store(token, true)
		reply(w, http.StatusOK, map[string]string{"token": token})
	})
	http.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := tokens.Load(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")); !ok {
			http.Error(w, "log in first", http.StatusUnauthorized)
			return
		}
		var in struct{ Items []string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		id, err := create(r.Context(), db, in.Items)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		reply(w, http.StatusCreated, map[string]int{"id": id})
		// Nobody waits for the audit log.
		go func() {
			time.Sleep(20 * time.Millisecond)
			if _, err := db.Exec(context.Background(), "INSERT INTO audit (order_id) VALUES ($1)", id); err != nil {
				log.Print(err)
			}
		}()
	})
	log.Fatal(http.ListenAndServe(":"+os.Getenv("PORT"), nil))
}

var tokens sync.Map

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func create(ctx context.Context, db *pgxpool.Pool, items []string) (id int, err error) {
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "INSERT INTO orders DEFAULT VALUES RETURNING id").Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO items (order_id, sku) SELECT $1, unnest($2::text[])", id, items)
		return err
	})
	return id, err
}

func list(ctx context.Context, db *pgxpool.Pool) ([]order, error) {
	rows, err := db.Query(ctx, `
		SELECT o.id, array_agg(i.sku ORDER BY i.id)
		FROM orders o JOIN items i ON i.order_id = o.id
		GROUP BY o.id ORDER BY o.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[order])
}

// Only a comment, the behaviour is as before.
