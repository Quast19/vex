package ordergateway

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Quast19/vex/internal/book"
	"github.com/Quast19/vex/internal/broadcaster"
	"github.com/Quast19/vex/internal/engine"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Server struct {
	eng    *engine.Engine
	hub    *broadcaster.Hub
	pool   *pgxpool.Pool
	nextID atomic.Uint64
}

func NewServer(eng *engine.Engine, hub *broadcaster.Hub, pool *pgxpool.Pool) *Server {
	return &Server{
		eng:  eng,
		hub:  hub,
		pool: pool,
	}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /ws", s.hub.ServeWS)
	mux.HandleFunc("POST /orders", s.handleCreateOrder)
	mux.HandleFunc("DELETE /orders/{id}", s.handleCancelOrder)
	mux.HandleFunc("GET /trades", s.handleGetLatestTrades)
	return withCORS(mux)
}

type createOrderRequest struct {
	Side  string `json:"side"`
	Price int64  `json:"price"`
	Qty   int64  `json:"qty"`
}

type tradeResponse struct {
	ID           int64     `json:"id"`
	EventSeq     uint64    `json:"event_seq"`
	MakerOrderID uint64    `json:"maker_order_id"`
	TakerOrderID uint64    `json:"taker_order_id"`
	Price        int64     `json:"price"`
	Qty          int64     `json:"qty"`
	ExecutedAt   time.Time `json:"executed_at"`
}

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	var req createOrderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	var side book.Side
	switch req.Side {
	case "buy", "BUY":
		side = book.SideBuy
	case "sell", "SELL":
		side = book.SideSell
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "side must be buy or sell"})
		return
	}

	if req.Price <= 0 || req.Qty <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "price and qty must be positive"})
		return
	}

	id := s.nextID.Add(1)
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Millisecond)
	defer cancel()

	trades, err := s.eng.SubmitLimit(ctx, id, side, req.Price, req.Qty, time.Now().UnixNano())
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, engine.ErrEngineStopped) {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"order_id": id,
		"trades":   trades,
	})
}

func (s *Server) handleCancelOrder(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil || id == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid order id"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Millisecond)
	defer cancel()

	cancelled, err := s.eng.SubmitCancel(ctx, id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, engine.ErrEngineStopped) {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}

	if !cancelled {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "order not found"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"order_id":  id,
		"cancelled": true,
	})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleGetLatestTrades(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	// 1. Parse ?limit= (default 50, clamp to [1, 200])
	limit := 50
	if rawLimit := q.Get("limit"); rawLimit != "" {
		v, err := strconv.Atoi(rawLimit)
		if err != nil || v < 1 {
			http.Error(w, "invalid limit parameter", http.StatusBadRequest)
			return
		}
		if v > 200 {
			v = 200
		}
		limit = v
	}

	// 2. Optional ?before_seq= cursor for paginating older trades
	var (
		rows pgx.Rows
		err  error
	)
	if rawBefore := q.Get("before_seq"); rawBefore != "" {
		beforeSeq, err := strconv.ParseUint(rawBefore, 10, 64)
		if err != nil {
			http.Error(w, "invalid before_seq parameter", http.StatusBadRequest)
			return
		}
		rows, err = s.pool.Query(r.Context(), `
			SELECT id, event_seq, maker_order_id, taker_order_id, price, qty, executed_at
			FROM trades
			WHERE event_seq < $1
			ORDER BY event_seq DESC, id DESC
			LIMIT $2
		`, beforeSeq, limit)
	} else {
		rows, err = s.pool.Query(r.Context(), `
			SELECT id, event_seq, maker_order_id, taker_order_id, price, qty, executed_at
			FROM trades
			ORDER BY event_seq DESC, id DESC
			LIMIT $1
		`, limit)
	}
	if err != nil {
		log.Printf("query trades error: %v", err)
		http.Error(w, "failed to query trades", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	// Initialize non-nil slice so empty results serialize as [] instead of null
	trades := make([]tradeResponse, 0, limit)
	for rows.Next() {
		var t tradeResponse
		if err := rows.Scan(&t.ID, &t.EventSeq, &t.MakerOrderID, &t.TakerOrderID, &t.Price, &t.Qty, &t.ExecutedAt); err != nil {
			http.Error(w, "failed to scan trade", http.StatusInternalServerError)
			return
		}
		trades = append(trades, t)
	}
	if err := rows.Err(); err != nil {
		http.Error(w, "trade rows iteration error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(trades)
}
