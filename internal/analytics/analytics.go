// Package analytics records visits off the redirect path.
package analytics

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/BleSSSeDDD/url-shortener/internal/metrics"
	"github.com/segmentio/kafka-go"
)

const (
	topic     = "link-visits"
	batchSize = 128
)

type visit struct {
	ID   string    `json:"id"`
	Code string    `json:"code"`
	At   time.Time `json:"visited_at"`
}

type Stats struct {
	Code      string     `json:"code"`
	Visits    int64      `json:"visits"`
	LastDay   int64      `json:"last_24h"`
	LastVisit *time.Time `json:"last_visit"`
	ExpiresAt *time.Time `json:"expires_at"`
	Expired   bool       `json:"expired"`
}

type Tracker struct {
	db     *sql.DB
	queue  chan visit
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func Start(db *sql.DB, broker string) *Tracker {
	ctx, cancel := context.WithCancel(context.Background())
	t := &Tracker{db: db, queue: make(chan visit, 8192), cancel: cancel}
	var writer *kafka.Writer
	if broker != "" {
		writer = &kafka.Writer{
			Addr: kafka.TCP(broker), Topic: topic, AllowAutoTopicCreation: true,
			RequiredAcks: kafka.RequireAll, BatchSize: 1, MaxAttempts: 2,
			WriteTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second,
		}
		t.wg.Go(func() { t.consume(ctx, broker) })
	}
	t.wg.Go(func() { t.run(ctx, writer) })
	return t
}

func (t *Tracker) Close() {
	t.cancel()
	t.wg.Wait()
}

func (t *Tracker) Record(code string) {
	select {
	case t.queue <- visit{ID: rand.Text(), Code: code, At: time.Now().UTC()}:
	default:
		metrics.VisitsDropped.Inc()
	}
}

func (t *Tracker) Stats(ctx context.Context, code string) (Stats, error) {
	var stats Stats
	err := t.db.QueryRowContext(ctx, `SELECT u.code, u.expires_at, coalesce(u.expires_at <= now(), false),
		count(v.visited_at), count(*) FILTER (WHERE v.visited_at >= now() - interval '24 hours'), max(v.visited_at)
		FROM urls_and_codes u LEFT JOIN link_visits v USING (code)
		WHERE u.code = $1 GROUP BY u.code`, code).Scan(&stats.Code, &stats.ExpiresAt, &stats.Expired,
		&stats.Visits, &stats.LastDay, &stats.LastVisit)
	return stats, err
}

func (t *Tracker) run(ctx context.Context, writer *kafka.Writer) {
	if writer != nil {
		defer func() {
			if err := writer.Close(); err != nil {
				log.Printf("close Kafka writer: %v", err)
			}
		}()
	}

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	batch := make([]visit, 0, batchSize)
	for {
		select {
		case v := <-t.queue:
			batch = append(batch, v)
			if len(batch) < batchSize {
				continue
			}
		case <-ticker.C:
		case <-ctx.Done():
			// HTTP has stopped. Flush pending visits directly before closing the DB.
			for len(t.queue) > 0 {
				batch = append(batch, <-t.queue)
			}
			t.flush(context.Background(), nil, batch)
			return
		}
		t.flush(ctx, writer, batch)
		batch = batch[:0]
	}
}

// A timed-out Kafka write can still arrive. Reuse the same IDs in the fallback
// and in the consumer so that delivery retries cannot double-count a visit.
func (t *Tracker) flush(ctx context.Context, writer *kafka.Writer, batch []visit) {
	if len(batch) == 0 {
		return
	}
	data, err := json.Marshal(batch)
	if err != nil {
		log.Printf("marshal visits: %v", err)
		metrics.VisitsDropped.Add(float64(len(batch)))
		return
	}
	if writer != nil {
		send, cancel := context.WithTimeout(ctx, 2*time.Second)
		err = writer.WriteMessages(send, kafka.Message{Value: data})
		cancel()
		if err == nil {
			return
		}
		log.Printf("Kafka unavailable, writing visits directly: %v", err)
	}
	if err := t.save(context.WithoutCancel(ctx), data); err != nil {
		log.Printf("save visits: %v", err)
		metrics.VisitsDropped.Add(float64(len(batch)))
	}
}

func (t *Tracker) save(parent context.Context, data []byte) error {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	_, err := t.db.ExecContext(ctx, `INSERT INTO link_visits(event_id, code, visited_at)
		SELECT v.id, v.code, v.visited_at
		FROM jsonb_to_recordset($1::jsonb) AS v(id text, code text, visited_at timestamptz)
		JOIN urls_and_codes u USING(code)
		ON CONFLICT (event_id) DO NOTHING`, string(data))
	return err
}

func (t *Tracker) consume(ctx context.Context, broker string) {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers: []string{broker}, GroupID: "url-shortener", Topic: topic, MaxWait: 200 * time.Millisecond,
	})
	defer func() {
		if err := reader.Close(); err != nil {
			log.Printf("close Kafka reader: %v", err)
		}
	}()
	for ctx.Err() == nil {
		msg, err := reader.FetchMessage(ctx)
		if err == nil {
			// Never advance past a failed insert. Rebalancing may redeliver it.
			for ctx.Err() == nil {
				if err = t.save(ctx, msg.Value); err == nil {
					err = reader.CommitMessages(ctx, msg)
					break
				}
				log.Printf("retry visit batch: %v", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("Kafka reader: %v", err)
			time.Sleep(time.Second)
		}
	}
}
