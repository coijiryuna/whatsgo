package whatsapp

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// MessageJob merepresentasikan satu tugas pengiriman pesan yang akan diproses worker per sesi.
type MessageJob struct {
	SessionID string
	JID       types.JID
	Send      func(ctx context.Context, cli *whatsmeow.Client) (string, int64, error)
	Result    chan MessageResult
}

// MessageResult adalah hasil pengiriman satu job.
type MessageResult struct {
	MessageID string
	Timestamp int64
	Err       error
}

// QueueConfig menyimpan parameter anti-spam dari .env.
type QueueConfig struct {
	MinDelayMs       int
	MaxDelayMs       int
	TypingDurationMs int
	BufferSize       int
}

// QueueManager mengelola worker goroutine per session_id.
type QueueManager struct {
	manager *SessionManager
	cfg     QueueConfig

	mu      sync.Mutex
	queues  map[string]*sessionQueue
	baseCtx context.Context
}

type sessionQueue struct {
	ch      chan MessageJob
	pending atomic.Int64
	once    sync.Once
}

// NewQueueManager membuat instance baru.
func NewQueueManager(baseCtx context.Context, manager *SessionManager, cfg QueueConfig) *QueueManager {
	if cfg.MinDelayMs <= 0 {
		cfg.MinDelayMs = 2000
	}
	if cfg.MaxDelayMs < cfg.MinDelayMs {
		cfg.MaxDelayMs = cfg.MinDelayMs
	}
	if cfg.TypingDurationMs <= 0 {
		cfg.TypingDurationMs = 1500
	}
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = 500
	}
	return &QueueManager{
		manager: manager,
		cfg:     cfg,
		queues:  make(map[string]*sessionQueue),
		baseCtx: baseCtx,
	}
}

func (q *QueueManager) getQueue(sessionID string) *sessionQueue {
	q.mu.Lock()
	defer q.mu.Unlock()
	if sq, ok := q.queues[sessionID]; ok {
		return sq
	}
	sq := &sessionQueue{ch: make(chan MessageJob, q.cfg.BufferSize)}
	q.queues[sessionID] = sq
	sq.once.Do(func() {
		go q.worker(sessionID, sq)
	})
	return sq
}

func (q *QueueManager) worker(sessionID string, sq *sessionQueue) {
	for {
		select {
		case <-q.baseCtx.Done():
			return
		case job, ok := <-sq.ch:
			if !ok {
				return
			}
			q.processJob(sq, sessionID, job)
		}
	}
}

func (q *QueueManager) processJob(sq *sessionQueue, sessionID string, job MessageJob) {
	sq.pending.Add(-1)
	ctx, cancel := context.WithTimeout(q.baseCtx, 60*time.Second)
	defer cancel()

	cli, exists := q.manager.GetClient(sessionID)
	if !exists || !cli.IsConnected() || !cli.IsLoggedIn() {
		job.Result <- MessageResult{Err: fmt.Errorf("sesi WhatsApp belum aktif atau belum terhubung")}
		return
	}

	// 1. status mengetik
	_ = cli.SendChatPresence(ctx, job.JID, types.ChatPresenceComposing, types.ChatPresenceMediaText)
	time.Sleep(time.Duration(q.cfg.TypingDurationMs) * time.Millisecond)

	// 2. hentikan mengetik
	_ = cli.SendChatPresence(ctx, job.JID, types.ChatPresencePaused, types.ChatPresenceMediaText)

	msgID, ts, err := job.Send(ctx, cli)
	job.Result <- MessageResult{MessageID: msgID, Timestamp: ts, Err: err}

	// 3. delay acak
	delay := q.cfg.MinDelayMs
	if q.cfg.MaxDelayMs > q.cfg.MinDelayMs {
		delay = q.cfg.MinDelayMs + rand.IntN(q.cfg.MaxDelayMs-q.cfg.MinDelayMs+1)
	}
	time.Sleep(time.Duration(delay) * time.Millisecond)
}

// Enqueue menambahkan job ke antrean sesi. Mengembalikan posisi antrean (1-based).
func (q *QueueManager) Enqueue(sessionID string, job MessageJob) (int, error) {
	sq := q.getQueue(sessionID)
	select {
	case sq.ch <- job:
		sq.pending.Add(1)
		// posisi perkiraan berdasarkan panjang channel saat ini
		pos := len(sq.ch)
		if pos == 0 {
			pos = 1
		}
		return pos, nil
	default:
		return 0, fmt.Errorf("antrean sesi %s penuh", sessionID)
	}
}

// PendingCount mengembalikan jumlah job yang masih mengantre atau sedang diproses.
func (q *QueueManager) PendingCount(sessionID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	sq, ok := q.queues[sessionID]
	if !ok {
		return 0
	}
	return int(sq.pending.Load())
}
