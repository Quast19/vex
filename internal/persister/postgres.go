package persister

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/Quast19/vex/internal/book"
	"github.com/Quast19/vex/internal/engine"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	batchSize     = 100
	flushInterval = 50 * time.Millisecond
)

type PostgresPersister struct {
	pool   *pgxpool.Pool
	events <-chan engine.MarketEvent
}

func NewPostgresPersister(pool *pgxpool.Pool, events <-chan engine.MarketEvent) *PostgresPersister {
	return &PostgresPersister{
		pool:   pool,
		events: events,
	}
}

func (p *PostgresPersister) Run(ctx context.Context, workers int) {
	if workers < 1 {
		workers = 1
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.workerLoop(ctx)
		}()
	}

	wg.Wait()
}

func (p *PostgresPersister) workerLoop(ctx context.Context) {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	batch := make([]engine.MarketEvent, 0, batchSize)

	flush := func() {
		if len(batch) == 0 {
			return
		}
		flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := p.writeBatch(flushCtx, batch); err != nil {
			log.Printf("persister flush error (%d events): %v", len(batch), err)
		}
		batch = batch[:0]
	}

	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case ev, ok := <-p.events:
					if !ok {
						flush()
						return
					}
					batch = append(batch, ev)
				default:
					flush()
					return
				}
			}

		case ev, ok := <-p.events:
			if !ok {
				flush()
				return
			}
			batch = append(batch, ev)
			if len(batch) >= batchSize {
				flush()
			}

		case <-ticker.C:
			flush()
		}
	}
}

func (p *PostgresPersister) writeBatch(ctx context.Context, batch []engine.MarketEvent) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Bulk-copy top-of-book market snapshots with engine-stamped Seq
	_, err = tx.CopyFrom(
		ctx,
		pgx.Identifier{"market_events"},
		[]string{"seq", "best_bid_price", "best_bid_qty", "has_bid", "best_ask_price", "best_ask_qty", "has_ask", "trade_count", "payload"},
		pgx.CopyFromSlice(len(batch), func(i int) ([]any, error) {
			ev := batch[i]
			raw, err := json.Marshal(ev)
			if err != nil {
				return nil, err
			}
			return []any{
				ev.Seq,
				ev.BestBidPrice,
				ev.BestBidQty,
				ev.HasBid,
				ev.BestAskPrice,
				ev.BestAskQty,
				ev.HasAsk,
				len(ev.Trades),
				raw,
			}, nil
		}),
	)
	if err != nil {
		return err
	}

	// 2. Flatten ev.Trades while preserving each trade's parent ev.Seq
	type tradeRow struct {
		eventSeq uint64
		trade    book.Trade
	}
	var trades []tradeRow
	for _, ev := range batch {
		for _, t := range ev.Trades {
			trades = append(trades, tradeRow{eventSeq: ev.Seq, trade: t})
		}
	}

	if len(trades) > 0 {
		_, err = tx.CopyFrom(
			ctx,
			pgx.Identifier{"trades"},
			[]string{"event_seq", "maker_order_id", "taker_order_id", "price", "qty"},
			pgx.CopyFromSlice(len(trades), func(i int) ([]any, error) {
				tr := trades[i]
				return []any{tr.eventSeq, tr.trade.MakerOrderID, tr.trade.TakerOrderID, tr.trade.Price, tr.trade.Qty}, nil
			}),
		)
		if err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}
